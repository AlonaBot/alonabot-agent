package tasks

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
)

const agentTaskName = "agent"

var (
	// AgentTask 固定后台 Agent 任务的声明与业务载荷。
	AgentTask    = taskapi.New[ScheduledPrompt](agentTaskName)
	rawAgentTask = taskapi.New[taskPayload](agentTaskName)
)

type taskPayload map[string]json.RawMessage

// Creator 保存创建任务时可信的实例和用户身份。
type Creator struct {
	Instance string `json:"instance"`
	User     string `json:"user"`
}

// ScheduledPrompt 保存后台轮次的名称、原始提示词、创建者、目标和创建时间。
type ScheduledPrompt struct {
	Name      string                `json:"name,omitempty"` // 仅供列表辨认，不进入模型输入。
	Creator   Creator               `json:"creator"`
	Target    agentmessaging.Target `json:"target"`
	Prompt    string                `json:"prompt"`
	CreatedAt string                `json:"created_at"` // RFC 3339 纳秒时间。
}

// taskListing 保留任务调度信息与可解码的业务字段，单条载荷错误随该任务返回。
type taskListing struct {
	taskapi.Instance[taskPayload]
	ScheduledPrompt
	decodeError error
}

type listedSchedule struct {
	At       *time.Time `json:"at,omitempty"`
	Interval int64      `json:"interval_seconds,omitempty"`
	Cron     string     `json:"cron,omitempty"`
	Timezone string     `json:"timezone,omitempty"`
	NextAt   *time.Time `json:"next_at"`
}

// schedule 对工具和管理页使用相同的秒数与时间表示，省略周期任务的单次执行时间。
func (task taskListing) schedule() listedSchedule {
	schedule := listedSchedule{Interval: int64(task.Interval / time.Second), Cron: task.Cron, Timezone: task.Timezone, NextAt: task.NextAt}
	if !task.At.IsZero() {
		schedule.At = &task.At
	}
	return schedule
}

// Actor 固定本轮任务工具使用的可信用户、管理员身份及目标能力。
type Actor struct {
	Creator      Creator
	Target       agentmessaging.Target
	Admin        bool
	Capabilities []message.Capability
}

// Session 将本轮任务操作限定在可信目标内，取消时与管理页共用在途登记表。
type Session struct {
	ctx   context.Context
	actor Actor
	runs  *Runs
}

// ForSession 绑定本次工具发现的调用身份，仅供当前轮次使用。
func (r *Runs) ForSession(ctx context.Context, actor Actor) Session {
	return Session{ctx: ctx, actor: actor, runs: r}
}

// readAgentTasks 保留完整任务列表及逐条业务解码错误，使损坏任务仍可管理。
func readAgentTasks(ctx context.Context) ([]taskListing, error) {
	instances, err := rawAgentTask.List(ctx)
	if err != nil {
		return nil, err
	}
	tasks := make([]taskListing, len(instances))
	for i, instance := range instances {
		tasks[i].Instance = instance
		payload, err := json.Marshal(instance.Args)
		if err == nil {
			err = json.Unmarshal(payload, &tasks[i].ScheduledPrompt)
		}
		tasks[i].decodeError = err
	}
	return tasks, nil
}

// Schedule 将可信创建者和目标能力写入任务载荷，返回 Core 分配的任务键。
func (s Session) Schedule(trigger Trigger, name, prompt string) (string, error) {
	actor := s.actor
	args := ScheduledPrompt{Name: name, Creator: actor.Creator, Target: actor.Target, Prompt: prompt, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, capability := range actor.Capabilities {
		if capability.Name == "message.send" && capability.Supported && capability.TextLimit != nil {
			args.Target.TextLimit = capability.TextLimit.Max
			args.Target.TextUnit = capability.TextLimit.Unit
		}
	}
	return createTask(s.ctx, trigger, args)
}

// List 列出目标会话的可解码任务及下一次执行时间。
func (s Session) List() (string, error) {
	instances, err := readAgentTasks(s.ctx)
	if err != nil {
		return "", err
	}
	type listedTask struct {
		ID     string `json:"id"`
		Name   string `json:"name,omitempty"`
		Prompt string `json:"prompt"`
		listedSchedule
	}
	tasks := []listedTask{}
	for _, instance := range instances {
		if instance.decodeError != nil || !instance.Target.MatchesSession(s.actor.Target.SID) {
			continue
		}
		task := listedTask{ID: instance.Key, Name: instance.Name, Prompt: instance.Prompt, listedSchedule: instance.schedule()}
		tasks = append(tasks, task)
	}
	encoded, err := json.Marshal(tasks)
	return string(encoded), err
}

// Cancel 仅取消可解码且属于目标会话的任务，其他任务按未找到处理。
func (s Session) Cancel(id string) error {
	instances, err := readAgentTasks(s.ctx)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.Key == id && instance.decodeError == nil && instance.Target.MatchesSession(s.actor.Target.SID) {
			err := s.runs.CancelByKey(s.ctx, id)
			if errcode.Of(err) == errcode.NotFound {
				return errcode.NotFound.New("task not found")
			}
			return err
		}
	}
	return errcode.NotFound.New("task not found")
}

// Runs 按任务键跟踪本实例的在途调用。Core 对同一任务键只允许一次执行。
type Runs struct {
	active sync.Map // 任务键到当前执行的用户取消请求数。
}

// Begin 在接收任务时登记，调用方在结束时调用 End。
func (r *Runs) Begin(key string) {
	r.active.Store(key, new(atomic.Int32))
}

// End 移除本次执行及其取消标记。
func (r *Runs) End(key string) { r.active.Delete(key) }

// UserCancelled 在 Begin 与 End 之间判断当前取消是否来自管理页或工具。
func (r *Runs) UserCancelled(key string) bool {
	requests, _ := r.active.Load(key)
	return requests.(*atomic.Int32).Load() > 0
}

// CancelByKey 供管理页或已验证目标的工具调用，在 Core 发出协作取消前标记来源，失败只撤销本次请求。
func (r *Runs) CancelByKey(ctx context.Context, key string) error {
	requests, running := r.active.Load(key)
	if running {
		requests.(*atomic.Int32).Add(1)
	}
	err := AgentTask.Cancel(ctx, key)
	if err != nil && running {
		requests.(*atomic.Int32).Add(-1)
	}
	return err
}
