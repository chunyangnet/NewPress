package comment

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const commentReaderPermits = 1 << 30

// storeRWMutex lets cancelled requests leave the wait queue while another
// request retains the lock. Readers take one permit; writers take all of them.
// Weighted preserves waiting-writer priority, including on its fast path.
// The zero value is usable and must not be copied after first use.
type storeRWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeRWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(commentReaderPermits) })
	// Avoid allocating a fresh request's Done channel unless it must wait.
	// TryAcquire also checks the queue, so readers cannot bypass a writer.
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
	return m.acquire(ctx, commentReaderPermits)
}

func (m *storeRWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *storeRWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *storeRWMutex) Unlock()                                { m.permits.Release(commentReaderPermits) }
func (m *storeRWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *storeRWMutex) RUnlock()                               { m.permits.Release(1) }
