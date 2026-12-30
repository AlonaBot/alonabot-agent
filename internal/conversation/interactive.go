package conversation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agentreply "github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// Enabled 是交互与消息过滤共用的会话配置键。
const Enabled = "conversation_service_enabled"
const conversationToolGuidance = `When someone mentions an uncertain recent claim, verify it with a relevant read-only lookup before agreeing or speculating, even in casual conversation. Share the useful finding naturally. Answer greetings and self-contained remarks directly.
Only take actions the speaker requested. Resolve “me” and “my” to the current speaker. Check the conversation, quotes and tool results first. Use relevant read-only tools such as chat history to find missing inputs before asking. Match the sender, target and identifier type. If several targets fit, ask which one before acting.`

// Converse 运行交互轮次的钩子、压缩、工具与流式投递，按 reset 代次保存正文和安全调用记录。
func (a *Service) Converse(c *sdk.ContinuationContext, position *dispatch.Position, chain message.Chain, explicit bool, action string, expected *turn.Run) (turnError error) {
	arrived := time.Now()

	// 1. 按钮、ask 和任务控制命令统一检查发言开关，自由消息在接管事件前检查。
	if explicit && !c.Config().Bool(Enabled) {
		return agentreply.Markdown(c, c.T("agent.conversation_disabled"))
	}
	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		if !explicit {
			slog.Debug("Skipping free chat because no chat model is configured")
			return nil
		}
		if c.Has(permissionapi.Admin) {
			return agentreply.Markdown(c, c.T("agent.no_model.admin"))
		}
		return agentreply.Markdown(c, c.T("agent.no_model"))
	}

	// 2. 按发起人顺序接纳输入，释放输入槽后再收集追补、等待历史执行槽。
	var cancelled bool
	attempt := &interactive{service: a}
	attempt.saved.Round = &agentmessaging.Round{}
	reply := func(text string) error {
		attempt.replied = true
		return agentreply.Markdown(c, agentmessaging.FailureNotice(c, text, attempt.saved.Round.RanTools()))
	}
	defer func() {
		if turnError == nil || cancelled || c.Err() != nil || errors.Is(turnError, agentmemory.ErrConversationReset) {
			return
		}
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(turnError.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] conversation %q failed: %s", c.Instance(), c.Session(), reason), "error", reason)
		if attempt.replied {
			return
		}
		text := c.T("agent.internal_error")
		var hookFailure *agenthooks.Failure
		if errors.As(turnError, &hookFailure) {
			text = models.FormatServiceError(c, "agent.hook_error", turnError)
		}
		turnError = errors.Join(turnError, reply(text))
	}()
	session, err := agentmemory.ConversationKey(c)
	if err != nil {
		return err
	}
	var admit func()
	if position == nil {
		// 按钮由 SDK 直接启动延续，进入对话时才有机会排队。
		admit, err = a.Inputs.AcquireInput(c, c.Session(), c.User())
	} else {
		admit, err = position.Wait(c)
	}
	if err != nil {
		return err
	}
	defer func() {
		if admit != nil {
			admit()
		}
	}()
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	settings, err := a.Memory.Settings(c, session, db)
	lock.Unlock()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(c)
	defer cancel()
	admission, err := a.Turns.Admit(c, db, turn.Incoming{
		Session: session, ResetGeneration: settings.ResetGeneration, Model: selected,
		Chain: chain, Explicit: explicit, Action: action, Expected: expected, Arrived: arrived,
	}, cancel)
	if err != nil || admission == nil {
		return err
	}
	admit()
	admit = nil
	run, input := admission.Run, admission.Input
	header := agentmessaging.EventHeader(c.Event(), c.Config().Bool("show_group_name"))
	attempt.saved.Input, attempt.saved.Header = input, header
	if c.ChatType() == message.ChatGroup && c.Event().Actor != nil {
		attempt.saved.Speaker = c.Event().Actor.ExternalUserID
	}
	attempt.reply = reply
	attempt.call = run.InteractiveCall(ctx, c)
	attempt.run, attempt.db, attempt.session, attempt.selected = run, db, session, selected
	defer func() {
		cancelled = ctx.Err() != nil
		admission.Close(ctx.Err(), attempt.silent, turnError != nil || attempt.reported != nil)
		if cancelled && c.Err() == nil && turnError == context.Canceled {
			turnError = nil
		}
	}()
	_, err = a.Executor.Execute(ctx, flow.Request{
		State:   run.State,
		Collect: func(ctx context.Context) (bool, error) { return admission.Collect(ctx, c, explicit) },
		Wait: func(ctx context.Context) (func(), error) {
			attempt.events = records.New(c, run.ID(), run.ID(), a.Models.Sanitize)
			attempt.events.Event("queue", "queued")
			return admission.Wait(ctx)
		},
		Unstarted: attempt.saveCancelled,
		Prepare:   attempt.prepare,
		Publish:   attempt.publish,
	})
	return err
}

// interactive 保存一次交互延续的原始输入、钩子和已投递结果。阶段和控制信号由 run 持有。
type interactive struct {
	service         *Service
	call            turn.Call
	run             *turn.Run
	db              *gorm.DB
	session         string
	selected        *models.Model
	events          *records.Run
	hooks           *agenthooks.Run
	saved           turn.History
	usedModel       string
	reported        error
	replied, silent bool
	reply           func(string) error
}
