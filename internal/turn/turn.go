package turn

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// ModelCatalog 提供入站媒体能力和运行记录脱敏。
type ModelCatalog interface {
	Model(string) *models.Model
	Sanitize(string) string
	AttachmentModalities(*models.Model) map[string]bool
}

// HistoryStore 保存会话附件，并在会话锁内复核重置代次和追加历史。
type HistoryStore interface {
	SaveAttachment(context.Context, string, string, io.Reader) (string, error)
	SessionLock(string) *sync.Mutex
	Settings(context.Context, string, *gorm.DB) (memory.Settings, error)
	AppendImages(context.Context, *gorm.DB, string, uint64, memory.Entry, []memory.Entry, []provider.Image) (bool, error)
}

// InputReader 在当前授权有效时展开交互输入、插件提交和追补消息。
type InputReader interface {
	ReadConversationInput(*sdk.ContinuationContext, message.Chain, bool, string, agentmessaging.SaveFile, map[string]bool) (*agentmessaging.TurnInput, error)
	ReadTurnChain(context.Context, message.Chain, string) (agentmessaging.TurnInput, error)
}

// Queues 为输入接纳和历史执行提供独立次序。
type Queues interface {
	Register(string, string) *dispatch.Position
	AcquireInput(context.Context, string, string) (func(), error)
	AcquireTurn(context.Context, string, string) (func(), error)
	WaitOrder() map[string]int
}

// New 在注册入口前建立每个插件实例独有的轮次登记表。
func New(
	configuration *agentconfig.Configuration, registry ModelCatalog, store HistoryStore, queues Queues,
	estimate func(*models.Model, provider.Request) int, inputs InputReader, shellAvailable func(context.Context) (bool, error),
) *Service {
	return &Service{
		configuration: configuration, models: registry, memory: store, sessions: queues,
		estimate: estimate, inputs: inputs, shellAvailable: shellAvailable,
		runs: make(map[string]*Run), endedIDs: make(map[string]struct{}),
	}
}

// Service 拥有轮次状态、控制入口与事件订阅。
type Service struct {
	configuration  *agentconfig.Configuration
	models         ModelCatalog
	memory         HistoryStore
	sessions       Queues
	estimate       func(*models.Model, provider.Request) int
	inputs         InputReader
	shellAvailable func(context.Context) (bool, error)

	mutex    sync.Mutex
	endedIDs map[string]struct{}
	runs     map[string]*Run // runs 按 ID 保存排队中、执行中和保留中的轮次。
}

// Run 保存一轮的相位、保留结果、控制入口与订阅者，字段由 Service.mutex 保护。
type Run struct {
	id         string
	target     turnTarget  // target 保留原会话、历史键与重置代次，追加时使用新延续的可信身份。
	startTimer *time.Timer // 延续开始或轮次提前结束时停止等待。
	caller     string
	result     turnapi.Result
	cancel     context.CancelFunc
	*flow.State
	service *Service
	TaskState
	owner           string
	deferred        bool // 显式排队的输入不影响后续追补。
	admitted        time.Time
	started         time.Time
	subs            []*turnSubscriber
	ended           turnapi.Event             // ended 在发布期间保存下一序号和最近请求，关闭 done 前固定终态。
	ranTools        bool                      // done 关闭后供停止命令读取。
	pluginCancelled bool                      // 仅 turn.Handle.Cancel 由调用插件发起。
	stopContext     context.Context           // 旧实例收尾沿用 OnStop 的截止时间。
	pendingInput    *agentmessaging.TurnInput // 供延续开始前取消或排队退出时保存输入。

	done chan struct{}
}

// Stop 取消在途轮次并等待其收尾，未完成的轮次标记为插件中断。
func (s *Service) Stop(ctx context.Context) error {
	// 1. 先把全部在途轮次标记为中断并取消，排队中的轮次不再开始执行。
	s.mutex.Lock()
	var waits []chan struct{}
	var pending []*Run
	for _, run := range s.runs {
		if run.Ended() {
			continue
		}
		if run.Live() {
			run.Interrupt()
			run.stopContext = ctx
			if run.cancel != nil {
				run.cancel()
			} else {
				pending = append(pending, run)
			}
		}
		waits = append(waits, run.done)
	}
	s.mutex.Unlock()

	// 2. Session 释放后尚未重发的回调会被丢弃，由停止入口直接结束这些轮次。
	for _, run := range pending {
		s.finish(ctx, run, Outcome{Err: context.Canceled})
	}

	// 3. 在关闭截止前等待各轮收尾，超时保留已记录的相位。
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Start 取得历史执行槽后开始计算免点名窗口。
func (s *Service) Start(run *Run) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.Ended() {
		return
	}
	run.pendingInput = nil
	run.result.Status = turnapi.Running
	run.started = time.Now()
}
