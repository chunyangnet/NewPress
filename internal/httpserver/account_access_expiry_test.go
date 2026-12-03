package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type accessExpiryUsers struct {
	*registrationConcurrentUsers
	deadline time.Time
	entered  atomic.Bool
}

func (s *accessExpiryUsers) RedeemAccess(ctx context.Context, hash, kind string, input auth.UserInput, password string, now time.Time) (auth.User, error) {
	ctx = auth.WithWriteAuthorization(ctx, func(bound context.Context) error {
		s.entered.Store(true)
		// Wait only inside the real store's final authorization boundary.
		// The HTTP service uses its normal wall clock and password hasher.
		timer := time.NewTimer(max(time.Until(s.deadline)+20*time.Millisecond, 0))
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-bound.Done():
			return bound.Err()
		}
	})
	return s.registrationConcurrentUsers.RedeemAccess(ctx, hash, kind, input, password, now)
}

func TestAccountRecoveryExpiryAfterCommitWait(t *testing.T) {
	s, h, _, base, _, _ := registrationConcurrentFixture(t)
	store := &accessExpiryUsers{registrationConcurrentUsers: base}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Sessions: auth.NewMemorySessionStore()})
	if err != nil {
		t.Fatal(err)
	}
	s.auth = m
	u, err := base.FindUserByLogin(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	old, err := m.LoginVerifiedUser(t.Context(), u.ID, auth.SessionMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	u, err = base.GetUser(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, record, err := auth.NewAccessToken(auth.AccessRecover, u.Email, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	record.UserID, record.UserVersion = u.ID, u.Version
	record.ExpiresAt = time.Now().Add(5 * time.Second)
	store.deadline = record.ExpiresAt
	if err = base.IssueAccess(t.Context(), record, "test"); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"kind":"recover","token":%q,"password":"Must not commit after expiry 2026"}`, raw)
	response := serveContentAPI(h, &http.Cookie{Name: auth.CookieName, Value: old}, http.MethodPost, "https://example.test/api/v1/social/access/complete", body, registrationHeaders)
	if !store.entered.Load() {
		t.Fatal("fixture did not reach the commit boundary before expiry")
	}
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "auth.link_invalid") {
		t.Error("expired recovery not reported as an invalid link", response.Code, response.Body.String())
	}
	current, err := base.GetUser(t.Context(), u.ID)
	if err != nil || !reflect.DeepEqual(current, u) {
		t.Error("expired recovery changed account or password", err)
	}
	// Read with the recorded creation time only to inspect consumption state.
	// The actual HTTP request above used the production clock throughout.
	remaining, err := base.LookupAccess(t.Context(), record.Hash, record.Kind, record.CreatedAt)
	if err != nil || remaining.ConsumedAt != nil {
		t.Error("rejected recovery consumed its token", err)
	}
	if _, err := m.ResolveSession(t.Context(), old); err != nil {
		t.Error("rejected recovery invalidated original session", err)
	}
	if strings.Contains(response.Body.String(), raw) || strings.Contains(response.Body.String(), u.Email) {
		t.Error("invalid link response disclosed credentials")
	}
}
