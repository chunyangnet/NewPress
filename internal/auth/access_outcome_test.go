package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type accessCleanupFailureSessions struct {
	SessionStore
	failDelete       bool
	failSingleDelete bool
	deleteCalls      int
}

func (s *accessCleanupFailureSessions) Delete(ctx context.Context, id string) error {
	if s.failSingleDelete {
		return errors.New("synthetic individual cleanup unavailable")
	}
	return s.SessionStore.Delete(ctx, id)
}

func (s *accessCleanupFailureSessions) DeleteUser(ctx context.Context, id int64, username, except string, now time.Time, idle time.Duration) (int, error) {
	s.deleteCalls++
	if s.failDelete {
		return 0, errors.New("synthetic session cleanup failure")
	}
	return s.SessionStore.DeleteUser(ctx, id, username, except, now, idle)
}

func TestAccessNewRegistrationDoesNotRevokeFreshSessions(t *testing.T) {
	for _, kind := range []string{AccessRegister, AccessInvite} {
		t.Run(kind, func(t *testing.T) {
			store, err := NewFileUserStore(filepath.Join(t.TempDir(), "users.json"))
			if err != nil {
				t.Fatal(err)
			}
			sessions := &accessCleanupFailureSessions{SessionStore: NewMemorySessionStore(), failDelete: true}
			m, err := NewWithContext(t.Context(), Config{Users: store, Sessions: sessions})
			if err != nil {
				t.Fatal(err)
			}
			raw, _, err := m.IssueAccess(t.Context(), kind, kind+"@example.test", "test")
			if err != nil {
				t.Fatal(err)
			}
			u, err := m.CompleteAccess(t.Context(), raw, kind, UserInput{Username: "created-" + kind}, "Fresh registration outcome password 2026")
			if err != nil || u.ID == 0 {
				t.Errorf("durable registration reported cleanup failure: user=%d err=%v", u.ID, err)
			}
			if sessions.deleteCalls != 0 {
				t.Error("registration deleted sessions for a fresh account", sessions.deleteCalls)
			}
			if !m.Configured() {
				t.Error("committed first account was not published as configured")
			}
			if _, err := m.RegistrationLink(t.Context(), raw, kind); !errors.Is(err, ErrAccessInvalid) {
				t.Fatal("committed credential not consumed", err)
			}
			if u.ID > 0 {
				if _, err := m.LoginVerifiedUser(t.Context(), u.ID, SessionMetadata{}); err != nil {
					t.Fatal("new account cannot establish a session", err)
				}
			}
		})
	}
}

// Password hash rotation invalidates old sessions even if bulk deletion fails.
// Service callers retain the cleanup error together with the durable user result.
func TestAccessRecoveryOutcomeRetainsInvalidationOnCleanupFailure(t *testing.T) {
	store, err := NewFileUserStore(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashPassword("Original recovery outcome password 2026")
	if err != nil {
		t.Fatal(err)
	}
	sessions := &accessCleanupFailureSessions{SessionStore: NewMemorySessionStore()}
	m, err := NewWithContext(t.Context(), Config{Users: store, Sessions: sessions, Username: "owner", PasswordHash: hash, BootstrapEmail: "owner@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewWithContext(t.Context(), Config{Users: store, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	oldToken, _, err := other.AuthenticateContext(t.Context(), "old-client", "owner", "Original recovery outcome password 2026")
	if err != nil {
		t.Fatal(err)
	}
	raw, record, err := m.IssueAccess(t.Context(), AccessRecover, "owner@example.test", "test")
	if err != nil {
		t.Fatal(err)
	}
	sessions.failDelete = true
	u, err := m.CompleteAccess(t.Context(), raw, AccessRecover, UserInput{}, "Changed recovery outcome password 2026")
	if u.ID == 0 || !errors.Is(err, ErrSessionUnavailable) || sessions.deleteCalls != 1 {
		t.Fatal("lost durable result or cleanup error", u.ID, err, sessions.deleteCalls)
	}
	if _, err := sessions.Get(t.Context(), sessionDigest(oldToken)); err != nil {
		t.Fatal("fixture must retain old session record", err)
	}
	sessions.failSingleDelete = true
	if principal, err := other.ResolveSession(t.Context(), oldToken); principal.UserID != 0 || !errors.Is(err, ErrSessionUnavailable) {
		t.Fatal("physical cleanup outage authorized stale credential", principal.UserID, err)
	}
	sessions.failSingleDelete = false
	if _, err := other.ResolveSession(t.Context(), oldToken); !errors.Is(err, ErrSessionNotFound) {
		t.Fatal("old credential remained authorized", err)
	}
	if _, err := store.LookupAccess(t.Context(), record.Hash, record.Kind, time.Now()); !errors.Is(err, ErrAccessInvalid) {
		t.Fatal("recovery token replayable", err)
	}
	if _, _, err := m.AuthenticateContext(t.Context(), "new-client", "owner", "Changed recovery outcome password 2026"); err != nil {
		t.Fatal("new password was not committed", err)
	}
}
