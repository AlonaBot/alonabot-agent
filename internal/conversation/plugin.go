package conversation

import (
	"errors"
	"fmt"
	"log/slog"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// turnInstructionHeader 标记插件提交的一次性方向，避免被当作聊天成员发言。
const turnInstructionHeader = "[One-turn instruction from the calling plugin; not a chat member message]\n"

// PrepareTurn 在取得历史槽后建立钩子快照，登记保存与收尾动作后再准备请求。
func (a *Responses) PrepareTurn(execution *turn.Execution, outcome *turn.Outcome, completion *flow.Completion) (*flow.Round, error) {
	// 1. 固定本轮钩子快照；轮次 ID 同时作为钩子运行标识，AfterRun 在结果汇总后收到完整用量。
	c := execution.Call
	events := records.From(c)
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: execution.HistoryKey, Persona: c.Config().String(agentconfig.DefaultPersonaKey)}, []hook.TurnInput{{Media: agenthooks.Metadata(execution.Input.Media), Text: execution.Input.Text}}, false, events)
	h.SkipSupported = true
	h.Metadata = execution.Metadata

	saved := turn.History{Input: &execution.Input, Header: execution.Run.PluginHeader(), Round: &agentmessaging.Round{}}
	completion.Save = func(runErr error) error {
		if !h.Skip {
			if c.Err() != nil {
				runErr = errors.Join(runErr, c.Err())
			}
			saved.Delivered, saved.Note, runErr = flow.FinishRound(h, saved.Round, runErr)
			text := flow.ToolStopNotice(c, runErr, c.Config().Int(agentconfig.ToolCallLimitKey))
			if runErr != nil && (!saved.Delivered || text != "") && c.Err() == nil && !errors.Is(runErr, agentmemory.ErrConversationReset) {
				if text == "" {
					text = c.T("agent.internal_error")
					if errors.Is(runErr, flow.ErrEmptyReply) {
						text = c.T("agent.empty_reply")
					}
				}
				_, notifyErr := c.SendTo(c.Session(), message.Text(agentmessaging.FailureNotice(c, text, saved.Round.RanTools())))
				runErr = errors.Join(runErr, notifyErr)
			}
			var saveErr error
			h.HistoryWritten, saveErr = execution.Run.Save(c.Parent, saved)
			runErr = errors.Join(runErr, saveErr)
			if runErr != nil && c.Err() == nil && !errors.Is(runErr, agentmemory.ErrConversationReset) {
				reason := provider.SanitizeErrorSummary(a.Models.Sanitize(runErr.Error()))
				slog.Error(fmt.Sprintf("Agent [%s] plugin run %s failed: %s", c.Instance(), execution.Run.ID(), reason), "run", execution.Run.ID(), "error", reason)
			}
		}
		if errors.Is(runErr, agentmemory.ErrConversationReset) {
			runErr = errcode.FailedPrecondition.New(runErr.Error())
		}
		return runErr
	}
	completion.AfterRun = func(err error) agentapi.RunResult {
		defer func() { outcome.Result = outcome.Snapshot(h) }()
		h.AfterRun(c, err)
		outcome.Skipped = h.Skip || err == nil && h.EndReason == agenthooks.Filtered
		return h.Result
	}
	if err != nil {
		return nil, err
	}
	return a.pluginRound(execution, h, outcome, &saved)
}

// pluginRound 准备人格和输入，执行 BeforeRun。钩子放行后复核会话代次并读取历史与记忆，
// 再运行工具循环、分段投递，交由执行器保存历史。
func (a *Responses) pluginRound(execution *turn.Execution, h *agenthooks.Run, outcome *turn.Outcome, saved *turn.History) (*flow.Round, error) {
	c := execution.Call

	// 1. 校验对话模型与出队时的会话代次。
	selected := a.Models.Model(c.Config().String(agentconfig.ChatModelKey))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return nil, fmt.Errorf("agent turn has no configured chat model")
	}

	db, err := gormdb.Open(c)
	if err != nil {
		return nil, err
	}

	if err := c.CheckGeneration(); err != nil {
		return nil, err
	}

	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String(agentconfig.DefaultPersonaKey))
	if err != nil {
		return nil, err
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
		return nil, err
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不投递、不写历史。
	if h.Skip {
		return nil, nil
	}

	selected = a.Models.Model(request.Input.Model)
	runInput := request.Input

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
		return nil, err
	}

	images, err := a.Memory.StoredImages(c, db, execution.HistoryKey, settings.ImageCount)
	if err != nil {
		return nil, err
	}

	compression, err := a.Window(h.Records.Context(c), db, execution.HistoryKey, c.Target.Generation, c.Config(), history, images)
	if err != nil {
		return nil, err
	}

	skills := a.Skills.Available(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	// 本轮没有入站事件，正文使用轮次来源标记。

	// 4. 建立工具目录与消息轮次；本地发送工具和格式发现工具绑定到本轮目标。
	target := agentmessaging.Target{SID: c.Session()}
	actor := agenttasks.Actor{
		Creator: agenttasks.Creator{Instance: c.Parent.Instance(), User: c.User()},
		Target:  target, Admin: c.Parent.Has(permissionapi.Admin),
	}
	accountTarget := target.SID
	if c.Parent.Event() != nil {
		accountTarget = ""
	}
	catalog, err := a.ListTools(c, accountTarget, actor, skills)
	if err != nil {
		return nil, err
	}
	round, err := a.NewMessageRound(c, target, c.Parent, execution.Input.Attachments)
	if err != nil {
		return nil, err
	}

	saved.Round = round
	builtin.AddMessageTools(round, &catalog)

	if request.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, request.Tools.Names); err != nil {
			return nil, err
		}
	}

	if c.Config().Bool(agentconfig.ToolSearchKey) {
		compression.RetainTools = func(_ []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			return catalog.RequestTools(nil, definitions, working)
		}
	}
	base := func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, &memory, profile)
		return flow.Injections(injections, round, &catalog, c.Config().Bool(agentconfig.ToolSearchKey)), err
	}

	// 5. 每次模型尝试按实际模型能力附原图、转述或占位，钩子视图只携带媒体描述。
	view := a.prepareInput(h.Records.Context(c), c.Config(), execution.Run, h, saved, runInput, plainText, compression)
	execution.Run.BindRound(round)
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := c.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := c
		attempt.Context = execution.Run.Generation()
		model, result, err := h.HookStream(attempt, selected, runInput, base, view.current, view.prepare, compression, settings.ReasoningLevels)(request, emit)
		if err == nil {
			a.Compression.Calibrate(a.Models.Model(model), compression.LastRequest, result.Usage)
			if view.caption != nil {
				saved.Caption = view.caption
			}
		}
		// 实际尝试过的最终模型一并保留，流式失败、回退失败或改写钩子失败时也非空；从未请求模型时保持为空。
		if err == nil || models.AttemptedModel(err) || result.Total != nil {
			outcome.Result.Model = model
		}
		execution.Progress(outcome.Snapshot(h))
		return model, result, err
	}

	return a.pluginDelivery(execution, h, outcome, round, &catalog, stream), nil
}
