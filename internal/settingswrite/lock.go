package settingswrite

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const readerPermits = 1 << 30

// RWMutex lets a cancelled settings writer leave without waiting for the lock
// holder. Its zero value is usable; it must not be copied after first use.
type RWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *RWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(readerPermits) })
	if !m.permits.TryAcquire(weight) {
		if err := m.permits.Acquire(ctx, weight); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		m.permits.Release(weight)
		return err
	}
	return nil
}

func (m *RWMutex) LockContext(ctx context.Context) error  { return m.acquire(ctx, readerPermits) }
func (m *RWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *RWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *RWMutex) Unlock()                                { m.permits.Release(readerPermits) }
func (m *RWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *RWMutex) RUnlock()                               { m.permits.Release(1) }

func (m *RWMutex) TryRLock() bool {
	m.once.Do(func() { m.permits = semaphore.NewWeighted(readerPermits) })
	return m.permits.TryAcquire(1)
}
