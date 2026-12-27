package turn

import (
	"context"
	"strconv"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
	"gorm.io/gorm"
)

// StatusCommand 选择本人任务并显示上下文用量。
const StatusCommand = "status"

// controlActor 仅读取 Core 提供的会话与身份，引用内容不参与鉴权。
type controlActor interface {
	Config() config.Config
	Instance() string
	AdapterID() string
	Session() string
	ChatType() message.ChatType
	User() string
	Has(permission.Permission) bool
}

// ManagesHistory 统一核对菜单查询和命令执行权限。
func ManagesHistory(c controlActor) bool {
	return !memory.SharedGroupConversation(c) || c.Has(permission.Admin)
}

// current 在登记锁内选择本人任务，只有共享群管理员停止任务时可跨发起人。
func (s *Service) current(c controlActor, key, action string) (*Run, int) {
	var selected *Run
	count := 0
	for _, r := range s.runs {
		if !r.live() || r.closing && action != StatusCommand || r.target.historyKey != key || r.target.instance != c.Instance() || r.target.sid != c.Session() {
			continue
		}
		own := r.owner == c.User() && c.User() != ""
		if own && r.phase == queued {
			count++
		}
		adminStop := action == "stop" && memory.SharedGroupConversation(c) && c.Has(permission.Admin)
		if !own && !adminStop {
			continue
		}
		if action == policyQueue {
			if selected == nil || r.admitted.After(selected.admitted) {
				selected = r
			}
			continue
		}
		if r.phase == queued && action != "stop" && action != StatusCommand {
			continue
		}
		if action == "" && r.phase == collecting {
			if selected == nil || selected.phase != collecting || r.admitted.After(selected.admitted) {
				selected = r
			}
			continue
		}
		if selected == nil || selected.phase == queued && r.phase != queued ||
			action != "" && selected.phase == collecting && r.phase != collecting && r.phase != queued ||
			selected.phase == r.phase && r.admitted.Before(selected.admitted) {
			selected = r
		}
	}
	return selected, count
}

// control 同时为菜单和执行入口确定可用性及控制目标。
func (s *Service) control(c controlActor, action string) (*Run, int, bool, error) {
	key, err := memory.ConversationKey(c)
	if err != nil {
		return nil, 0, false, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, n := s.current(c, key, action)
	switch action {
	case "busy":
		return r, n, c.User() != "" && (c.Config().Bool("advanced_controls") || c.Has(permission.Admin)), nil
	case policyInterrupt:
		return r, n, r != nil && r.phase == waiting, nil
	default:
		return r, n, r != nil, nil
	}
}

// RegisterControls 用同一条权限路径处理菜单、直接命令及执行前复核。
func (s *Service) RegisterControls(p *sdk.Plugin, converse func(*sdk.ContinuationContext, *dispatch.Position, message.Chain, bool, string, *Run) error) {
	for _, spec := range []struct{ name, description string }{
		{"busy", "Show or set your busy policy"},
		{policyQueue, "List your queue or add a follow-up"},
		{policySteer, "Adjust your current task"},
		{policyInterrupt, "Restart a pending model request with new input"},
		{"stop", "Stop the current task"},
	} {
		action := spec.name
		route := p.Command(action).Permission(permission.User).Description(spec.description).Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
			r, n, ok, err := s.control(c, action)
			if r == nil && (action == "stop" || action == policyQueue || action == "busy" && n == 0) {
				return c.Caller() == "", err
			}
			return ok, err
		})
		switch action {
		case "busy":
			route.Handle(s.busy)
		case "stop":
			route.Handle(func(c *sdk.CommandContext) error {
				c.StopPropagation()
				r, _, ok, err := s.control(c, action)
				if err != nil {
					return err
				}
				if !ok {
					return reply.Markdown(c, c.T("agent.status.none"))
				}
				s.cancelRun(c, r, false)
				select {
				case <-c.Done():
					return c.Err()
				case <-r.done:
					text := c.T("agent.stopped")
					if r.unknown {
						text = c.T("agent.stop_unknown")
					}
					return reply.Markdown(c, messaging.FailureNotice(c, text, r.ranTools))
				}
			})
		default:
			handle := func(c *sdk.CommandContext, chain message.Chain) error {
				c.StopPropagation()
				r, n, ok, err := s.control(c, action)
				if err != nil {
					return err
				}
				if !ok {
					if action == policyQueue {
						return reply.Markdown(c, c.T("agent.status.none"))
					}
					return reply.Markdown(c, c.T("agent.missed"))
				}
				if action == policyQueue && len(chain) == 0 {
					return reply.Markdown(c, c.T("agent.queue_count", "count", strconv.Itoa(n)))
				}
				return s.sessions.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
					return converse(parent, position, chain, true, action, r)
				})
			}
			if action == policyQueue {
				route.Handle(func(c *sdk.CommandContext, args struct {
					Content *message.Chain `arg:"content"`
				}) error {
					if args.Content == nil {
						return handle(c, nil)
					}
					return handle(c, *args.Content)
				})
			} else {
				route.Handle(func(c *sdk.CommandContext, args struct {
					Content message.Chain `arg:"content"`
				}) error {
					return handle(c, args.Content)
				})
			}
		}
	}
}

// cancelRun 标记取消并唤醒模型或工具；尚未收到延续的插件轮次直接结束。
func (s *Service) cancelRun(ctx context.Context, r *Run, plugin bool) bool {
	s.mutex.Lock()
	if !r.live() {
		s.mutex.Unlock()
		return false
	}
	r.cancelled = true
	r.pluginCancelled = plugin
	pending := r.cancel == nil
	if !pending {
		r.cancel()
	}
	s.mutex.Unlock()
	if pending {
		events := records.New(ctx, r.id, r.id, s.models.Sanitize)
		s.finish(events.Context(ctx), r, Outcome{Err: context.Canceled})
	}
	return true
}

// ResetRuns 取消同一历史的执行者和排队者，保留重置后提交的轮次。
func (s *Service) ResetRuns(ctx context.Context, key string, generation uint64) {
	s.mutex.Lock()
	var runs []*Run
	for _, r := range s.runs {
		if r.target.historyKey == key && r.target.Generation < generation && !r.finished {
			// 重置持有历史锁，尚未启动的旧输入直接丢弃。
			r.pendingInput = nil
			runs = append(runs, r)
		}
	}
	s.mutex.Unlock()
	for _, r := range runs {
		s.cancelRun(ctx, r, false)
	}
}

// busyPolicy 按用户和实际会话读取个人选择，缺少记录时使用当前 Profile。
func busyPolicy(c controlActor, db *gorm.DB) (string, error) {
	var pref memory.BusyPreference
	query := db.Where("session = ? AND user = ?", c.Session(), c.User()).Limit(1).Find(&pref)
	if query.Error != nil {
		return "", query.Error
	}
	if query.RowsAffected == 0 {
		return c.Config().String("busy_policy"), nil
	}
	return pref.Policy, nil
}

// busy 查询或保存当前用户的会话策略，reset 删除个人覆盖。
func (s *Service) busy(c *sdk.CommandContext, args struct {
	Policy *string `arg:"policy"`
}) error {
	var value string
	if args.Policy != nil {
		value = *args.Policy
	}
	c.StopPropagation()
	r, n, ok, err := s.control(c, "busy")
	if err != nil {
		return err
	}
	if r == nil && n == 0 {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	if !ok {
		return reply.Markdown(c, c.T("agent.missed"))
	}
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	pref := memory.BusyPreference{Session: c.Session(), User: c.User(), Policy: value}
	switch value {
	case policyAuto, policyQueue, policySteer, policyInterrupt:
		err = db.Save(&pref).Error
	case "reset":
		err = db.Delete(&pref).Error
	case "":
	default:
		return reply.Markdown(c, c.T("agent.busy_invalid"))
	}
	if err != nil {
		return err
	}
	value, err = busyPolicy(c, db)
	if err != nil {
		return err
	}
	phase := queued
	if r != nil {
		s.mutex.Lock()
		phase = r.phase
		s.mutex.Unlock()
	}
	return reply.Markdown(c, c.T("agent.busy_state", "policy", reply.InlineCode(value), "phase", reply.Escape(c.T("agent.phase."+phase)), "count", strconv.Itoa(n)))
}

// InWindow 仅为发起人的收集期或执行期开放免点名入口。
func (s *Service) InWindow(c *sdk.MessageContext) (*Run, error) {
	if len(c.Config().Strings("triggers")) == 0 {
		return nil, nil
	}
	key, err := memory.ConversationKey(c)
	if err != nil {
		return nil, err
	}
	release, err := s.sessions.AcquireInput(c, c.Session(), c.User())
	if err != nil {
		return nil, err
	}
	defer release()
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, _ := s.current(c, key, "")
	if r != nil && (r.phase == collecting && c.Config().Bool("merge_messages") || !r.started.IsZero() && time.Since(r.started) < time.Duration(c.Config().Float("follow_up_seconds")*float64(time.Second))) {
		return r, nil
	}
	return nil, nil
}
