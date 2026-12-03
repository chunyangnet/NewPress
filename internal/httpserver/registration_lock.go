package httpserver

import (
	"context"
	"net/http"
	"sync"

	"golang.org/x/sync/semaphore"
)

// registrationMutex supports cancellable exclusive ownership for shared proof
// map access and per-browser account admission. Its zero value is ready to use;
// like sync.Mutex, it must not be copied after first use.
type registrationMutex struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (m *registrationMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.permits = semaphore.NewWeighted(1) })
	if !m.permits.TryAcquire(1) {
		if err := m.permits.Acquire(ctx, 1); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		m.permits.Release(1)
		return err
	}
	return nil
}

// Lock remains available for publishing a completed delivery or invalidating
// pending OAuth state after configuration has already committed.
func (m *registrationMutex) Lock()   { _ = m.LockContext(context.Background()) }
func (m *registrationMutex) Unlock() { m.permits.Release(1) }

func (s *Server) lockRegistration(w http.ResponseWriter, r *http.Request) bool {
	if err := s.registration.mu.LockContext(r.Context()); err != nil {
		s.accessError(w, r, err)
		return false
	}
	return true
}
