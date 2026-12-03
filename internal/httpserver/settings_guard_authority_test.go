package httpserver

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
	"newpress.local/newpress/internal/theme"
)

// The resource guard runs after form authentication. Revocation there must
// prevent publication, including durable writes and reset/import shortcuts.
func TestSettingsWritesRecheckAfterResourceGuard(t *testing.T) {
	for _, area := range []string{"settings", "appearance"} {
		for _, action := range []string{"save", "reset", "import"} {
			for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "cancel", "allowed"} {
				t.Run(area+"/"+action+"/"+change, func(t *testing.T) {
					t.Parallel()
					base, _, manager, repository, ownerCookie, owner := newPersistentAdminTestServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "guard-actor", "guard@example.test", "Guard actor", "administrator")
					sitePath, themeDir := filepath.Join(t.TempDir(), "site-settings.json"), t.TempDir()
					settings, err := site.NewManager(sitePath, base.siteSettings.Snapshot().Settings)
					if err != nil {
						t.Fatal(err)
					}
					newThemes := func() *theme.Manager {
						m := theme.NewManager(filepath.Join("..", "..", "themes"), "chunnel", theme.WithSettingsDir(themeDir))
						if err := m.Load(); err != nil {
							t.Fatal(err)
						}
						return m
					}
					s := NewWithSiteSettings(base.config, repository, newThemes(), base.plugins, settings, manager)
					r := settingsAuthorityRequest(t, s, area, action, cookie, actor)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r = r.WithContext(ctx)
					if change == "logout-with-fallback" {
						r.AddCookie(ownerCookie)
					}
					beforeSite, beforeTheme := settings.Snapshot(), s.themes.SettingsSnapshot()
					path := sitePath
					if area == "appearance" {
						path = filepath.Join(themeDir, "chunnel.json")
					}
					beforeBytes, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					reached, released := false, false
					guard := func() (func(), map[string]string, error) {
						reached = true
						switch change {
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
						case "cancel":
							cancel()
						}
						return func() { released = true }, nil, nil
					}
					if area == "settings" {
						settings.SetSaveGuard(func(site.Settings) (func(), map[string]string, error) { return guard() })
					} else {
						s.themes.SetSaveGuard(func(map[string]any) (func(), map[string]string, error) { return guard() })
					}
					w, aborted := serveWriteAuthorityRequest(t, s.routes(), r)
					afterBytes, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					afterSite, afterTheme := settings.Snapshot(), s.themes.SettingsSnapshot()
					if !reached || !released {
						t.Fatal("resource boundary or release not reached")
					}
					if change == "allowed" {
						if aborted || w.Code != 303 || bytes.Equal(beforeBytes, afterBytes) {
							t.Fatalf("authorized write failed: %d aborted=%v", w.Code, aborted)
						}
						return
					}
					if !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(beforeSite, afterSite) || !reflect.DeepEqual(beforeTheme, afterTheme) {
						t.Errorf("revoked request changed durable settings: status=%d aborted=%v", w.Code, aborted)
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Error("cancelled request returned a response")
						}
					} else {
						want := http.StatusUnauthorized
						if change == "permission" {
							want = http.StatusForbidden
						}
						if aborted || w.Code != want || strings.Contains(w.Header().Get("Location"), "notice=") {
							t.Errorf("stale write response: %d aborted=%v", w.Code, aborted)
						}
					}
					reloaded, err := site.NewManager(sitePath, site.DefaultSettings("Fallback", "Fallback"))
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(beforeSite, reloaded.Snapshot()) || !reflect.DeepEqual(beforeTheme, newThemes().SettingsSnapshot()) {
						t.Error("reloaded settings changed")
					}
				})
			}
		}
	}
}
