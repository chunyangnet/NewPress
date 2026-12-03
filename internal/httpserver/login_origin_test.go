package httpserver

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/config"
)

func TestRequestOriginBrowserSameOriginWithDifferentPublicURL(t *testing.T) {
	s := &Server{config: config.Config{PublicURL: "https://canonical.example.test"}}
	for _, tc := range []struct {
		name    string
		headers http.Header
		want    bool
	}{
		{"browser origin", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"same-origin"}}, true},
		{"browser referer", http.Header{"Referer": {"https://www.example.test:8443/admin/login/"}, "Sec-Fetch-Site": {"same-origin"}}, true},
		{"foreign origin despite metadata", http.Header{"Origin": {"https://attacker.test"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"foreign referer despite metadata", http.Header{"Referer": {"https://attacker.test/account/"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"origin without metadata", http.Header{"Origin": {"https://www.example.test:8443"}}, false},
		{"referer without metadata", http.Header{"Referer": {"https://www.example.test:8443/admin/"}}, false},
		{"same-site is not same-origin", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"same-site"}}, false},
		{"cross-site", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"cross-site"}}, false},
		{"none is not same-origin", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"none"}}, false},
		{"null origin", http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"empty origin", http.Header{"Origin": {""}, "Referer": {"https://www.example.test:8443/"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"origin with path", http.Header{"Origin": {"https://www.example.test:8443/path"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"origin with credentials", http.Header{"Origin": {"https://user@www.example.test:8443"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"referer with fragment", http.Header{"Referer": {"https://www.example.test:8443/#fragment"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"duplicate origin", http.Header{"Origin": {"https://www.example.test:8443", "https://canonical.example.test"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"duplicate referer", http.Header{"Origin": {"https://www.example.test:8443"}, "Referer": {"https://www.example.test:8443/", "https://canonical.example.test/"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"duplicate metadata", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"same-origin", "cross-site"}}, false},
		{"combined metadata", http.Header{"Origin": {"https://www.example.test:8443"}, "Sec-Fetch-Site": {"same-origin, cross-site"}}, false},
		{"metadata without source", http.Header{"Sec-Fetch-Site": {"same-origin"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// TLS may terminate at a proxy, but its Host must preserve the
			// actual browser authority when PublicURL does not match it.
			r := httptest.NewRequest(http.MethodPost, "http://www.example.test:8443/api/v1/social/login", nil)
			r.Header = tc.headers.Clone()
			r.Header.Set("X-Forwarded-Host", "attacker.test")
			r.Header.Set("X-Forwarded-Proto", "https")
			if got := s.sameOriginPublicWrite(r); got != tc.want {
				t.Fatalf("public source allowed = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestLoginSameOriginWithDifferentPublicURL(t *testing.T) {
	s, handler, manager, _, _, _ := newPersistentAdminTestServer(t)
	s.config.PublicURL = "https://canonical.example.test"
	for _, path := range []string{"/admin/login/", "/api/v1/social/login"} {
		t.Run(path, func(t *testing.T) {
			body, mediaType, want := `{"username":"owner","password":"Persistent owner password 2026"}`, "application/json", http.StatusOK
			if path == "/admin/login/" {
				body = url.Values{"username": {"owner"}, "password": {"Persistent owner password 2026"}}.Encode()
				mediaType, want = "application/x-www-form-urlencoded", http.StatusSeeOther
			}
			r := httptest.NewRequest(http.MethodPost, "http://www.example.test:8443"+path, strings.NewReader(body))
			r.Header.Set("Content-Type", mediaType)
			r.Header.Set("Origin", "https://www.example.test:8443")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("same-origin login: HTTP %d, want %d: %s", w.Code, want, w.Body.String())
			}
			var cookie *http.Cookie
			for _, c := range w.Result().Cookies() {
				if c.Name == auth.CookieName {
					cookie = c
				}
			}
			if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("invalid session cookie: %+v", cookie)
			}
			principal, ok := manager.ValidateSessionContext(t.Context(), cookie.Value)
			if !ok || principal.Username != "owner" {
				t.Fatal("login did not establish the expected session")
			}
			for _, csrf := range []string{"invalid", principal.CSRFToken} {
				logout := httptest.NewRequest(http.MethodPost, "http://www.example.test:8443/api/v1/social/logout", strings.NewReader(`{}`))
				logout.AddCookie(cookie)
				logout.Header.Set("Content-Type", "application/json")
				logout.Header.Set("Origin", "https://www.example.test:8443")
				logout.Header.Set("Sec-Fetch-Site", "same-origin")
				logout.Header.Set("X-CSRF-Token", csrf)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, logout)
				status := http.StatusOK
				if csrf == "invalid" {
					status = http.StatusForbidden
				}
				if response.Code != status {
					t.Fatalf("logout: HTTP %d, want %d: %s", response.Code, status, response.Body.String())
				}
				if _, valid := manager.ValidateSessionContext(t.Context(), cookie.Value); valid != (csrf == "invalid") {
					t.Fatal("logout did not enforce CSRF before revoking the session")
				}
			}
		})
	}
}

func TestAccountAccessSameOriginWithDifferentPublicURL(t *testing.T) {
	s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
	s.config.PublicURL = "http://localhost:8080"
	for _, path := range []string{
		"/api/v1/social/access/request", "/api/v1/social/access/complete",
		"/api/v1/social/access/code", "/api/v1/social/access/code-login",
		"/api/v1/social/access/register", "/api/v1/social/access/bind",
		"/api/v1/verification/challenge", "/api/v1/verification/verify",
	} {
		t.Run(path, func(t *testing.T) {
			// Unknown input must reach strict validation without creating an
			// account, sending a code or consuming a verification challenge.
			r := httptest.NewRequest(http.MethodPost, "http://www.example.test:8443"+path, strings.NewReader(`{"unexpected":true}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://www.example.test:8443")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "auth.origin_invalid") {
				t.Fatalf("valid source did not reach input validation: HTTP %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
