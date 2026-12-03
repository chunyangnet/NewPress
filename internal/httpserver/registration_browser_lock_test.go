package httpserver

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func registrationBrowserAdmissions(t *testing.T, b *registrationBrowsers, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		total := b.total
		b.mu.Unlock()
		if total == want {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("browser admission count did not reach", want)
}

func TestRegistrationBrowserLockCancellationKeepsCurrentOwner(t *testing.T) {
	var b registrationBrowsers
	unlock, err := b.acquire(t.Context(), "first-browser")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		release, err := b.acquire(ctx, "first-browser")
		if err == nil {
			release()
		}
		done <- err
	}()
	registrationBrowserAdmissions(t, &b, 2)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled browser waiter stayed queued")
	}
	registrationBrowserAdmissions(t, &b, 1)
	live, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	other, err := b.acquire(live, "second-browser")
	if err != nil {
		t.Fatal("unrelated browser was blocked", err)
	}
	other()
	// A later waiter must still share the original owner's mutex after a
	// canceled predecessor released its reference.
	ctx, stopWait := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stopWait()
	if release, err := b.acquire(ctx, "first-browser"); err == nil {
		release()
		t.Fatal("cancellation deleted a lock that still had an owner")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	unlock()
	unlock() // Cleanup must be idempotent for early-release + deferred paths.
	if b.total != 0 || len(b.entries) != 0 {
		t.Fatal("browser entries leaked after cancellation", b.total, len(b.entries))
	}
}

func TestRegistrationBrowserLockAdmissionBound(t *testing.T) {
	var b registrationBrowsers
	releases := make([]func(), 0, maxRegistrationOperations)
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for i := range maxRegistrationOperations {
		release, err := b.acquire(t.Context(), fmt.Sprintf("browser-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	for _, key := range []string{"new-browser", "browser-0"} {
		if release, err := b.acquire(t.Context(), key); !errors.Is(err, errRegistrationBusy) {
			if release != nil {
				release()
			}
			t.Fatal("capacity bound failed", key, err)
		}
	}
	releases[0]()
	retry, err := b.acquire(t.Context(), "new-browser")
	if err != nil {
		t.Fatal("capacity was not returned", err)
	}
	retry()
	for _, release := range releases {
		release()
	}
	if len(b.entries) != 0 || b.total != 0 {
		t.Fatal("completed browser entries retained", len(b.entries), b.total)
	}
}

func TestRegistrationBrowserLockConcurrentLifetimes(t *testing.T) {
	var b registrationBrowsers
	var inside [4]atomic.Int32
	var violations atomic.Int32
	var done sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for worker := range 32 {
		done.Go(func() {
			key := fmt.Sprintf("browser-%d", worker%4)
			for range 64 {
				release, err := b.acquire(ctx, key)
				if err != nil {
					t.Error(err)
					return
				}
				if inside[worker%4].Add(1) != 1 {
					violations.Add(1)
				}
				runtime.Gosched()
				inside[worker%4].Add(-1)
				release()
			}
		})
	}
	done.Wait()
	if violations.Load() != 0 || b.total != 0 || len(b.entries) != 0 {
		t.Fatal("browser lifetime lost exclusion or leaked references", violations.Load(), b.total, len(b.entries))
	}
}
