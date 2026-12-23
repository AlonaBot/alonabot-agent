package dispatch

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
)

type inputCall struct {
	start func(*sdk.ContinuationContext) error
}

func (*inputCall) Session() string                                          { return "chat" }
func (*inputCall) User() string                                             { return "member" }
func (*inputCall) Deadline() (time.Time, bool)                              { return time.Now().Add(time.Second), true }
func (c *inputCall) Continue(fn func(*sdk.ContinuationContext) error) error { c.start = fn; return nil }

// TestInputAdmissionOrder 验证后发消息的延续先启动时，仍按原调用顺序接纳。
func TestInputAdmissionOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queues Queues
		var calls [2]inputCall
		var admitted []int
		for i := range calls {
			err := queues.ContinueInput(&calls[i], func(_ *sdk.ContinuationContext, p *Position) error {
				release, err := p.Wait(t.Context())
				if err != nil {
					return err
				}
				admitted = append(admitted, i)
				release()
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		go func() {
			if err := calls[1].start(nil); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		if err := calls[0].start(nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !slices.Equal(admitted, []int{0, 1}) {
			t.Fatalf("admission order = %v", admitted)
		}
	})
}
