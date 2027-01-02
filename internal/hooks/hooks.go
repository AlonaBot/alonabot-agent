package hooks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sort"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	compactapi "github.com/AlonaBot/AlonaBot/sdk/agent/hook/compact"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// 轮次主动结束时使用的历史说明，追补发起下一次请求时清空。
const (
	ToolEnded = "A tool or hook ended the turn"
	Filtered  = "Stream hooks suppressed the model response"
)

// Run 固定轮次服务快照并保存注入、模型步骤、工具步骤和实际投递结果。
type Run struct {
	OrderInput       func(*provider.Message, []aiapi.Part)               // 使用原片段位置恢复本轮已读取的附件。
	DeliverMedia     func(provider.InlineAttachment) (aiapi.Part, error) // 独立调用将生成附件交付给原调用方。
	Records          *records.Run                                        // 本轮所有实际请求与投递的记录。
	Prepared         func(*models.Model, provider.Request)               // 对话请求准备完成后同步实际模型与窗口估算。
	RestoreImages    func(*models.Model, *provider.Message)              // 对话请求替换后按实际尝试模型恢复本轮图片或转述。
	ImagesRequired   bool                                                // 本轮带有图片且没有转述模型；主模型支持图片时，回退须跳过不支持图片的模型。
	agent            *Dispatcher                                         // agent 指向本轮使用的组件及配置。
	Meta             hook.Meta                                           // meta 关联本轮与当前请求；独立生成的 RunID 为空、Iteration 为零。
	routes           []rpc.Descriptor                                    // routes 保存开始时准入并排序的服务快照，整轮保持不变。
	injections       []hook.Injection                                    // injections 保存插件注入；Request 项在对应请求结束时移除，Run 项保留至轮次结束。
	Inputs           []hook.TurnInput                                    // inputs 保存原始输入及可信来源，供 BeforeRun 与 AfterRun 共用。
	Metadata         map[string]string                                   // metadata 保存插件提交轮次时的注释，只交给钩子，不进入提示词。
	Skip             bool                                                // skip 记录 BeforeRun 要求静默结束本轮；此时不调用模型也不写历史。
	HoldText         bool                                                // HoldText 表示目标不能编辑消息，正文收齐后才一次交给改写钩子。
	EndReason        string                                              // EndReason 仅记录最后一次请求的主动结束原因。
	SkipSupported    bool                                                // skipSupported 表示该入口支持轮次跳过语义，独立任务保持关闭。
	deliveries       []turnapi.Delivery                                  // deliveries 按实际投递顺序保存正文、消息句柄与失败。
	ToolDeliveries   []*message.SendResult                               // ToolDeliveries 保存插件工具自行发送的回执，含其他会话和未送达的发送，不计入本轮投递结果。
	Result           agentapi.RunResult                                  // result 按模型与工具执行顺序累积结果，AfterRun 汇总完整用量。
	MessagesPatched  bool                                                // MessagesPatched 记录钩子是否显式替换了消息。
	HistoryWritten   bool                                                // historyWritten 记录本轮历史是否已追加；代次作废时为 false。
	runMaxTokens     *int                                                // runMaxTokens 保存 BeforeRun 覆盖的输出上限；nil 表示沿用各模型配置。
	requestMaxTokens *int                                                // requestMaxTokens 保存当前请求的输出上限；请求开始时继承 runMaxTokens，nil 表示沿用模型配置。
	RequestTools     *[]string                                           // requestTools 保存当前请求实际可见的工具名；首次请求 Patch 完成前为 nil。
}

// Failure 标记必需钩子失败并保留原始错误链。
type Failure struct {
	cause error // cause 保存发现、调用或 Patch 应用失败的原始原因。
}

// Error 返回必需钩子失败的完整说明。
func (e *Failure) Error() string { return e.cause.Error() }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *Failure) Unwrap() error { return e.cause }

// NewHookRun 建立轮次标识与钩子准入快照，发现失败时同时返回可观察状态和原错。
func (a *Dispatcher) NewHookRun(ctx context.Context, meta hook.Meta, inputs []hook.TurnInput, standalone bool, run *records.Run) (*Run, error) {
	// 1. 为运行分配标识；独立生成保持空 RunID。
	meta.InjectionPositions = true
	h := &Run{agent: a, Meta: meta, Inputs: inputs, Records: run}
	if !standalone {
		h.Meta.RunID = run.ID
		h.Result.RunID = run.ID
	}

	// 2. 重入调用跳过钩子，其余轮次发现全部已注册钩子并固定排序快照。
	if call, ok := ctx.(interface{ Reentrant() bool }); ok && call.Reentrant() {
		return h, nil
	}
	routes, err := rpc.Discover(ctx, rpc.Filter{})
	if err != nil {
		return h, &Failure{err}
	}
	h.routes = sortHookRoutes(routes)
	return h, nil
}

// schemaID 按 SDK 的包路径与具名类型生成 Schema 标识。
func schemaID[T any]() string { t := reflect.TypeFor[T](); return t.PkgPath() + "." + t.Name() }

// hookCall 依次调度匹配阶段的钩子，保留必需钩子失败及可跳过调用的日志。
func hookCall[In, Out any](ctx context.Context, h *Run, stage string, in func() In, apply func(rpc.Descriptor, Out) error, observer bool) error {
	return hookCallUntil(ctx, h, stage, in, apply, observer, nil)
}

// hookCallUntil 在 stop 返回真时跳过剩余钩子，用于 BeforeRun 提出 Skip 后不再调度后续 Patch。
func hookCallUntil[In, Out any](ctx context.Context, h *Run, stage string, in func() In, apply func(rpc.Descriptor, Out) error, observer bool, stop func() bool) error {
	for _, r := range h.routes {
		// 1. 用输入输出 Schema 匹配阶段，后序路由读取前序 Patch 的结果；已满足停止条件时不再调用。
		if r.InputSchemaID != schemaID[In]() || r.OutputSchemaID != schemaID[Out]() {
			continue
		}
		if stop != nil && stop() {
			return nil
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
				slog.Warn(fmt.Sprintf("Agent continued after the %s observer of plugin %s failed: %v", stage, r.PluginID, err), "hook_plugin_id", r.PluginID, "stage", stage, "error", err)
			} else {
				slog.Warn(fmt.Sprintf("Agent skipped the optional %s hook of plugin %s: %v", stage, r.PluginID, err), "hook_plugin_id", r.PluginID, "stage", stage, "error", err)
			}
			continue
		}
		return &Failure{err}
	}
	return nil
}

// BeforeRun 按顺序应用轮次钩子的请求字段补丁与注入变更；任一钩子提出 Skip 后不再调用后续钩子。
func (h *Run) BeforeRun(ctx context.Context, request *agentapi.RunRequest) error {
	return hookCallUntil[hook.RunInput, hook.RunPatch](ctx, h, "BeforeRun", func() hook.RunInput {
		view := *request
		view.Input.Messages = slices.Clone(view.Input.Messages)
		for i := range view.Input.Messages {
			view.Input.Messages[i].Content = PublicParts(view.Input.Messages[i].Content)
		}
		return hook.RunInput{Meta: h.Meta, Request: view, Inputs: h.Inputs, Injections: h.effective(nil), Metadata: h.Metadata}
	}, func(r rpc.Descriptor, p hook.RunPatch) error {
		return h.applyRunPatch(r, p, request)
	}, false, func() bool { return h.Skip })
}

// validateModel 在插件 Patch 边界校验所选模型存在且支持聊天。
func (h *Run) validateModel(name string) error {
	m := h.agent.Models.Model(name)
	if m == nil || m.ModelType != agentconfig.ModelChat {
		return errcode.InvalidArgument.New("unknown chat model")
	}
	return nil
}

// beforeRequest 建立请求标识并应用钩子 Patch，返回消息替换状态与各提示段落。
func (h *Run) beforeRequest(ctx context.Context, view *hook.RequestView, base []hook.Injection) (bool, Prompt, error) {
	// 1. 生成本次请求标识：Run 内为 RunID-序号，独立生成为随机值；重试和模型回退沿用该标识。
	if h.Meta.RunID != "" {
		h.Meta.Iteration++
		h.Meta.RequestID = fmt.Sprintf("%s-%d", h.Meta.RunID, h.Meta.Iteration)
	} else {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return false, Prompt{}, err
		}
		h.Meta.RequestID = hex.EncodeToString(id[:])
	}

	// 2. 输出上限重置为 Run 级取值，再依次调用 BeforeRequest 钩子；后一个钩子读到的 view 已含前一个钩子的 Patch。
	h.requestMaxTokens = h.runMaxTokens
	replaced := false
	rendered, err := renderBase(base, view.Tools)
	if err != nil {
		return false, Prompt{}, err
	}
	err = hookCall[hook.RequestInput, hook.RequestPatch](ctx, h, "BeforeRequest", func() hook.RequestInput {
		return hook.RequestInput{Meta: h.Meta, Request: *view, Injections: h.effective(rendered)}
	}, func(r rpc.Descriptor, p hook.RequestPatch) error {
		if err := h.applyRequestPatch(r, p, view, &replaced); err != nil {
			return err
		}
		if p.Tools != nil {
			var renderErr error
			rendered, renderErr = renderBase(base, view.Tools)
			return renderErr
		}
		return nil
	}, false)

	// 3. 按最终人格和注入归属拆分提示段落。
	return replaced, promptSections(*view, h.effective(rendered)), err
}

// FailureOf 将错误链转换为钩子与轮次结果共用的失败快照，保留取消、超时及已有错误码。
func FailureOf(err error) *agentapi.Failure {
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
	if errors.Is(err, agentmemory.ErrConversationReset) {
		message = agentmemory.ErrConversationReset.Message
	}
	return &agentapi.Failure{Code: code.String(), Message: message}
}

// OnResponse 观察最终模型尝试并追加模型步骤，随后清理当前请求注入。
func (h *Run) OnResponse(ctx context.Context, response llm.Response, err error) {
	_ = hookCall[hook.ResponseOutcome, hook.Observed](context.WithoutCancel(ctx), h, "OnResponse", func() hook.ResponseOutcome {
		return hook.ResponseOutcome{Meta: h.Meta, Response: publicResponse(response), Failure: FailureOf(err)}
	}, func(rpc.Descriptor, hook.Observed) error { return nil }, true)
	h.injections = slices.DeleteFunc(h.injections, func(v hook.Injection) bool { return v.Scope == hook.Request })
	if h.Meta.RunID != "" {
		h.Result.Steps = append(h.Result.Steps, agentapi.RunStep{Kind: agentapi.ModelStep, RequestID: h.Meta.RequestID, Model: &response})
		h.Result.Content = append(h.Result.Content, response.Content...)
	}
}

// AfterRun 汇总完整轮次用量和投递结果，取消后仍向观察者发布终态。
func (h *Run) AfterRun(ctx context.Context, err error) {
	// 1. 仅在每个模型步骤都提供用量时发布合计。
	u := h.Records.Total
	h.Result.InputTokens, h.Result.OutputTokens = u.InputTokens, u.OutputTokens
	h.Result.ReasoningTokens, h.Result.CacheReadTokens, h.Result.CacheWriteTokens = u.ReasoningTokens, u.CacheReadTokens, u.CacheWriteTokens

	// 2. 去除原调用取消信号，继续按快照通知观察者。
	_ = hookCall[hook.RunOutcome, hook.Observed](context.WithoutCancel(ctx), h, "AfterRun", func() hook.RunOutcome {
		return hook.RunOutcome{Meta: h.Meta, Result: publicResult(h.Result), Inputs: h.Inputs, Deliveries: hookDeliveries(h.deliveries), Skipped: h.Skip, HistoryWritten: h.HistoryWritten, Failure: FailureOf(err)}
	}, func(rpc.Descriptor, hook.Observed) error { return nil }, true)
}

// GenerateResponse 为独立生成合并图片转述和所有模型尝试的用量。
func (h *Run) GenerateResponse(model string, content []aiapi.Part, stop provider.StopReason) llm.Response {
	u := h.Records.Total
	return llm.Response{Model: model, Content: aiapi.Coalesce(content), StopReason: string(stop), Usage: aiapi.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		ReasoningTokens: u.ReasoningTokens, CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens}}
}

// responseFrom 保留单个模型步骤的实际模型、正文、停止原因和所有尝试的用量。
func responseFrom(model string, content []aiapi.Part, result provider.Result) llm.Response {
	response := llm.Response{Model: model, Content: aiapi.Coalesce(content), StopReason: string(result.StopReason)}
	if result.Total != nil {
		response.InputTokens = result.Total.InputTokens
		response.OutputTokens = result.Total.OutputTokens
		response.ReasoningTokens, response.CacheReadTokens, response.CacheWriteTokens = result.Total.ReasoningTokens, result.Total.CacheReadTokens, result.Total.CacheWriteTokens
	}
	return response
}

// Deliveries 返回本轮按实际顺序记录的投递正文、句柄与未确认原因。
func (h *Run) Deliveries() []turnapi.Delivery { return h.deliveries }

// hookDeliveries 把 Agent 投递事实投影为 Core 钩子契约。
func hookDeliveries(deliveries []turnapi.Delivery) []hook.Delivery {
	result := make([]hook.Delivery, 0, len(deliveries))
	for _, delivery := range deliveries {
		result = append(result, hook.Delivery{Text: delivery.Text, Messages: delivery.Messages, Failure: delivery.Failure})
	}
	return result
}

// Delivery 按实际投递顺序保存句柄、正文及未确认投递的原因。
func (h *Run) Delivery(delivery turnapi.Delivery) {
	h.deliveries = append(h.deliveries, delivery)
	h.deliveryEvent(delivery)
}

// FilterRunTools 在轮次 Patch 边界校验工具名称并收窄本轮目录。
func FilterRunTools(catalog *agenttools.Catalog, names []string) error {
	var definitions []provider.Tool
	aliases := make(map[string]string, len(catalog.ByName))
	for name, t := range catalog.ByName {
		aliases[hookName(t.Definition)] = name
	}
	names = slices.Clone(names)
	for i, name := range names {
		if alias, ok := aliases[name]; ok {
			name = alias
		}
		names[i] = name
		tool, ok := catalog.ByName[name]
		if !ok {
			return errcode.InvalidArgument.New("unknown run tool")
		}
		definitions = append(definitions, tool.Definition)
	}

	catalog.Definitions = definitions
	for name := range catalog.ByName {
		if !slices.Contains(names, name) {
			delete(catalog.ByName, name)
		}
	}

	return nil
}

// TriggerMessage 读取消息创建事件的可引用句柄，其他触发事件返回空值。
func TriggerMessage(event *message.Event) string {
	if event.Type != eventapi.MessageCreated.Name() {
		return ""
	}
	return event.Ref()
}

// sortHookRoutes 按优先级及稳定身份排序全部已发现的钩子路由。
func sortHookRoutes(routes []rpc.Descriptor) []rpc.Descriptor {
	selected := slices.Clone(routes)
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

// skipHookFailure 按观察者属性、Optional 声明及失败码判断是否继续调度。
func skipHookFailure(optional, observer bool, code errcode.Code) bool {
	return observer || optional && (code == errcode.Unavailable || code == errcode.DeadlineExceeded || code == errcode.NotFound)
}

// BeforeCompact 按路由身份追加保留重点，手动命令没有轮次标识。
func (h *Run) BeforeCompact(ctx context.Context, in *compactapi.Input) error {
	in.Meta = h.Meta
	in.Trigger = compactapi.Auto
	if h.Meta.RunID == "" {
		in.Trigger = compactapi.Manual
	}
	return hookCall(ctx, h, "BeforeCompact", func() compactapi.Input { return *in }, func(r rpc.Descriptor, p compactapi.Patch) error {
		if p.AppendFocus != "" && in.Mode == compactapi.Summary {
			in.Contributions = append(in.Contributions, compactapi.Focus{PluginID: r.PluginID, Text: p.AppendFocus})
		}
		return nil
	}, false)
}

// AfterCompact 同步通知已发布的检查点，观察失败沿用轮次观察者策略。
func (h *Run) AfterCompact(ctx context.Context, out compactapi.Outcome) {
	_ = hookCall(context.WithoutCancel(ctx), h, "AfterCompact", func() compactapi.Outcome { return out }, func(rpc.Descriptor, hook.Observed) error { return nil }, true)
}

// ChatModels 提供钩子选型校验和模型尝试，连接及重试策略由模型目录维护。
type ChatModels interface {
	Model(string) *models.Model
	RetryStream(context.Context, *models.Model, bool, []llm.Message, map[string]string, func(*models.Model, provider.Request) (provider.Request, error)) models.ConversationStream
}

// Dispatcher 借用模型目录建立钩子调度，单轮状态留在 Run。
type Dispatcher struct{ Models ChatModels }
