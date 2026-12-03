package auth

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const authReaderPermits = 1 << 30

// storeRWMutex lets abandoned requests leave the store lock queue without a
// helper goroutine or polling. Readers take one permit; writers take all of
// them. The ordered queue prevents later readers from starving a writer.
// The zero value is ready to use and must not be copied after first use.
type storeRWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeRWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(authReaderPermits) })
	// TryAcquire respects queued waiters and avoids allocating a request's
	// Done channel when there is no contention.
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
	return m.acquire(ctx, authReaderPermits)
}

func (m *storeRWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *storeRWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *storeRWMutex) Unlock()                                { m.permits.Release(authReaderPermits) }
func (m *storeRWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *storeRWMutex) RUnlock()                               { m.permits.Release(1) }
