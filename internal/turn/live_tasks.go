package turn

import (
	"cmp"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Core 在途任务与取消响应的取值，独立于内部执行相位。
const (
	stageWaitingModel     = "waiting_model"
	stageExecutingTool    = "executing_tool"
	stageCompressing      = "compressing"
	cancelNotFound        = "not_found"
	cancelAlreadyFinished = "already_finished"
)

// TaskState 只保留管理快照和本人状态需要的标量，不持有请求正文。
type TaskState struct {
	compressing    bool
	Task           execution.LiveTask
	ActualProvider string
	Level          string
	Estimated      int
	Window         int
}

// initializeTask 在登记前从已解析的会话和 Profile 固定初始目标。
func (r *Run) initializeTask(profile string, model *models.Model) {
	_, _, chat, _, _ := message.ParseSID(r.target.sid)
	plugin := r.caller
	if plugin == "" {
		plugin = agentconfig.AgentPluginID
	}
	r.Task = execution.LiveTask{
		RunID: r.id, TurnID: r.id, ProfileID: profile, InstanceID: r.target.instance,
		ChatID: chat, UserID: r.owner, PluginID: plugin,
		StartedAtMS: r.admitted.UnixMilli(), UpdatedAtMS: r.admitted.UnixMilli(),
	}
	if model != nil {
		r.Task.TargetProvider, r.Task.TargetModel = model.Provider.Name, model.Name
	}
}

// Prepared 按每次尝试的最终请求估算输入，回退时整体替换快照。
func (r *Run) Prepared(model *models.Model, request provider.Request) {
	r.recordRequest(model, request, r.service.estimate(model, request), false)
}

// Compressing 只更新本人查询的快照，追补和中断仍按等待模型处理。
func (r *Run) Compressing(model *models.Model, request provider.Request, estimate int) {
	r.recordRequest(model, request, estimate, true)
}

// recordRequest 在登记锁内同时更新阶段和对应的模型输入估算。
func (r *Run) recordRequest(model *models.Model, request provider.Request, estimate int, compressing bool) {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	r.compressing = compressing
	r.ActualProvider, r.Task.Model = model.Provider.Name, model.Name
	r.Level, r.Estimated, r.Window = request.ReasoningLevel, estimate, model.ContextWindow
	r.Task.UpdatedAtMS = time.Now().UnixMilli()
}

// LiveTasks 按执行槽顺序快照在途任务，队列位置按历史执行槽分别计算。
func (s *Service) LiveTasks(_ *sdk.RPCContext, _ execution.LiveTasksRequest) (execution.LiveTasksResponse, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	// 1. 排除终态和已接受取消的任务。
	runs := make([]*Run, 0, len(s.runs))
	for _, r := range s.runs {
		if r.Live() {
			runs = append(runs, r)
		}
	}
	// 等待前驱或延续的轮次尚未争用执行槽，排在已入队者之后，按登记时间排序。
	order := s.sessions.WaitOrder()
	rank := func(r *Run) int {
		if r.Stage() != flow.Queued {
			return 0
		}
		return cmp.Or(order[r.id], math.MaxInt)
	}
	slices.SortFunc(runs, func(a, b *Run) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), a.admitted.Compare(b.admitted), strings.Compare(a.id, b.id))
	})

	// 2. 将内部阶段投影到 Core 契约，仅以阶段名作摘要。
	positions := make(map[string]int)
	response := execution.LiveTasksResponse{Tasks: make([]execution.LiveTask, 0, len(runs))}
	for _, r := range runs {
		task := r.Task
		task.UpdatedAtMS = max(task.UpdatedAtMS, r.Updated())
		task.Status, task.Stage = records.StatusRunning, r.Stage()
		switch r.Stage() {
		case flow.Queued:
			positions[r.target.historyKey]++
			task.Status, task.QueuePosition = flow.Queued, positions[r.target.historyKey]
		case flow.Waiting, flow.Planning:
			task.Stage = stageWaitingModel
		case flow.Executing:
			task.Stage = stageExecutingTool
		case flow.Confirming:
			task.Stage = records.StatusWaitingConfirmation
		}
		task.Summary = task.Stage
		response.Tasks = append(response.Tasks, task)
	}
	return response, nil
}

// forget 在登记锁内释放轮次，仅在结果保留期内记住已结束的 ID。
func (s *Service) forget(id string) {
	delete(s.runs, id)
	s.endedIDs[id] = struct{}{}
	time.AfterFunc(s.configuration.TurnResultRetention, func() {
		s.mutex.Lock()
		delete(s.endedIDs, id)
		s.mutex.Unlock()
	})
}

// CancelTask 按管理端指定的 ID 复用停止流程，已退出的任务保持终态。
func (s *Service) CancelTask(c *sdk.RPCContext, request execution.CancelTaskRequest) (execution.CancelTaskResponse, error) {
	if strings.TrimSpace(request.RunID) == "" {
		return execution.CancelTaskResponse{}, errcode.InvalidArgument.New("run_id is required")
	}
	s.mutex.Lock()
	r := s.runs[request.RunID]
	_, ended := s.endedIDs[request.RunID]
	s.mutex.Unlock()
	if r == nil && !ended {
		return execution.CancelTaskResponse{Status: cancelNotFound, Detail: "task not found"}, nil
	}
	if r == nil || !s.cancelRun(c, r, false, false) {
		return execution.CancelTaskResponse{Status: cancelAlreadyFinished, Detail: "task has already ended"}, nil
	}
	slog.Info(fmt.Sprintf("Agent accepted cancellation of run %q", request.RunID), "run_id", request.RunID, "operator", request.Operator)
	return execution.CancelTaskResponse{Status: records.StatusCanceled, Detail: "task cancellation requested"}, nil
}

// OwnTask 在同一锁内选取本人执行者或最早的排队者，并只计其余本人队列。
func (s *Service) OwnTask(c ControlActor) (TaskState, string, int, error) {
	key, err := memory.ConversationKey(c)
	if err != nil {
		return TaskState{}, "", 0, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, n := s.selectTargetAndCountQueued(c, key, StatusCommand)
	if r == nil {
		return TaskState{}, key, 0, nil
	}
	if r.Stage() == flow.Queued {
		n--
	}
	snapshot := r.TaskState
	snapshot.Task.UpdatedAtMS = max(snapshot.Task.UpdatedAtMS, r.Updated())
	snapshot.Task.Stage = r.Stage()
	if snapshot.compressing {
		snapshot.Task.Stage = stageCompressing
	}
	return snapshot, key, n, nil
}
