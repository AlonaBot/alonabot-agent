package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/button"
	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	ruleapi "github.com/AlonaBot/AlonaBot/sdk/rule"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const (
	roleUser      = "user"
	roleAssistant = "assistant"
	roleSystem    = "system"
)

// conversationEntry 记录 Core 会话中保存的一条历史。Kind 为空表示普通正文，其余取值为压缩检查点
// （compressionEntry）、记忆快照（memorySnapshot）和富消息（rich）；Images 是该条目引用的会话图片编号。
type conversationEntry struct {
	Role        string                 `json:"role"`
	Kind        string                 `json:"kind,omitempty"`
	Speaker     string                 `json:"speaker,omitempty"` // 群聊 user 条目的平台外部用户 ID。
	Content     string                 `json:"content"`
	Images      []uint64               `json:"images,omitempty"`
	ImagePaths  []string               `json:"image_paths,omitempty"` // 与 Images 同序的节点路径；普通顶层图片省略。
	Compression *compressionCheckpoint `json:"compression,omitempty"`
	seq         uint64                 // 读取时保留 Core 序号，校验图片所属条目；不写入 JSON。
}

// registerConversation 登记三个对话入口：选项按钮、/ask 命令和触发词或唤醒词消息，都转入 converse。
func (a *component) registerConversation(p *sdk.Plugin) {
	button.On(p, agentChoice).Permission(permissionapi.User).Continue().Handle(func(c *sdk.ContinuationContext, label string) error {
		return a.converse(c, message.Chain{message.Text(label)}, true)
	})
	p.Command("ask").Args("text").Permission(permissionapi.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, chain message.Chain) error {
		c.StopPropagation()
		chain = commandConversationChain(chain, c.Event().Payload.(*message.CreatedPayload).Chain)
		return c.Continue(func(c *sdk.ContinuationContext) error { return a.converse(c, chain, true) })
	})
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.On(eventapi.MessageCreated).Filter(eventapi.MessageFilter{TriggersConfig: "triggers", WakeWordsConfig: "wake_words"}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.EventContext) error {
		selected := a.config.model(c.Config().String("chat_model"))
		if selected == nil || selected.modelType != modelChat {
			missingChatModel.Do(func() {
				slog.Warn("Agent skipped a triggered conversation because no default chat model is available; set a default chat model on the WebUI Models page")
			})
			return nil
		}
		chain := c.Event().Payload.(*message.CreatedPayload).Chain
		if err := c.Continue(func(c *sdk.ContinuationContext) error { return a.converse(c, chain, false) }); err != nil {
			return err
		}
		c.StopPropagation()
		return nil
	})
}

// converse 在延续调用内完成一个对话轮次：读取历史、调度 AI 钩子、流式投递并按代次追加历史。
// 钩子快照建立后，任何退出路径都恰好触发一次 AfterRun。已在本层记录并回复用户的失败只交给 AfterRun，
// 返回值保持回复结果，避免 Core 重复记录同一错误。
func (a *component) converse(c *sdk.ContinuationContext, chain message.Chain, explicit bool) (turnError error) {
	// 1. 先检查对话模型；自由对话在未配置模型时静默忽略，显式触发再按身份提示。
	selected := a.config.model(c.Config().String("chat_model"))
	if selected == nil || selected.modelType != modelChat {
		if !explicit {
			c.Logger().DebugContext(c, "Skipping free chat because no chat model is configured")
			return nil
		}
		if c.Has(permissionapi.Admin) {
			return c.Reply(c.T("agent.no_model.admin"))
		}
		return c.Reply(c.T("agent.no_model"))
	}

	// 2. 固定整轮钩子快照，所有退出路径都由同一 defer 通知 AfterRun。
	var reported error // 已在本层记录日志并回复用户的失败；只交给 AfterRun，不返回给 Core。
	h, err := a.newHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: conversationKey(c), Persona: c.Config().String("default_persona")}, nil, false)
	if h != nil {
		defer func() { h.afterRun(c, errors.Join(reported, turnError)) }()
	}
	if err != nil {
		return errors.Join(err, c.Reply(formatServiceError(c, "agent.hook_error", err)))
	}

	// 3. 持会话锁读取设置、历史、用户档案和图片后立即解锁，建立压缩上下文；再读取本轮输入，
	// 准备人格、技能、记忆和档案段落及发言人。
	db, err := gormdb.Open(c)
	if err != nil {
		reported = err
		return memoryError(c, err)
	}

	session := conversationKey(c)
	lock := a.sessionLock(session)
	// 等 reset 的代次递增和历史清空一起完成，再取得新轮次的代次。
	lock.Lock()
	settings, err := a.settings(c, session, db)
	if err != nil {
		lock.Unlock()
		return err
	}

	// 快照初始化与 reset 共用会话锁；生成期间释放，由代次保护最终追加。
	history, profile, err := a.conversationMemory(c, db, session)
	if err != nil {
		lock.Unlock()
		reported = err
		return memoryError(c, err)
	}

	images, err := storedImages(c, db, session, settings.ImageCount)
	lock.Unlock()
	if err != nil {
		return err
	}

	compression, err := newCompressionContext(a, c, db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		reported = err
		return compressionFailure(c, err)
	}

	input, err := readConversationInput(c, chain)
	if err != nil {
		c.Logger().ErrorContext(c, "message content read failed", "error", err)
		reported = err
		return c.Reply(formatErrorSummary(c, "agent.input_error", err))
	}
	incoming := input.images
	imagesToSave := incoming
	plainText := input.text.String()
	attached := make([]bool, len(incoming))
	for index := range attached {
		attached[index] = true
	}

	prompt, err := a.personaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}

	skills, _ := a.skillSnapshotFor(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = skillPrompt(skills, c.T("agent.skills.header"))
	}

	memory := ""
	if compression.snapshot != nil {
		memory = compression.snapshot.Content
	}

	base := func() ([]hook.Injection, error) { return agentInjections(c.Config(), skillText, &memory, profile) }

	speaker := ""
	if c.Event().Actor != nil {
		speaker = c.Event().Actor.ExternalUserID
	}

	// 4. 记录本轮原始输入供钩子读取，执行 BeforeRun 并取 Patch 后的模型、人格与消息；Patch 只改变发给模型的内容，
	// 历史仍写入原始输入。prepare 在每次模型尝试时按模型能力附原图、转述或图片占位，再交给压缩上下文。
	h.inputs = []hook.TurnInput{{Text: plainText, Speaker: speaker, Message: triggerMessage(c.Event())}}

	// 后登记的 defer 先核对代次，再让外层 AfterRun 读取最终取消与写入结果。
	defer func() {
		lock.Lock()
		current, readError := a.settings(context.WithoutCancel(c), session, db)
		lock.Unlock()
		if readError != nil {
			turnError = errors.Join(turnError, readError)
		} else if current.ResetGeneration != settings.ResetGeneration {
			h.historyWritten = false
			turnError = errors.Join(errConversationReset, turnError)
		}
	}()

	runRequest := agentapi.RunRequest{Input: llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser, Text: plainText}}, Model: selected.name, MaxOutputTokens: selected.maxTokens}}
	if err := h.beforeRun(c, &runRequest); err != nil {
		return errors.Join(err, c.Reply(formatServiceError(c, "agent.hook_error", err)))
	}

	selected = a.config.model(runRequest.Input.Model)
	prompt = runRequest.Input.System
	var turnMessages []provider.Message
	for _, m := range runRequest.Input.Messages {
		turnMessages = append(turnMessages, provider.Message{Role: string(m.Role), Content: m.Text})
	}

	var prefix []provider.Message
	captionName := c.Config().String("image_caption_model")
	captionModel := a.config.model(captionName)
	if captionName != "" && (captionModel == nil || captionModel.modelType != modelChat || !captionModel.imageInput) {
		return fmt.Errorf("$.image_caption_model: must name a configured chat model with image_input enabled")
	}

	var captioned *string
	var attemptUsedCaption bool
	prepare := func(model *configuredModel, request provider.Request, system string) (provider.Request, error) {
		var suffix []provider.Message
		current := provider.Message{Role: roleUser, Content: plainText}
		attemptUsedCaption = !model.imageInput && captionModel != nil && len(imagesToSave) > 0
		switch {
		case model.imageInput:
			current.Images = imagesToSave
			current.Content = imageLegend(plainText, input.imagePaths, attached)
		case attemptUsedCaption:
			// 图片转述每轮只请求一次并缓存；支持图片输入的模型（包括回退模型）仍直接读取原图。
			if captioned == nil {
				captioned = new(a.captionImages(c, db, captionModel, plainText, incoming, input.imagePaths))
			}
			current.Content = *captioned
		default:
			current.Content = imageLegend(prependImages(plainText, len(imagesToSave)), input.imagePaths, make([]bool, len(incoming)))
		}
		suffix = append(suffix, turnMessages...)
		// 仅未替换的原始输入携带本轮图片或图片转述。
		if !h.runRequestPatched {
			suffix[0] = current
		}
		prefix = []provider.Message{{Role: roleSystem, Content: system}}
		return compression.prepare(model, prefix, suffix, request, false)
	}

	// 5. 建立本轮工具目录与消息轮次，绑定发送工具，并按 RunPatch 收窄工具。
	catalog, err := a.listTools(c, c.Logger(), taskActor{Creator: taskCreator{Instance: c.Instance(), User: c.User()}, Target: currentTaskTarget(c.Session(), c.Instance()), Admin: c.Has(permissionapi.Admin), Capabilities: c.Event().Capabilities}, skills)
	if err != nil {
		if c.Err() != nil {
			return c.Err()
		}
		c.Logger().ErrorContext(c, "tool directory failed", "error", err)
		reported = err
		return c.Reply(formatServiceError(c, "agent.tools_error", err))
	}

	round, err := newMessageRound(c, currentTaskTarget(c.Session(), c.Instance()), c, input.attachments)
	if err != nil {
		return err
	}

	round.addTools(&catalog)
	h.bindSend(&catalog, round)

	if runRequest.Tools != nil {
		if err := filterRunTools(&catalog, runRequest.Tools.Names); err != nil {
			return errors.Join(err, c.Reply(formatServiceError(c, "agent.hook_error", err)))
		}
	}

	// 6. 段边界交给外层 Stream，完成前段投递后才继续工具循环。
	var usedCaption bool
	retry := h.hookStream(c, c.Logger(), selected, prompt, base, func(request provider.Request) []provider.Message {
		var messages []provider.Message
		for _, entry := range compression.history {
			messages = append(messages, replayImages(entry, images, false))
		}
		// 钩子看到的是图片占位文本；消息未被钩子替换时，各模型尝试再经 prepare 附原图或转述。
		viewTurn := cloneMessages(turnMessages)
		if !h.runRequestPatched {
			viewTurn[0].Content = imageLegend(prependImages(plainText, len(incoming)), input.imagePaths, make([]bool, len(incoming)))
		}
		messages = append(messages, viewTurn...)
		return append(messages, request.Messages...)
	}, prepare, compression)

	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		model, result, err := retry(request, emit)
		if err == nil {
			a.calibrate(a.config.model(model), compression.lastRequest, result.Usage)
		}
		if err == nil && attemptUsedCaption {
			usedCaption = true
		}
		return model, result, err
	}

	providerError := round.streamConversation(func(emit func(conversationDelta) error) error {
		return runToolLoop(c, c.Logger(), db, provider.Request{}, catalog, c.Config().Bool("tool_search"), stream, emit, h)
	}, h)
	toolLimitReached := errors.Is(providerError, errToolLimit)

	// 7. 已投递条目按原序追加；reset 代次保护旧轮次，后续错误也保留发送事实。
	user := conversationEntry{Role: roleUser, Content: plainText, ImagePaths: input.imagePaths}
	if usedCaption {
		user.Content = *captioned
		imagesToSave = nil
		user.ImagePaths = nil
	}
	if c.ChatType() == message.ChatGroup && c.Event().Actor != nil {
		user.Speaker = c.Event().Actor.ExternalUserID
	}

	if len(round.history) > 0 {
		lock.Lock()
		h.historyWritten, err = a.appendImages(c, db, settings.ResetGeneration, user, round.history, imagesToSave)
		lock.Unlock()
		if err != nil {
			return errors.Join(providerError, err)
		}
	}

	// 8. 按失败类型回复用户：工具上限、钩子失败、压缩失败和用量记录失败各自处理，其余记录日志并回复 Provider 错误。
	if toolLimitReached {
		return c.Reply(c.T("agent.tool_limit", "limit", strconv.Itoa(toolStepLimit)))
	}
	if providerError != nil {
		if c.Err() != nil {
			return c.Err()
		}
		var hookFailure *hookError
		if errors.As(providerError, &hookFailure) {
			return errors.Join(providerError, c.Reply(formatServiceError(c, "agent.hook_error", providerError)))
		}
		if errors.Is(providerError, errCompression) {
			reported = providerError
			return compressionFailure(c, providerError)
		}
		if errors.Is(providerError, errModelUsage) {
			return providerError
		}

		c.Logger().ErrorContext(c, "provider conversation failed", "error", providerError)
		reported = providerError
		return c.Reply(formatProviderError(c, providerError))
	}
	return nil
}

// readConversation 分页读取会话的全部条目并按原序返回，每条记下 Core 序号；不做截取，哪些条目对模型可见由压缩上下文决定。
func readConversation(ctx context.Context, key string) ([]conversationEntry, error) {
	var recent []conversationEntry
	var from uint64
	for {
		entries, next, more, err := conversationapi.List(ctx, key, from)
		if err != nil {
			return nil, err
		}
		for _, stored := range entries {
			var entry conversationEntry
			if err := json.Unmarshal(stored.Entry, &entry); err != nil {
				return nil, fmt.Errorf("decode conversation entry %d: %w", stored.Seq, err)
			}
			entry.seq = stored.Seq
			recent = append(recent, entry)
		}
		if !more {
			break
		}
		from = next
	}
	return recent, nil
}
