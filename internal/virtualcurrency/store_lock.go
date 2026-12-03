package virtualcurrency

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const currencyReaderPermits = 1 << 30

// storeRWMutex allows abandoned requests to leave the lock queue without a
// helper goroutine or polling. Readers take one permit; writers take all of
// them, retaining parallel reads and exclusive publication of ledger state.
// Weighted's ordered queue prevents readers from starving a waiting writer.
// The zero value is ready to use and must not be copied after first use.
type storeRWMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *storeRWMutex) acquire(ctx context.Context, weight int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(currencyReaderPermits) })
	// TryAcquire respects queued waiters, so this does not let readers pass
	// a waiting writer. Avoid asking a fresh request context for Done until
	// waiting is necessary: Done may lazily allocate a channel.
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
	return m.acquire(ctx, currencyReaderPermits)
}

func (m *storeRWMutex) RLockContext(ctx context.Context) error { return m.acquire(ctx, 1) }
func (m *storeRWMutex) Lock()                                  { _ = m.LockContext(context.Background()) }
func (m *storeRWMutex) Unlock()                                { m.permits.Release(currencyReaderPermits) }
func (m *storeRWMutex) RLock()                                 { _ = m.RLockContext(context.Background()) }
func (m *storeRWMutex) RUnlock()                               { m.permits.Release(1) }
