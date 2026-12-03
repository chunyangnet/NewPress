package verification

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

// The zero value is usable. Challenge admission can leave a contended service
// lock when its request ends; legacy proof operations keep their Lock contract.
type serviceLock struct {
	once sync.Once
	gate *semaphore.Weighted
}

func (m *serviceLock) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.gate = semaphore.NewWeighted(1) })
	if !m.gate.TryAcquire(1) {
		if err := m.gate.Acquire(ctx, 1); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		m.gate.Release(1)
		return err
	}
	return nil
}

func (m *serviceLock) Lock()   { _ = m.LockContext(context.Background()) }
func (m *serviceLock) Unlock() { m.gate.Release(1) }
