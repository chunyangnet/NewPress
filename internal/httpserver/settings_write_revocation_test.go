package httpserver

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
	"newpress.local/newpress/internal/theme"
)

func serveWriteAuthorityRequest(t *testing.T, handler http.Handler, request *http.Request) (response *httptest.ResponseRecorder, aborted bool) {
	t.Helper()
	response = httptest.NewRecorder()
	defer func() {
		if recovered := recover(); recovered != nil {
			if recovered != http.ErrAbortHandler {
				panic(recovered)
			}
			aborted = true
		}
	}()
	handler.ServeHTTP(response, request)
	return response, false
}

// Each action changes a non-default value so a successful no-op cannot hide a
// missing authority barrier. Imports contain the original default settings.
func settingsAuthorityRequest(t *testing.T, s *Server, area, action string, cookie *http.Cookie, actor auth.Principal) *http.Request {
	t.Helper()
	var exported bytes.Buffer
	var revision string
	var fields url.Values
	if area == "settings" {
		if err := s.siteSettings.Export(&exported); err != nil {
			t.Fatal(err)
		}
		before := s.siteSettings.Snapshot()
		candidate := before.Settings
		candidate.Identity.Title = "Authority before"
		seeded, invalid, err := s.siteSettings.Save(before.Revision, candidate)
		if err != nil || len(invalid) != 0 {
			t.Fatalf("seed site settings: %v %v", invalid, err)
		}
		revision = seeded.Revision
		fields = siteSettingsForm(seeded, actor.CSRFToken)
		fields.Set("site_title", "Authority after")
	} else {
		if err := s.themes.ExportSettings(&exported); err != nil {
			t.Fatal(err)
		}
		before := s.themes.SettingsSnapshot()
		before.Values["paper_color"] = "#123456"
		seeded, invalid, err := s.themes.SaveSettingsRevision(before.Revision, before.Values)
		if err != nil || len(invalid) != 0 {
			t.Fatalf("seed appearance: %v %v", invalid, err)
		}
		revision = seeded.Revision
		fields = url.Values{}
		for key, value := range seeded.Values {
			fields.Set(key, fmt.Sprint(value))
		}
		fields.Set("paper_color", "#654321")
	}
	if action != "save" {
		fields = url.Values{}
	}
	fields.Set("action", action)
	fields.Set("revision", revision)
	fields.Set("csrf_token", actor.CSRFToken)
	endpoint := "https://example.test/admin/" + area + "/"
	var request *http.Request
	if action == "import" {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for key, entries := range fields {
			if err := form.WriteField(key, entries[0]); err != nil {
				t.Fatal(err)
			}
		}
		file, err := form.CreateFormFile("settings_file", "settings.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(exported.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		request = httptest.NewRequest(http.MethodPost, endpoint, &body)
		request.Header.Set("Content-Type", form.FormDataContentType())
	} else {
		request = httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(fields.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	request.Header.Set("Origin", "https://example.test")
	request.AddCookie(cookie)
	t.Cleanup(func() {
		if request.MultipartForm != nil {
			_ = request.MultipartForm.RemoveAll()
		}
	})
	return request
}

func TestSettingsWritesRecheckOriginalAuthorityAfterBody(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, action := range []string{"save", "reset", "import"} {
			for _, change := range []string{"permission", "logout", "logout-with-fallback", "suspension", "cancel", "allowed"} {
				t.Run(area+"/"+action+"/"+change, func(t *testing.T) {
					s, handler, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "settings-actor", "settings-actor@example.test", "Settings actor", "administrator")
					request := settingsAuthorityRequest(t, s, area, action, cookie, actor)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					request = request.WithContext(ctx)
					if change == "logout-with-fallback" {
						request.AddCookie(ownerCookie)
					}
					beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					changed := false
					request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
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
					}}
					response, aborted := serveWriteAuthorityRequest(t, handler, request)
					afterSite, afterTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					if !changed {
						t.Fatal("fixture did not reach body authorization boundary")
					}
					if change == "cancel" {
						if !aborted || !reflect.DeepEqual(beforeSite, afterSite) || !reflect.DeepEqual(beforeTheme, afterTheme) {
							t.Fatalf("cancelled request was not aborted before settings mutation: aborted=%v", aborted)
						}
						return
					}
					if aborted {
						t.Fatal("live request was unexpectedly aborted")
					}
					if change == "allowed" {
						wantNotice := map[string]string{"save": "saved", "reset": "reset", "import": "imported"}[action]
						if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/admin/"+area+"/?notice="+wantNotice {
							t.Fatalf("authorized settings write failed: status=%d body=%s", response.Code, response.Body.String())
						}
						if area == "settings" && (reflect.DeepEqual(beforeSite, afterSite) || !reflect.DeepEqual(beforeTheme, afterTheme)) || area == "appearance" && (reflect.DeepEqual(beforeTheme, afterTheme) || !reflect.DeepEqual(beforeSite, afterSite)) {
							t.Fatal("authorized request did not change exactly its settings area")
						}
						return
					}
					want := http.StatusSeeOther
					if change == "permission" {
						want = http.StatusForbidden
					} else if !strings.HasPrefix(response.Header().Get("Location"), "/admin/login/") {
						t.Error("revoked original session did not redirect to login")
					}
					if response.Code != want || !reflect.DeepEqual(beforeSite, afterSite) || !reflect.DeepEqual(beforeTheme, afterTheme) {
						t.Fatalf("revoked request wrote settings: status=%d site_changed=%v theme_changed=%v", response.Code, !reflect.DeepEqual(beforeSite, afterSite), !reflect.DeepEqual(beforeTheme, afterTheme))
					}
				})
			}
		}
	}
}

func TestSettingsWritesPreservePersistedStateAfterRevocation(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, action := range []string{"save", "reset", "import"} {
			t.Run(area+"/"+action, func(t *testing.T) {
				base, _, manager, repository, cookie, actor := newPersistentAdminTestServer(t)
				sitePath, themeDir := filepath.Join(t.TempDir(), "site-settings.json"), t.TempDir()
				settings, err := site.NewManager(sitePath, base.siteSettings.Snapshot().Settings)
				if err != nil {
					t.Fatal(err)
				}
				newThemes := func() *theme.Manager {
					themes := theme.NewManager(filepath.Join("..", "..", "themes"), "chunnel", theme.WithSettingsDir(themeDir))
					if err := themes.Load(); err != nil {
						t.Fatal(err)
					}
					return themes
				}
				s := NewWithSiteSettings(base.config, repository, newThemes(), base.plugins, settings, manager)
				request := settingsAuthorityRequest(t, s, area, action, cookie, actor)
				beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
				path := sitePath
				if area == "appearance" {
					path = filepath.Join(themeDir, "chunnel.json")
				}
				beforeBytes, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				}}
				response := httptest.NewRecorder()
				s.routes().ServeHTTP(response, request)
				afterBytes, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				reloadedSite, err := site.NewManager(sitePath, site.DefaultSettings("Fallback", "Fallback"))
				if err != nil {
					t.Fatal(err)
				}
				if response.Code != http.StatusSeeOther || !strings.HasPrefix(response.Header().Get("Location"), "/admin/login/") || !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(beforeSite, reloadedSite.Snapshot()) || !reflect.DeepEqual(beforeTheme, newThemes().SettingsSnapshot()) {
					t.Fatalf("revoked request changed durable settings: status=%d bytes_changed=%v", response.Code, !bytes.Equal(beforeBytes, afterBytes))
				}
			})
		}
	}
}
