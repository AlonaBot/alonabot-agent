package records

// 执行报告使用 Core 约定的阶段名称，与轮次内部相位分开维护。
const (
	stageRun          = "run"
	stageQueue        = "queue"
	StageModel        = "model"
	StageTool         = "tool"
	StageConfirmation = "confirmation"
	StageContext      = "context"
	StageDelivery     = "delivery"
)

// 运行、工具、确认和投递上报的状态值，供在途任务查询和日志复用。
const (
	statusQueued              = "queued"
	statusSilent              = "silent"
	StatusRunning             = "running"
	StatusSucceeded           = "succeeded"
	StatusFailed              = "failed"
	StatusCanceled            = "canceled"
	StatusPartial             = "partial"
	StatusSkipped             = "skipped"
	StatusExecuted            = "executed"
	StatusWaitingConfirmation = "waiting_confirmation"
)
