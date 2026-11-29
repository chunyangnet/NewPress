package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

func TestAccountAccessOriginValidation(t *testing.T) {
	_, handler, _, _, _, _ := newPersistentAdminTestServer(t)
	for _, path := range []string{
		"/api/v1/social/access/request", "/api/v1/social/access/complete",
		"/api/v1/social/access/code", "/api/v1/social/access/code-login",
		"/api/v1/social/access/register", "/api/v1/social/access/bind",
		"/api/v1/verification/challenge", "/api/v1/verification/verify",
	} {
		for _, tc := range []struct {
			name    string
			headers http.Header
			allowed bool
		}{
			{"origin", http.Header{"Origin": {"https://example.test"}}, true},
			{"article referer", http.Header{"Referer": {"https://example.test/posts/example"}, "Sec-Fetch-Site": {"same-origin"}}, true},
			{"access page referer", http.Header{"Referer": {"https://example.test/account/access/"}}, true},
			{"missing source", http.Header{}, false},
			{"metadata alone", http.Header{"Sec-Fetch-Site": {"same-origin"}}, false},
			{"foreign referer", http.Header{"Referer": {"https://attacker.test/"}}, false},
			{"same-site subdomain", http.Header{"Referer": {"https://other.example.test/"}, "Sec-Fetch-Site": {"same-site"}}, false},
			{"foreign origin with local referer", http.Header{"Origin": {"https://attacker.test"}, "Referer": {"https://example.test/"}}, false},
			{"null origin with local referer", http.Header{"Origin": {"null"}, "Referer": {"https://example.test/"}}, false},
			{"empty origin with local referer", http.Header{"Origin": {""}, "Referer": {"https://example.test/"}}, false},
			{"duplicate origin", http.Header{"Origin": {"https://example.test", "https://attacker.test"}}, false},
			{"duplicate referer", http.Header{"Referer": {"https://example.test/", "https://attacker.test/"}}, false},
			{"referer credentials", http.Header{"Referer": {"https://attacker@example.test/"}}, false},
			{"referer fragment", http.Header{"Referer": {"https://example.test/#fragment"}}, false},
			{"cross-site metadata", http.Header{"Referer": {"https://example.test/"}, "Sec-Fetch-Site": {"cross-site"}}, false},
			{"duplicate metadata", http.Header{"Referer": {"https://example.test/"}, "Sec-Fetch-Site": {"same-origin", "cross-site"}}, false},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				// An unknown field proves valid sources reach strict body validation
				// without creating accounts, sending codes or consuming challenges.
				r := httptest.NewRequest(http.MethodPost, "https://example.test"+path, strings.NewReader(`{"unexpected":true}`))
				r.Header = tc.headers.Clone()
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				want := http.StatusForbidden
				if tc.allowed {
					want = http.StatusBadRequest
				}
				if w.Code != want || strings.Contains(w.Body.String(), "auth.origin_invalid") == tc.allowed {
					t.Fatalf("HTTP %d, want %d: %s", w.Code, want, w.Body.String())
				}
			})
		}
	}
}

func TestRegistrationWithArticleRefererCreatesSession(t *testing.T) {
	s, handler, manager, _, _, _ := newPersistentAdminTestServer(t)
	policy := site.DefaultRegistrationPolicy()
	policy.Fields.Email = "hidden"
	policy.EmailVerification = false
	setEnhancedRegistration(t, s, "open", policy)
	cookie := registrationBrowser(t, handler)
	requestID, err := auth.RandomCredential()
	if err != nil {
		t.Fatal(err)
	}
	input := registrationInput{
		RequestID: requestID, Username: "article-reader", DisplayName: "评论读者",
		Password: "Registration password 2026", ConfirmPassword: "Registration password 2026",
	}
	response := serveContentAPI(handler, cookie, http.MethodPost, "https://example.test/api/v1/social/access/register", registrationBody(t, input), map[string]string{
		"Content-Type": "application/json", "Referer": "https://example.test/posts/example", "Sec-Fetch-Site": "same-origin",
	})
	if response.Code != http.StatusOK {
		t.Fatalf("registration failed: HTTP %d %s", response.Code, response.Body.String())
	}
	for _, sessionCookie := range response.Result().Cookies() {
		if sessionCookie.Name != auth.CookieName {
			continue
		}
		principal, ok := manager.ValidateSessionContext(t.Context(), sessionCookie.Value)
		if !ok || principal.Username != input.Username || principal.UserID == 0 || principal.Can(auth.CapabilityUsersManage) {
			t.Fatal("registration did not create a reader session")
		}
		return
	}
	t.Fatal("registration did not issue a session cookie")
}
