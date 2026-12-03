package audit

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

// protocolMutex serializes complete prepare/write/commit sequences while
// allowing cancelled callers to leave the wait queue. Once acquired, a writer
// retains the permit until the protocol has finished. Its zero value is ready
// to use and must not be copied after first use.
type protocolMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *protocolMutex) TryLock() bool {
	m.once.Do(func() { m.permits = semaphore.NewWeighted(1) })
	return m.permits.TryAcquire(1)
}

func (m *protocolMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.TryLock() {
		if err := m.permits.Acquire(ctx, 1); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		m.Unlock()
		return err
	}
	return nil
}

func (m *protocolMutex) Lock()   { _ = m.LockContext(context.Background()) }
func (m *protocolMutex) Unlock() { m.permits.Release(1) }
