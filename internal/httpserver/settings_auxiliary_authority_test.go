package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

func settingsAuxiliaryRequest(t *testing.T, s *Server, route string, cookie *http.Cookie, actor auth.Principal) *http.Request {
	t.Helper()
	if area, action, ok := strings.Cut(route, "/"); ok {
		return settingsAuthorityRequest(t, s, area, action, cookie, actor)
	}
	method, endpoint, body, contentType := "POST", "", "", "application/x-www-form-urlencoded"
	switch route {
	case "layout":
		snapshot := s.themes.SettingsSnapshot()
		fields := url.Values{"revision": {snapshot.Revision}, "csrf_token": {actor.CSRFToken}}
		for key, value := range snapshot.Values {
			fields.Set(key, fmt.Sprint(value))
		}
		fields.Set("paper_color", "#654321")
		endpoint, body = "/admin/appearance/layout/", fields.Encode()
	case "modules-form":
		endpoint, body = "/admin/modules/", url.Values{"revision": {s.siteSettings.Snapshot().Revision}, "csrf_token": {actor.CSRFToken}}.Encode()
	case "modules-api":
		method, endpoint, contentType = "PATCH", "/api/v1/admin/modules", "application/json"
		body = fmt.Sprintf(`{"revision":%q,"modules":{"feedback":false}}`, s.siteSettings.Snapshot().Revision)
	case "registration-policy":
		endpoint, contentType = "/api/v1/admin/registration-codes/policy", "application/json"
		body = fmt.Sprintf(`{"revision":%q,"mode":"required","code_url":"/get-code/"}`, s.siteSettings.Snapshot().Revision)
	default:
		t.Fatal("unknown route", route)
	}
	r := httptest.NewRequest(method, "https://example.test"+endpoint, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Origin", "https://example.test")
	if contentType == "application/json" {
		r.Header.Set("X-CSRF-Token", actor.CSRFToken)
	}
	r.AddCookie(cookie)
	return r
}

func installSettingsAuthorityGuard(s *Server, route string, guard func() (func(), map[string]string, error)) {
	if route == "layout" || strings.HasPrefix(route, "appearance/") {
		s.themes.SetSaveGuard(func(map[string]any) (func(), map[string]string, error) { return guard() })
	} else {
		s.siteSettings.SetSaveGuard(func(site.Settings) (func(), map[string]string, error) { return guard() })
	}
}

func TestSettingsAuxiliaryWritesRecheckAuthority(t *testing.T) {
	for _, route := range []string{"layout", "modules-form", "modules-api", "registration-policy"} {
		for _, boundary := range []string{"body", "guard"} {
			for _, change := range []string{"logout", "fallback", "outage", "cancel", "allowed"} {
				t.Run(route+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, h, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
					r := settingsAuxiliaryRequest(t, s, route, cookie, actor)
					if change == "fallback" {
						_, other, _ := createAndLoginTestUser(t, manager, actor, "fallback-settings", "fallback-settings@example.test", "Fallback", "administrator")
						r.AddCookie(other)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r = r.WithContext(ctx)
					beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					reached := false
					changeAuthority := func() {
						reached = true
						switch change {
						case "logout", "fallback":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Fatal(err)
							}
						case "outage":
							sessions.getErr = errors.New("private-settings-outage")
						case "cancel":
							cancel()
						}
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: changeAuthority}
					} else {
						installSettingsAuthorityGuard(s, route, func() (func(), map[string]string, error) { changeAuthority(); return func() {}, nil, nil })
					}
					w, aborted := serveWriteAuthorityRequest(t, h, r)
					afterSite, afterTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					if !reached {
						t.Fatal("fixture boundary not reached", w.Code, w.Body.String())
					}
					if change == "allowed" {
						want := 303
						if strings.HasPrefix(r.URL.Path, "/api/") {
							want = 200
						}
						if aborted || w.Code != want || reflect.DeepEqual(beforeSite, afterSite) && reflect.DeepEqual(beforeTheme, afterTheme) {
							t.Fatalf("authorized request failed %d %v %s", w.Code, aborted, w.Body.String())
						}
						return
					}
					if !reflect.DeepEqual(beforeSite, afterSite) || !reflect.DeepEqual(beforeTheme, afterTheme) {
						t.Error("revoked auxiliary settings changed")
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Error("cancelled request completed")
						}
						return
					}
					want := 401
					if change == "outage" {
						want = 503
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "private-settings-outage") {
						t.Fatalf("stale auxiliary response %d %v", w.Code, aborted)
					}
				})
			}
		}
	}
}

func TestSettingsCommittedResponseAuthority(t *testing.T) {
	for _, route := range []string{"settings/save", "settings/reset", "settings/import", "appearance/save", "appearance/reset", "appearance/import", "layout", "modules-form", "modules-api", "registration-policy"} {
		for _, change := range []string{"logout", "outage", "cancel", "allowed"} {
			t.Run(route+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, h, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
				r := settingsAuxiliaryRequest(t, s, route, cookie, actor)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r = r.WithContext(ctx)
				beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
				released := false
				installSettingsAuthorityGuard(s, route, func() (func(), map[string]string, error) {
					return func() {
						released = true
						switch change {
						case "logout":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Fatal(err)
							}
						case "outage":
							sessions.getErr = errors.New("private-post-commit-outage")
						case "cancel":
							cancel()
						}
					}, nil, nil
				})
				w, aborted := serveWriteAuthorityRequest(t, h, r)
				if !released || reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) && reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
					t.Fatal("write did not commit before revocation", w.Code, w.Body.String())
				}
				if change == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Error("cancelled output leaked")
					}
					return
				}
				want := 401
				if change == "outage" {
					want = 503
				}
				if change == "allowed" {
					want = 303
					if strings.HasPrefix(r.URL.Path, "/api/") {
						want = 200
					}
				}
				if aborted || w.Code != want || change != "allowed" && strings.Contains(w.Header().Get("Location"), "notice=") {
					t.Fatal("stale successful response", w.Code, aborted)
				}
			})
		}
	}
}

func TestSettingsAppearanceImportRejectedResources(t *testing.T) {
	for _, outcome := range []string{"invalid-reference", "conflict"} {
		t.Run(outcome, func(t *testing.T) {
			s, h, _, _, cookie, actor := newPersistentAdminTestServer(t)
			r := settingsAuthorityRequest(t, s, "appearance", "import", cookie, actor)
			if outcome == "conflict" {
				current := s.themes.SettingsSnapshot()
				current.Values["paper_color"] = "#abcdef"
				if _, fields, err := s.themes.SaveSettingsRevision(current.Revision, current.Values); err != nil || len(fields) > 0 {
					t.Fatal(fields, err)
				}
			} else {
				s.themes.SetSaveGuard(func(map[string]any) (func(), map[string]string, error) {
					return func() {}, map[string]string{"paper_color": "引用资源不可用"}, nil
				})
			}
			before := s.themes.SettingsSnapshot()
			w, aborted := serveWriteAuthorityRequest(t, h, r)
			want := 422
			if outcome == "conflict" {
				want = 409
			}
			if aborted || w.Code != want || w.Header().Get("Location") != "" || !reflect.DeepEqual(before, s.themes.SettingsSnapshot()) {
				t.Fatal("import incorrectly reported success", w.Code, aborted)
			}
		})
	}
}
