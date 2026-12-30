package turn

import (
	"context"
	"errors"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// turnTarget 固定原会话的存储与投递目标，供 FollowUp 复用。
type turnTarget struct {
	sid         string
	instance    string
	adapterID   string
	historyKey  string
	Generation  uint64
	ReadProfile bool // 本次可信调用是否允许向目标注入发起人档案。
}

// Call 以可取消的延续调用工具与记忆服务，显式目标只改变会话作用域。
type Call struct {
	context.Context
	Parent    *sdk.ContinuationContext
	Target    turnTarget
	memory    HistoryStore
	reentrant bool
}

// Reentrant 沿用提交 RPC 的重入标记，避免工具和钩子重入时再次派发钩子。
func (c Call) Reentrant() bool { return c.reentrant }

// CheckSettings 拒绝重置前提交的轮次，防止旧输入进入新会话。
func (t turnTarget) CheckSettings(settings agentmemory.Settings) error {
	if settings.ResetGeneration != t.Generation {
		return agentmemory.ErrConversationReset
	}
	return nil
}

// CheckGeneration 在模型请求、工具调用和投递前核对提交时的历史代次。
func (c Call) CheckGeneration() error {
	settings, err := turnSettings(c, c.memory, c.Target.historyKey)
	if err != nil {
		return err
	}
	return c.Target.CheckSettings(settings)
}

// turnSettings 读取目标会话的当前代次，供提交与投递核对。
func turnSettings(ctx context.Context, memory HistoryStore, key string) (agentmemory.Settings, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return agentmemory.Settings{}, err
	}
	return memory.Settings(ctx, key, db)
}

// Config 读取当前延续的 Profile 配置。
func (c Call) Config() sdkconfig.Config { return c.Parent.Config() }

// T 使用当前延续的翻译资源。
func (c Call) T(key string, args ...any) string { return c.Parent.T(key, args...) }

// AdapterFor 通过服务延续的调用身份解析本轮显式目标。
func (c Call) AdapterFor(sid string) (*platformapi.Client, error) {
	return c.Parent.AdapterFor(sid)
}

// AdapterID 返回目标会话所属平台。
func (c Call) AdapterID() string { return c.Target.adapterID }

// Session 返回本轮目标会话的 SID。
func (c Call) Session() string { return c.Target.sid }

// Instance 返回本轮目标会话的适配器实例。
func (c Call) Instance() string { return c.Target.instance }

// User 返回当前延续的可信用户标识，无 Actor 时为空。
func (c Call) User() string { return c.Parent.User() }

// SendTo 在会话锁内核对代次并投递，使正文、富消息与重置有明确的先后顺序。
func (c Call) SendTo(sid string, content message.Content, options ...sendapi.Options) (*message.SendResult, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	lock := c.memory.SessionLock(c.Target.historyKey)
	lock.Lock()
	defer lock.Unlock()
	if err := c.CheckGeneration(); err != nil {
		return nil, err
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return c.Parent.SendTo(sid, content, options...)
}

var checkAgent = rpc.Proto[*wrapperspb.StringValue, *wrapperspb.BoolValue]("core.profile.check_agent")

// CheckSession 检查未由 Core 入站事件确定的目标，包括定时任务及跨会话轮次。
func CheckSession(ctx context.Context, session string) error {
	enabled, err := checkAgent.Call(ctx, wrapperspb.String(session))
	// Core v0.7.0 尚无此固定服务，沿用旧版的后台任务行为，其他查询失败照常返回。
	var failure *errcode.Error
	if errors.As(err, &failure) && failure.Code == errcode.NotFound && failure.Message == "Core service not found" {
		slog.Warn("Core does not support checking the Agent switch for a background session")
		return nil
	}
	if err != nil {
		return err
	}
	if !enabled.Value {
		return errcode.PermissionDenied.New("agent is disabled for this profile")
	}
	return nil
}

// readTurnTarget 按同一实例的可信平台与目标 SID 解析会话历史键。
func readTurnTarget(c *sdk.RPCContext, session string) (turnTarget, error) {
	if session == "" {
		return turnTarget{}, errcode.InvalidArgument.New("agent turn requires a session")
	}
	instance, chatType, chat, _, err := message.ParseSID(session)
	if err != nil {
		return turnTarget{}, errcode.InvalidArgument.Errorf("read agent turn session %q: %v", session, err)
	}
	if instance != c.Instance() || c.AdapterID() == "" {
		return turnTarget{}, errcode.FailedPrecondition.New("agent turn requires the target adapter platform to resolve its conversation key")
	}
	user := c.User()
	current := session == c.Session()
	readProfile := user != "" && (current || chatType == message.ChatPrivate && message.UID(c.AdapterID(), chat) == user)
	if !current {
		user = ""
	}
	key, err := agentmemory.ConversationKeyFor(c.AdapterID(), session, chatType, user, c.Config().Bool(agentconfig.MemberSessionsKey))
	if err != nil {
		return turnTarget{}, err
	}
	return turnTarget{sid: session, instance: instance, adapterID: c.AdapterID(), historyKey: key, ReadProfile: readProfile}, nil
}

// access 返回调用方拥有的一轮，区分无权和不存在。
func (s *Service) access(c *sdk.RPCContext, id string) (*Run, error) {
	s.mutex.Lock()
	run, ok := s.runs[id]
	s.mutex.Unlock()
	if !ok {
		return nil, errcode.NotFound.New("agent turn not found")
	}
	if run.caller == "" || run.caller != c.Caller() {
		return nil, errcode.PermissionDenied.New("agent turn belongs to another plugin")
	}
	if run.target.sid != c.Session() {
		if err := CheckSession(c, run.target.sid); err != nil {
			return nil, err
		}
	}
	return run, nil
}
