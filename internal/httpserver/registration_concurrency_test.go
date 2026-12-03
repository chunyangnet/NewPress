package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type registrationConcurrentUsers struct {
	*auth.FileUserStore
	pausedUser       string
	entered, release chan struct{}
	once             sync.Once
	fail             error
	readTarget       string
	readEntered      chan struct{}
	readRelease      chan struct{}
	readOnce         sync.Once
}

func (s *registrationConcurrentUsers) FindRegistration(ctx context.Context, kind, key string) (auth.User, error) {
	u, err := s.FileUserStore.FindRegistration(ctx, kind, key)
	if kind == "email" && key == s.readTarget {
		s.readOnce.Do(func() {
			close(s.readEntered)
			select {
			case <-s.readRelease:
			case <-ctx.Done():
			}
		})
	}
	if ctx.Err() != nil {
		return auth.User{}, ctx.Err()
	}
	return u, err
}

func (s *registrationConcurrentUsers) CreateUser(ctx context.Context, mutation auth.UserMutation, input auth.UserInput, hash string) (auth.User, error) {
	if input.Username == s.pausedUser {
		s.once.Do(func() {
			close(s.entered)
			select {
			case <-s.release:
			case <-ctx.Done():
			}
		})
		if s.fail != nil {
			return auth.User{}, s.fail
		}
	}
	return s.FileUserStore.CreateUser(ctx, mutation, input, hash)
}

type registrationPasswordBoundary struct {
	context.Context
	entered, release chan struct{}
	once             sync.Once
}

// Pause the real password-work admission at its context check. This does not
// replace the password hasher or infer that it has started from elapsed time.
func (c *registrationPasswordBoundary) Err() error {
	pc := make([]uintptr, 24)
	frames := runtime.CallersFrames(pc[:runtime.Callers(1, pc)])
	for {
		frame, more := frames.Next()
		if strings.Contains(frame.Function, "auth.(*Manager).acquirePasswordWork") {
			c.once.Do(func() {
				close(c.entered)
				select {
				case <-c.release:
				case <-c.Done():
				}
			})
			break
		}
		if !more {
			break
		}
	}
	return c.Context.Err()
}

func registrationConcurrentFixture(t *testing.T) (*Server, http.Handler, *auth.Manager, *registrationConcurrentUsers, *http.Cookie, *http.Cookie) {
	t.Helper()
	s, h, original, _, _, owner := newPersistentAdminTestServer(t)
	u, err := original.GetUser(t.Context(), owner.UserID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := auth.NewFileUserStore(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &registrationConcurrentUsers{FileUserStore: file, pausedUser: "paused-registration", entered: make(chan struct{}), release: make(chan struct{})}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Username: "owner", PasswordHash: u.PasswordHash})
	if err != nil {
		t.Fatal(err)
	}
	s.auth = m
	setEnhancedRegistration(t, s, "open", registrationWaitPolicy())
	return s, h, m, store, registrationBrowser(t, h), registrationBrowser(t, h)
}

func registrationConcurrentInput(t *testing.T, username string) registrationInput {
	t.Helper()
	id, err := auth.RandomCredential()
	if err != nil {
		t.Fatal(err)
	}
	return registrationInput{RequestID: id, Username: username, Password: "Independent registration password 2026", ConfirmPassword: "Independent registration password 2026"}
}

func TestRegistrationIndependentBrowsersProgressDuringAccountWork(t *testing.T) {
	for _, boundary := range []string{"password-admission", "account-write"} {
		for _, operation := range []string{"register", "pending", "send-code"} {
			t.Run(boundary+"/"+operation, func(t *testing.T) {
				s, h, m, store, first, second := registrationConcurrentFixture(t)
				s.mailSender = &accessMailbox{}
				input := registrationConcurrentInput(t, store.pausedUser)
				r := registrationWaitRequest(t, first, "/api/v1/social/access/register", registrationBody(t, input))
				firstHandler := h
				entered, release := store.entered, store.release
				if boundary == "password-admission" {
					store.pausedUser = ""
					gate := &registrationPasswordBoundary{Context: r.Context(), entered: make(chan struct{}), release: make(chan struct{})}
					r = r.WithContext(gate)
					// The route middleware derives a cancel context and therefore
					// hides this test context's Err observer. Call the same production
					// handler directly for this boundary; storage cases use full routes.
					firstHandler = http.HandlerFunc(s.socialRegister)
					entered, release = gate.entered, gate.release
				}
				var once sync.Once
				resume := func() { once.Do(func() { close(release) }) }
				defer resume()
				done := startRegistrationWaitRequest(t, firstHandler, r)
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("registration did not reach its account-work boundary")
				}
				var independent *http.Request
				want := http.StatusOK
				switch operation {
				case "register":
					independent = registrationWaitRequest(t, second, "/api/v1/social/access/register", registrationBody(t, registrationConcurrentInput(t, "independent-registration")))
				case "pending":
					independent = registrationWaitRequest(t, second, "/api/v1/social/access/pending", "")
					independent.Method, want = http.MethodGet, http.StatusUnauthorized
				case "send-code":
					independent = registrationWaitRequest(t, second, "/api/v1/social/access/code", `{"channel":"email","target":"independent@example.test","purpose":"register"}`)
				}
				other := startRegistrationWaitRequest(t, h, independent)
				select {
				case result := <-other:
					if result.aborted || result.response.Code != want {
						t.Error("independent operation failed", result.response.Code, result.response.Body.String())
					}
				case <-time.After(1500 * time.Millisecond):
					t.Error("unrelated browser waited behind another account's password or storage work")
					resume()
					registrationWaitResponse(t, other)
				}
				resume()
				if result := registrationWaitResponse(t, done); result.aborted || result.response.Code != http.StatusOK {
					t.Fatal("paused registration failed after resuming", result.response.Code, result.response.Body.String())
				}
				users, err := m.ListUsers(t.Context(), auth.UserQuery{})
				count := 2
				if operation == "register" {
					count++
				}
				if err != nil || users.Total != count {
					t.Fatal("unexpected account inventory", users.Total, err)
				}
			})
		}
	}
}

func installRegistrationContact(t *testing.T, s *Server, cookie *http.Cookie, purpose, email string) string {
	t.Helper()
	challenge, err := auth.RandomCredential()
	if err != nil {
		t.Fatal(err)
	}
	s.registration.mu.Lock()
	s.registration.prepare()
	s.registration.codes[secretDigest(challenge)] = &contactCode{Browser: secretDigest(cookie.Value), Channel: "email", Target: email, Purpose: purpose, Digest: secretDigest(challenge + ":123456"), Ready: true, Sent: time.Now(), Expires: time.Now().Add(time.Minute)}
	s.registration.mu.Unlock()
	return challenge
}

func TestRegistrationDoesNotConsumeUnverifiedForeignContact(t *testing.T) {
	s, h, _, _, first, second := registrationConcurrentFixture(t)
	challenge := installRegistrationContact(t, s, second, "register", "other-browser@example.test")
	input := registrationConcurrentInput(t, "unverified-challenge")
	input.EmailChallenge, input.EmailCode = challenge, "wrong-proof"
	response := serveContentAPI(h, first, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	s.registration.mu.Lock()
	err := s.checkContact(secretDigest(second.Value), "email", "other-browser@example.test", "register", challenge, "123456")
	s.registration.mu.Unlock()
	if err != nil {
		t.Fatal("unverified client-supplied challenge deleted another browser's contact proof", err)
	}
}

func TestRegistrationSameBrowserFailurePreservesContactForRetry(t *testing.T) {
	s, h, m, store, first, _ := registrationConcurrentFixture(t)
	p := registrationWaitPolicy()
	p.Fields.Email, p.EmailVerification = "required", true
	setEnhancedRegistration(t, s, "open", p)
	challenge := installRegistrationContact(t, s, first, "register", "retry@example.test")
	input := registrationConcurrentInput(t, store.pausedUser)
	input.Email, input.EmailChallenge, input.EmailCode = "retry@example.test", challenge, "123456"
	store.fail = errors.New("synthetic persistence unavailable")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := registrationWaitRequest(t, first, "/api/v1/social/access/register", registrationBody(t, input)).WithContext(ctx)
	done := startRegistrationWaitRequest(t, h, r)
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not reach storage")
	}
	other := registrationConcurrentInput(t, "different-same-browser")
	other.Email, other.EmailChallenge, other.EmailCode = input.Email, challenge, "123456"
	waiterCtx, stop := context.WithCancel(t.Context())
	defer stop()
	waiter := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, first, "/api/v1/social/access/register", registrationBody(t, other)).WithContext(waiterCtx))
	awaitRegistrationLock(t, "registerOrBind")
	stop()
	result := registrationWaitResponse(t, waiter)
	if !result.aborted && result.response.Code < 400 {
		t.Error("canceled browser waiter succeeded")
	}
	cancel()
	close(store.release)
	result = registrationWaitResponse(t, done)
	if !result.aborted && result.response.Code < 400 {
		t.Error("failed store returned success")
	}
	store.fail = nil
	response := serveContentAPI(h, first, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
	if response.Code != http.StatusOK {
		t.Fatal("storage rejection lost the contact proof or browser slot", response.Code, response.Body.String())
	}
	u, err := m.FindRegistration(t.Context(), "email", input.Email)
	if err != nil || u.EmailVerifiedAt == nil {
		t.Fatal("retry did not preserve verified identity", err)
	}
	other.RequestID, _ = auth.RandomCredential()
	response = serveContentAPI(h, first, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, other), registrationHeaders)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatal(fmt.Sprintf("committed proof reused: %d %s", response.Code, response.Body.String()))
	}
}

func TestRegistrationCodeLoginLookupReleasesRuntimeAndRechecks(t *testing.T) {
	for _, change := range []string{"unchanged", "disabled", "expired"} {
		t.Run(change, func(t *testing.T) {
			s, h, m, store, first, second := registrationConcurrentFixture(t)
			owner, err := m.GetUser(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			store.readTarget, store.readEntered, store.readRelease = "lookup-login@example.test", make(chan struct{}), make(chan struct{})
			_, err = store.FileUserStore.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "lookup-login", Email: store.readTarget, EmailVerified: true, RoleSlugs: []string{"subscriber"}}, owner.PasswordHash)
			if err != nil {
				t.Fatal(err)
			}
			challenge := installRegistrationContact(t, s, first, "login", store.readTarget)
			body := fmt.Sprintf(`{"channel":"email","target":%q,"challenge":%q,"code":"123456"}`, store.readTarget, challenge)
			r := registrationWaitRequest(t, first, "/api/v1/social/access/code-login", body)
			var once sync.Once
			resume := func() { once.Do(func() { close(store.readRelease) }) }
			defer resume()
			done := startRegistrationWaitRequest(t, h, r)
			select {
			case <-store.readEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("login did not reach account lookup")
			}
			pending := registrationWaitRequest(t, second, "/api/v1/social/access/pending", "")
			pending.Method = http.MethodGet
			other := startRegistrationWaitRequest(t, h, pending)
			select {
			case result := <-other:
				if result.aborted || result.response.Code != http.StatusUnauthorized {
					t.Error("independent runtime read failed", result.response.Code)
				}
			case <-time.After(750 * time.Millisecond):
				t.Error("private login lookup retained the shared runtime lock")
				resume()
				registrationWaitResponse(t, other)
			}
			want := http.StatusOK
			switch change {
			case "disabled":
				p := registrationWaitPolicy()
				p.CodeLoginEnabled = false
				setEnhancedRegistration(t, s, "open", p)
				want = http.StatusForbidden
			case "expired":
				s.registration.mu.Lock()
				s.registration.codes[secretDigest(challenge)].Expires = time.Now().Add(-time.Second)
				s.registration.mu.Unlock()
				want = http.StatusUnprocessableEntity
			}
			resume()
			result := registrationWaitResponse(t, done)
			if result.aborted || result.response.Code != want {
				t.Fatal("login ignored post-lookup state", result.response.Code, result.response.Body.String())
			}
		})
	}
}

func TestRegistrationCommitPreservesNewOAuthPending(t *testing.T) {
	s, h, _, store, first, _ := registrationConcurrentFixture(t)
	configureTestLoginProvider(t, s, "github", "parallel-client", "parallel-secret")
	p := registrationWaitPolicy()
	p.OAuthBindings = []string{"username"}
	setEnhancedRegistration(t, s, "open", p)
	browser := secretDigest(first.Value)
	s.registration.mu.Lock()
	s.registration.prepare()
	s.registration.pending[browser] = oauthPending{Provider: "github", ExternalKey: secretDigest("github:parallel-client:old-subject"), Fingerprint: secretDigest("parallel-client:parallel-secret"), BindingID: "old-binding", Expires: time.Now().Add(time.Minute)}
	s.registration.mu.Unlock()
	input := registrationConcurrentInput(t, store.pausedUser)
	input.BindingID = "old-binding"
	var once sync.Once
	resume := func() { once.Do(func() { close(store.release) }) }
	defer resume()
	done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, first, "/api/v1/social/access/bind", registrationBody(t, input)))
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("binding did not reach account creation")
	}
	s.registration.client = &http.Client{Transport: oauthTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == oauthEndpoints["github"].Token {
			return oauthTestResponse(`{"access_token":"synthetic-access"}`), nil
		}
		return oauthTestResponse(`{"id":987654321,"name":"New pending identity"}`), nil
	})}
	start := serveContentAPI(h, first, http.MethodGet, "https://example.test/auth/github/start", "", nil)
	if start.Code != http.StatusFound {
		t.Fatal(start.Code, start.Body.String())
	}
	redirect, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	callback := serveContentAPI(h, first, http.MethodGet, "https://example.test/auth/github/callback?code=synthetic-code&state="+url.QueryEscape(redirect.Query().Get("state")), "", nil)
	if callback.Code != http.StatusSeeOther || callback.Header().Get("Location") != "/account/access/?flow=bind" {
		t.Fatal(callback.Code, callback.Header())
	}
	s.registration.mu.Lock()
	newPending := s.registration.pending[browser]
	s.registration.mu.Unlock()
	if newPending.BindingID == "" || newPending.BindingID == input.BindingID {
		t.Fatal("new OAuth callback did not publish its pending identity")
	}
	resume()
	if result := registrationWaitResponse(t, done); result.aborted || result.response.Code != http.StatusOK {
		t.Fatal("original admitted binding failed", result.response.Code, result.response.Body.String())
	}
	s.registration.mu.Lock()
	current := s.registration.pending[browser]
	s.registration.mu.Unlock()
	if current != newPending {
		t.Fatal("older binding commit deleted newer OAuth pending state")
	}
}

func TestRegistrationSameBrowserCommitConsumesProofOnce(t *testing.T) {
	s, h, m, store, first, _ := registrationConcurrentFixture(t)
	p := registrationWaitPolicy()
	p.Fields.Email, p.EmailVerification = "required", true
	setEnhancedRegistration(t, s, "open", p)
	challenge := installRegistrationContact(t, s, first, "register", "one-proof@example.test")
	input := registrationConcurrentInput(t, store.pausedUser)
	input.Email, input.EmailChallenge, input.EmailCode = "one-proof@example.test", challenge, "123456"
	var once sync.Once
	resume := func() { once.Do(func() { close(store.release) }) }
	defer resume()
	done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, first, "/api/v1/social/access/register", registrationBody(t, input)))
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first registration did not reach its write boundary")
	}
	other := input
	other.RequestID, _ = auth.RandomCredential()
	other.Username = "second-same-browser"
	waiter := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, first, "/api/v1/social/access/register", registrationBody(t, other)))
	awaitRegistrationLock(t, "registerOrBind")
	resume()
	if result := registrationWaitResponse(t, done); result.aborted || result.response.Code != http.StatusOK {
		t.Fatal("original registration failed", result.response.Code)
	}
	if result := registrationWaitResponse(t, waiter); result.aborted || result.response.Code != http.StatusUnprocessableEntity {
		t.Fatal("queued request reused an already consumed proof", result.response.Code, result.response.Body.String())
	}
	users, err := m.ListUsers(t.Context(), auth.UserQuery{})
	if err != nil || users.Total != 2 {
		t.Fatal("proof race created additional accounts", users.Total, err)
	}
}
