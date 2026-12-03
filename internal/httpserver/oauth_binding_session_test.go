package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

func TestOAuthBindingRechecksOriginalSessionAfterExchange(t *testing.T) {
	for _, change := range []string{"unchanged", "revoke_token", "revoke_profile_with_fallback", "account_changed"} {
		t.Run(change, func(t *testing.T) {
			s, h, manager, _, _, owner := newPersistentAdminTestServer(t)
			user, cookie, principal := createAndLoginTestUser(t, manager, owner, "binding-recheck", "binding-recheck@example.test", "Binding", "subscriber")
			configureTestLoginProvider(t, s, "github", "binding-client", "binding-secret")
			callback, browser := startOAuthSessionBinding(t, h, cookie, principal)
			fallback, err := manager.LoginVerifiedUser(t.Context(), user.ID, auth.SessionMetadata{})
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			s.registration.client = &http.Client{Transport: oauthTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if change == "revoke_token" && calls == 1 || change == "revoke_profile_with_fallback" && calls == 2 {
					if err := manager.RevokeSessionContext(r.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				}
				if change == "account_changed" && calls == 2 {
					if _, err := manager.UpdateUser(r.Context(), owner, user.ID, user.Version, auth.UserInput{
						Username: user.Username, DisplayName: "Changed while authorizing", Email: user.Email,
						Locale: user.Locale, Status: auth.UserStatusActive, RoleSlugs: []string{"subscriber"},
					}); err != nil {
						t.Fatal(err)
					}
				}
				if r.URL.String() == oauthEndpoints["github"].Token {
					return oauthTestResponse(`{"access_token":"fixture"}`), nil
				}
				return oauthTestResponse(`{"id":1234,"name":"Bound reader"}`), nil
			})}
			request := httptest.NewRequest(http.MethodGet, callback, nil)
			request.AddCookie(cookie)
			request.AddCookie(browser)
			if change == "revoke_profile_with_fallback" {
				request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: fallback})
			}
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			fresh, err := manager.GetUser(t.Context(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantLocation := "/account/?view=security#binding_error"
			if change == "unchanged" {
				wantLocation = "/account/?view=security#binding_success"
			}
			if response.Code != http.StatusSeeOther || response.Header().Get("Location") != wantLocation || (fresh.OAuthBindings["github"] != "") != (change == "unchanged") {
				t.Fatalf("binding after %s: status=%d location=%s bound=%t", change, response.Code, response.Header().Get("Location"), fresh.OAuthBindings["github"] != "")
			}
			if _, err := manager.ResolveSession(t.Context(), fallback); err != nil {
				t.Fatalf("independent session was changed: %v", err)
			}
		})
	}
}

func TestOAuthBindingStartRefreshesCookieWithoutExtendingSession(t *testing.T) {
	s, h, manager, _, _, owner := newPersistentAdminTestServer(t)
	_, cookie, principal := createAndLoginTestUser(t, manager, owner, "binding-cookie", "binding-cookie@example.test", "Cookie", "subscriber")
	configureTestLoginProvider(t, s, "github", "binding-client", "binding-secret")
	// A configured cookie duration longer than this session must not extend it.
	s.config.AdminSessionTTL = 24 * time.Hour
	response := serveContentAPI(h, cookie, http.MethodPost, "https://example.test/api/v1/social/oauth-bindings/github/start", "{}", map[string]string{
		"Content-Type": "application/json", "Origin": "https://example.test", "X-CSRF-Token": principal.CSRFToken,
	})
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	var renewed *http.Cookie
	for _, c := range response.Result().Cookies() {
		if c.Name == auth.CookieName {
			renewed = c
		}
	}
	if renewed == nil || renewed.Value != cookie.Value || renewed.SameSite != http.SameSiteLaxMode || !renewed.HttpOnly || !renewed.Secure || renewed.Path != "/" || renewed.MaxAge <= 0 || renewed.MaxAge > int(time.Until(principal.ExpiresAt).Seconds())+1 {
		t.Fatalf("binding cookie is missing, unsafe, or exceeds session expiry: %+v", renewed)
	}
	fresh, err := manager.ResolveSession(t.Context(), cookie.Value)
	if err != nil || !fresh.ExpiresAt.Equal(principal.ExpiresAt) || !fresh.CreatedAt.Equal(principal.CreatedAt) || fresh.CSRFToken != principal.CSRFToken {
		t.Fatalf("binding start replaced or extended the server session: %v", err)
	}
	denied := serveContentAPI(h, cookie, http.MethodPost, "https://example.test/api/v1/social/oauth-bindings/github/start", "{}", map[string]string{"Origin": "https://attacker.test", "X-CSRF-Token": principal.CSRFToken})
	if denied.Code != http.StatusForbidden || len(denied.Result().Cookies()) != 0 {
		t.Fatal("cross-site binding refreshed cookies", denied.Code)
	}
}

func startOAuthSessionBinding(t *testing.T, handler http.Handler, cookie *http.Cookie, principal auth.Principal) (string, *http.Cookie) {
	t.Helper()
	response := serveContentAPI(handler, cookie, http.MethodPost, "https://example.test/api/v1/social/oauth-bindings/github/start", "{}", map[string]string{
		"Content-Type": "application/json", "Origin": "https://example.test", "X-CSRF-Token": principal.CSRFToken,
	})
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	var result struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	redirect, err := url.Parse(result.URL)
	if err != nil || redirect.Query().Get("state") == "" {
		t.Fatal("missing OAuth state", err)
	}
	for _, c := range response.Result().Cookies() {
		if c.Name == accessBrowserCookie {
			return "https://example.test/auth/github/callback?code=fixture&state=" + url.QueryEscape(redirect.Query().Get("state")), c
		}
	}
	t.Fatal("missing browser cookie")
	return "", nil
}
