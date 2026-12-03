package mediausage

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const mediaUsageReaderPermits = 1 << 30

// storeRWMutex allows a cancelled waiter to leave while the holder retains its
// lock. Readers take one permit and writers take all permits. The zero value is
// usable and must not be copied after first use.
type storeRWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeRWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(mediaUsageReaderPermits) })
	// TryAcquire also respects queued writers without allocating a Done channel
	// for an uncontended request.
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

func (m *storeRWMutex) LockContext(ctx context.Context) error {
	return m.acquire(ctx, mediaUsageReaderPermits)
}
func (m *storeRWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *storeRWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *storeRWMutex) Unlock()                                { m.permits.Release(mediaUsageReaderPermits) }
func (m *storeRWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *storeRWMutex) RUnlock()                               { m.permits.Release(1) }
