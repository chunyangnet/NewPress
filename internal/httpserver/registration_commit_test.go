package httpserver

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

func TestRegistrationCommitRechecksPolicy(t *testing.T) {
	for _, change := range []string{"unchanged", "closed", "invite", "registration-code", "email-proof", "phone-region"} {
		t.Run(change, func(t *testing.T) {
			s, h, m, store, browser, _ := registrationConcurrentFixture(t)
			p := registrationWaitPolicy()
			p.Fields.Email, p.Fields.Phone = "required", "optional"
			setEnhancedRegistration(t, s, "open", p)
			input := registrationConcurrentInput(t, store.pausedUser)
			input.Email, input.Phone = "commit-policy@example.test", "+14155552671"
			var once sync.Once
			resume := func() { once.Do(func() { close(store.release) }) }
			defer resume()
			done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, "/api/v1/social/access/register", registrationBody(t, input)))
			select {
			case <-store.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("registration did not reach storage after initial checks and hashing")
			}
			mode := "open"
			switch change {
			case "closed", "invite":
				mode = change
			case "registration-code":
				p.Fields.RegistrationCode = "required"
			case "email-proof":
				p.EmailVerification = true
			case "phone-region":
				region := p.PhoneRegions()
				region.Selectable, region.DefaultCode = false, "+86"
				p.PhoneRegion = &region
			}
			setEnhancedRegistration(t, s, mode, p)
			resume()
			result := registrationWaitResponse(t, done)
			if change == "unchanged" {
				if result.aborted || result.response.Code != http.StatusOK {
					t.Fatal(result.response.Code, result.response.Body.String())
				}
				return
			}
			if result.aborted || result.response.Code != http.StatusConflict {
				t.Error("registration committed using obsolete policy", result.response.Code, result.response.Body.String())
			}
			if _, err := m.FindRegistration(t.Context(), "email", input.Email); !errors.Is(err, auth.ErrUserNotFound) {
				t.Fatal("policy rejection left a user", err)
			}
		})
	}
}

func TestRegistrationCommitRejectsBusySettingsWithoutHoldingUserStore(t *testing.T) {
	s, h, m, store, browser, _ := registrationConcurrentFixture(t)
	repo := &referralSettingsWaitRepository{entered: make(chan struct{}), release: make(chan struct{})}
	settings, err := site.NewManagerWithRepository(t.Context(), repo, "", s.siteSettings.Snapshot().Settings)
	if err != nil {
		t.Fatal(err)
	}
	s.siteSettings = settings
	snapshot := settings.Snapshot()
	input := registrationConcurrentInput(t, store.pausedUser)
	var storeOnce, settingsOnce sync.Once
	resumeStore := func() { storeOnce.Do(func() { close(store.release) }) }
	resumeSettings := func() { settingsOnce.Do(func() { close(repo.release) }) }
	defer resumeSettings()
	defer resumeStore()
	done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, "/api/v1/social/access/register", registrationBody(t, input)))
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("registration did not reach user write")
	}
	snapshot.Settings.Accounts.Registration = "closed"
	saved := make(chan error, 1)
	go func() {
		_, fields, err := settings.Save(snapshot.Revision, snapshot.Settings)
		if len(fields) > 0 && err == nil {
			err = errors.New("invalid test settings")
		}
		saved <- err
	}()
	select {
	case <-repo.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("settings did not reach persistence while holding its lock")
	}
	resumeStore()
	select {
	case result := <-done:
		if result.aborted || result.response.Code != http.StatusConflict {
			t.Fatal("busy settings not rejected", result.response.Code, result.response.Body.String())
		}
	case <-time.After(time.Second):
		resumeSettings()
		registrationWaitResponse(t, done)
		t.Fatal("registration waited on settings while owning user resources")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if users, err := m.ListUsers(ctx, auth.UserQuery{}); err != nil || users.Total != 1 {
		t.Fatal("user store not released", users.Total, err)
	}
	resumeSettings()
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationCommitRechecksProvider(t *testing.T) {
	for _, change := range []string{"unchanged", "disabled", "credentials"} {
		t.Run(change, func(t *testing.T) {
			s, h, m, store, browser, _ := registrationConcurrentFixture(t)
			configureTestLoginProvider(t, s, "github", "commit-client", "commit-secret")
			p := registrationWaitPolicy()
			p.OAuthBindings = []string{"username"}
			setEnhancedRegistration(t, s, "open", p)
			pending := oauthPending{Provider: "github", ExternalKey: secretDigest("github:commit-client:subject"), Fingerprint: secretDigest("commit-client:commit-secret"), BindingID: "commit-binding", Expires: time.Now().Add(time.Minute)}
			s.registration.mu.Lock()
			s.registration.prepare()
			s.registration.pending[secretDigest(browser.Value)] = pending
			s.registration.mu.Unlock()
			input := registrationConcurrentInput(t, store.pausedUser)
			input.BindingID = pending.BindingID
			var once sync.Once
			resume := func() { once.Do(func() { close(store.release) }) }
			defer resume()
			done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, "/api/v1/social/access/bind", registrationBody(t, input)))
			select {
			case <-store.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("binding did not reach storage")
			}
			config := s.accessConfig()
			for i := range config.Providers {
				if config.Providers[i].ID == "github" {
					if change == "disabled" {
						config.Providers[i].Enabled = false
					} else if change == "credentials" {
						config.Providers[i].Secret = "new-commit-secret"
					}
				}
			}
			if _, err := s.accessSettings.Save(config); err != nil {
				t.Fatal(err)
			}
			resume()
			result := registrationWaitResponse(t, done)
			if change == "unchanged" {
				if result.aborted || result.response.Code != http.StatusOK {
					t.Fatal(result.response.Code, result.response.Body.String())
				}
				return
			}
			if result.aborted || result.response.Code != http.StatusConflict {
				t.Error("binding committed after provider revocation", result.response.Code, result.response.Body.String())
			}
			if _, err := m.FindRegistration(t.Context(), "external", pending.ExternalKey); !errors.Is(err, auth.ErrUserNotFound) {
				t.Fatal("revoked binding left an account", err)
			}
		})
	}
}

func TestRegistrationCommitRechecksProofExpiry(t *testing.T) {
	for _, proof := range []string{"email", "oauth"} {
		t.Run(proof, func(t *testing.T) {
			s, h, m, store, browser, _ := registrationConcurrentFixture(t)
			input := registrationConcurrentInput(t, store.pausedUser)
			path := "/api/v1/social/access/register"
			p := registrationWaitPolicy()
			expires := time.Now().Add(2 * time.Second)
			if proof == "email" {
				p.Fields.Email, p.EmailVerification = "required", true
				input.Email = "expires-before-commit@example.test"
				input.EmailChallenge = installRegistrationContact(t, s, browser, "register", input.Email)
				input.EmailCode = "123456"
				s.registration.mu.Lock()
				s.registration.codes[secretDigest(input.EmailChallenge)].Expires = expires
				s.registration.mu.Unlock()
			} else {
				configureTestLoginProvider(t, s, "github", "expiry-client", "expiry-secret")
				p.OAuthBindings = []string{"username"}
				path = "/api/v1/social/access/bind"
				input.BindingID = "expiring-binding"
				s.registration.mu.Lock()
				s.registration.prepare()
				s.registration.pending[secretDigest(browser.Value)] = oauthPending{Provider: "github", ExternalKey: secretDigest("github:expiry-client:subject"), Fingerprint: secretDigest("expiry-client:expiry-secret"), BindingID: input.BindingID, Expires: expires}
				s.registration.mu.Unlock()
			}
			setEnhancedRegistration(t, s, "open", p)
			var once sync.Once
			resume := func() { once.Do(func() { close(store.release) }) }
			defer resume()
			done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, path, registrationBody(t, input)))
			select {
			case <-store.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("proof was not valid at the initial check")
			}
			if !time.Now().Before(expires) {
				t.Fatal("fixture did not reach storage before proof expired")
			}
			time.Sleep(time.Until(expires) + 5*time.Millisecond)
			resume()
			result := registrationWaitResponse(t, done)
			if result.aborted || result.response.Code != http.StatusConflict {
				t.Error("expired proof was committed", result.response.Code, result.response.Body.String())
			}
			users, err := m.ListUsers(t.Context(), auth.UserQuery{})
			if err != nil || users.Total != 1 {
				t.Fatal("expired proof created an account", users.Total, err)
			}
		})
	}
}

// A rejected precommit callback must leave the runtime proof usable for retry.
func TestRegistrationCommitRejectedPolicyCanRetry(t *testing.T) {
	s, h, m, store, browser, _ := registrationConcurrentFixture(t)
	p := registrationWaitPolicy()
	p.Fields.Email, p.EmailVerification = "required", true
	setEnhancedRegistration(t, s, "open", p)
	input := registrationConcurrentInput(t, store.pausedUser)
	input.Email = "commit-retry@example.test"
	input.EmailChallenge, input.EmailCode = installRegistrationContact(t, s, browser, "register", input.Email), "123456"
	var once sync.Once
	resume := func() { once.Do(func() { close(store.release) }) }
	defer resume()
	done := startRegistrationWaitRequest(t, h, registrationWaitRequest(t, browser, "/api/v1/social/access/register", registrationBody(t, input)))
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("registration did not reach storage")
	}
	setEnhancedRegistration(t, s, "closed", p)
	resume()
	result := registrationWaitResponse(t, done)
	if result.response.Code != http.StatusConflict {
		t.Fatal(result.response.Code, result.response.Body.String())
	}
	s.registration.mu.Lock()
	err := s.checkContact(secretDigest(browser.Value), "email", input.Email, "register", input.EmailChallenge, input.EmailCode)
	s.registration.mu.Unlock()
	if err != nil {
		t.Fatal("rejected write consumed proof", err)
	}
	if _, err = m.FindRegistration(t.Context(), "email", input.Email); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatal("rejected write persisted", err)
	}
	setEnhancedRegistration(t, s, "open", p)
	response := serveContentAPI(h, browser, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), registrationHeaders)
	if response.Code != http.StatusOK {
		t.Fatal("valid retry failed", response.Code, response.Body.String())
	}
}
