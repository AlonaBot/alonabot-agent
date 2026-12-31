package turn_test

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// TestTurnOrder 验证后接纳的轮次先准备好时仍按接纳顺序取得历史槽。
func TestTurnOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queues dispatch.Queues
		first, second := turn.Reserve(&queues, "chat", "member", "a"), turn.Reserve(&queues, "chat", "member", "b")
		var entered []string
		start := func(id string, position *turn.Reservation) {
			_, err := (flow.Machine{}).Execute(t.Context(), flow.Request{Wait: position.Wait, Prepare: func(*flow.Completion) (*flow.Round, error) { entered = append(entered, id); return nil, nil }})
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
