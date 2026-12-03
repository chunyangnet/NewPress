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

func TestFileInvitationAuthorizationAfterWaits(t *testing.T) {
	const password = "Invitation file authority password 2026"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, boundary := range []string{"user", "audit"} {
		for _, operation := range []string{"issue", "revoke", "revoke-closed"} {
			if boundary == "audit" && operation == "revoke-closed" {
				continue
			}
			for _, outcome := range []string{"revoked", "allowed"} {
				t.Run(boundary+"/"+operation+"/"+outcome, func(t *testing.T) {
					f := newReferralAuditFixture(t, hash, "generate")
					now := time.Now().UTC().Truncate(time.Second)
					_, invitation, err := NewAccessToken(AccessInvite, "waiting-invitee@example.test", now)
					if err != nil {
						t.Fatal(err)
					}
					if operation != "issue" {
						if err := f.store.IssueAccess(t.Context(), invitation, "fixture"); err != nil {
							t.Fatal(err)
						}
						if operation == "revoke-closed" {
							if err := f.store.RevokeInvitation(t.Context(), invitation.Hash, "fixture", now); err != nil {
								t.Fatal(err)
							}
						}
					}
					m, err := NewWithContext(t.Context(), Config{Users: f.store, Sessions: NewMemorySessionStore()})
					if err != nil {
						t.Fatal(err)
					}
					token, _, err := m.AuthenticateContext(t.Context(), "invitation-lock", f.user.Username, password)
					if err != nil {
						t.Fatal(err)
					}
					before, disk := registrationFileState(t, f.store), authReadBytes(t, f.userPath)
					journal := authReadBytes(t, f.auditPath)
					ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
					defer cancel()
					ctx = WithWriteAuthorization(ctx, func(bound context.Context) error {
						if !bytes.Equal(before, registrationFileState(t, f.store)) {
							t.Error("authorization saw a published candidate")
						}
						_, err := m.ResolveSession(bound, token)
						return err
					})
					var release func()
					var blockerDone chan error
					if boundary == "user" {
						f.store.mu.Lock()
						release = f.store.mu.Unlock
					} else {
						entered, unblock := make(chan struct{}), make(chan struct{})
						blockerDone = make(chan error, 1)
						path := filepath.Join(filepath.Dir(f.userPath), "blocker.json")
						go func() {
							_, err := f.store.audit.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "menu", ObjectID: "invitation-fixture", Actor: "test"}, []byte("{}"), path, func() error {
								close(entered)
								<-unblock
								return os.WriteFile(path, []byte("{}"), 0600)
							})
							blockerDone <- err
						}()
						select {
						case <-entered:
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
						release = func() { close(unblock) }
					}
					held := true
					defer func() {
						if held {
							release()
						}
					}()
					started, done := make(chan string, 1), make(chan error, 1)
					go func() {
						buf := make([]byte, 80)
						n := runtime.Stack(buf, false)
						started <- strings.Fields(string(buf[:n]))[1]
						if operation == "issue" {
							done <- f.store.IssueAccess(ctx, invitation, "authority")
						} else {
							done <- f.store.RevokeInvitation(ctx, invitation.Hash, "authority", now)
						}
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
					release()
					held = false
					if blockerDone != nil {
						if err := <-blockerDone; err != nil {
							t.Fatal(err)
						}
					}
					select {
					case err = <-done:
					case <-ctx.Done():
						t.Fatal("locked user authorization deadlocked", ctx.Err())
					}
					if outcome == "revoked" {
						if !errors.Is(err, ErrSessionNotFound) {
							t.Errorf("revoked waiter returned %v", err)
						}
						if !bytes.Equal(before, registrationFileState(t, f.store)) || !bytes.Equal(disk, authReadBytes(t, f.userPath)) {
							t.Error("revoked waiter published invitation state")
						}
						afterJournal := authReadBytes(t, f.auditPath)
						for _, action := range []string{"user.access_issued", "user.invitation_revoked"} {
							if bytes.Count(journal, []byte(action)) != bytes.Count(afterJournal, []byte(action)) {
								t.Error("rejected request appended invitation audit action", action)
							}
						}
					} else if err != nil {
						t.Fatal("authorized waiter rejected", err)
					}
					current, err := f.store.ListInvitations(t.Context(), now)
					if err != nil {
						t.Fatal(err)
					}
					reopened, err := NewFileUserStore(f.userPath)
					if err != nil {
						t.Fatal(err)
					}
					persisted, err := reopened.ListInvitations(t.Context(), now)
					if err != nil || !reflect.DeepEqual(current, persisted) {
						t.Fatal("persisted invitations disagree", err)
					}
					if outcome == "allowed" && (len(current) != 1 || operation == "issue" && current[0].ConsumedAt != nil || operation != "issue" && current[0].ConsumedAt == nil) {
						t.Error("authorized operation had no durable effect")
					}
					if err := f.store.audit.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
						t.Fatal("audit continuity broken", err)
					}
				})
			}
		}
	}
}
