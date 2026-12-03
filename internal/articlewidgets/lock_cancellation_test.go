package articlewidgets

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWidgetStoreCancellationWhileContended(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, action := range []string{"state", "vote", "activate", "pause", "claim"} {
			for _, phase := range []string{"already-cancelled", "cancel-while-contended", "deadline-while-contended"} {
				t.Run(backend+"/"+action+"/"+phase, func(t *testing.T) {
					path := ""
					if backend == "file" {
						path = filepath.Join(t.TempDir(), "widgets")
					}
					s := NewStore(path)
					c := example("poll")
					ledger := &recordingLedger{}
					if action != "state" && action != "vote" {
						c = example("redpacket")
						c.Amount, c.Count = "2", 2
					}
					if action == "pause" || action == "claim" {
						if err := s.Activate(t.Context(), 1, 1, c, ledger, true); err != nil {
							t.Fatal(err)
						}
					}
					before, err := s.State(t.Context(), 1, 1, c, "u:2")
					if err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					if phase == "deadline-while-contended" {
						cancel()
						ctx, cancel = context.WithTimeout(t.Context(), 30*time.Millisecond)
					}
					defer cancel()
					if phase == "already-cancelled" {
						cancel()
					}
					s.mu.Lock()
					locked := true
					defer func() {
						if locked {
							s.mu.Unlock()
						}
					}()
					started, done := make(chan struct{}), make(chan error, 1)
					go func() {
						close(started)
						var err error
						switch action {
						case "state":
							_, err = s.State(ctx, 1, 1, c, "u:2")
						case "vote":
							_, err = s.Vote(ctx, 1, 1, c, "u:2", 1)
						case "activate", "pause":
							err = s.Activate(ctx, 1, 1, c, ledger, action == "activate")
						case "claim":
							_, err = s.Claim(ctx, 1, 1, 2, c, ledger)
						}
						done <- err
					}()
					<-started
					if phase == "cancel-while-contended" {
						cancel()
					}
					<-ctx.Done()
					cancelledAt := time.Now()
					var result error
					select {
					case result = <-done:
						t.Logf("returned before lock release in %s", time.Since(cancelledAt))
					case <-time.After(250 * time.Millisecond):
						t.Errorf("cancelled %s still waits for unrelated lock holder after %s", action, time.Since(cancelledAt))
						s.mu.Unlock()
						locked = false
						select {
						case result = <-done:
						case <-time.After(2 * time.Second):
							t.Fatal("operation did not finish after lock release")
						}
					}
					if !errors.Is(result, ctx.Err()) {
						t.Fatalf("returned %v, want %v", result, ctx.Err())
					}
					if locked {
						s.mu.Unlock()
						locked = false
					}
					current := s
					if path != "" {
						current = NewStore(path)
					}
					after, err := current.State(t.Context(), 1, 1, c, "u:2")
					if err != nil || !reflect.DeepEqual(before, after) || ledger.calls != 0 {
						t.Fatalf("cancelled operation changed state or called ledger: before=%+v after=%+v err=%v calls=%d", before, after, err, ledger.calls)
					}
				})
			}
		}
	}
}

func TestWidgetStoreCancelledQueueDoesNotLeakPermits(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			path := ""
			if backend == "file" {
				path = filepath.Join(t.TempDir(), "widgets")
			}
			s := NewStore(path)
			c := example("poll")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.mu.Lock()
			locked := true
			defer func() {
				if locked {
					s.mu.Unlock()
				}
			}()
			const waiters = 32
			done := make(chan error, waiters)
			for range waiters {
				go func() { _, err := s.State(ctx, 1, 1, c, "u:2"); done <- err }()
			}
			cancel()
			timer := time.NewTimer(250 * time.Millisecond)
			defer timer.Stop()
			for received := 0; received < waiters; received++ {
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Errorf("waiter returned %v", err)
					}
				case <-timer.C:
					t.Errorf("%d cancelled readers still wait behind the holder", waiters-received)
					s.mu.Unlock()
					locked = false
					for ; received < waiters; received++ {
						<-done
					}
				}
			}
			if locked {
				s.mu.Unlock()
				locked = false
			}
			live, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			state, err := s.Vote(live, 1, 1, c, "u:2", 1)
			if err != nil || state.Total != 1 {
				t.Fatalf("cancelled queue prevented a live write: %+v %v", state, err)
			}
		})
	}
}
