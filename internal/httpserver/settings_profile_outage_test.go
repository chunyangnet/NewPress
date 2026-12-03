package httpserver

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
)

func TestSettingsAndProfileSessionOutageAfterBody(t *testing.T) {
	for _, operation := range []string{"settings/save", "settings/reset", "settings/import", "appearance/save", "appearance/reset", "appearance/import", "profile", "avatar"} {
		t.Run(operation, func(t *testing.T) {
			s, _, _, _, _, _ := newPersistentAdminTestServer(t)
			sessions := &observedSessionStore{SessionStore: auth.NewMemorySessionStore()}
			users, err := auth.NewFileUserStore("")
			if err != nil {
				t.Fatal(err)
			}
			const password = "Settings profile outage fixture 2026"
			hash, err := auth.HashPassword(password)
			if err != nil {
				t.Fatal(err)
			}
			manager, err := auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: users, Sessions: sessions})
			if err != nil {
				t.Fatal(err)
			}
			token, actor, err := manager.AuthenticateContext(t.Context(), "write-outage", "owner", password)
			if err != nil {
				t.Fatal(err)
			}
			user, err := manager.GetUser(t.Context(), actor.UserID)
			if err != nil {
				t.Fatal(err)
			}
			s.auth = manager
			s.mediaUsage.SetProfiles(manager)
			handler := s.routes()
			cookie := &http.Cookie{Name: auth.CookieName, Value: token}
			var request *http.Request
			if area, action, ok := strings.Cut(operation, "/"); ok {
				request = settingsAuthorityRequest(t, s, area, action, cookie, actor)
			} else {
				request = profileAuthorityRequest(t, operation, cookie, actor, user)
			}
			payload, err := io.ReadAll(request.Body)
			if err != nil {
				t.Fatal(err)
			}
			_ = request.Body.Close()
			retry := request.Clone(t.Context())
			retry.Body = io.NopCloser(bytes.NewReader(payload))
			t.Cleanup(func() {
				if retry.MultipartForm != nil {
					_ = retry.MultipartForm.RemoveAll()
				}
			})
			beforeSite, beforeTheme, beforeMedia := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot(), s.media.Snapshot()
			const privateError = "private settings profile session storage details"
			request.Body = &mediaAuthorityBody{ReadCloser: io.NopCloser(bytes.NewReader(payload)), onRead: func() {
				sessions.getErr = errors.New(privateError)
			}}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			updated, err := manager.GetUser(t.Context(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusServiceUnavailable || response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), privateError) || !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) || !reflect.DeepEqual(beforeMedia, s.media.Snapshot()) || !reflect.DeepEqual(user, updated) {
				t.Fatalf("session outage did not stop mutation and preserve the cookie: status=%d", response.Code)
			}
			sessions.getErr = nil
			beforeGets := sessions.gets
			response = httptest.NewRecorder()
			handler.ServeHTTP(response, retry)
			want, wantGets := http.StatusSeeOther, 2
			if operation == "profile" || operation == "avatar" {
				want = http.StatusOK
				wantGets = 3
			}
			if operation == "avatar" {
				wantGets = 4
			}
			lookups := sessions.gets - beforeGets
			validLookups := lookups == wantGets
			if strings.Contains(operation, "/") {
				// Settings also check after resource/lock waits and at commit and
				// output. Bound the work without pinning an obsolete entry-only count.
				validLookups = lookups >= 3 && lookups <= 16
			}
			if response.Code != want || !validLookups {
				t.Fatalf("valid session did not recover with bounded authority lookups: status=%d lookups=%d", response.Code, sessions.gets-beforeGets)
			}
		})
	}
}
