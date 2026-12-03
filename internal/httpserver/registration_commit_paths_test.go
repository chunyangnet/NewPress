package httpserver

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type registrationCommitPathUsers struct {
	*registrationConcurrentUsers
	entered, release chan struct{}
	once             sync.Once
}

func (store *registrationCommitPathUsers) wait(ctx context.Context) {
	store.once.Do(func() {
		close(store.entered)
		select {
		case <-store.release:
		case <-ctx.Done():
		}
	})
}

func (store *registrationCommitPathUsers) BindRegistration(ctx context.Context, id, version int64, input auth.UserInput, hash string) (auth.User, error) {
	store.wait(ctx)
	return store.registrationConcurrentUsers.BindRegistration(ctx, id, version, input, hash)
}

func (store *registrationCommitPathUsers) RedeemAccess(ctx context.Context, hash, kind string, input auth.UserInput, password string, now time.Time) (auth.User, error) {
	store.wait(ctx)
	return store.registrationConcurrentUsers.RedeemAccess(ctx, hash, kind, input, password, now)
}

func TestRegistrationCommitOtherStoragePaths(t *testing.T) {
	for _, operation := range []string{"existing-binding", "invite-link"} {
		for _, change := range []string{"unchanged", "policy"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				s, h, _, base, browser, _ := registrationConcurrentFixture(t)
				base.pausedUser = ""
				owner, err := base.FindUserByLogin(t.Context(), "owner")
				if err != nil {
					t.Fatal(err)
				}
				store := &registrationCommitPathUsers{registrationConcurrentUsers: base, entered: make(chan struct{}), release: make(chan struct{})}
				m, err := auth.NewWithContext(t.Context(), auth.Config{Users: store, Username: "owner", PasswordHash: owner.PasswordHash})
				if err != nil {
					t.Fatal(err)
				}
				s.auth = m
				p := registrationWaitPolicy()
				input := registrationConcurrentInput(t, "commit-storage-path")
				path := "/api/v1/social/access/register"
				var existing auth.User
				if operation == "existing-binding" {
					configureTestLoginProvider(t, s, "github", "path-client", "path-secret")
					external := secretDigest("github:path-client:existing-subject")
					existing, err = base.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "incomplete-oauth", RoleSlugs: []string{"subscriber"}, OAuthProvider: "github", ExternalKey: external}, owner.PasswordHash)
					if err != nil {
						t.Fatal(err)
					}
					p.OAuthBindings = []string{"username"}
					input.BindingID = "existing-path-binding"
					s.registration.mu.Lock()
					s.registration.prepare()
					s.registration.pending[secretDigest(browser.Value)] = oauthPending{Provider: "github", ExternalKey: external, Fingerprint: secretDigest("path-client:path-secret"), BindingID: input.BindingID, UserID: existing.ID, Expires: time.Now().Add(time.Minute)}
					s.registration.mu.Unlock()
					path = "/api/v1/social/access/bind"
				} else {
					raw, _, err := m.IssueAccess(t.Context(), auth.AccessInvite, "commit-link@example.test", "test")
					if err != nil {
						t.Fatal(err)
					}
					input.Token, input.Kind = raw, auth.AccessInvite
				}
				setEnhancedRegistration(t, s, "open", p)
				var once sync.Once
				resume := func() { once.Do(func() { close(store.release) }) }
				defer resume()
				done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, path, registrationBody(t, input)))
				select {
				case <-store.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("request did not reach selected storage path")
				}
				mode := "open"
				if change == "policy" {
					if operation == "existing-binding" {
						p.Fields.Email = "required"
						p.EmailVerification = true
						p.OAuthBindings = []string{"username", "email"}
					} else {
						mode = "closed"
					}
				} else if operation == "existing-binding" {
					// Closing new registrations must still allow existing identities to finish.
					mode = "closed"
				}
				setEnhancedRegistration(t, s, mode, p)
				resume()
				result := registrationWaitResponse(t, done)
				want := http.StatusOK
				if change == "policy" {
					want = http.StatusConflict
				}
				if result.aborted || result.response.Code != want {
					t.Fatal("storage path ignored commit policy", result.response.Code, result.response.Body.String())
				}
				if change == "policy" {
					if operation == "existing-binding" {
						current, err := m.GetUser(t.Context(), existing.ID)
						if err != nil || current.Version != existing.Version {
							t.Fatal("rejected binding changed user", current.Version, err)
						}
					} else {
						if _, err := m.RegistrationLink(t.Context(), input.Token, input.Kind); err != nil {
							t.Fatal("rejected link consumed its token", err)
						}
						setEnhancedRegistration(t, s, "open", p)
						retry := serveContentAPI(h, browser, http.MethodPost, "https://example.test"+path, registrationBody(t, input), registrationHeaders)
						if retry.Code != http.StatusOK {
							t.Fatal("link retry failed", retry.Code, retry.Body.String())
						}
					}
				}
			})
		}
	}
}
