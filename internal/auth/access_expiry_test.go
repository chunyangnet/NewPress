package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func accessExpiryFixture(t testing.TB, hash, kind string) *registrationFileFixture {
	t.Helper()
	f := newRegistrationFileFixture(t, hash, 4, "audited", "create")
	email := f.input.Email
	if kind == AccessRecover {
		email = f.target.Email
	}
	_, token, err := NewAccessToken(kind, email, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if kind == AccessRecover {
		token.UserID, token.UserVersion = f.target.ID, f.target.Version
	}
	if err = f.s.IssueAccess(t.Context(), token, "expiry-fixture"); err != nil {
		t.Fatal(err)
	}
	f.token = token
	return f
}

func TestFileAccessExpiryAfterWaits(t *testing.T) {
	hash, err := HashPassword("Access expiry storage fixture 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{AccessRegister, AccessInvite, AccessRecover} {
		for _, boundary := range []string{"lookup-user", "redeem-user", "redeem-audit", "redeem-authorization"} {
			for _, outcome := range []string{"expired", "valid"} {
				t.Run(kind+"/"+boundary+"/"+outcome, func(t *testing.T) {
					f := accessExpiryFixture(t, hash, kind)
					before := registrationFileState(t, f.s)
					disk := authReadBytes(t, f.userPath)
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					// The public store API accepts a time observation. Keep the
					// token valid at entry and let only real waiting age it.
					remaining := 80 * time.Millisecond
					if outcome == "valid" {
						remaining = time.Minute
					}
					observed := f.token.ExpiresAt.Add(-remaining)
					var release func()
					var blockerDone chan error
					if boundary == "redeem-audit" {
						entered, unblock := make(chan struct{}), make(chan struct{})
						blockerDone = make(chan error, 1)
						path := filepath.Join(filepath.Dir(f.userPath), "blocker.json")
						go func() {
							_, err := f.s.audit.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "menu", ObjectID: "expiry-fixture", Actor: "test"}, []byte("{}"), path, func() error {
								close(entered)
								<-unblock
								return os.WriteFile(path, []byte("{}"), 0o600)
							})
							blockerDone <- err
						}()
						select {
						case <-entered:
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
						release = func() { close(unblock) }
					} else if boundary != "redeem-authorization" {
						f.s.mu.Lock()
						release = f.s.mu.Unlock
					}
					held := release != nil
					defer func() {
						if held {
							release()
						}
					}()
					checks := 0
					if boundary == "redeem-authorization" {
						ctx = WithWriteAuthorization(ctx, func(bound context.Context) error {
							checks++
							if _, err := f.s.GetUser(bound, 2); err != nil {
								return err
							}
							if !bytes.Equal(before, registrationFileState(t, f.s)) {
								t.Error("expiry check saw published candidate")
							}
							if checks == 1 {
								time.Sleep(120 * time.Millisecond)
							}
							return nil
						})
					}
					started, done := make(chan string, 1), make(chan error, 1)
					go func() {
						buf := make([]byte, 80)
						n := runtime.Stack(buf, false)
						started <- strings.Fields(string(buf[:n]))[1]
						if boundary == "lookup-user" {
							_, err := f.s.LookupAccess(ctx, f.token.Hash, kind, observed)
							done <- err
							return
						}
						_, err := f.s.RedeemAccess(ctx, f.token.Hash, kind, f.input, hash, observed)
						done <- err
					}()
					id := <-started
					if held {
						if boundary == "redeem-audit" {
							waitReferralBoundary(t, id, "(*Ledger).ApplyFileCheckedContext")
						} else {
							waitAuthStoreLock(t, id)
						}
						time.Sleep(120 * time.Millisecond)
						release()
						held = false
					}
					if blockerDone != nil {
						if err := <-blockerDone; err != nil {
							t.Fatal(err)
						}
					}
					select {
					case err = <-done:
					case <-ctx.Done():
						t.Fatal("access worker did not finish", ctx.Err())
					}
					if outcome == "expired" {
						if !errors.Is(err, ErrAccessInvalid) {
							t.Errorf("expired waiter returned %v", err)
						}
						if !bytes.Equal(before, registrationFileState(t, f.s)) || !bytes.Equal(disk, authReadBytes(t, f.userPath)) {
							t.Error("expired waiter committed identity, password, token or counters")
						}
					} else if err != nil {
						t.Fatal("still-valid link rejected after wait", err)
					}
					if boundary == "redeem-authorization" && checks == 0 {
						t.Error("original authorization was lost")
					}
					if outcome == "valid" && boundary != "lookup-user" && f.s.accessTokens[f.token.Hash].ConsumedAt == nil {
						t.Error("valid redemption did not consume token")
					}
					if err := f.s.audit.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
						t.Fatal("expiry rejection broke audit continuity", err)
					}
				})
			}
		}
	}
}
