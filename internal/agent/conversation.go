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
	"github.com/AlonaBot/AlonaBot/sdk/button"
	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const (
	roleUser      = "user"
	roleAssistant = "assistant"
	roleSystem    = "system"
)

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

func (a *component) registerConversation(p *sdk.Plugin) {
	button.On(p, agentChoice).Permission(sdk.User).Continue().Handle(func(c *sdk.ContinuationContext, label string) error {
		return a.converse(c, message.Chain{message.Text(label)}, true)
	})
	p.Command("ask").Args("text").Permission(sdk.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, chain message.Chain) error {
		c.StopPropagation()
		chain = commandConversationChain(chain, c.Event().Payload.(*message.CreatedPayload).Chain)
		return c.Continue(func(c *sdk.ContinuationContext) error { return a.converse(c, chain, true) })
	})
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.On(sdk.MessageCreated).Filter(sdk.MessageFilter{TriggersConfig: "triggers", WakeWordsConfig: "wake_words"}).Rule(sdk.NotCommand()).Handle(func(c *sdk.EventContext) error {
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

func (a *component) converse(c *sdk.ContinuationContext, chain message.Chain, explicit bool) error {
	// 1. 先检查对话模型；自由对话在未配置模型时静默忽略，显式触发再按身份提示。
	selected := a.config.model(c.Config().String("chat_model"))
	if selected == nil || selected.modelType != modelChat {
		if !explicit {
			c.Logger().DebugContext(c, "Skipping free chat because no chat model is configured")
			return nil
		}
		if c.Has(sdk.Admin) {
			return c.Reply(c.T("agent.no_model.admin"))
		}
		return c.Reply(c.T("agent.no_model"))
	}

	// 2. 在延续调用内读取当前选择与最近的历史，按原序组装请求。
	db, err := gormdb.Open(c)
	if err != nil {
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
		return memoryError(c, err)
	}
	images, err := storedImages(c, db, session, settings.ImageCount)
	lock.Unlock()
	if err != nil {
		return err
	}
	compression, err := newCompressionContext(a, c, db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		return compressionFailure(c, err)
	}
	input, err := readConversationInput(c, chain)
	if err != nil {
		c.Logger().ErrorContext(c, "message content read failed", "error", err)
		return errors.Join(err, c.Reply(formatErrorSummary(c, "agent.input_error", err)))
	}
	incoming := input.images
	imagesToSave := incoming
	plainText := input.text.String()
	attached := make([]bool, len(incoming))
	for index := range attached {
		attached[index] = true
	}
	var prefix []provider.Message
	prompt, err := a.personaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}
	prefix = append(prefix, provider.Message{Role: roleSystem, Content: prompt})
	skills, _ := a.skillSnapshotFor(c)
	if len(skills) > 0 {
		prefix = append(prefix, provider.Message{Role: roleSystem, Content: skillPrompt(skills, c.T("agent.skills.header"))})
	}
	captionName := c.Config().String("image_caption_model")
	captionModel := a.config.model(captionName)
	if captionName != "" && (captionModel == nil || captionModel.modelType != modelChat || !captionModel.imageInput) {
		return fmt.Errorf("$.image_caption_model: must name a configured chat model with image_input enabled")
	}
	var captioned *string
	var attemptUsedCaption bool
	prepare := func(model *configuredModel, request provider.Request) (provider.Request, error) {
		var suffix []provider.Message
		if profile != "" {
			suffix = append(suffix, provider.Message{Role: roleSystem, Content: profile})
		}
		current := provider.Message{Role: roleUser, Content: plainText}
		attemptUsedCaption = !model.imageInput && captionModel != nil && len(imagesToSave) > 0
		switch {
		case model.imageInput:
			current.Images = imagesToSave
			current.Content = imageLegend(plainText, input.imagePaths, attached)
		case attemptUsedCaption:
			// 转述每轮只发一次；带图片的回退模型仍读取原图。
			if captioned == nil {
				captioned = new(a.captionImages(c, db, captionModel, plainText, incoming, input.imagePaths))
			}
			current.Content = *captioned
		default:
			current.Content = imageLegend(prependImages(plainText, len(imagesToSave)), input.imagePaths, make([]bool, len(incoming)))
		}
		suffix = append(suffix, current)
		return compression.prepare(model, prefix, suffix, request, false)
	}

	catalog, err := a.listTools(c, c.Logger(), taskActor{Creator: taskCreator{Instance: c.Instance(), User: c.User()}, Target: currentTaskTarget(c.Session(), c.Instance()), Admin: c.Has(sdk.Admin), Capabilities: c.Event().Capabilities}, skills)
	if err != nil {
		if c.Err() != nil {
			return c.Err()
		}
		c.Logger().ErrorContext(c, "tool directory failed", "error", err)
		return c.Reply(formatServiceError(c, "agent.tools_error", err))
	}
	round, err := newMessageRound(c, currentTaskTarget(c.Session(), c.Instance()), c, input.attachments)
	if err != nil {
		return err
	}
	round.addTools(&catalog)

	// 3. 段边界交给外层 Stream，完成前段投递后才继续工具循环。
	var usedCaption bool
	retry := a.config.retryStream(c, c.Logger(), selected, prepare)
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
		return runToolLoop(c, c.Logger(), db, provider.Request{}, catalog, c.Config().Bool("tool_search"), stream, emit)
	})
	toolLimitReached := errors.Is(providerError, errToolLimit)

	// 4. 已投递条目按原序追加；reset 代次保护旧轮次，后续错误也保留发送事实。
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
		err = a.appendImages(c, db, settings.ResetGeneration, user, round.history, imagesToSave)
		lock.Unlock()
		if err != nil {
			return errors.Join(providerError, err)
		}
	}
	if toolLimitReached {
		return c.Reply(c.T("agent.tool_limit", "limit", strconv.Itoa(toolStepLimit)))
	}
	if providerError != nil {
		if c.Err() != nil {
			return c.Err()
		}
		if errors.Is(providerError, errCompression) {
			return compressionFailure(c, providerError)
		}
		if errors.Is(providerError, errModelUsage) {
			return providerError
		}
		c.Logger().ErrorContext(c, "provider conversation failed", "error", providerError)
		return errors.Join(providerError, c.Reply(formatProviderError(c, providerError)))
	}
	return nil
}

// readConversation 保留原始顺序和检查点，模型可见的历史由压缩上下文选择。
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
