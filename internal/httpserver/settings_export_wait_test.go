package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/site"
)

// Hold the real settings writer mutex inside repository persistence. Release
// only after the read responds, so cancellation cannot pass by waiting it out.
func TestSettingsExportsCancelPersistenceWait(t *testing.T) {
	for _, boundary := range []string{"entry", "module", "handler"} {
		for _, area := range []string{"settings", "appearance", "modules"} {
			if boundary == "handler" && area == "appearance" {
				continue // The theme snapshot has a separate mutex.
			}
			t.Run(boundary+"/"+area, func(t *testing.T) {
				t.Parallel()
				s, h, _, _, sessions, cookie, _ := newProfileCommitServer(t)
				start, release, entered := holdExportSiteSettings(t, s)
				if boundary == "entry" {
					start()
				} else {
					sessions.afterTouch = func(int) { sessions.afterTouch = nil; start() }
				}
				if boundary == "handler" {
					h = exportHandlerWithSession(s, area)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+settingsExportPath(area), nil).WithContext(ctx)
				r.AddCookie(cookie)
				type result struct {
					response *httptest.ResponseRecorder
					aborted  bool
				}
				done := make(chan result, 1)
				go func() { w, aborted := serveWriteAuthorityRequest(t, h, r); done <- result{w, aborted} }()
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("persistence barrier not reached")
				}
				select {
				case <-done:
					t.Fatal("request completed while settings persistence was blocked")
				case <-time.After(25 * time.Millisecond):
				}
				cancel()
				select {
				case got := <-done:
					if !got.aborted || got.response.Body.Len() != 0 {
						t.Error("cancelled settings read produced a response", got.response.Code, got.aborted)
					}
				case <-time.After(time.Second):
					t.Error("cancelled read retained its goroutine until settings persistence completed")
					release()
					select {
					case <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("request did not recover")
					}
				}
			})
		}
	}
}

func holdExportSiteSettings(t *testing.T, s *Server) (func(), func(), <-chan struct{}) {
	t.Helper()
	repo := &referralSettingsWaitRepository{entered: make(chan struct{}), release: make(chan struct{})}
	manager, err := site.NewManagerWithRepository(t.Context(), repo, "", s.siteSettings.Snapshot().Settings)
	if err != nil {
		t.Fatal(err)
	}
	s.siteSettings = manager
	current := manager.Snapshot()
	current.Settings.Writing.DefaultCategory = settingsPagePrivateMarker + "AFTER-WAIT"
	holderContext, cancelHolder := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	var started, released sync.Once
	saved := make(chan error, 1)
	start := func() {
		started.Do(func() {
			go func() {
				_, fields, err := manager.SaveContext(holderContext, current.Revision, current.Settings)
				if len(fields) > 0 {
					t.Error("invalid settings fixture", fields)
				}
				saved <- err
			}()
		})
		<-repo.entered
	}
	release := func() { released.Do(func() { close(repo.release) }) }
	t.Cleanup(func() {
		defer cancelHolder()
		release()
		start()
		if err := <-saved; err != nil {
			t.Error("settings holder failed", err)
		}
	})
	return start, release, repo.entered
}

func exportHandlerWithSession(s *Server, area string) http.Handler {
	handler := s.adminSiteSettingsExport
	if area == "modules" {
		handler = s.adminModulesAPI
	}
	return s.sessionState(http.HandlerFunc(handler))
}

func TestSettingsExportsRecheckAfterPersistenceWait(t *testing.T) {
	for _, area := range []string{"settings", "modules"} {
		for _, change := range []string{"logout", "allowed"} {
			t.Run(area+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, _, manager, _, sessions, cookie, _ := newProfileCommitServer(t)
				start, release, _ := holdExportSiteSettings(t, s)
				reached := make(chan struct{})
				sessions.afterTouch = func(int) { sessions.afterTouch = nil; start(); close(reached) }
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+settingsExportPath(area), nil)
				r.AddCookie(cookie)
				type result struct {
					response *httptest.ResponseRecorder
					aborted  bool
				}
				done := make(chan result, 1)
				go func() {
					w, aborted := serveWriteAuthorityRequest(t, exportHandlerWithSession(s, area), r)
					done <- result{w, aborted}
				}()
				<-reached
				select {
				case <-done:
					t.Fatal("read passed the persistence barrier")
				case <-time.After(25 * time.Millisecond):
				}
				if change == "logout" {
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				}
				release()
				select {
				case got := <-done:
					w := got.response
					if change == "allowed" {
						if got.aborted || w.Code != 200 || !json.Valid(w.Body.Bytes()) {
							t.Fatal("valid read failed", w.Code, got.aborted)
						}
						if area == "settings" && !strings.Contains(w.Body.String(), "AFTER-WAIT") {
							t.Error("read returned a stale settings snapshot")
						}
					} else {
						want := 303
						if area == "modules" {
							want = 401
						}
						if got.aborted || w.Code != want || w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), settingsPagePrivateMarker) || strings.Contains(w.Body.String(), `"routes"`) {
							t.Error("revoked waiter disclosed settings", w.Code, got.aborted)
						}
					}
				case <-time.After(3 * time.Second):
					t.Fatal("read did not finish after releasing persistence")
				}
			})
		}
	}
}
