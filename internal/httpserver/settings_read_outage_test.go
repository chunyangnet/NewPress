package httpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
)

func newSettingsPageSessionServer(t *testing.T) (*Server, http.Handler, *auth.Manager, *observedSessionStore, *http.Cookie, auth.Principal) {
	t.Helper()
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	sessions := &observedSessionStore{SessionStore: auth.NewMemorySessionStore()}
	users, err := auth.NewFileUserStore("")
	if err != nil {
		t.Fatal(err)
	}
	const password = "Settings page authority fixture 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: users, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	token, actor, err := manager.AuthenticateContext(t.Context(), "settings-page-session", "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	s.auth = manager
	s.mediaUsage.SetProfiles(manager)
	return s, s.routes(), manager, sessions, &http.Cookie{Name: auth.CookieName, Value: token}, actor
}

func TestSettingsPagesSessionOutagePreservesCookie(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, boundary := range []string{"body-urlencoded-error", "body-multipart-error", "body-oversized-error", "view-get", "view-validation-error", "view-multipart-error"} {
			t.Run(area+"/"+boundary, func(t *testing.T) {
				s, handler, _, sessions, cookie, actor := newSettingsPageSessionServer(t)
				seedPrivateSettingsPage(t, s, area, "OUTAGE")
				request := settingsPageReadRequest(t, s, area, boundary, cookie, actor)
				var payload []byte
				if request.Body != nil {
					var err error
					payload, err = io.ReadAll(request.Body)
					if err != nil {
						t.Fatal(err)
					}
					_ = request.Body.Close()
					request.Body = io.NopCloser(bytes.NewReader(payload))
				}
				retry := request.Clone(t.Context())
				if request.Body != nil {
					retry.Body = io.NopCloser(bytes.NewReader(payload))
				}
				t.Cleanup(func() {
					if retry.MultipartForm != nil {
						_ = retry.MultipartForm.RemoveAll()
					}
				})
				beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
				const privateError = "private settings page session storage details"
				changed := false
				outage := func() {
					changed = true
					sessions.getErr = errors.New(privateError)
				}
				viewReads := 0
				if strings.HasPrefix(boundary, "body-") {
					request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: outage}
					s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: func() { viewReads++ }}
				} else {
					s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: outage}
				}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				if !changed || aborted || response.Code != http.StatusServiceUnavailable || response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Length") != "" || strings.Contains(response.Body.String(), privateError) || strings.Contains(response.Body.String(), settingsPagePrivateMarker) || !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
					t.Fatalf("outage did not prevent private settings output: status=%d changed=%v aborted=%v", response.Code, changed, aborted)
				}
				if strings.HasPrefix(boundary, "body-") && viewReads != 0 {
					t.Fatal("body outage reached private view-data loading")
				}
				sessions.getErr = nil
				beforeGets := sessions.gets
				response = httptest.NewRecorder()
				handler.ServeHTTP(response, retry)
				want := http.StatusBadRequest
				if boundary == "view-get" {
					want = http.StatusOK
				} else if boundary == "view-validation-error" {
					want = http.StatusUnprocessableEntity
				}
				if response.Code != want || !strings.Contains(response.Body.String(), settingsPagePrivateMarker) || response.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("original session failed to recover: %d", response.Code)
				}
				t.Logf("recovered settings page authority lookups: area=%s boundary=%s count=%d", area, boundary, sessions.gets-beforeGets)
			})
		}
	}
}

type settingsPageHeaderWriter struct {
	http.ResponseWriter
	beforeHeader func()
}

func (w *settingsPageHeaderWriter) WriteHeader(status int) {
	if status == http.StatusOK && w.beforeHeader != nil {
		before := w.beforeHeader
		w.beforeHeader = nil
		before()
	}
	w.ResponseWriter.WriteHeader(status)
}

func TestSettingsPagesAbortRevokedOutputAfterHeaders(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, change := range []string{"logout", "logout-with-fallback", "permission", "cancel", "outage"} {
			t.Run(area+"/"+change, func(t *testing.T) {
				s, handler, manager, sessions, ownerCookie, owner := newSettingsPageSessionServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "settings-stream-reader", "settings-stream-reader@example.test", "Settings stream", "administrator")
				seedPrivateSettingsPage(t, s, area, "OUTPUT")
				request := settingsPageReadRequest(t, s, area, "view-get", cookie, actor)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(ctx)
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
				changed := false
				wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					handler.ServeHTTP(&settingsPageHeaderWriter{ResponseWriter: w, beforeHeader: func() {
						changed = true
						switch change {
						case "logout", "logout-with-fallback":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Fatal(err)
							}
						case "permission":
							if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: user.Status, RoleSlugs: []string{"editor"}}); err != nil {
								t.Fatal(err)
							}
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("private late settings storage details")
						}
					}}, r)
				})
				response, aborted := serveWriteAuthorityRequest(t, wrapped, request)
				if !changed || !aborted || response.Code != http.StatusOK || response.Body.Len() != 0 || response.Header().Get("Set-Cookie") != "" || !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
					t.Fatalf("late revocation leaked a settings payload: changed=%v aborted=%v status=%d bytes=%d", changed, aborted, response.Code, response.Body.Len())
				}
			})
		}
	}
}
