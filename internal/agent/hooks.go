package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const (
	// agentPluginID 标识官方 Agent 段落的可信所有者。
	agentPluginID = "alonabot-agent-official"
	// skillsInjectionKey 标识本轮可用技能说明。
	skillsInjectionKey = "skills"
	// memoryInjectionKey 标识内置记忆段落，内容取自会话首条 memory_snapshot 条目冻结的笔记。
	memoryInjectionKey = "memory"
	// profileInjectionKey 标识本轮读取的用户档案。
	profileInjectionKey = "profile"
	// datetimeInjectionKey 标识每次请求生成的日期时间段落。
	datetimeInjectionKey = "datetime"
)

// errConversationReset 保留会话代次作废的取消原因，供生成与识别共同使用。
var errConversationReset = errcode.Cancelled.New("conversation reset during turn")

// hookRun 持有一次 Run 或独立生成的钩子快照、注入及已确认结果。
type hookRun struct {
	agent             *component         // agent 指向本轮使用的组件及配置。
	logger            *slog.Logger       // logger 保留发起调用的身份，供各阶段记录 Hook 失败。
	meta              hook.Meta          // meta 关联本轮与当前请求；独立生成的 RunID 为空、Iteration 为零。
	routes            []rpc.Descriptor   // routes 保存开始时准入并排序的服务快照，整轮保持不变。
	injections        []hook.Injection   // injections 保存插件注入；Request 项在对应请求结束时移除，Run 项保留至轮次结束。
	inputs            []hook.TurnInput   // inputs 保存原始输入及可信来源，供 BeforeRun 与 AfterRun 共用。
	deliveries        []hook.Delivery    // deliveries 按实际投递顺序保存正文、消息句柄与失败。
	result            agentapi.RunResult // result 按模型与工具执行顺序累积结果，AfterRun 汇总完整用量。
	runRequestPatched bool               // runRequestPatched 记录本轮是否已应用 RunPatch.Request，即使消息文本保持相同。
	historyWritten    bool               // historyWritten 记录本轮历史是否已追加；代次作废时为 false。
	runMaxTokens      *int               // runMaxTokens 保存 BeforeRun 覆盖的输出上限；nil 表示沿用各模型配置。
	requestMaxTokens  *int               // requestMaxTokens 保存当前请求的输出上限；请求开始时继承 runMaxTokens，nil 表示沿用模型配置。
	requestTools      *[]string          // requestTools 保存当前请求实际可见的工具名；首次请求 Patch 完成前为 nil。
}

// hookError 标记应交由调用入口处理的必需修改钩子错误，并保留原始错误链。
type hookError struct {
	cause error // cause 保存发现、调用或 Patch 应用失败的原始原因。
}

// Error 返回必需钩子失败的完整错误文本。
func (e *hookError) Error() string { return e.cause.Error() }

// Unwrap 暴露原始原因，保留错误码与取消原因的识别。
func (e *hookError) Unwrap() error { return e.cause }

// newHookRun 建立标识和整轮服务快照；重入或空名单保留空快照，发现失败同时返回运行状态与错误。
func (a *component) newHookRun(ctx context.Context, logger *slog.Logger, meta hook.Meta, inputs []hook.TurnInput, standalone bool) (*hookRun, error) {
	// 1. 为运行分配标识；独立生成保持空 RunID。
	h := &hookRun{agent: a, logger: logger, meta: meta, inputs: inputs}
	if !standalone {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return nil, err
		}
		h.meta.RunID = hex.EncodeToString(id[:])
		h.result.RunID = h.meta.RunID
	}

	// 2. 按重入状态和名单决定是否发现服务，整轮只持有这一份快照。
	if call, ok := ctx.(interface{ Reentrant() bool }); ok && call.Reentrant() {
		return h, nil
	}
	allowed := a.config.hookAllowedPlugins
	if len(allowed) == 0 {
		return h, nil
	}
	routes, err := rpc.Discover(ctx, rpc.Filter{})
	if err != nil {
		return h, &hookError{err}
	}
	h.routes = allowedHookRoutes(routes, allowed)
	return h, nil
}

// schemaID 按 SDK 的具名类型规则取得完整 Schema ID。
func schemaID[T any]() string { t := reflect.TypeFor[T](); return t.PkgPath() + "." + t.Name() }

// hookCall 顺序调用匹配阶段的服务；可跳过的失败由本层记录，必需失败保留原因返回入口。
func hookCall[In, Out any](ctx context.Context, h *hookRun, stage string, in func() In, apply func(rpc.Descriptor, Out) error, observer bool) error {
	for _, r := range h.routes {
		// 1. 用输入输出 Schema 匹配阶段，后序路由读取前序 Patch 的结果。
		if r.InputSchemaID != schemaID[In]() || r.OutputSchemaID != schemaID[Out]() {
			continue
		}
		out, err := rpc.JSON[In, Out](r.Target).Call(ctx, in())
		if err == nil {
			err = apply(r, out)
		}
		if err == nil {
			continue
		}

		// 2. 仅由本层记录允许跳过的错误，其余原因交给入口处理。
		code := errcode.Of(err)
		if skipHookFailure(r.Optional, observer, code) {
			if observer {
				h.logger.Warn(fmt.Sprintf("Agent continued after the %s observer of plugin %s failed: %v", stage, r.PluginID, err), "hook_plugin_id", r.PluginID, "stage", stage, "error", err)
			} else {
				h.logger.Warn(fmt.Sprintf("Agent skipped the optional %s hook of plugin %s: %v", stage, r.PluginID, err), "hook_plugin_id", r.PluginID, "stage", stage, "error", err)
			}
			continue
		}
		return &hookError{err}
	}
	return nil
}

// changes 先校验插件注入的所有权与作用域，再按插件、作用域和 Key 更新运行态存储。
func (h *hookRun) changes(r rpc.Descriptor, changes []hook.InjectionChange) error {
	// 1. 整批校验通过后才修改注入存储。
	for _, change := range changes {
		if r.PluginID == agentPluginID || change.Key == "" || change.Scope != hook.Run && change.Scope != hook.Request || change.Op != hook.Upsert && change.Op != hook.Delete || h.meta.RunID == "" && change.Scope == hook.Run {
			return errcode.InvalidArgument.New("invalid hook injection")
		}
	}

	// 2. 所有者取自服务描述符 r 的 PluginID 与 RouteID，不信任插件自报；先删除同一 PluginID、Scope、Key 的旧注入，Upsert 再追加新注入。
	for _, c := range changes {
		h.injections = slices.DeleteFunc(h.injections, func(v hook.Injection) bool { return v.PluginID == r.PluginID && v.Scope == c.Scope && v.Key == c.Key })
		if c.Op == hook.Upsert {
			h.injections = append(h.injections, hook.Injection{PluginID: r.PluginID, RouteID: r.RouteID, Scope: c.Scope, Key: c.Key, Text: c.Text})
		}
	}
	return nil
}

// effective 返回本次请求生效的注入：base 中的 Agent 段落、插件注入，最后是时间段落。
func (h *hookRun) effective(base []hook.Injection) []hook.Injection {
	// 1. 同一插件、同一 Key 同时有 Run 与 Request 注入时丢弃 Run 注入；其余按路由在发现快照中的位置、再按 Key 排序。
	result := slices.Clone(base)
	var plugins []hook.Injection
	for _, v := range h.injections {
		if v.Scope == hook.Run && slices.ContainsFunc(h.injections, func(w hook.Injection) bool {
			return w.PluginID == v.PluginID && w.Key == v.Key && w.Scope == hook.Request
		}) {
			continue
		}
		plugins = append(plugins, v)
	}

	rank := func(v hook.Injection) int {
		for i, r := range h.routes {
			if r.PluginID == v.PluginID && r.RouteID == v.RouteID {
				return i
			}
		}
		return len(h.routes)
	}
	sort.SliceStable(plugins, func(i, j int) bool {
		x, y := rank(plugins[i]), rank(plugins[j])
		if x != y {
			return x < y
		}
		return plugins[i].Key < plugins[j].Key
	})

	// 2. Agent 固定段落在前，插件注入居中，易变时间段落在最后。
	var datetime []hook.Injection
	result = slices.DeleteFunc(result, func(v hook.Injection) bool {
		if v.Key == datetimeInjectionKey {
			datetime = append(datetime, v)
			return true
		}
		return false
	})

	return append(append(result, plugins...), datetime...)
}

// agentInjections 按技能、记忆、档案、时间的顺序构建 Agent 段落；memory 为 nil（定时任务）或 memory_enabled 关闭时不生成记忆段落。
func agentInjections(values config.Values, skills string, memory *string, profile string) ([]hook.Injection, error) {
	// 1. 按配置省略不可用段落，保持技能、记忆和档案的稳定顺序。
	var result []hook.Injection
	add := func(key, text string) {
		result = append(result, hook.Injection{PluginID: agentPluginID, Scope: hook.Request, Key: key, Text: text})
	}
	if skills != "" {
		add(skillsInjectionKey, skills)
	}
	if values.Bool("memory_enabled") && memory != nil {
		add(memoryInjectionKey, *memory)
	}
	if profile != "" {
		add(profileInjectionKey, profile)
	}

	// 2. 当前时间按请求计算，并放在其余 Agent 段落之后。
	location, err := promptTimezone(values.String("timezone"))
	if err != nil {
		return nil, err
	}
	if values.Bool("datetime_prompt") {
		add(datetimeInjectionKey, time.Now().In(location).Format("2006-01-02 15:04:05 Monday MST -07:00")+" "+location.String())
	}

	return result, nil
}

// promptTimezone 解析配置时区；空值使用主机时区，非法名称保留原始错误。
func promptTimezone(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("$.timezone: %w", err)
	}
	return location, nil
}

// beforeRun 依次调用 BeforeRun 钩子并应用各自的 RunPatch：可整体替换 req，也可增删 Run 与 Request 注入。
func (h *hookRun) beforeRun(ctx context.Context, req *agentapi.RunRequest) error {
	return hookCall[hook.RunInput, hook.RunPatch](ctx, h, "BeforeRun", func() hook.RunInput {
		return hook.RunInput{Meta: h.meta, Request: *req, Inputs: h.inputs, Injections: h.effective(nil)}
	}, func(r rpc.Descriptor, p hook.RunPatch) error {
		return h.applyRunPatch(r, p, req)
	}, false)
}

// validateModel 校验插件选定的模型已配置且支持聊天。
func (h *hookRun) validateModel(name string) error {
	m := h.agent.config.model(name)
	if m == nil || m.modelType != modelChat {
		return errcode.InvalidArgument.New("unknown chat model")
	}
	return nil
}

// beforeRequest 生成请求标识、应用请求 Patch 并拼装 system；返回值标明消息是否被替换。
func (h *hookRun) beforeRequest(ctx context.Context, view *hook.RequestView, base []hook.Injection) (bool, string, error) {
	// 1. 生成本次请求标识：Run 内为 RunID-序号，独立生成为随机值；重试和模型回退沿用该标识。
	if h.meta.RunID != "" {
		h.meta.Iteration++
		h.meta.RequestID = fmt.Sprintf("%s-%d", h.meta.RunID, h.meta.Iteration)
	} else {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return false, "", err
		}
		h.meta.RequestID = hex.EncodeToString(id[:])
	}

	// 2. 输出上限重置为 Run 级取值，再依次调用 BeforeRequest 钩子；后一个钩子读到的 view 已含前一个钩子的 Patch。
	h.requestMaxTokens = h.runMaxTokens
	replaced := false
	err := hookCall[hook.RequestInput, hook.RequestPatch](ctx, h, "BeforeRequest", func() hook.RequestInput {
		return hook.RequestInput{Meta: h.meta, Request: *view, Injections: h.effective(base)}
	}, func(r rpc.Descriptor, p hook.RequestPatch) error {
		return h.applyRequestPatch(r, p, view, &replaced)
	}, false)

	// 3. 以最终人格及有效段落拼装 Provider 的系统提示。
	system := (hook.RequestInput{Request: *view, Injections: h.effective(base)}).SystemText()
	return replaced, system, err
}

// hookTools 将 Provider 工具目录转换为钩子的只读描述。
func hookTools(tools []provider.Tool) []hook.Tool {
	var result []hook.Tool
	for _, t := range tools {
		result = append(result, hook.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	return result
}

// providerTools 将钩子筛选后的工具转换为 Provider 目录。
func providerTools(tools []hook.Tool) []provider.Tool {
	var result []provider.Tool
	for _, t := range tools {
		result = append(result, provider.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	return result
}

// hookMessages 把压缩前的消息转成钩子视图：跳过 system 消息，每条工具结果拆成独立的 tool 消息，
// ToolCall 的 Replay 只读地带到所在消息上。
func hookMessages(messages []provider.Message) []hook.Message {
	var result []hook.Message
	for _, m := range messages {
		if m.Role == roleSystem {
			continue
		}
		v := hook.Message{Role: hook.Role(m.Role), Text: m.Content}
		for _, c := range m.ToolCalls {
			v.ToolCalls = append(v.ToolCalls, agentapi.ToolCall{Name: c.Name, CallID: c.ID, Arguments: c.Arguments})
			v.Replay = c.Replay
		}
		if len(m.ToolResults) == 0 {
			result = append(result, v)
		}
		for _, t := range m.ToolResults {
			result = append(result, hook.Message{Role: hook.RoleTool, Text: t.Content, ToolResult: &agentapi.ToolResult{Call: agentapi.ToolCall{CallID: t.ToolCallID}, Text: t.Content}})
		}
	}
	return result
}

// providerMessages 把钩子消息转回 Provider 消息，tool 消息还原为 user 角色的 ToolResult。
// 这里带回的 Replay 不被采用：hookStream 清空它，再按 CallID 从原请求恢复。
func providerMessages(messages []hook.Message) []provider.Message {
	var result []provider.Message
	for _, m := range messages {
		v := provider.Message{Role: string(m.Role), Content: m.Text}
		for _, c := range m.ToolCalls {
			v.ToolCalls = append(v.ToolCalls, provider.ToolCall{Name: c.Name, ID: c.CallID, Arguments: c.Arguments, Replay: m.Replay})
		}
		if m.ToolResult != nil {
			v.Role = roleUser
			v.ToolResults = []provider.ToolResult{{ToolCallID: m.ToolResult.Call.CallID, Content: m.ToolResult.Text}}
		}
		result = append(result, v)
	}
	return result
}

// hookFailure 把错误转成钩子观察到的 Failure：nil 返回 nil；context 取消与超时分别映射为 Cancelled、DeadlineExceeded；
// 会话在本轮期间被重置、轮次作废时 Message 只用固定说明。
func hookFailure(err error) *agentapi.Failure {
	if err == nil {
		return nil
	}
	code := errcode.Of(err)
	if errors.Is(err, context.Canceled) {
		code = errcode.Cancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		code = errcode.DeadlineExceeded
	}
	message := err.Error()
	if errors.Is(err, errConversationReset) {
		message = errConversationReset.Message
	}
	return &agentapi.Failure{Code: code.String(), Message: message}
}

// onResponse 观察重试链的最终结果，清理 Request 注入，并向 Run 追加模型步骤。
func (h *hookRun) onResponse(ctx context.Context, response llm.Response, err error) {
	_ = hookCall[hook.ResponseOutcome, hook.Observed](context.WithoutCancel(ctx), h, "OnResponse", func() hook.ResponseOutcome {
		return hook.ResponseOutcome{Meta: h.meta, Response: response, Failure: hookFailure(err)}
	}, func(rpc.Descriptor, hook.Observed) error { return nil }, true)
	h.injections = slices.DeleteFunc(h.injections, func(v hook.Injection) bool { return v.Scope == hook.Request })
	if h.meta.RunID != "" {
		h.result.Steps = append(h.result.Steps, agentapi.RunStep{Kind: agentapi.ModelStep, RequestID: h.meta.RequestID, Model: &response})
		h.result.Text += response.Text
	}
}

// afterRun 汇总所有已确认步骤的完整用量，并在取消后继续通知整轮观察者。
func (h *hookRun) afterRun(ctx context.Context, err error) {
	// 1. 仅在每个模型步骤都提供用量时发布合计。
	input, output := 0, 0
	complete := true
	for _, step := range h.result.Steps {
		if step.Model != nil {
			if step.Model.InputTokens == nil || step.Model.OutputTokens == nil {
				complete = false
			} else {
				input += *step.Model.InputTokens
				output += *step.Model.OutputTokens
			}
		}
	}
	if complete && len(h.result.Steps) > 0 {
		h.result.InputTokens = &input
		h.result.OutputTokens = &output
	}

	// 2. 去除原调用取消信号，继续按快照通知观察者。
	_ = hookCall[hook.RunOutcome, hook.Observed](context.WithoutCancel(ctx), h, "AfterRun", func() hook.RunOutcome {
		return hook.RunOutcome{Meta: h.meta, Result: h.result, Inputs: h.inputs, Deliveries: h.deliveries, HistoryWritten: h.historyWritten, Failure: hookFailure(err)}
	}, func(rpc.Descriptor, hook.Observed) error { return nil }, true)
}

// responseFrom 保留实际模型、文本、停止原因和可选用量，零用量通过指针保留。
func responseFrom(model, text string, result provider.Result) llm.Response {
	response := llm.Response{Model: model, Text: text, StopReason: string(result.StopReason)}
	if result.Usage != nil {
		response.InputTokens = &result.Usage.InputTokens
		response.OutputTokens = &result.Usage.OutputTokens
	}
	return response
}

// delivery 按回执顺序汇集本段消息句柄，并保留未完整投递的原因。
func (h *hookRun) delivery(text string, receipts []messageReceipt) {
	d := hook.Delivery{Text: text}
	for _, r := range receipts {
		for _, part := range r.Parts {
			d.Messages = append(d.Messages, part.MessageReferences...)
		}
		if r.Status != "accepted" || r.Error != "" {
			d.Failure = &agentapi.Failure{Code: errcode.Unavailable.String(), Message: r.Error}
		}
	}
	h.deliveries = append(h.deliveries, d)
}

// bindSend 包装本轮发送工具，将已产生的富消息回执同步记录到 Run；策略禁止发送时目录中没有该工具，保持原样。
func (h *hookRun) bindSend(catalog *toolCatalog, r *messageRound) {
	t, ok := catalog.byName[sendMessageToolName]
	if !ok {
		return
	}
	send := t.local
	t.local = func(args json.RawMessage) (string, error) {
		before := len(r.history)
		text, err := send(args)
		if len(r.history) > before {
			var receipt messageReceipt
			if decode := json.Unmarshal([]byte(text), &receipt); decode != nil {
				return text, fmt.Errorf("decode send receipt: %w", decode)
			}

			h.delivery(strings.TrimSuffix(r.history[len(r.history)-1].Content, "\n"+text), []messageReceipt{receipt})
		}
		return text, err
	}
	catalog.byName[sendMessageToolName] = t
}

// hookStream 在尝试循环之外执行钩子，所有尝试共享最终请求视图，日志沿用调用方 logger。
func (h *hookRun) hookStream(ctx context.Context, logger *slog.Logger, selected *configuredModel, persona string, base func() ([]hook.Injection, error), full func(provider.Request) []provider.Message, prepare func(*configuredModel, provider.Request, string) (provider.Request, error), compression *compressionContext) conversationStream {
	return func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		// 1. 在尝试循环外应用一次请求钩子，冻结本次 system 和工具子集。
		injections, err := base()
		if err != nil {
			return "", provider.Result{}, err
		}
		initialTokens := selected.maxTokens
		if h.runMaxTokens != nil {
			initialTokens = *h.runMaxTokens
		}
		view := hook.RequestView{Persona: persona, Model: selected.name, MaxOutputTokens: initialTokens, Messages: hookMessages(full(request)), Tools: hookTools(request.Tools)}
		replaced, system, err := h.beforeRequest(ctx, &view, injections)
		if err != nil {
			return "", provider.Result{}, err
		}
		request.Tools = providerTools(view.Tools)
		names := []string{}
		for _, tool := range view.Tools {
			names = append(names, tool.Name)
		}
		h.requestTools = &names
		var text strings.Builder

		// 2. 各尝试模型按自身容量压缩；消息 Patch 只含文本，Replay 从原请求恢复。
		stream := h.agent.config.retryStream(ctx, logger, h.agent.config.model(view.Model), func(model *configuredModel, current provider.Request) (provider.Request, error) {
			current.MaxTokens = model.maxTokens
			if h.requestMaxTokens != nil && *h.requestMaxTokens > 0 {
				current.MaxTokens = *h.requestMaxTokens
			}
			// 消息被钩子替换时，以 Patch 后的消息为全部输入，用清空历史的压缩副本只做容量裁剪，不附原图或转述；
			// 未替换时走调用方的 prepare。
			if replaced {
				current.Messages = providerMessages(view.Messages)
				originals := make(map[string]provider.ToolCall)
				for _, message := range full(request) {
					for _, call := range message.ToolCalls {
						originals[call.ID] = call
					}
				}
				for mi := range current.Messages {
					for ci, call := range current.Messages[mi].ToolCalls {
						call.Replay = nil
						if original, ok := originals[call.ID]; ok {
							original.Name = call.Name
							original.Arguments = call.Arguments
							call = original
						}
						current.Messages[mi].ToolCalls[ci] = call
					}
				}
				candidate := *compression
				candidate.history = nil
				candidate.summary = ""
				candidate.working = nil
				candidate.workingCount = 0
				candidate.workingSummary = ""
				var err error
				current, err = candidate.prepare(model, []provider.Message{{Role: roleSystem, Content: system}}, nil, current, false)
				if err != nil {
					return current, err
				}
				compression.lastRequest = current
			} else {
				var err error
				current, err = prepare(model, current, system)
				if err != nil {
					return current, err
				}
			}
			current.Messages = slices.DeleteFunc(current.Messages, func(m provider.Message) bool { return m.Role == roleSystem })
			current.Messages = append([]provider.Message{{Role: roleSystem, Content: system}}, current.Messages...)

			return current, nil
		})

		// 3. 仅对最终尝试结果运行观察者，已交付增量按原序汇总。
		model, result, err := stream(request, func(event provider.Event) error {
			if err := emit(event); err != nil {
				return err
			}
			text.WriteString(event.Text)
			return nil
		})
		h.onResponse(ctx, responseFrom(model, text.String(), result), err)

		return model, result, err
	}
}

// filterRunTools 校验并收窄本轮工具目录，未知名称返回错误。
func filterRunTools(catalog *toolCatalog, names []string) error {
	var definitions []provider.Tool
	for _, name := range names {
		tool, ok := catalog.byName[name]
		if !ok {
			return errcode.InvalidArgument.New("unknown run tool")
		}
		definitions = append(definitions, tool.definition)
	}

	catalog.definitions = definitions
	for name := range catalog.byName {
		if !slices.Contains(names, name) {
			delete(catalog.byName, name)
		}
	}

	return nil
}

// generateHooks 为独立生成建立请求级调度，返回 Patch 后的模型和文本请求。
func (a *component) generateHooks(c *sdk.RPCContext, selected *configuredModel, request provider.Request) (*hookRun, *configuredModel, provider.Request, error) {
	// 1. 新建只调度请求级钩子的 hookRun，取 system 消息作人格构造请求视图，再调用 BeforeRequest 钩子。
	h, err := a.newHookRun(c, c.Logger(), hook.Meta{}, nil, true)
	if err != nil {
		return h, selected, request, err
	}
	persona := ""
	for _, m := range request.Messages {
		if m.Role == roleSystem {
			persona = m.Content
		}
	}
	view := hook.RequestView{Persona: persona, Messages: hookMessages(request.Messages), Model: selected.name, MaxOutputTokens: request.MaxTokens}

	_, system, err := h.beforeRequest(c, &view, nil)
	if err != nil {
		return h, selected, request, err
	}

	// 2. 将最终文本视图及注入交给 Provider，输出零值仍沿用模型配置。
	request.Messages = providerMessages(view.Messages)
	request.Messages = append([]provider.Message{{Role: roleSystem, Content: system}}, request.Messages...)
	selected = a.config.model(view.Model)
	request.MaxTokens = view.MaxOutputTokens
	if request.MaxTokens == 0 {
		request.MaxTokens = selected.maxTokens
	}

	return h, selected, request, nil
}

// triggerMessage 取得创建事件的触发消息句柄，按钮等其他事件返回空串。
func triggerMessage(event *message.Event) string {
	if event.Type != eventapi.MessageCreated.Name() {
		return ""
	}
	return event.Ref()
}

// applyRequestPatch 校验并应用当前请求的可写字段与插件注入，保留模型工具描述。
func (h *hookRun) applyRequestPatch(r rpc.Descriptor, p hook.RequestPatch, view *hook.RequestView, replaced *bool) error {
	// 1. 校验并应用模型、输出上限、人格和文本消息。
	if p.Model != nil {
		if err := h.validateModel(*p.Model); err != nil {
			return err
		}
		view.Model = *p.Model
	}
	if p.MaxOutputTokens != nil {
		if *p.MaxOutputTokens < 0 {
			return errcode.InvalidArgument.New("max_output_tokens must be non-negative")
		}
		view.MaxOutputTokens = *p.MaxOutputTokens
		h.requestMaxTokens = p.MaxOutputTokens
	}
	if p.Persona != nil {
		view.Persona = *p.Persona
	}
	if p.Messages != nil {
		for _, m := range *p.Messages {
			if m.Role != hook.RoleUser && m.Role != hook.RoleAssistant && m.Role != hook.RoleTool {
				return errcode.InvalidArgument.New("invalid hook message role")
			}
		}
		view.Messages = *p.Messages
		*replaced = true
	}

	// 2. 工具只保留当前视图的子集，描述仍取可信目录。
	if p.Tools != nil {
		if h.meta.RunID == "" && len(*p.Tools) > 0 {
			return errcode.InvalidArgument.New("standalone generation does not support tools")
		}
		var selected []hook.Tool
		for _, tool := range *p.Tools {
			index := slices.IndexFunc(view.Tools, func(v hook.Tool) bool { return v.Name == tool.Name })
			if index < 0 {
				return errcode.InvalidArgument.New("unknown hook tool")
			}
			selected = append(selected, view.Tools[index])
		}
		view.Tools = selected
	}

	// 3. 注入继续按服务身份绑定所有者及作用域。
	return h.changes(r, p.Injections)
}

// allowedHookRoutes 按插件名单筛选快照，并按优先级、插件 ID、路由 ID 排序。
func allowedHookRoutes(routes []rpc.Descriptor, allowed []string) []rpc.Descriptor {
	var selected []rpc.Descriptor
	for _, r := range routes {
		if slices.Contains(allowed, "*") || slices.Contains(allowed, r.PluginID) {
			selected = append(selected, r)
		}
	}
	sort.Slice(selected, func(i, j int) bool {
		x, y := selected[i], selected[j]
		if x.Priority != y.Priority {
			return x.Priority < y.Priority
		}
		if x.PluginID != y.PluginID {
			return x.PluginID < y.PluginID
		}
		return x.RouteID < y.RouteID
	})
	return selected
}

// skipHookFailure 判断观察者失败或 Optional 调用级错误是否允许继续。
func skipHookFailure(optional, observer bool, code errcode.Code) bool {
	return observer || optional && (code == errcode.Unavailable || code == errcode.DeadlineExceeded || code == errcode.NotFound)
}

// applyRunPatch 应用一个 BeforeRun 钩子的 RunPatch：先替换请求，再更新注入。
func (h *hookRun) applyRunPatch(r rpc.Descriptor, p hook.RunPatch, req *agentapi.RunRequest) error {
	// 1. Patch 带完整请求时，校验模型与请求后整体替换 req，标记 runRequestPatched，并以新请求的 MaxOutputTokens 作为 Run 级输出上限。
	if p.Request != nil {
		if err := h.validateModel(p.Request.Input.Model); err != nil {
			return err
		}
		if err := llm.Validate(p.Request.Input); err != nil {
			return err
		}
		*req = *p.Request
		h.runRequestPatched = true
		h.runMaxTokens = new(req.Input.MaxOutputTokens)
	}

	// 2. 请求注入留至第一次模型请求，Run 注入留至整轮结束。
	return h.changes(r, p.Injections)
}
