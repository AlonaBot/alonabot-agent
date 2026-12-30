package dispatch_test

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
)

// TestInputAdmissionOrder 验证在后发消息延续先启动时仍按原序接纳。
func TestInputAdmissionOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queues dispatch.Queues
		first, second := queues.ReserveInput("chat", "member"), queues.ReserveInput("chat", "member")
		var entered []string
		start := func(id string, position *dispatch.Position) {
			_, err := (flow.Machine{}).Execute(t.Context(), flow.Request{Wait: position.Claim().Wait, Prepare: func(*flow.Completion) (*flow.Round, error) { entered = append(entered, id); return nil, nil }})
			if err != nil {
				t.Error(err)
			}
		}
		go start("b", second)
		synctest.Wait()
		if len(entered) != 0 {
			t.Fatalf("second entered early: %v", entered)
		}
		start("a", first)
		synctest.Wait()
		if !slices.Equal(entered, []string{"a", "b"}) {
			t.Fatalf("order = %v", entered)
		}
	})
}
