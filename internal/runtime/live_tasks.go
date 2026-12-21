package runtime

import (
	"cmp"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// taskState 只保留管理快照和本人状态需要的标量，不持有请求正文。
type taskState struct {
	task           execution.LiveTask
	actualProvider string
	level          string
	estimated      int
	window         int
}

// initializeTask 在登记前从已解析的会话和 Profile 固定初始目标。
func (r *turnRun) initializeTask(profile string, model *models.Model) {
	_, _, chat, _, _ := message.ParseSID(r.target.sid)
	plugin := r.caller
	if plugin == "" {
		plugin = execution.OfficialAgentID
	}
	r.task = execution.LiveTask{
		RunID: r.id, TurnID: r.id, ProfileID: profile, InstanceID: r.target.instance,
		ChatID: chat, UserID: r.owner, PluginID: plugin,
		StartedAtMS: r.admitted.UnixMilli(), UpdatedAtMS: r.admitted.UnixMilli(),
	}
	if model != nil {
		r.task.TargetProvider, r.task.TargetModel = model.Provider.Name, model.Name
	}
}

// setPhase 在登记锁内记录最近一次阶段变化。
func (r *turnRun) setPhase(phase string) {
	if r.phase != phase {
		r.phase = phase
		r.task.UpdatedAtMS = time.Now().UnixMilli()
	}
}

// prepared 按每次尝试的最终请求估算输入，回退时整体替换快照。
func (r *turnRun) prepared(model *models.Model, request provider.Request) {
	estimate := r.service.Engine.Compression.Estimate(model, request)
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	r.actualProvider, r.task.Model = model.Provider.Name, model.Name
	r.level, r.estimated, r.window = request.ReasoningLevel, estimate, model.ContextWindow
	r.task.UpdatedAtMS = time.Now().UnixMilli()
}

// live 判断轮次是否仍在途，包括已经关闭输入的收尾阶段。
func (r *turnRun) live() bool { return !r.finished && !r.cancelled && !r.interrupted }

// liveTasks 按执行槽顺序快照在途任务，队列位置按历史执行槽分别计算。
func (s *TurnService) liveTasks(_ *sdk.RPCContext, _ execution.LiveTasksRequest) (execution.LiveTasksResponse, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	// 1. 排除终态和已接受取消的任务。
	runs := make([]*turnRun, 0, len(s.runs))
	for _, r := range s.runs {
		if r.live() {
			runs = append(runs, r)
		}
	}
	// 等待前驱或延续的轮次尚未争用执行槽，排在已入队者之后，按登记时间排序。
	order := s.Engine.sessions.waitOrder()
	rank := func(r *turnRun) int {
		if r.phase != queued {
			return 0
		}
		return cmp.Or(order[r], math.MaxInt)
	}
	slices.SortFunc(runs, func(a, b *turnRun) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), a.admitted.Compare(b.admitted), strings.Compare(a.id, b.id))
	})

	// 2. 将内部阶段投影到 Core 契约，仅以阶段名作摘要。
	positions := make(map[string]int)
	response := execution.LiveTasksResponse{Tasks: make([]execution.LiveTask, 0, len(runs))}
	for _, r := range runs {
		task := r.task
		task.Status, task.Stage = "running", r.phase
		switch r.phase {
		case queued:
			positions[r.target.historyKey]++
			task.Status, task.QueuePosition = queued, positions[r.target.historyKey]
		case waiting, planning:
			task.Stage = "waiting_model"
		case executing:
			task.Stage = "executing_tool"
		case confirming:
			task.Stage = "waiting_confirmation"
		}
		task.Summary = task.Stage
		response.Tasks = append(response.Tasks, task)
	}
	return response, nil
}

// forget 在登记锁内释放轮次，仅在结果保留期内记住已结束的 ID。
func (s *TurnService) forget(id string) {
	delete(s.runs, id)
	s.endedIDs[id] = struct{}{}
	time.AfterFunc(s.Engine.Configuration.TurnResultRetention, func() {
		s.mutex.Lock()
		delete(s.endedIDs, id)
		s.mutex.Unlock()
	})
}

// cancelTask 按管理端指定的 ID 复用停止流程，已退出的任务保持终态。
func (s *TurnService) cancelTask(c *sdk.RPCContext, request execution.CancelTaskRequest) (execution.CancelTaskResponse, error) {
	if strings.TrimSpace(request.RunID) == "" {
		return execution.CancelTaskResponse{}, errcode.InvalidArgument.New("run_id is required")
	}
	s.mutex.Lock()
	r := s.runs[request.RunID]
	_, ended := s.endedIDs[request.RunID]
	s.mutex.Unlock()
	if r == nil && !ended {
		return execution.CancelTaskResponse{Status: "not_found", Detail: "task not found"}, nil
	}
	if r == nil || !s.cancelRun(c, r) {
		return execution.CancelTaskResponse{Status: "already_finished", Detail: "task has already ended"}, nil
	}
	slog.Info("Agent accepted task cancellation", "run_id", request.RunID, "operator", request.Operator)
	return execution.CancelTaskResponse{Status: "canceled", Detail: "task cancellation requested"}, nil
}
