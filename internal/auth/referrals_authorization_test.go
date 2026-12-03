package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func waitReferralBoundary(t *testing.T, id, boundary string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" ") && strings.Contains(stack, boundary) && strings.Contains(stack, "[select]") {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("referral worker did not reach its expected lock boundary", boundary)
}

func TestFileReferralAuthorizationAfterLockWaits(t *testing.T) {
	const password = "Referral lock authority password 2026"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, boundary := range []string{"user", "audit"} {
		for _, operation := range []string{"generate", "disable", "enable"} {
			for _, outcome := range []string{"revoked", "allowed"} {
				t.Run(boundary+"/"+operation+"/"+outcome, func(t *testing.T) {
					f := newReferralAuditFixture(t, hash, operation)
					m, err := NewWithContext(t.Context(), Config{Users: f.store, Sessions: NewMemorySessionStore()})
					if err != nil {
						t.Fatal(err)
					}
					token, _, err := m.AuthenticateContext(t.Context(), "lock", f.user.Username, password)
					if err != nil {
						t.Fatal(err)
					}
					before := authReadBytes(t, f.userPath)
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					checks := 0
					ctx = WithWriteAuthorization(ctx, func(ctx context.Context) error {
						checks++
						_, err := m.ResolveSession(ctx, token)
						return err
					})
					var unlock func()
					var blockerDone chan error
					if boundary == "user" {
						f.store.mu.Lock()
						unlock = f.store.mu.Unlock
					} else {
						entered, release := make(chan struct{}), make(chan struct{})
						blockerDone = make(chan error, 1)
						path := filepath.Join(filepath.Dir(f.userPath), "blocker.json")
						go func() {
							_, err := f.store.audit.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "menu", ObjectID: "1", Actor: "test"}, []byte("{}"), path, func() error {
								close(entered)
								<-release
								return os.WriteFile(path, []byte("{}"), 0600)
							})
							blockerDone <- err
						}()
						select {
						case <-entered:
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
						unlock = func() { close(release) }
					}
					held := true
					defer func() {
						if held {
							unlock()
						}
					}()
					started, done := make(chan string, 1), make(chan error, 1)
					go func() {
						buf := make([]byte, 80)
						n := runtime.Stack(buf, false)
						started <- strings.Fields(string(buf[:n]))[1]
						done <- f.mutate(ctx, operation)
					}()
					id := <-started
					if boundary == "user" {
						waitAuthStoreLock(t, id)
					} else {
						waitReferralBoundary(t, id, "(*Ledger).ApplyFileCheckedContext")
					}
					if outcome == "revoked" {
						if err := m.RevokeSessionContext(t.Context(), token); err != nil {
							t.Fatal(err)
						}
					}
					unlock()
					held = false
					if blockerDone != nil {
						if err := <-blockerDone; err != nil {
							t.Fatal(err)
						}
					}
					var result error
					select {
					case result = <-done:
					case <-ctx.Done():
						t.Fatal("authorization deadlocked after lock release", ctx.Err())
					}
					if outcome == "allowed" {
						if result != nil || bytes.Equal(before, authReadBytes(t, f.userPath)) {
							t.Fatal("authorized referral write failed", result)
						}
					} else {
						if !errors.Is(result, ErrSessionNotFound) {
							t.Errorf("revoked lock waiter returned %v", result)
						}
						if !bytes.Equal(before, authReadBytes(t, f.userPath)) {
							t.Error("revoked lock waiter persisted a referral change")
						}
					}
					if checks == 0 {
						t.Error("storage never checked its bound session")
					}
					if err := f.store.Ready(t.Context()); err != nil {
						t.Error("authority rejection faulted users", err)
					}
					if err := f.store.audit.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
						t.Error("authority gate broke audit consistency", err)
					}
				})
			}
		}
	}
}

func TestFileReferralAuthorizationRejectsPreparedCandidate(t *testing.T) {
	hash, err := HashPassword("Referral commit authority password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, disk := range []bool{false, true} {
		for _, operation := range []string{"generate", "disable", "enable"} {
			name := "memory/" + operation
			if disk {
				name = "disk/" + operation
			}
			t.Run(name, func(t *testing.T) {
				f := newReferralAuditFixture(t, hash, operation)
				if !disk {
					f.store.path = ""
				}
				before, journal := authReadBytes(t, f.userPath), authReadBytes(t, f.auditPath)
				original, err := f.store.GetUser(t.Context(), f.user.ID)
				if err != nil {
					t.Fatal(err)
				}
				checks := 0
				ctx := WithWriteAuthorization(t.Context(), func(ctx context.Context) error {
					checks++
					if checks > 1 {
						return ErrSessionForbidden
					}
					_, err := f.store.GetUser(ctx, f.user.ID)
					return err
				})
				if err := f.mutate(ctx, operation); !errors.Is(err, ErrSessionForbidden) {
					t.Error("prepared candidate ignored revoked authority", err)
				}
				current, err := f.store.GetUser(t.Context(), f.user.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, authReadBytes(t, f.userPath)) || !bytes.Equal(journal, authReadBytes(t, f.auditPath)) || !reflect.DeepEqual(original, current) {
					t.Error("rejected candidate changed user or audit state")
				}
			})
		}
	}
}

func TestFileReferralAuthorizationLockedReadIsStoreSpecific(t *testing.T) {
	hash, err := HashPassword("Referral isolated store password 2026")
	if err != nil {
		t.Fatal(err)
	}
	first := newReferralAuditFixture(t, hash, "disable")
	second := newReferralAuditFixture(t, hash, "disable")
	second.store.mu.Lock()
	defer second.store.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reachedSecond := make(chan struct{})
	ctx = WithWriteAuthorization(ctx, func(bound context.Context) error {
		if _, err := first.store.GetUser(bound, first.user.ID); err != nil {
			return err
		}
		close(reachedSecond)
		_, err := second.store.GetUser(bound, second.user.ID)
		return err
	})
	before := authReadBytes(t, first.userPath)
	started, done := make(chan string, 1), make(chan error, 1)
	go func() {
		buf := make([]byte, 80)
		n := runtime.Stack(buf, false)
		started <- strings.Fields(string(buf[:n]))[1]
		done <- first.mutate(ctx, "disable")
	}()
	id := <-started
	select {
	case <-reachedSecond:
	case <-time.After(3 * time.Second):
		t.Fatal("authorization deadlocked reading its own locked store")
	}
	waitReferralBoundary(t, id, "(*FileUserStore).GetUser")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("another store's lock was bypassed", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cross-store authorization read did not cancel")
	}
	if !bytes.Equal(before, authReadBytes(t, first.userPath)) {
		t.Fatal("canceled authorization changed the first store")
	}
}
