package execution

// 执行协程按当前阶段派发操作。对外查询只投影到原有任务阶段。
const (
	admitted    = "admitted"
	preparing   = "preparing"
	nextModel   = "next_model"
	batch       = "batch"
	summarizing = "summarizing"
	restoring   = "restoring"
	saving      = "saving"
	notifying   = "notifying"
	releasing   = "releasing"
	publishing  = "publishing"
)

// event 由执行操作的结果或登记锁内的控制请求产生。
type event uint8

const (
	admit event = iota + 1
	enqueue
	acquired
	prepared
	toolsRequested
	toolsReturned
	answerReady
	finish
	recoverHistory
	settleNext
	collectInputs
	modelStarted
	planningTools
	streamOutput
	executingTool
	confirmingTool
	summaryRequested
	cancel
	reset
	interrupt
)

// transition 在登记锁内决定下一个可执行阶段。停止信号不抢占已认领的操作，
// 操作返回后只允许收尾；最后一次追补检查和关闭接纳也在这里完成。
func (s *State) transition(e event) string {
	if s.Ended() {
		return s.phase
	}
	if e == cancel || e == interrupt || e == reset {
		s.stop = e
		return s.phase
	}
	// 已关闭接纳后，迟到的确认、投递和生成事件都无权重启执行或倒退收尾步骤。
	if s.Stage() == Finishing && e != settleNext {
		return s.phase
	}
	switch e {
	case recoverHistory:
		s.setPhase(restoring)
	case settleNext:
		switch s.phase {
		case saving:
			s.setPhase(notifying)
		case notifying:
			s.setPhase(releasing)
		case publishing:
			return ""
		case releasing, restoring:
			s.setPhase(publishing)
		default:
			s.setPhase(saving)
		}
	case finish:
		s.setPhase(Finishing)
	case collectInputs:
		s.setPhase(Collecting)
	case modelStarted:
		s.setPhase(Waiting)
	case planningTools:
		s.setPhase(Planning)
	case streamOutput:
		s.setPhase(Streaming)
	case executingTool:
		s.setPhase(Executing)
	case confirmingTool:
		s.setPhase(Confirming)
	default:
		switch {
		case s.stop != 0:
			s.setPhase(Finishing)
		case e == admit && s.phase != Collecting:
			s.setPhase(admitted)
		case e == enqueue:
			s.setPhase(Queued)
		case e == acquired:
			s.setPhase(preparing)
		case e == summaryRequested && len(s.steers) == 0:
			s.setPhase(summarizing)
		case e == toolsRequested:
			s.setPhase(batch)
		case e == answerReady && len(s.steers) == 0:
			s.setPhase(Finishing)
		case e == prepared || e == toolsReturned || e == answerReady || e == summaryRequested:
			s.setPhase(nextModel)
		}
	}
	return s.phase
}

// advance 只持锁决定后继，不在登记锁内执行回调。
func (s *State) advance(e event) string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.transition(e)
}
