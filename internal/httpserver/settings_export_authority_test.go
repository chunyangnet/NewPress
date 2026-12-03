package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type settingsExportBoundaryWriter struct {
	http.ResponseWriter
	after   func()
	started bool
}

func (w *settingsExportBoundaryWriter) WriteHeader(status int) {
	if w.started {
		return
	}
	w.started = true
	w.ResponseWriter.WriteHeader(status)
	if status == 200 {
		runAutosaveBoundary(&w.after)
	}
}
func (w *settingsExportBoundaryWriter) Write(p []byte) (int, error) {
	if !w.started {
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(p)
}

func settingsExportPath(area string) string {
	if area == "modules" {
		return "/api/v1/admin/modules"
	}
	return "/admin/" + area + "/export/"
}

func TestSettingsExportsRecheckOriginalAuthority(t *testing.T) {
	for _, area := range []string{"settings", "appearance", "modules"} {
		for _, boundary := range []string{"resolved", "headers"} {
			for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "outage", "cancel", "allowed"} {
				t.Run(area+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, h, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, _ := createAndLoginTestUser(t, manager, owner, "export-reader", "export-reader@example.test", "Export reader", "administrator")
					if area != "modules" {
						seedPrivateSettingsPage(t, s, area, "EXPORT")
					}
					beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := httptest.NewRequest(http.MethodGet, "https://example.test"+settingsExportPath(area), nil).WithContext(ctx)
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					reached := false
					after := func() {
						reached = true
						switch change {
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("PRIVATE-EXPORT-SESSION-FAILURE")
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}
					if boundary == "resolved" {
						sessions.touches = 0
						sessions.afterTouch = func(count int) {
							if count == 1 {
								sessions.afterTouch = nil
								runAutosaveBoundary(&after)
							}
						}
					}
					response := httptest.NewRecorder()
					var writer http.ResponseWriter = response
					if boundary == "headers" {
						writer = &settingsExportBoundaryWriter{ResponseWriter: response, after: after}
					}
					aborted := false
					func() {
						defer func() {
							if v := recover(); v != nil {
								if v != http.ErrAbortHandler {
									panic(v)
								}
								aborted = true
							}
						}()
						h.ServeHTTP(writer, r)
					}()
					if !reached {
						t.Fatal("authority boundary not reached", response.Code)
					}
					if !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
						t.Error("read mutated settings")
					}
					body := response.Body.String()
					if change == "allowed" {
						if aborted || response.Code != 200 || !json.Valid(response.Body.Bytes()) {
							t.Fatal("valid export failed", response.Code, aborted)
						}
						if area != "modules" && !strings.Contains(body, settingsPagePrivateMarker) {
							t.Error("private fixture missing")
						}
						return
					}
					if boundary == "headers" || change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Errorf("revoked export returned body: status=%d aborted=%v bytes=%d", response.Code, aborted, response.Body.Len())
						}
						return
					}
					want := 303
					if area == "modules" {
						want = 401
					}
					if change == "permission" {
						want = 403
					}
					if change == "outage" {
						want = 503
					}
					if aborted || response.Code != want || strings.Contains(body, settingsPagePrivateMarker) || strings.Contains(body, `"routes"`) || strings.Contains(body, "PRIVATE-EXPORT-SESSION-FAILURE") || response.Header().Get("Content-Disposition") != "" {
						t.Fatalf("revoked export disclosed data or metadata: status=%d aborted=%v", response.Code, aborted)
					}
				})
			}
		}
	}
}
