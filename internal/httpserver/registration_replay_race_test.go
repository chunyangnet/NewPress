package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

type racingRegistrationStore struct {
	*auth.FileUserStore
	reads   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (s *racingRegistrationStore) FindRegistration(ctx context.Context, kind, key string) (auth.User, error) {
	user, err := s.FileUserStore.FindRegistration(ctx, kind, key)
	if kind == "request" && s.reads.Add(1) <= 2 {
		s.entered <- struct{}{}
		select {
		case <-s.release:
		case <-ctx.Done():
			return auth.User{}, ctx.Err()
		}
	}
	return user, err
}

func TestRegistrationConcurrentReplayReconcilesConsumedProof(t *testing.T) {
	for _, test := range []struct {
		name     string
		captcha  bool
		conflict bool
	}{
		{name: "same email code"},
		{name: "same email code and captcha", captcha: true},
		{name: "different payload", conflict: true},
		{name: "different payload and captcha", captcha: true, conflict: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, handler, originalManager, _, _, owner := newPersistentAdminTestServer(t)
			original, err := originalManager.GetUser(t.Context(), owner.UserID)
			if err != nil {
				t.Fatal(err)
			}
			users, err := auth.NewFileUserStore("")
			if err != nil {
				t.Fatal(err)
			}
			store := &racingRegistrationStore{FileUserStore: users, entered: make(chan struct{}, 2), release: make(chan struct{})}
			var release sync.Once
			t.Cleanup(func() { release.Do(func() { close(store.release) }) })
			manager, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Username: "owner", PasswordHash: original.PasswordHash})
			if err != nil {
				t.Fatal(err)
			}
			s.auth = manager
			policy := site.DefaultRegistrationPolicy()
			policy.EmailVerification = true
			policy.Fields.Email = "required"
			setEnhancedRegistration(t, s, "open", policy)
			mailbox := &accessMailbox{}
			s.mailSender = mailbox
			browser := registrationBrowser(t, handler)
			sent := serveContentAPI(handler, browser, http.MethodPost, "https://example.test/api/v1/social/access/code", `{"channel":"email","target":"concurrent@example.test","purpose":"register"}`, registrationHeaders)
			if sent.Code != http.StatusOK || len(mailbox.messages) != 1 {
				t.Fatal(sent.Code, sent.Body.String())
			}
			var delivery struct{ Challenge string }
			decodeAPIResponse(t, sent, &delivery)
			requestID, err := auth.RandomCredential()
			if err != nil {
				t.Fatal(err)
			}
			input := registrationInput{
				RequestID: requestID, Username: "concurrent-reader", DisplayName: "并发读者", Email: "concurrent@example.test",
				EmailChallenge: delivery.Challenge, EmailCode: regexp.MustCompile(`[0-9]{6}`).FindString(mailbox.messages[0].body),
				Password: "Concurrent registration password 2026", ConfirmPassword: "Concurrent registration password 2026",
			}
			if test.captcha {
				enableTestVerification(t, s)
				input.VerificationToken = mintHTTPVerification(t, handler, "register", "concurrent-proof")
			}
			other := input
			if test.conflict {
				other.DisplayName = "another concurrent payload"
			}
			responses := make(chan *httptest.ResponseRecorder, 2)
			for _, body := range []string{registrationBody(t, input), registrationBody(t, other)} {
				go func() {
					responses <- serveContentAPI(handler, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", body, registrationHeaders)
				}()
			}
			for range 2 {
				select {
				case <-store.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("registration requests did not reach the concurrent receipt lookup")
				}
			}
			release.Do(func() { close(store.release) })
			succeeded, conflicts := 0, 0
			for range 2 {
				select {
				case response := <-responses:
					if test.conflict && response.Code == http.StatusConflict {
						conflicts++
						continue
					}
					if response.Code != http.StatusOK {
						t.Errorf("identical concurrent registration was not reconciled: %d %s", response.Code, response.Body.String())
						continue
					}
					succeeded++
					var receipt struct {
						Authenticated bool   `json:"authenticated"`
						Username      string `json:"username"`
					}
					decodeAPIResponse(t, response, &receipt)
					if !receipt.Authenticated || receipt.Username != input.Username {
						t.Errorf("unexpected receipt: %+v", receipt)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("concurrent registration did not complete")
				}
			}
			if test.conflict && (succeeded != 1 || conflicts != 1) || !test.conflict && succeeded != 2 {
				t.Errorf("unexpected concurrent results: successes=%d conflicts=%d", succeeded, conflicts)
			}
			accounts, err := manager.ListUsers(t.Context(), auth.UserQuery{Search: input.Username})
			if err != nil || accounts.Total != 1 {
				t.Fatalf("duplicate or missing account: total=%d error=%v", accounts.Total, err)
			}
			input.DisplayName = "third payload after commit"
			conflict := serveContentAPI(handler, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
			if conflict.Code != http.StatusConflict {
				t.Fatal("changed payload reused a committed request", conflict.Code, conflict.Body.String())
			}
		})
	}
}
