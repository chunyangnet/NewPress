package articlewidgets

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

// storeMutex preserves exclusive access while allowing abandoned requests to
// leave the wait queue, even if the current holder is blocked on a ledger call.
// The zero value is usable. No helper goroutine is needed to wait for a lock.
type storeMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(1) })
	if err := m.permits.Acquire(ctx, 1); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		m.permits.Release(1)
		return err
	}
	return nil
}

func (m *storeMutex) Lock()   { _ = m.LockContext(context.Background()) }
func (m *storeMutex) Unlock() { m.permits.Release(1) }
