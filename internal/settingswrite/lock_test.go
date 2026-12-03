package settingswrite

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestSettingsLockCancellation(t *testing.T) {
	for _, reader := range []bool{false, true} {
		for _, deadline := range []bool{false, true} {
			name := "writer"
			if reader {
				name = "reader"
			}
			if deadline {
				name += "/deadline"
			} else {
				name += "/cancel"
			}
			t.Run(name, func(t *testing.T) {
				var m RWMutex
				m.Lock()
				ctx, cancel := context.WithCancel(t.Context())
				if deadline {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
				}
				defer cancel()
				done := make(chan error, 1)
				go func() {
					var err error
					if reader {
						err = m.RLockContext(ctx)
						if err == nil {
							m.RUnlock()
						}
					} else {
						err = m.LockContext(ctx)
						if err == nil {
							m.Unlock()
						}
					}
					done <- err
				}()
				until := time.Now().Add(time.Second)
				for m.permits.TryAcquire(0) && time.Now().Before(until) {
					runtime.Gosched()
				}
				if !deadline {
					cancel()
				}
				select {
				case err := <-done:
					if !errors.Is(err, ctx.Err()) || err == nil {
						t.Error(err)
					}
				case <-time.After(time.Second):
					m.Unlock()
					<-done
					t.Fatal("cancelled waiter retained behind holder")
				}
				m.Unlock()
				if !m.TryRLock() {
					t.Fatal("lock leaked permits")
				}
				m.RUnlock()
				m.Lock()
				m.Unlock()
			})
		}
	}
}

func TestSettingsAuthorityCancellationInsideCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	ctx = WithAccess(ctx, func(context.Context) error { calls++; cancel(); return nil })
	if err := Check(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := Check(ctx); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
}
