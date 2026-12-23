package turn

import (
	"testing"
	"testing/synctest"

	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
)

// TestTurnOrder 验证后接纳的轮次先准备好时，仍排在先接纳的轮次之后。
func TestTurnOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{sessions: &dispatch.Queues{}}
		admissions := make([]*Admission, 2)
		for i := range admissions {
			run := &Run{id: string(rune('a' + i)), target: turnTarget{historyKey: "chat"}, controlState: controlState{service: service, owner: "member"}}
			admissions[i] = &Admission{Run: run, order: service.sessions.Register("order", "")}
		}
		var entered []string
		enter := func(a *Admission) {
			release, err := a.Enter(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			entered = append(entered, a.Run.id)
			release()
		}
		go enter(admissions[1])
		synctest.Wait()
		enter(admissions[0])
		synctest.Wait()
		if len(entered) != 2 || entered[0] != "a" {
			t.Fatalf("turn order = %v", entered)
		}
	})
}
