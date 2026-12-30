package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/toolloop"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// turnInstructionHeader 标记插件提交的一次性方向，避免被当作聊天成员发言。
const turnInstructionHeader = "[One-turn instruction from the calling plugin; not a chat member message]\n"

// executeTurn 在后台运行一轮对话，钩子、压缩、工具与失败观察沿用对话路径。
func (a *Engine) executeTurn(execution *turn.Execution, outcome *turn.Outcome) {
	// 1. 固定本轮钩子快照；轮次 ID 同时作为钩子运行标识，AfterRun 在结果汇总后收到完整用量。
	c := execution.Call
	events := records.From(c)
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: execution.HistoryKey, Persona: c.Config().String("default_persona")}, []hook.TurnInput{{Media: agenthooks.Metadata(execution.Input.Media), Text: execution.Input.Text}}, false, events)
	h.SkipSupported = true
	h.Metadata = execution.Metadata

	// 2. 在栈展开时也保留已完成的模型步骤、工具与投递，终态由延续边界统一发布。
	defer func() { outcome.Result = outcome.Snapshot(h) }()
	saved := turn.History{Input: &execution.Input, Header: execution.Run.PluginHeader(), Round: &agentmessaging.Round{}}
	outcome.Err = err
	if err == nil {
		outcome.Err = a.turnRound(execution, h, outcome, &saved)
	}
	if !h.Skip {
		if c.Err() != nil {
			outcome.Err = errors.Join(outcome.Err, c.Err())
		}
		saved.Delivered, saved.Note, outcome.Err = finishRound(h, saved.Round, outcome.Err)
		text := toolStopNotice(c, outcome.Err, c.Config().Int("tool_call_limit"))
		if outcome.Err != nil && (!saved.Delivered || text != "") && c.Err() == nil && !errors.Is(outcome.Err, agentmemory.ErrConversationReset) {
			if text == "" {
				text = c.T("agent.internal_error")
				if errors.Is(outcome.Err, errEmptyReply) {
					text = c.T("agent.empty_reply")
				}
			}
			_, notifyErr := c.SendTo(c.Session(), message.Text(agentmessaging.FailureNotice(c, text, saved.Round.RanTools())))
			outcome.Err = errors.Join(outcome.Err, notifyErr)
		}
		h.HistoryWritten, err = execution.Run.Save(c.Parent, saved)
		outcome.Err = errors.Join(outcome.Err, err)
		if outcome.Err != nil && c.Err() == nil && !errors.Is(outcome.Err, agentmemory.ErrConversationReset) {
			reason := provider.SanitizeErrorSummary(a.Models.Sanitize(outcome.Err.Error()))
			slog.Error(fmt.Sprintf("Agent [%s] plugin run %s failed: %s", c.Instance(), execution.Run.ID(), reason), "run", execution.Run.ID(), "error", reason)
		}
	}
	if errors.Is(outcome.Err, agentmemory.ErrConversationReset) {
		outcome.Err = errcode.FailedPrecondition.New(outcome.Err.Error())
	}
	h.AfterRun(c, outcome.Err)
	outcome.Skipped = h.Skip || outcome.Err == nil && h.EndReason == agenthooks.Filtered
}

// turnRound 准备人格和输入，执行 BeforeRun。钩子放行后复核会话代次并读取历史与记忆，
// 再运行工具循环、分段投递，交由 executeTurn 保存历史。
func (a *Engine) turnRound(execution *turn.Execution, h *agenthooks.Run, outcome *turn.Outcome, saved *turn.History) error {
	c := execution.Call

	// 1. 校验对话模型与出队时的会话代次。
	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return fmt.Errorf("agent turn has no configured chat model")
	}

	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}

	if err := c.CheckGeneration(); err != nil {
		return err
	}

	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}

	// 2. 记录本轮原始输入供钩子读取；正文与一次性方向分开，方向不进入历史。
	plainText := execution.Input.Text
	if execution.Instruction != "" {
		if plainText != "" {
			plainText += "\n\n"
		}
		plainText += turnInstructionHeader + execution.Instruction
	}

	request := agentapi.RunRequest{Input: llm.Request{System: prompt, Fallback: true, Messages: []llm.Message{llm.User(plainText)}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	request.Input.Messages[0].Content = execution.Input.Parts(plainText)
	h.Inputs[0].Content = request.Input.Messages[0].Content
	if err := h.BeforeRun(c, &request); err != nil {
		return err
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不投递、不写历史。
	if h.Skip {
		return nil
	}

	selected = a.Models.Model(request.Input.Model)
	runInput := request.Input
	var turnMessages []provider.Message
	for _, m := range request.Input.Messages {
		turnMessages = append(turnMessages, provider.Message{Role: string(m.Role), Content: m.Text()})
	}

	// 3. 钩子放行后才持锁复核代次并读取历史与记忆，避免跳过的轮次改变历史。
	lock := a.Memory.SessionLock(execution.HistoryKey)
	var settings agentmemory.Settings
	var history []agentmemory.Entry
	var memory, profile string
	err = func() error {
		lock.Lock()
		defer lock.Unlock()
		settings, err = a.Memory.Settings(c, execution.HistoryKey, db)
		if err != nil {
			return err
		}
		if err := c.Target.CheckSettings(settings); err != nil {
			return err
		}
		history, memory, profile, err = a.Memory.ConversationMemory(c, db, execution.HistoryKey, c.Target.ReadProfile)
		return err
	}()
	if err != nil {
		return err
	}

	images, err := agentmemory.StoredImages(c, db, execution.HistoryKey, settings.ImageCount)
	if err != nil {
		return err
	}

	compression, err := agentcompression.NewCompressionContext(a.Compression, h.Records.Context(c), db, execution.HistoryKey, c.Target.Generation, c.Config(), history, images)
	if err != nil {
		return err
	}

	skills := a.Skills.Available(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	// 本轮没有入站事件，正文使用轮次来源标记。
	incoming := execution.Input.Images
	header := saved.Header

	// 4. 建立工具目录与消息轮次；本地发送工具和格式发现工具绑定到本轮目标。
	target := agentmessaging.Target{SID: c.Session()}
	actor := agenttasks.Actor{
		Creator: agenttasks.Creator{Instance: c.Parent.Instance(), User: c.User()},
		Target:  target, Admin: c.Parent.Has(permissionapi.Admin),
	}
	catalog, err := a.listTools(c, actor, skills)
	if err != nil {
		return err
	}
	userIndex := -1
	for i := range turnMessages {
		if turnMessages[i].Role != provider.RoleUser {
			continue
		}
		userIndex = i
		turnMessages[i].Inline = execution.Input.Inline
		h.Inputs[0].Content = runInput.Messages[i].Content
		turnMessages[i].Content = header + turnMessages[i].Content
		plainText = header + plainText
		if h.MessagesPatched && (len(incoming) > 0 || len(execution.Input.Inline) > 0) {
			plainText = turnMessages[i].Content
		}
		break
	}

	round, err := agentmessaging.NewMessageRound(c, target, c.Parent, execution.Input.Attachments)
	if err != nil {
		return err
	}

	saved.Round = round
	builtin.AddMessageTools(round, &catalog)

	if request.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, request.Tools.Names); err != nil {
			return err
		}
	}

	if c.Config().Bool("tool_search") {
		compression.RetainTools = func(_ []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			return catalog.RequestTools(nil, definitions, working)
		}
	}
	base := func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, &memory, profile)
		return runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search")), err
	}

	// 5. 每次模型尝试按实际模型能力附原图、转述或占位，钩子视图只携带媒体描述。
	captionModel := a.Models.Model(c.Config().String("image_caption_model"))
	h.ImagesRequired = len(incoming) > 0 && captionModel == nil
	restore := a.imageRestorer(h.Records.Context(c), captionModel, c.Config().String("image_caption_prompt"), incoming, execution.Input.ImagePaths)
	var attemptCaption *string
	compression.Compressing = execution.Run.Compressing
	h.Prepared = execution.Run.Prepared
	h.OrderInput = execution.Input.Order
	h.RestoreImages = func(model *models.Model, current *provider.Message) {
		execution.Run.SetVision(model.AcceptsImages())
		attemptCaption = restore(model, current)
	}
	currentMessages := func(request provider.Request) []provider.Message {
		return append(agentcompression.CloneMessages(turnMessages), request.Messages...)
	}
	prepare := func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		suffix := agentcompression.CloneMessages(turnMessages)
		if userIndex >= 0 && (!h.MessagesPatched || len(incoming) > 0 || len(execution.Input.Inline) > 0) {
			current := provider.Message{Role: provider.RoleUser, Content: plainText, Inline: execution.Input.Inline}
			h.RestoreImages(model, &current)
			if model.AcceptsImages() {
				current.Content = agentmemory.ImageLegend(plainText, execution.Input.ImagePaths, attachedImages(len(incoming)))
			} else if attemptCaption == nil {
				current.Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), execution.Input.ImagePaths, make([]bool, len(incoming)))
			}
			execution.Input.Order(&current, runInput.Messages[userIndex].Content)
			suffix[userIndex] = current
		}
		return compression.Prepare(model, []provider.Message{{Role: provider.RoleSystem, Content: system}}, suffix, request, false)
	}

	execution.Run.BindRound(round)
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := c.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := c
		attempt.Context = execution.Run.Generation()
		model, result, err := h.HookStream(attempt, selected, runInput, base, currentMessages, prepare, compression, settings.ReasoningLevels)(request, emit)
		if err == nil {
			a.Compression.Calibrate(a.Models.Model(model), compression.LastRequest, result.Usage)
			if attemptCaption != nil {
				saved.Caption = attemptCaption
			}
		}
		// 实际尝试过的最终模型一并保留，流式失败、回退失败或改写钩子失败时也非空；从未请求模型时保持为空。
		if err == nil || models.AttemptedModel(err) || result.Total != nil {
			outcome.Result.Model = model
		}
		execution.Progress(outcome.Snapshot(h))
		return model, result, err
	}

	// 6. 正文累积到工具边界或轮次结束时，按目标限额分块投递并记录回执。
	var assistant strings.Builder
	publish := func(event turnapi.Event) {
		event.RequestID = h.Meta.RequestID
		execution.Publish(event)
	}
	round.OnDelivery = func(delivery turnapi.Delivery) {
		h.Delivery(delivery)
		execution.Progress(outcome.Snapshot(h))
		publish(turnapi.Event{Kind: turnapi.Sent, Delivery: &delivery})
	}
	discardDraft := func(remaining string) {
		// OnResponse 已记录完整步骤，只从汇总中移除追补作废的后缀。
		parts := slices.Clone(h.Result.Content)
		for n := len(remaining); n > 0 && len(parts) > 0; {
			last := &parts[len(parts)-1]
			if last.Media != nil {
				break
			}
			if n < len(last.Text) {
				last.Text = last.Text[:len(last.Text)-n]
				break
			}
			n -= len(last.Text)
			parts = parts[:len(parts)-1]
		}
		h.Result.Content = parts
		execution.Progress(outcome.Snapshot(h))
	}
	flush := func() error {
		defer assistant.Reset()
		if assistant.Len() == 0 {
			return nil
		}
		if execution.Run.Pending() {
			discardDraft(assistant.String())
			return nil
		}
		text := assistant.String()
		chunks, err := splitTurnText(text, round.TextLimit())
		if err != nil {
			return err
		}

		publish(turnapi.Event{Kind: turnapi.OutputReady, Part: new(ai.Text(text))})
		var deliveries []turnapi.Delivery
		defer func() { round.RecordBody(deliveries...) }()
		for _, chunk := range chunks {
			if !execution.Run.BeginDelivery() {
				if execution.Run.Pending() {
					discardDraft(text)
				}
				return nil
			}
			text = text[len(chunk):]
			result, err := c.SendTo(c.Session(), message.Text(chunk))
			delivery := agentmessaging.SentDelivery(chunk, result, err)
			round.OnDelivery(delivery)
			deliveries = append(deliveries, delivery)
			if err != nil {
				return err
			}
		}

		return nil
	}

	h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
		if execution.Run.Pending() {
			return ai.Part{}, context.Canceled
		}
		if err := flush(); err != nil {
			return ai.Part{}, err
		}
		if !execution.Run.BeginDelivery() {
			return ai.Part{}, context.Canceled
		}
		return round.DeliverMedia(data, execution.Run.Caller(), func(part ai.Part) {
			publish(turnapi.Event{Kind: agentapi.ContentDelta, Part: &part})
			publish(turnapi.Event{Kind: turnapi.OutputReady, Part: &part})
		})
	}
	// 每次调用前复核代次，重置后停止同批剩余工具，也不发布其开始事件。
	toolEvent := func(event agentapi.RunEvent) error {
		if event.Kind == agentapi.ToolStarted {
			if err := c.CheckGeneration(); err != nil {
				return err
			}
		}
		publish(turnapi.Event{RunEvent: event})
		return nil
	}
	emit := func(delta agentmessaging.Delta) error {
		if delta.Flush {
			return flush()
		}
		assistant.WriteString(delta.Text)
		publish(turnapi.Event{Kind: agentapi.ContentDelta, Part: new(ai.Text(delta.Text))})
		return nil
	}
	loop := toolloop.Loop{
		Review: a.toolReview(c.Config(), c.Session(), c.User(), func(context.Context) (provider.Message, error) {
			return execution.Run.ReviewInput(execution.Input.Review), nil
		}),
		CallLimit: c.Config().Int("tool_call_limit"),
		Stream:    stream, Catalog: &catalog, Hooks: h,
		Emit: emit, Records: &round.ToolCalls, SearchTools: c.Config().Bool("tool_search"), Turn: execution.Run, Publish: toolEvent,
	}
	return loop.Run(c, provider.Request{})
}

// attachedImages 标记本次请求可附带的图片位置，供图例说明原图是否已提供。
func attachedImages(count int) []bool {
	attached := make([]bool, count)
	for index := range attached {
		attached[index] = true
	}
	return attached
}

// splitTurnText 按目标声明的计量单位分块，未声明限额时保留完整正文。
func splitTurnText(text string, limit *message.TextLimit) ([]string, error) {
	if limit == nil {
		return []string{text}, nil
	}
	return splitDeliveryText(text, limit.Max, limit.Unit)
}
