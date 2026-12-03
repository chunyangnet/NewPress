package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

type registrationWaitResult struct {
	response *httptest.ResponseRecorder
	aborted  bool
}

func registrationWaitRequest(t *testing.T, cookie *http.Cookie, path, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "https://example.test"+path, strings.NewReader(body))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
	r.AddCookie(cookie)
	for name, value := range registrationHeaders {
		r.Header.Set(name, value)
	}
	return r
}

func startRegistrationWaitRequest(t *testing.T, h http.Handler, r *http.Request) <-chan registrationWaitResult {
	t.Helper()
	done := make(chan registrationWaitResult, 1)
	go func() {
		response, aborted := serveWriteAuthorityRequest(t, h, r)
		done <- registrationWaitResult{response, aborted}
	}()
	return done
}

// Observe a request actually parked on the shared runtime lock. A fixed sleep
// could let a policy change happen before the old policy was ever sampled.
func awaitRegistrationLock(t *testing.T, function string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		buf := make([]byte, 1<<20)
		stack := string(buf[:runtime.Stack(buf, true)])
		for _, goroutine := range strings.Split(stack, "\n\n") {
			if strings.Contains(goroutine, "."+function+"(") &&
				(strings.Contains(goroutine, "sync.(*Mutex).Lock(") || strings.Contains(goroutine, "semaphore.(*Weighted).Acquire(")) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("request did not reach the shared registration lock", function)
}

func registrationWaitResponse(t *testing.T, done <-chan registrationWaitResult) registrationWaitResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("registration request did not finish after its barrier was released")
		return registrationWaitResult{}
	}
}

func registrationWaitPolicy() site.RegistrationPolicy {
	p := site.DefaultRegistrationPolicy()
	p.Fields.Email, p.Fields.DisplayName = "hidden", "optional"
	p.EmailVerification = false
	return p
}

func TestRegistrationWaitCancellation(t *testing.T) {
	for _, test := range []struct{ name, path, body, function string }{
		{"register", "/api/v1/social/access/register", "", "registerOrBind"},
		{"bind", "/api/v1/social/access/bind", "", "registerOrBind"},
		{"code-login", "/api/v1/social/access/code-login", `{"channel":"email","target":"wait@example.test"}`, "socialCodeLogin"},
		{"send-code", "/api/v1/social/access/code", `{"channel":"email","target":"wait@example.test","purpose":"register"}`, "socialRegistrationCode"},
		{"bind-code", "/api/v1/social/access/code", `{"channel":"email","target":"wait@example.test","purpose":"bind"}`, "socialRegistrationCode"},
		{"oauth-start", "/auth/github/start", "", "oauthStart"},
		{"oauth-callback", "/auth/github/callback?code=synthetic&state=synthetic", "", "oauthCallback"},
		{"oauth-pending", "/api/v1/social/access/pending", "", "socialOAuthPending"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, h, m, _, _, _ := newPersistentAdminTestServer(t)
			setEnhancedRegistration(t, s, "open", registrationWaitPolicy())
			configureTestLoginProvider(t, s, "github", "wait-fixture", "wait-fixture-secret")
			s.mailSender = &accessMailbox{}
			cookie := registrationBrowser(t, h)
			body := test.body
			if test.function == "registerOrBind" {
				id, err := auth.RandomCredential()
				if err != nil {
					t.Fatal(err)
				}
				body = registrationBody(t, registrationInput{RequestID: id, Username: "canceled-waiter", Password: "Registration waiter password 2026", ConfirmPassword: "Registration waiter password 2026"})
			}
			r := registrationWaitRequest(t, cookie, test.path, body)
			if strings.HasPrefix(test.name, "oauth-") {
				r.Method = http.MethodGet
			}
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			s.registration.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(s.registration.mu.Unlock) }
			defer unlock()
			done := startRegistrationWaitRequest(t, h, r.WithContext(ctx))
			awaitRegistrationLock(t, test.function)
			cancel()
			select {
			case result := <-done:
				if !result.aborted && result.response.Code < 400 {
					t.Error("canceled waiter reported success", result.response.Code)
				}
			case <-time.After(750 * time.Millisecond):
				t.Error("canceled HTTP request remained queued while registration lock was held")
				unlock()
				registrationWaitResponse(t, done)
			}
			unlock()
			if _, err := m.FindRegistration(t.Context(), "email", "wait@example.test"); !errors.Is(err, auth.ErrUserNotFound) {
				t.Fatal("canceled request created an account", err)
			}
			users, err := m.ListUsers(t.Context(), auth.UserQuery{})
			if err != nil || users.Total != 1 {
				t.Fatal("canceled request changed the account inventory", users.Total, err)
			}
			if len(s.registration.codes)+len(s.registration.states)+len(s.registration.pending) != 0 {
				t.Error("canceled waiter published registration runtime state")
			}
		})
	}
}

func TestRegistrationWaitRefreshesAdmissionPolicy(t *testing.T) {
	for _, change := range []string{"closed", "invite", "registration-code", "email-proof"} {
		t.Run(change, func(t *testing.T) {
			s, h, m, _, _, _ := newPersistentAdminTestServer(t)
			p := registrationWaitPolicy()
			p.Fields.Email = "required"
			setEnhancedRegistration(t, s, "open", p)
			cookie := registrationBrowser(t, h)
			id, _ := auth.RandomCredential()
			input := registrationInput{RequestID: id, Username: "policy-waiter", Email: "policy-waiter@example.test", Password: "Registration waiter password 2026", ConfirmPassword: "Registration waiter password 2026"}
			r := registrationWaitRequest(t, cookie, "/api/v1/social/access/register", registrationBody(t, input))
			s.registration.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(s.registration.mu.Unlock) }
			defer unlock()
			done := startRegistrationWaitRequest(t, h, r)
			awaitRegistrationLock(t, "registerOrBind")
			mode, want := "open", http.StatusUnprocessableEntity
			switch change {
			case "closed":
				mode, want = "closed", http.StatusForbidden
			case "invite":
				mode = "invite"
			case "registration-code":
				p.Fields.RegistrationCode = "required"
			case "email-proof":
				p.EmailVerification = true
			}
			setEnhancedRegistration(t, s, mode, p)
			unlock()
			result := registrationWaitResponse(t, done)
			if result.aborted || result.response.Code != want {
				t.Error("queued request used obsolete admission policy", result.response.Code, result.response.Body.String())
			}
			if _, err := m.FindRegistration(t.Context(), "email", input.Email); !errors.Is(err, auth.ErrUserNotFound) {
				t.Error("policy-rejected registration committed an account", err)
			}
		})
	}
}

type registrationWaitSessions struct {
	auth.SessionStore
	entered, release chan struct{}
	once             sync.Once
}

func (s *registrationWaitSessions) Create(ctx context.Context, record auth.SessionRecord, policy auth.SessionPolicy) error {
	s.once.Do(func() {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	})
	return s.SessionStore.Create(ctx, record, policy)
}

func registrationWaitLogin(t *testing.T, s *Server, h http.Handler, original *auth.Manager, owner auth.Principal, sessions auth.SessionStore) (*http.Cookie, *http.Request) {
	t.Helper()
	u, err := original.GetUser(t.Context(), owner.UserID)
	if err != nil {
		t.Fatal(err)
	}
	users, err := auth.NewFileUserStore("")
	if err != nil {
		t.Fatal(err)
	}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: u.PasswordHash, Users: users, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	s.auth = m
	if _, err := users.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "login-waiter", Email: "login-waiter@example.test", EmailVerified: true, RoleSlugs: []string{"subscriber"}}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	cookie := registrationBrowser(t, h)
	challenge, err := auth.RandomCredential()
	if err != nil {
		t.Fatal(err)
	}
	s.registration.mu.Lock()
	s.registration.prepare()
	s.registration.codes[secretDigest(challenge)] = &contactCode{Browser: secretDigest(cookie.Value), Channel: "email", Target: "login-waiter@example.test", Purpose: "login", Digest: secretDigest(challenge + ":123456"), Ready: true, Expires: time.Now().Add(time.Minute)}
	s.registration.mu.Unlock()
	body := fmt.Sprintf(`{"channel":"email","target":"login-waiter@example.test","challenge":%q,"code":"123456"}`, challenge)
	return cookie, registrationWaitRequest(t, cookie, "/api/v1/social/access/code-login", body)
}

func TestRegistrationWaitRefreshesCodeLoginPolicy(t *testing.T) {
	s, h, m, _, _, owner := newPersistentAdminTestServer(t)
	p := registrationWaitPolicy()
	setEnhancedRegistration(t, s, "open", p)
	_, r := registrationWaitLogin(t, s, h, m, owner, nil)
	s.registration.mu.Lock()
	var once sync.Once
	unlock := func() { once.Do(s.registration.mu.Unlock) }
	defer unlock()
	done := startRegistrationWaitRequest(t, h, r)
	awaitRegistrationLock(t, "socialCodeLogin")
	p.CodeLoginEnabled = false
	setEnhancedRegistration(t, s, "open", p)
	unlock()
	result := registrationWaitResponse(t, done)
	if result.aborted || result.response.Code != http.StatusForbidden {
		t.Fatal("queued login ignored disabled code-login policy", result.response.Code, result.response.Body.String())
	}
	// Rejection must preserve the valid contact proof for a deliberate retry.
	p.CodeLoginEnabled = true
	setEnhancedRegistration(t, s, "open", p)
	r.Body, _ = r.GetBody()
	response := httptest.NewRecorder()
	h.ServeHTTP(response, r)
	if response.Code != http.StatusOK {
		t.Fatal("policy rejection consumed the valid contact proof", response.Code, response.Body.String())
	}
	r.Body, _ = r.GetBody()
	response = httptest.NewRecorder()
	h.ServeHTTP(response, r)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatal("successful retry allowed contact-proof replay", response.Code, response.Body.String())
	}
}

func TestRegistrationSessionWaitDoesNotBlockRuntime(t *testing.T) {
	for _, operation := range []string{"register", "code-login"} {
		t.Run(operation, func(t *testing.T) {
			s, h, m, _, _, owner := newPersistentAdminTestServer(t)
			setEnhancedRegistration(t, s, "open", registrationWaitPolicy())
			sessions := &registrationWaitSessions{SessionStore: auth.NewMemorySessionStore(), entered: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(sessions.release) }) }
			defer release()
			cookie, r := registrationWaitLogin(t, s, h, m, owner, sessions)
			if operation == "register" {
				id, _ := auth.RandomCredential()
				r = registrationWaitRequest(t, cookie, "/api/v1/social/access/register", registrationBody(t, registrationInput{RequestID: id, Username: "session-waiter", Password: "Registration waiter password 2026", ConfirmPassword: "Registration waiter password 2026"}))
			}
			done := startRegistrationWaitRequest(t, h, r)
			select {
			case <-sessions.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("request did not reach session storage")
			}
			pending := registrationWaitRequest(t, cookie, "/api/v1/social/access/pending", "")
			pending.Method = http.MethodGet
			other := startRegistrationWaitRequest(t, h, pending)
			select {
			case result := <-other:
				if result.aborted || result.response.Code != http.StatusUnauthorized {
					t.Error("unexpected independent pending-state response", result.response.Code)
				}
			case <-time.After(750 * time.Millisecond):
				t.Error("session storage wait blocked unrelated OAuth runtime read")
				release()
				registrationWaitResponse(t, other)
			}
			release()
			result := registrationWaitResponse(t, done)
			if result.aborted || result.response.Code != http.StatusOK {
				t.Fatal("registration did not recover after session storage resumed", result.response.Code, result.response.Body.String())
			}
		})
	}
}

func TestRegistrationCodeIssuanceRefreshesPolicy(t *testing.T) {
	for _, purpose := range []string{"register", "login"} {
		t.Run(purpose, func(t *testing.T) {
			s, h, _, _, _, _ := newPersistentAdminTestServer(t)
			p := registrationWaitPolicy()
			setEnhancedRegistration(t, s, "open", p)
			mail := &accessMailbox{}
			s.mailSender = mail
			cookie := registrationBrowser(t, h)
			body := fmt.Sprintf(`{"channel":"email","target":"queued-code@example.test","purpose":%q}`, purpose)
			r := registrationWaitRequest(t, cookie, "/api/v1/social/access/code", body)
			s.registration.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(s.registration.mu.Unlock) }
			defer unlock()
			done := startRegistrationWaitRequest(t, h, r)
			awaitRegistrationLock(t, "socialRegistrationCode")
			mode := "closed"
			if purpose == "login" {
				mode, p.CodeLoginEnabled = "open", false
			}
			setEnhancedRegistration(t, s, mode, p)
			unlock()
			result := registrationWaitResponse(t, done)
			if result.aborted || result.response.Code != http.StatusForbidden {
				t.Error("queued delivery used obsolete policy", result.response.Code, result.response.Body.String())
			}
			if len(mail.messages) != 0 || len(s.registration.codes) != 0 {
				t.Error("disabled delivery published or sent a contact proof")
			}
		})
	}
}

func TestRegistrationCodeProofConsumedBeforeSessionWait(t *testing.T) {
	s, h, m, _, _, owner := newPersistentAdminTestServer(t)
	setEnhancedRegistration(t, s, "open", registrationWaitPolicy())
	sessions := &registrationWaitSessions{SessionStore: auth.NewMemorySessionStore(), entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(sessions.release) }) }
	defer release()
	_, r := registrationWaitLogin(t, s, h, m, owner, sessions)
	duplicate := r.Clone(r.Context())
	duplicate.Body, _ = r.GetBody()
	done := startRegistrationWaitRequest(t, h, r)
	select {
	case <-sessions.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("login did not reach session creation")
	}
	other := startRegistrationWaitRequest(t, h, duplicate)
	select {
	case result := <-other:
		if result.aborted || result.response.Code != http.StatusUnprocessableEntity {
			t.Error("concurrent login reused a consumed contact proof", result.response.Code)
		}
	case <-time.After(750 * time.Millisecond):
		t.Error("consumed proof check waited for unrelated session storage")
		release()
		registrationWaitResponse(t, other)
	}
	release()
	if result := registrationWaitResponse(t, done); result.aborted || result.response.Code != http.StatusOK {
		t.Fatal("original valid proof failed", result.response.Code)
	}
}
