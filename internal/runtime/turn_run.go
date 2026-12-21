package runtime

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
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
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// turnInstructionHeader 标记插件提交的一次性方向，避免被当作聊天成员发言。
const turnInstructionHeader = "[One-turn instruction from the calling plugin; not a chat member message]\n"

// turnOutcome 汇总一轮后台对话的结论，终态与失败快照由轮次服务补齐。
type turnOutcome struct {
	result  agentapi.TurnResult
	err     error
	skipped bool
}

// turnExecution 固定一轮后台对话的输入、目标身份与控制入口。
type turnExecution struct {
	historyKey  string
	instruction string
	metadata    map[string]string
	turnInput   agentmessaging.TurnInput
	predecessor <-chan struct{} // predecessor 仅追加轮次等待，先于会话排队。
	call        turnCall
	publish     func(agentapi.TurnEvent) // publish 把正文、投递与工具事件交给订阅者。
	run         *turnRun
	progress    func(agentapi.TurnResult) // progress 保存尚未终止时已累计的模型与投递结果，供 Result 提前返回。
}

// executeTurn 在后台运行一轮对话，钩子、压缩、工具与失败观察沿用对话路径。
func (a *Engine) executeTurn(execution *turnExecution, outcome *turnOutcome) {
	// 1. 固定本轮钩子快照；轮次 ID 同时作为钩子运行标识，AfterRun 在结果汇总后收到完整用量。
	c := execution.call
	events := records.From(c)
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: execution.historyKey, Persona: c.Config().String("default_persona")}, []hook.TurnInput{{Media: agenthooks.Metadata(execution.turnInput.Media), Text: execution.turnInput.Text}}, false, events)
	if h == nil {
		outcome.err = err
		return
	}
	h.SkipSupported = true
	h.Metadata = execution.metadata

	// 2. 在栈展开时也保留已完成的模型步骤、工具与投递，终态由延续边界统一发布。
	defer func() { outcome.result = outcome.snapshot(h) }()
	outcome.err = err
	if err == nil {
		outcome.err = a.turnRound(execution, h, outcome)
	}
	if errors.Is(outcome.err, agentmemory.ErrConversationReset) {
		outcome.err = errcode.FailedPrecondition.New(outcome.err.Error())
	}
	h.AfterRun(c, outcome.err)
	outcome.skipped = h.Skip
}

// turnRound 执行一轮对话：读取会话前文与记忆，应用 BeforeRun，再按工具边界分段投递并写入历史。
func (a *Engine) turnRound(execution *turnExecution, h *agenthooks.Run, outcome *turnOutcome) error {
	c := execution.call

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
	originalText := execution.turnInput.Text
	plainText := execution.turnInput.Text
	if execution.instruction != "" {
		if plainText != "" {
			plainText += "\n\n"
		}
		plainText += turnInstructionHeader + execution.instruction
	}

	request := agentapi.RunRequest{Input: llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser, Text: plainText}}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	request.Input.Messages[0].Media = execution.turnInput.Media
	if err := h.BeforeRun(c, &request); err != nil {
		return err
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不投递、不写历史。
	if h.Skip {
		return nil
	}

	selected = a.Models.Model(request.Input.Model)
	prompt = request.Input.System
	var turnMessages []provider.Message
	for _, m := range request.Input.Messages {
		turnMessages = append(turnMessages, provider.Message{Role: string(m.Role), Content: m.Text})
	}

	// 3. 钩子放行后才持锁复核代次并冻结首次记忆快照，避免跳过的轮次改变历史。
	lock := a.Memory.SessionLock(execution.historyKey)
	var settings agentmemory.Settings
	var history []agentmemory.Entry
	var profile string
	err = func() error {
		lock.Lock()
		defer lock.Unlock()
		settings, err = a.Memory.Settings(c, execution.historyKey, db)
		if err != nil {
			return err
		}
		if err := c.target.checkGeneration(settings); err != nil {
			return err
		}
		history, profile, err = a.Memory.ConversationMemory(c, db, execution.historyKey, c.target.readProfile)
		return err
	}()
	if err != nil {
		return err
	}

	images, err := agentmemory.StoredImages(c, db, execution.historyKey, settings.ImageCount)
	if err != nil {
		return err
	}

	compression, err := agentcompression.NewCompressionContext(a.Compression, h.Records.Context(c), db, execution.historyKey, c.target.generation, c.Config(), history, images)
	if err != nil {
		return err
	}

	skills, _ := a.Skills.SkillSnapshotFor(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	memory := ""
	if compression.Snapshot != nil {
		memory = compression.Snapshot.Content
	}

	// 本轮没有入站事件，正文使用轮次来源标记。
	incoming := execution.turnInput.Images
	now := time.Now()
	header := fmt.Sprintf("[Turn session=%q time=%s; content submitted by a plugin, not a chat member]\n", c.Session(), now.Format(time.RFC3339))

	// 4. 建立工具目录与消息轮次；本地发送工具和格式发现工具绑定到本轮目标，归档上下文用目录中的可信账号。
	target := agentmessaging.Target{SID: c.Session()}
	actor := agenttasks.Actor{
		Creator: agenttasks.Creator{Instance: c.parent.Instance(), User: c.User()},
		Target:  target, Admin: c.parent.Has(permissionapi.Admin),
	}
	catalog, err := a.listTools(c, actor, skills)
	if err != nil {
		return err
	}
	public, err := agentmessaging.ArchiveContext(c, c.Session(), catalog.AccountID, c.Config().Bool("group_context"), settings.ArchiveSince, now, "", history)
	if err != nil {
		return err
	}
	userIndex := -1
	for i := range turnMessages {
		if turnMessages[i].Role != provider.RoleUser {
			continue
		}
		userIndex = i
		turnMessages[i].Content = public + header + turnMessages[i].Content
		plainText = public + header + plainText
		if h.RunRequestPatched && len(incoming) > 0 {
			plainText = turnMessages[i].Content
		}
		break
	}

	round, err := agentmessaging.NewMessageRound(c, target, c.parent, execution.turnInput.Attachments)
	if err != nil {
		return err
	}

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
	restore := a.imageRestorer(h.Records.Context(c), db, captionModel, incoming, execution.turnInput.ImagePaths)
	var attemptCaption *string
	h.Prepared = execution.run.prepared
	h.RestoreImages = func(model *models.Model, current *provider.Message) {
		execution.run.setVision(model.AcceptsImages())
		attemptCaption = restore(model, current)
	}
	full := func(request provider.Request) []provider.Message {
		var messages []provider.Message
		for _, entry := range compression.History {
			messages = append(messages, agentmemory.ReplayImages(entry, images, true))
		}
		// 钩子看到图片占位文本；消息未被钩子替换时，各模型尝试再按实际能力附原图或转述。
		viewTurn := agentcompression.CloneMessages(turnMessages)
		if !h.RunRequestPatched && userIndex >= 0 {
			viewTurn[userIndex].Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), execution.turnInput.ImagePaths, make([]bool, len(incoming)))
		}
		messages = append(messages, viewTurn...)
		return append(messages, request.Messages...)
	}
	prepare := func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		suffix := agentcompression.CloneMessages(turnMessages)
		if userIndex >= 0 && (!h.RunRequestPatched || len(incoming) > 0) {
			current := provider.Message{Role: provider.RoleUser, Content: plainText}
			h.RestoreImages(model, &current)
			if model.AcceptsImages() {
				current.Content = agentmemory.ImageLegend(plainText, execution.turnInput.ImagePaths, attachedImages(len(incoming)))
			} else if attemptCaption == nil {
				current.Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), execution.turnInput.ImagePaths, make([]bool, len(incoming)))
			}
			suffix[userIndex] = current
		}
		return compression.Prepare(model, []provider.Message{{Role: provider.RoleSystem, Content: system}}, suffix, request, false)
	}

	execution.run.round = round
	round.OnConfirmation = execution.run.confirmation
	var usedCaption *string
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := c.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := c
		attempt.Context = execution.run.generation
		model, result, err := h.HookStream(attempt, selected, prompt, base, full, prepare, compression, settings.ReasoningLevels)(request, emit)
		if err == nil {
			a.Compression.Calibrate(a.Models.Model(model), compression.LastRequest, result.Usage)
			if attemptCaption != nil {
				usedCaption = attemptCaption
			}
		}
		// 实际尝试过的最终模型一并保留，流式失败或回退失败时也非空；从未请求模型时保持为空。
		if err == nil || models.AttemptedModel(err) {
			outcome.result.Model = model
		}
		execution.progress(outcome.snapshot(h))
		return model, result, err
	}

	// 6. 正文累积到工具边界或轮次结束时，按目标限额分块投递并记录回执。
	var assistant strings.Builder
	publish := func(event agentapi.TurnEvent) {
		event.RequestID = h.Meta.RequestID
		execution.publish(event)
	}
	round.OnDelivery = func(delivery agentapi.TurnDelivery) {
		h.Delivery(delivery)
		execution.progress(outcome.snapshot(h))
		publish(agentapi.TurnEvent{Kind: agentapi.TurnSent, Delivery: &delivery})
	}
	flush := func() error {
		defer assistant.Reset()
		if assistant.Len() == 0 || execution.run.pending() {
			return nil
		}
		text := assistant.String()
		chunks, err := splitTurnText(text, round.TextLimit())
		if err != nil {
			return err
		}

		publish(agentapi.TurnEvent{Kind: agentapi.TurnOutputReady, Text: text})
		var deliveries []agentapi.TurnDelivery
		defer func() { round.RecordBody(deliveries...) }()
		for _, chunk := range chunks {
			if !execution.run.beginDelivery() {
				return nil
			}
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

	// 每次调用前复核代次，重置后停止同批剩余工具，也不发布其开始事件。
	toolEvent := func(event agentapi.RunEvent) error {
		if event.Kind == agentapi.ToolStarted {
			if err := c.CheckGeneration(); err != nil {
				return err
			}
		}
		publish(agentapi.TurnEvent{RunEvent: event})
		return nil
	}
	emit := func(delta agentmessaging.Delta) error {
		if delta.Flush {
			return flush()
		}
		assistant.WriteString(delta.Text)
		publish(agentapi.TurnEvent{Kind: agentapi.TextDelta, Text: delta.Text})
		return nil
	}
	runError := runToolLoop(c, db, provider.Request{}, &catalog, c.Config().Bool("tool_search"), stream, emit, h, &round.ToolCalls, toolEvent, execution.run)
	if errors.Is(runError, ErrToolLimit) {
		runError = errors.Join(runError, flush())
	}

	// 7. 只有平台确认接受的内容才进入历史，工具摘要附在最后一条已接受的回复上。
	if len(round.History) == 0 && len(round.ToolCalls) == 0 {
		return runError
	}
	// SendMessage 参数含整条候选内容，历史里只用上面筛过的片段，结果摘要仍保留实际投递状态。
	for index := range round.ToolCalls {
		if round.ToolCalls[index].Name == builtin.SendMessageToolName {
			round.ToolCalls[index].ArgsSummary = ""
		}
	}
	round.RecordTools()

	user := agentmemory.Entry{Role: provider.RoleUser, Content: originalText, EventHeader: header, ImagePaths: execution.turnInput.ImagePaths}
	imagesToSave := execution.turnInput.Images
	if usedCaption != nil {
		user.Content = *usedCaption + originalText
		user.ImagePaths = nil
		imagesToSave = nil
	}

	execution.run.retainInputs(&user, &imagesToSave)
	lock.Lock()
	defer lock.Unlock()
	written, err := a.Memory.AppendImages(c, db, execution.historyKey, c.target.generation, user, round.History, imagesToSave)
	h.HistoryWritten = written
	return errors.Join(runError, err)
}

// snapshot 复制当前会话步骤与投递事实，供保留结果在终止前逐步可见。
func (o turnOutcome) snapshot(h *agenthooks.Run) agentapi.TurnResult {
	run := h.Result
	run.Steps = slices.Clone(run.Steps)
	return agentapi.TurnResult{Model: o.result.Model, Run: run, Deliveries: h.Deliveries()}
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
