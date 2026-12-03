package content

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const contentReaderPermits = 1 << 30

// storeRWMutex follows the auth and linkpage stores' cancellation-aware lock.
// Readers share permits; writers acquire all of them. Queued writers prevent
// later readers from starving them. The zero value is usable and must not be
// copied after first use.
type storeRWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeRWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(contentReaderPermits) })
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
	return m.acquire(ctx, contentReaderPermits)
}

func (m *storeRWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *storeRWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *storeRWMutex) Unlock()                                { m.permits.Release(contentReaderPermits) }
func (m *storeRWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *storeRWMutex) RUnlock()                               { m.permits.Release(1) }
