package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type registrationOutcomeSessions struct {
	auth.SessionStore
	failDelete  bool
	deleteCalls int
}

func (store *registrationOutcomeSessions) DeleteUser(ctx context.Context, id int64, username, except string, now time.Time, idle time.Duration) (int, error) {
	store.deleteCalls++
	if store.failDelete {
		return 0, errors.New("synthetic private session cleanup failure")
	}
	return store.SessionStore.DeleteUser(ctx, id, username, except, now, idle)
}

type registrationOutcomeUsers struct {
	*registrationConcurrentUsers
	afterCommit func()
}

func (store *registrationOutcomeUsers) RedeemAccess(ctx context.Context, hash, kind string, input auth.UserInput, password string, now time.Time) (auth.User, error) {
	u, err := store.registrationConcurrentUsers.RedeemAccess(ctx, hash, kind, input, password, now)
	if err == nil && store.afterCommit != nil {
		store.afterCommit()
	}
	return u, err
}

func TestRegistrationOutcomeCommittedLinkConsumesProof(t *testing.T) {
	for _, failure := range []string{"cleanup-unavailable", "canceled-after-commit"} {
		t.Run(failure, func(t *testing.T) {
			s, h, _, base, browser, _ := registrationConcurrentFixture(t)
			base.pausedUser = ""
			store := &registrationOutcomeUsers{registrationConcurrentUsers: base}
			sessions := &registrationOutcomeSessions{SessionStore: auth.NewMemorySessionStore(), failDelete: true}
			m, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Sessions: sessions})
			if err != nil {
				t.Fatal(err)
			}
			s.auth = m
			p := registrationWaitPolicy()
			p.Fields.Phone, p.PhoneVerification = "required", true
			setEnhancedRegistration(t, s, "open", p)
			raw, _, err := m.IssueAccess(t.Context(), auth.AccessInvite, "link-outcome@example.test", "test")
			if err != nil {
				t.Fatal(err)
			}
			input := registrationConcurrentInput(t, "link-outcome")
			input.Kind, input.Token = auth.AccessInvite, raw
			input.Phone, input.PhoneCode = "+14155552671", "123456"
			input.PhoneChallenge, err = auth.RandomCredential()
			if err != nil {
				t.Fatal(err)
			}
			key := secretDigest(input.PhoneChallenge)
			s.registration.mu.Lock()
			s.registration.prepare()
			s.registration.codes[key] = &contactCode{Browser: secretDigest(browser.Value), Channel: "phone", Target: input.Phone, Purpose: "register", Digest: secretDigest(input.PhoneChallenge + ":" + input.PhoneCode), Ready: true, Sent: time.Now(), Expires: time.Now().Add(time.Minute)}
			s.registration.mu.Unlock()
			r := registrationWaitRequest(t, browser, "/api/v1/social/access/register", registrationBody(t, input))
			if failure == "canceled-after-commit" {
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				r = r.WithContext(ctx)
				store.afterCommit = cancel
			}
			result := registrationWaitResponse(t, startRegistrationWaitRequest(t, h, r))
			if failure == "cleanup-unavailable" && (result.aborted || result.response.Code != http.StatusOK) {
				t.Error("committed signup failed because of irrelevant cleanup", result.response.Code, result.response.Body.String())
			}
			if failure == "canceled-after-commit" && !result.aborted && result.response.Code < 400 {
				t.Error("canceled request reported authenticated success")
			}
			s.registration.mu.Lock()
			_, retained := s.registration.codes[key]
			s.registration.mu.Unlock()
			if retained {
				t.Error("committed account retained its consumed phone proof")
			}
			if sessions.deleteCalls != 0 {
				t.Error("signup revoked a new identity's sessions")
			}
			u, err := m.FindRegistration(t.Context(), "phone", input.Phone)
			if err != nil || u.PhoneVerifiedAt == nil {
				t.Fatal("fixture did not commit verified user", err)
			}
			store.afterCommit = nil
			retry := serveContentAPI(h, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
			if retry.Code != http.StatusOK {
				t.Fatal("durable receipt retry failed", retry.Code, retry.Body.String())
			}
			users, err := m.ListUsers(t.Context(), auth.UserQuery{})
			if err != nil || users.Total != 2 {
				t.Fatal("retry duplicated account", users.Total, err)
			}
			if retained {
				return
			}
			input.RequestID, _ = auth.RandomCredential()
			input.Kind, input.Token, input.Username = "", "", "proof-replay"
			replay := serveContentAPI(h, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
			if replay.Code != http.StatusUnprocessableEntity {
				t.Fatal("committed proof was reusable", replay.Code, replay.Body.String())
			}
		})
	}
}

func TestAccountRecoveryOutcomeAcknowledgesCommittedPassword(t *testing.T) {
	s, h, _, base, _, _ := registrationConcurrentFixture(t)
	sessions := &registrationOutcomeSessions{SessionStore: auth.NewMemorySessionStore()}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Users: base, Sessions: sessions})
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
	raw, _, err := m.IssueAccess(t.Context(), auth.AccessRecover, u.Email, "test")
	if err != nil {
		t.Fatal(err)
	}
	sessions.failDelete = true
	cookie := &http.Cookie{Name: auth.CookieName, Value: old}
	body := fmt.Sprintf(`{"kind":"recover","token":%q,"password":"Recovered outcome password 2026"}`, raw)
	response := serveContentAPI(h, cookie, http.MethodPost, "https://example.test/api/v1/social/access/complete", body, registrationHeaders)
	if response.Code != http.StatusOK {
		t.Error("durable password change reported as retryable failure", response.Code, response.Body.String())
	}
	cleared := false
	for _, c := range response.Result().Cookies() {
		if c.Name == auth.CookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("committed recovery retained browser cookie")
	}
	if strings.Contains(response.Body.String(), "private session") || strings.Contains(response.Body.String(), raw) {
		t.Error("recovery disclosed internal details")
	}
	if _, err := m.ResolveSession(t.Context(), old); err == nil {
		t.Fatal("pre-recovery session remained authorized")
	}
	if _, _, err := m.AuthenticateContext(t.Context(), "new-client", u.Username, "Recovered outcome password 2026"); err != nil {
		t.Fatal("new password not persisted", err)
	}
	replay := serveContentAPI(h, nil, http.MethodPost, "https://example.test/api/v1/social/access/complete", body, registrationHeaders)
	if replay.Code != http.StatusBadRequest {
		t.Fatal("used recovery token replayed", replay.Code)
	}
}

func TestRegistrationOutcomeReceiptSessionSurvivesOriginalCompletion(t *testing.T) {
	s, h, _, base, browser, _ := registrationConcurrentFixture(t)
	base.pausedUser = ""
	store := &registrationOutcomeUsers{registrationConcurrentUsers: base}
	sessions := &registrationOutcomeSessions{SessionStore: auth.NewMemorySessionStore()}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	s.auth = m
	raw, _, err := m.IssueAccess(t.Context(), auth.AccessInvite, "receipt-race@example.test", "test")
	if err != nil {
		t.Fatal(err)
	}
	input := registrationConcurrentInput(t, "receipt-race")
	input.Token, input.Kind = raw, auth.AccessInvite
	committed, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	defer resume()
	store.afterCommit = func() { close(committed); <-release }
	done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, "/api/v1/social/access/register", registrationBody(t, input)))
	select {
	case <-committed:
	case <-time.After(5 * time.Second):
		t.Fatal("original registration did not commit")
	}
	replay := serveContentAPI(h, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
	if replay.Code != http.StatusOK {
		t.Fatal("receipt replay did not finish while original paused", replay.Code, replay.Body.String())
	}
	var token string
	for _, c := range replay.Result().Cookies() {
		if c.Name == auth.CookieName {
			token = c.Value
		}
	}
	if token == "" {
		t.Fatal("replay did not create a session")
	}
	if _, err := m.ResolveSession(t.Context(), token); err != nil {
		t.Fatal("replay session initially invalid", err)
	}
	resume()
	if result := registrationWaitResponse(t, done); result.aborted || result.response.Code != http.StatusOK {
		t.Fatal("original request did not finish", result.response.Code, result.response.Body.String())
	}
	if _, err := m.ResolveSession(t.Context(), token); err != nil {
		t.Fatal("original registration revoked an already-issued receipt session", err)
	}
	users, err := m.ListUsers(t.Context(), auth.UserQuery{})
	if err != nil || users.Total != 2 {
		t.Fatal("receipt replay created another user", users.Total, err)
	}
}
