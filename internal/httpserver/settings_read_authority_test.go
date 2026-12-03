package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

type settingsPageReadRepository struct {
	content.Repository
	afterList func()
}

func (r *settingsPageReadRepository) ListAdmin(ctx context.Context, query content.AdminQuery) (content.AdminList, error) {
	result, err := r.Repository.ListAdmin(ctx, query)
	if r.afterList != nil {
		after := r.afterList
		r.afterList = nil
		after()
	}
	return result, err
}

const settingsPagePrivateMarker = "PRIVATE-SETTINGS-READ-"

// The default category has not been published; the custom HTML component is
// explicitly hidden. Neither marker should appear on the public home page.
func seedPrivateSettingsPage(t *testing.T, s *Server, area, suffix string) {
	t.Helper()
	marker := settingsPagePrivateMarker + suffix
	if area == "settings" {
		before := s.siteSettings.Snapshot()
		candidate := before.Settings
		candidate.Writing.DefaultCategory = marker
		if _, fields, err := s.siteSettings.Save(before.Revision, candidate); err != nil || len(fields) != 0 {
			t.Fatalf("seed private site setting: %v %v", fields, err)
		}
		return
	}
	before := s.themes.SettingsSnapshot()
	before.Values["home_custom_blocks"] = fmt.Sprintf(
		"[{\"key\":\"custom_private\",\"title\":\"Pending component\",\"html\":\"<p>%s</p>\",\"surface\":false,\"visibility\":\"hidden\"}]", marker)
	if _, fields, err := s.themes.SaveSettingsRevision(before.Revision, before.Values); err != nil || len(fields) != 0 {
		t.Fatalf("seed hidden appearance setting: %v %v", fields, err)
	}
}

func settingsPageReadRequest(t *testing.T, s *Server, area, boundary string, cookie *http.Cookie, actor auth.Principal) *http.Request {
	t.Helper()
	endpoint := "https://example.test/admin/" + area + "/"
	if boundary == "view-get" {
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		request.AddCookie(cookie)
		return request
	}
	body, contentType := "invalid=%zz", "application/x-www-form-urlencoded"
	if strings.Contains(boundary, "multipart") {
		contentType = "multipart/form-data; boundary=settings-read-boundary"
		body = "--settings-read-boundary\r\nContent-Disposition: form-data; name=\"settings_file\"; filename=\"settings.json\"\r\nContent-Type: application/json\r\n\r\n{\"unfinished\":true}"
	} else if boundary == "body-oversized-error" {
		body = "invalid=" + strings.Repeat("x", siteSettingsRequestMaxBytes)
	} else if boundary == "view-validation-error" {
		var fields url.Values
		if area == "settings" {
			fields = siteSettingsForm(s.siteSettings.Snapshot(), actor.CSRFToken)
			fields.Set("site_title", "")
		} else {
			before := s.themes.SettingsSnapshot()
			fields = url.Values{"action": {"save"}, "csrf_token": {actor.CSRFToken}, "revision": {before.Revision}}
			for key, value := range before.Values {
				fields.Set(key, fmt.Sprint(value))
			}
			fields.Set("paper_color", "invalid-color")
		}
		body = fields.Encode()
	}
	request := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Origin", "https://example.test")
	request.AddCookie(cookie)
	t.Cleanup(func() {
		if request.MultipartForm != nil {
			_ = request.MultipartForm.RemoveAll()
		}
	})
	return request
}

func TestSettingsPagesRecheckPrivateOutput(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, boundary := range []string{"body-urlencoded-error", "body-multipart-error", "body-oversized-error", "view-get", "view-validation-error", "view-multipart-error"} {
			for _, change := range []string{"permission", "logout", "logout-with-fallback", "suspension", "cancel", "allowed"} {
				t.Run(area+"/"+boundary+"/"+change, func(t *testing.T) {
					s, handler, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "settings-page-reader", "settings-page-reader@example.test", "Settings reader", "administrator")
					seedPrivateSettingsPage(t, s, area, "BEFORE")
					request := settingsPageReadRequest(t, s, area, boundary, cookie, actor)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					request = request.WithContext(ctx)
					if change == "logout-with-fallback" {
						request.AddCookie(ownerCookie)
					}
					beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					changed := false
					changeAuthority := func() {
						changed = true
						switch change {
						case "cancel":
							cancel()
						case "logout", "logout-with-fallback":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Fatal(err)
							}
						case "permission", "suspension":
							status, role := user.Status, "editor"
							if change == "suspension" {
								status, role = auth.UserStatusSuspended, "administrator"
							}
							if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: status, RoleSlugs: []string{role}}); err != nil {
								t.Fatal(err)
							}
						}
						// Another administrator commits a new setting after authority changes.
						seedPrivateSettingsPage(t, s, area, "AFTER")
						beforeSite, beforeTheme = s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					}
					if strings.HasPrefix(boundary, "body-") {
						request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: changeAuthority}
					} else {
						s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: changeAuthority}
					}
					response, aborted := serveWriteAuthorityRequest(t, handler, request)
					if !changed {
						t.Fatal("fixture did not reach the private settings boundary")
					}
					if !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
						t.Fatal("read or validation failure mutated settings")
					}
					body := response.Body.String()
					if change == "allowed" {
						want := http.StatusBadRequest
						if boundary == "view-get" {
							want = http.StatusOK
						} else if boundary == "view-validation-error" {
							want = http.StatusUnprocessableEntity
						}
						if aborted || response.Code != want || !strings.Contains(body, settingsPagePrivateMarker) {
							t.Fatalf("authorized settings response failed: status=%d aborted=%v marker=%v", response.Code, aborted, strings.Contains(body, settingsPagePrivateMarker))
						}
						if strings.HasPrefix(boundary, "body-") && !strings.Contains(body, settingsPagePrivateMarker+"AFTER") {
							t.Fatal("parse-error control did not render the newly committed settings")
						}
					} else {
						if strings.Contains(body, settingsPagePrivateMarker) || strings.Contains(body, "id=\"site-settings-form\"") || strings.Contains(body, "id=\"theme-settings-form\"") {
							t.Fatalf("revoked request disclosed private settings: status=%d aborted=%v", response.Code, aborted)
						}
						if change == "cancel" {
							if !aborted || response.Body.Len() != 0 {
								t.Fatal("cancelled settings response was not aborted before output")
							}
						} else {
							want := http.StatusSeeOther
							if change == "permission" {
								want = http.StatusForbidden
							} else if !strings.HasPrefix(response.Header().Get("Location"), "/admin/login/") {
								t.Error("revoked original session did not redirect to login")
							}
							if aborted || response.Code != want {
								t.Fatalf("unexpected authority failure: status=%d aborted=%v", response.Code, aborted)
							}
						}
					}
					public := httptest.NewRecorder()
					handler.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "https://example.test/", nil))
					if public.Code != http.StatusOK || strings.Contains(public.Body.String(), settingsPagePrivateMarker) {
						t.Fatal("fixture marker is not isolated from the public home page")
					}
				})
			}
		}
	}
}
