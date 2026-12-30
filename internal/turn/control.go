package turn

import (
	"context"
	"errors"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"gorm.io/gorm"
)

// StatusCommand 选择本人任务并显示上下文用量。
const StatusCommand = "status"

// ControlActor 仅读取 Core 提供的会话与身份，引用内容不参与鉴权。
type ControlActor interface {
	Config() config.Config
	Instance() string
	AdapterID() string
	Session() string
	ChatType() message.ChatType
	User() string
	Has(permission.Permission) bool
}

// ManagesHistory 统一核对菜单查询和命令执行权限。
func ManagesHistory(c ControlActor) bool {
	return !memory.SharedGroupConversation(c) || c.Has(permission.Admin)
}

// current 在登记锁内选择本人任务，只有共享群管理员停止任务时可跨发起人。
func (s *Service) current(c ControlActor, key, action string) (*Run, int) {
	var selected *Run
	count := 0
	for _, r := range s.runs {
		if !r.Live() || r.Stage() == flow.Finishing && action != StatusCommand || r.target.historyKey != key || r.target.instance != c.Instance() || r.target.sid != c.Session() {
			continue
		}
		own := r.owner == c.User() && c.User() != ""
		if own && r.Stage() == flow.Queued {
			count++
		}
		adminStop := action == "stop" && memory.SharedGroupConversation(c) && c.Has(permission.Admin)
		if !own && !adminStop {
			continue
		}
		if action == flow.PolicyQueue {
			if selected == nil || r.admitted.After(selected.admitted) {
				selected = r
			}
			continue
		}
		if r.Stage() == flow.Queued && action != "stop" && action != StatusCommand {
			continue
		}
		if action == "" && r.Stage() == flow.Collecting {
			if selected == nil || selected.Stage() != flow.Collecting || r.admitted.After(selected.admitted) {
				selected = r
			}
			continue
		}
		if selected == nil || selected.Stage() == flow.Queued && r.Stage() != flow.Queued ||
			action != "" && selected.Stage() == flow.Collecting && r.Stage() != flow.Collecting && r.Stage() != flow.Queued ||
			selected.Stage() == r.Stage() && r.admitted.Before(selected.admitted) {
			selected = r
		}
	}
	return selected, count
}

// Control 同时为菜单和执行入口确定可用性及控制目标。
func (s *Service) Control(c ControlActor, action string) (*Run, int, bool, error) {
	key, err := memory.ConversationKey(c)
	if err != nil {
		return nil, 0, false, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, n := s.current(c, key, action)
	switch action {
	case "busy":
		return r, n, c.User() != "", nil
	case flow.PolicyInterrupt:
		return r, n, r != nil && r.Stage() == flow.Waiting, nil
	default:
		return r, n, r != nil, nil
	}
}

// cancelRun 标记取消并唤醒模型或工具；尚未收到延续的插件轮次直接结束。
func (s *Service) cancelRun(ctx context.Context, r *Run, plugin, reset bool) bool {
	s.mutex.Lock()
	if !r.Live() {
		s.mutex.Unlock()
		return false
	}
	if reset {
		r.Reset()
	} else {
		r.Cancel()
	}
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
		if r.target.historyKey == key && r.target.Generation < generation && !r.Ended() {
			// 重置持有历史锁，尚未启动的旧输入直接丢弃。
			r.pendingInput = nil
			runs = append(runs, r)
		}
	}
	s.mutex.Unlock()
	for _, r := range runs {
		s.cancelRun(ctx, r, false, true)
	}
}

// busyPolicy 按用户和实际会话读取个人选择，缺少记录时使用当前 Profile。
func busyPolicy(c ControlActor, db *gorm.DB) (string, error) {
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
	if r != nil && (r.Stage() == flow.Collecting && c.Config().Bool("merge_messages") || !r.started.IsZero() && time.Since(r.started) < time.Duration(c.Config().Float("follow_up_seconds")*float64(time.Second))) {
		return r, nil
	}
	return nil, nil
}

// Cancel 请求终止后续工作并返回确认的相位，已终止的轮次保持不变。
func (s *Service) Cancel(c *sdk.RPCContext, input turnapi.Reference) (turnapi.Status, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	s.cancelRun(c, run, true, false)
	// 等待本轮确认相位；请求自身结束时返回错误，取消确认之后才能读到终态。
	select {
	case <-run.done:
	case <-c.Done():
		return s.status(run), c.Err()
	}
	return s.status(run), nil
}

// Steer 给当前轮追加输入；已终止或正在收尾的轮次拒绝，接受的输入交给下一次模型请求。
func (s *Service) Steer(c *sdk.RPCContext, input turnapi.Addition) (turnapi.SteerReceipt, error) {
	if err := generation.AllowModelService(c); err != nil {
		return "", err
	}
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	// 1. 按提交者的权限读取消息，使用独立路径区分每次追加的附件。
	release, err := s.sessions.AcquireInput(c, run.target.sid, run.owner)
	if err != nil {
		return "", err
	}
	defer release()
	chain, err := decodeTurnChain(input.Input)
	if err != nil {
		return "", err
	}
	path, err := newTurnID()
	if err != nil {
		return "", err
	}
	turnInput, err := s.inputs.ReadTurnChain(c, chain, "message."+path)
	if err != nil {
		return "", err
	}

	// 2. 会话重置、轮次收尾或已终止后拒绝新输入。
	settings, err := turnSettings(c, s.memory, run.target.historyKey)
	if err != nil {
		return "", err
	}
	if run.target.CheckSettings(settings) != nil {
		return turnapi.SteerRejected, nil
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if !run.Active() {
		return turnapi.SteerRejected, nil
	}
	if err := run.Offer(turnInput, flow.PolicyAuto, time.Now()); err != nil {
		return "", err
	}
	return turnapi.SteerAccepted, nil
}

// StopRun 取消选中的轮次并等待工具退出，返回未知结果和执行过工具的标志。
func (s *Service) StopRun(ctx context.Context, r *Run) (unknown, ranTools bool, err error) {
	s.cancelRun(ctx, r, false, false)
	select {
	case <-ctx.Done():
		return false, false, ctx.Err()
	case <-r.done:
		return r.Unknown, r.ranTools, nil
	}
}

// BusyPolicy 通过权限检查后查询或更新当前用户的策略，返回实际策略及所选轮次阶段。
func (s *Service) BusyPolicy(c *sdk.CommandContext, r *Run, value string) (string, string, error) {
	db, err := gormdb.Open(c)
	if err != nil {
		return "", "", err
	}
	pref := memory.BusyPreference{Session: c.Session(), User: c.User(), Policy: value}
	switch value {
	case flow.PolicyAuto, flow.PolicyQueue, flow.PolicySteer, flow.PolicyInterrupt:
		err = db.Save(&pref).Error
	case "reset":
		err = db.Delete(&pref).Error
	case "":
	default:
		return "", "", ErrPolicy
	}
	if err != nil {
		return "", "", err
	}
	value, err = busyPolicy(c, db)
	if err != nil {
		return "", "", err
	}
	phase := flow.Queued
	if r != nil {
		s.mutex.Lock()
		phase = r.Stage()
		s.mutex.Unlock()
	}
	return value, phase, nil
}

// ErrPolicy 表示命令指定了未支持的忙碌策略。
var ErrPolicy = errors.New("invalid busy policy")
