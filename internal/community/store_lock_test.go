package community

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type communityAfterAcquireContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *communityAfterAcquireContext) Err() error {
	c.checks++
	if c.checks == 2 {
		// Real cancellation at the wrapper's post-acquisition boundary.
		c.cancel()
	}
	return c.Context.Err()
}

func TestCommunityMutexCancelledAfterAcquisition(t *testing.T) {
	for _, read := range []bool{false, true} {
		name := "writer"
		if read {
			name = "reader"
		}
		t.Run(name, func(t *testing.T) {
			var mu storeRWMutex
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &communityAfterAcquireContext{Context: parent, cancel: cancel}
			acquire := mu.LockContext
			if read {
				acquire = mu.RLockContext
			}
			if err := acquire(ctx); !errors.Is(err, context.Canceled) || parent.Err() != context.Canceled || ctx.checks != 2 {
				t.Fatal("post-acquisition cancellation was not observed", err, ctx.checks)
			}
			live, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			if err := mu.LockContext(live); err != nil {
				t.Fatal("cancelled acquisition leaked permits", err)
			}
			mu.Unlock()
			if err := mu.RLockContext(live); err != nil {
				t.Fatal("reader could not follow cancelled acquisition", err)
			}
			mu.RUnlock()
		})
	}
}

// With one reader retained, all other permits are available. TryAcquire(1)
// can only fail once the writer has entered Weighted's ordered wait queue.
// This test-only observation avoids guessing queue admission from a sleep.
func waitCommunityWriter(t *testing.T, mu *storeRWMutex) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for mu.permits.TryAcquire(1) {
		mu.permits.Release(1)
		select {
		case <-deadline.C:
			t.Fatal("writer did not join wait queue")
		default:
		}
		runtime.Gosched()
	}
}

func TestCommunityMutexCancelledWriterWakesReaders(t *testing.T) {
	var mu storeRWMutex
	mu.RLock()
	locked := true
	defer func() {
		if locked {
			mu.RUnlock()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := mu.LockContext(ctx)
		if err == nil {
			mu.Unlock()
		}
		done <- err
	}()
	waitCommunityWriter(t, &mu)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("queued writer returned", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued writer retained after cancellation")
	}
	live, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	// The original reader remains held: a cancelled writer must no longer
	// prevent another reader from making progress.
	if err := mu.RLockContext(live); err != nil {
		t.Fatal("cancelled writer blocked later reader", err)
	}
	mu.RUnlock()
	mu.RUnlock()
	locked = false
	if err := mu.LockContext(live); err != nil {
		t.Fatal("cancelled writer leaked permits", err)
	}
	mu.Unlock()
}

func TestCommunityMutexWriterPrecedesLaterReaders(t *testing.T) {
	var mu storeRWMutex
	mu.RLock()
	locked := true
	defer func() {
		if locked {
			mu.RUnlock()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var writerSeen, readerJumped atomic.Bool
	const readers = 32
	done := make(chan error, readers+1)
	go func() {
		err := mu.LockContext(ctx)
		if err == nil {
			writerSeen.Store(true)
			mu.Unlock()
		}
		done <- err
	}()
	waitCommunityWriter(t, &mu)
	for range readers {
		go func() {
			err := mu.RLockContext(ctx)
			if err == nil {
				if !writerSeen.Load() {
					readerJumped.Store(true)
				}
				mu.RUnlock()
			}
			done <- err
		}()
	}
	mu.RUnlock()
	locked = false
	for range readers + 1 {
		if err := <-done; err != nil {
			t.Error("waiter failed", err)
		}
	}
	if !writerSeen.Load() || readerJumped.Load() {
		t.Fatal("later reader bypassed waiting writer")
	}
}

func TestCommunityMutexConcurrentFirstUse(t *testing.T) {
	var mu storeRWMutex
	var readers, writers, violations atomic.Int32
	var total int
	var workers sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const goroutines, iterations = 32, 32
	for worker := range goroutines {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range iterations {
				if worker%2 == 0 {
					if err := mu.LockContext(ctx); err != nil {
						t.Error(err)
						return
					}
					if writers.Add(1) != 1 || readers.Load() != 0 {
						violations.Add(1)
					}
					total++
					writers.Add(-1)
					mu.Unlock()
				} else {
					if err := mu.RLockContext(ctx); err != nil {
						t.Error(err)
						return
					}
					readers.Add(1)
					if writers.Load() != 0 {
						violations.Add(1)
					}
					readers.Add(-1)
					mu.RUnlock()
				}
			}
		}()
	}
	workers.Wait()
	if violations.Load() != 0 || total != goroutines/2*iterations {
		t.Fatal("overlapping ownership or lost writes", violations.Load(), total)
	}
}

func TestCommunityMutexStoreReadersRemainConcurrent(t *testing.T) {
	store, _, _, now := communityLockFixture(t, false)
	store.mu.RLock()
	defer store.mu.RUnlock()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, operation := range []string{"Ready", "Get", "List", "PendingActivity", "PendingActivityAfter"} {
		if got := communityLockAction(store, operation, now)(ctx); got.err != nil {
			t.Fatalf("%s blocked behind another reader: %v", operation, got.err)
		}
	}
}
