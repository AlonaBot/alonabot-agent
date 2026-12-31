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
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"gorm.io/gorm"
)

// 控制命令与接纳策略共用动作名，状态查询和停止另有目标选择规则。
const (
	StatusCommand    = "status"
	BusyCommand      = "busy"
	StopCommand      = "stop"
	QueueCommand     = flow.PolicyQueue
	SteerCommand     = flow.PolicySteer
	InterruptCommand = flow.PolicyInterrupt
)

// ErrNoTarget 表示当前调用者没有可操作的轮次。
var ErrNoTarget = errors.New("no eligible turn")

// ErrControlDenied 表示当前调用者缺少操作权限。
var ErrControlDenied = errors.New("turn control denied")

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

// selectTargetAndCountQueued 在同一登记锁快照中选择控制目标并统计本人排队数，管理员跨用户停止时仍只计本人。
func (s *Service) selectTargetAndCountQueued(c ControlActor, key, action string) (*Run, int) {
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
		adminStop := action == StopCommand && memory.SharedGroupConversation(c) && c.Has(permission.Admin)
		if !own && !adminStop {
			continue
		}
		if action == QueueCommand {
			if selected == nil || r.admitted.After(selected.admitted) {
				selected = r
			}
			continue
		}
		if r.Stage() == flow.Queued && action != StopCommand && action != StatusCommand {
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

// resolveControl 同时为菜单和执行入口确定可用性及控制目标。
func (s *Service) resolveControl(c ControlActor, action string) (*Run, int, bool, error) {
	key, err := memory.ConversationKey(c)
	if err != nil {
		return nil, 0, false, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, n := s.selectTargetAndCountQueued(c, key, action)
	switch action {
	case BusyCommand:
		return r, n, c.User() != "", nil
	case InterruptCommand:
		return r, n, r != nil && r.Stage() == flow.Waiting, nil
	default:
		return r, n, r != nil, nil
	}
}

// FollowUpTarget 在申请延续前选定本人可追补的轮次，未命中时不占用位置。
func (s *Service) FollowUpTarget(c *sdk.CommandContext, action string) (*Run, error) {
	target, _, ok, err := s.resolveControl(c, action)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoTarget
	}
	return target, nil
}

// CommandAvailable 保留直接输入时的空状态回复，菜单只展示当前可用的操作。
func (s *Service) CommandAvailable(c *sdk.CheckContext, action string) (bool, error) {
	if action == StatusCommand {
		if c.Caller() == "" {
			return true, nil
		}
		state, _, _, err := s.OwnTask(c)
		return state.Task.RunID != "", err
	}
	target, queued, ok, err := s.resolveControl(c, action)
	if target == nil && (action == StopCommand || action == QueueCommand || action == BusyCommand && queued == 0) {
		return c.Caller() == "", err
	}
	return ok, err
}

// QueueCount 区分有活动任务但队列为空和没有目标两种情况。
func (s *Service) QueueCount(c *sdk.CommandContext) (int, error) {
	_, queued, ok, err := s.resolveControl(c, QueueCommand)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrNoTarget
	}
	return queued, nil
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
		return c.Config().String(agentconfig.BusyPolicyKey), nil
	}
	return pref.Policy, nil
}

// FollowUpWindow 仅为发起人的收集期或执行期开放免点名入口。
func (s *Service) FollowUpWindow(c *sdk.MessageContext) (*Run, error) {
	if len(c.Config().Strings(agentconfig.TriggersKey)) == 0 {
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
	r, _ := s.selectTargetAndCountQueued(c, key, "")
	if r != nil && (r.Stage() == flow.Collecting && c.Config().Bool(agentconfig.MergeMessagesKey) || !r.started.IsZero() && time.Since(r.started) < time.Duration(c.Config().Float(agentconfig.FollowUpSecondsKey)*float64(time.Second))) {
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

// StopCurrent 按当前身份复核停止目标。取消后等待工具退出，再报告结果是否未知。
func (s *Service) StopCurrent(ctx *sdk.CommandContext) (unknown, ranTools bool, err error) {
	r, _, ok, err := s.resolveControl(ctx, StopCommand)
	if err != nil {
		return false, false, err
	}
	if !ok {
		return false, false, ErrNoTarget
	}
	s.cancelRun(ctx, r, false, false)
	select {
	case <-ctx.Done():
		return false, false, ctx.Err()
	case <-r.done:
		return r.Unknown, r.ranTools, nil
	}
}

// BusyState 同时展示生效策略、任务阶段与本人排队数。
type BusyState struct {
	Policy string
	Phase  string
	Queued int
}

// BusyPolicy 仅在有活动或排队任务时查询或修改本人的忙碌策略。
func (s *Service) BusyPolicy(c *sdk.CommandContext, value string) (BusyState, error) {
	r, queued, ok, err := s.resolveControl(c, BusyCommand)
	if err != nil {
		return BusyState{}, err
	}
	if r == nil && queued == 0 {
		return BusyState{}, ErrNoTarget
	}
	if !ok {
		return BusyState{}, ErrControlDenied
	}
	db, err := gormdb.Open(c)
	if err != nil {
		return BusyState{}, err
	}
	pref := memory.BusyPreference{Session: c.Session(), User: c.User(), Policy: value}
	switch value {
	case flow.PolicyAuto, flow.PolicyQueue, flow.PolicySteer, flow.PolicyInterrupt:
		err = db.Save(&pref).Error
	case agentconfig.ResetSelection:
		err = db.Delete(&pref).Error
	case "":
	default:
		return BusyState{}, ErrPolicy
	}
	if err != nil {
		return BusyState{}, err
	}
	value, err = busyPolicy(c, db)
	if err != nil {
		return BusyState{}, err
	}
	phase := flow.Queued
	if r != nil {
		s.mutex.Lock()
		phase = r.Stage()
		s.mutex.Unlock()
	}
	return BusyState{Policy: value, Phase: phase, Queued: queued}, nil
}

// ErrPolicy 表示命令指定了未支持的忙碌策略。
var ErrPolicy = errors.New("invalid busy policy")
