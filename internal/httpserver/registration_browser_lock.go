package httpserver

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

var errRegistrationBusy = errors.New("registration operation capacity exhausted")

const maxRegistrationOperations = 1000

type registrationBrowserEntry struct {
	mu   registrationMutex
	refs int
}

// Only account operations sharing a browser can consume the same contact or
// pending OAuth proof. Keep those operations ordered without serializing other
// browsers' password and storage work. Entries include waiters in their lifetime
// and disappear when the last holder/waiter leaves; total admissions are bounded.
type registrationBrowsers struct {
	mu      sync.Mutex
	entries map[string]*registrationBrowserEntry
	total   int
}

func (b *registrationBrowsers) acquire(ctx context.Context, browser string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.total >= maxRegistrationOperations {
		b.mu.Unlock()
		return nil, errRegistrationBusy
	}
	if b.entries == nil {
		b.entries = make(map[string]*registrationBrowserEntry)
	}
	entry := b.entries[browser]
	if entry == nil {
		entry = &registrationBrowserEntry{}
		b.entries[browser] = entry
	}
	entry.refs++
	b.total++
	b.mu.Unlock()
	forget := func() {
		b.mu.Lock()
		entry.refs--
		b.total--
		if entry.refs == 0 {
			delete(b.entries, browser)
		}
		b.mu.Unlock()
	}
	if err := entry.mu.LockContext(ctx); err != nil {
		forget()
		return nil, err
	}
	return sync.OnceFunc(func() { entry.mu.Unlock(); forget() }), nil
}

func (s *Server) lockRegistrationBrowser(w http.ResponseWriter, r *http.Request, browser string) (func(), bool) {
	unlock, err := s.registration.browsers.acquire(r.Context(), browser)
	if errors.Is(err, errRegistrationBusy) {
		w.Header().Set("Retry-After", "1")
		s.writeAPIError(w, r, http.StatusTooManyRequests, "auth.busy", "账号操作较多，请稍后重试", nil)
		return nil, false
	}
	if err != nil {
		s.accessError(w, r, err)
		return nil, false
	}
	return unlock, true
}
