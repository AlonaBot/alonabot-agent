package scheduled

import (
	"fmt"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"gorm.io/gorm"
)

// Register 将定时任务绑定到当前实例的任务登记表和执行器。
func (a *Service) Register(p *sdk.Plugin) {
	p.OnTask(agenttasks.AgentTask).Handle(a.trigger)
}

// trigger 解析后台任务目标并运行一轮 Agent，对拒绝与其他失败分别记录日志。
func (a *Service) trigger(c *sdk.TaskContext, task agenttasks.ScheduledPrompt) error {
	key := c.Event().Payload.(*message.ScheduledPayload).TaskKey
	a.TaskRuns.Begin(key)
	defer a.TaskRuns.End(key)
	sid, needsChatType, err := task.Target.ReadSID()
	if err == nil && needsChatType {
		sid, err = a.ResolveTelegramTaskSID(c, sid)
	}
	if err == nil {
		err = a.CheckSession(c, sid)
	}
	if err == nil {
		task.Target.SID = sid
		err = a.runScheduled(c, key, task)
	}
	if err != nil {
		if errcode.Of(err) == errcode.PermissionDenied {
			reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
			slog.Warn(fmt.Sprintf("Scheduled Agent task %q (%s) from %s denied: %s", task.Name, key, task.Creator.Instance, reason), "task_key", key, "error", reason)
		} else {
			reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
			slog.Error(fmt.Sprintf("Scheduled Agent task %q (%s) from %s failed: %s", task.Name, key, task.Creator.Instance, reason), "task_key", key, "error", reason)
		}
	}
	return err
}

// scheduledCall 将本次触发的所有投递绑定到运行开始时的会话代次。
type scheduledCall struct {
	*sdk.TaskContext
	memory   History
	db       *gorm.DB
	settings agentmemory.Settings
}

// SendTo 在同一把会话锁下核对代次并投递正文、富消息或失败通知。
func (c scheduledCall) SendTo(sid string, content message.Content, options ...sendapi.Options) (*message.SendResult, error) {
	lock := c.memory.SessionLock(c.settings.Session)
	lock.Lock()
	defer lock.Unlock()
	current, err := c.memory.Settings(c, c.settings.Session, c.db)
	if err != nil {
		return nil, err
	}
	if current.ResetGeneration != c.settings.ResetGeneration {
		return nil, agentmemory.ErrConversationReset
	}
	return c.TaskContext.SendTo(sid, content, options...)
}
