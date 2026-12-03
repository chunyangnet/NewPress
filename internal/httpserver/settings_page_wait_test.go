package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
)

func TestSettingsPagesCancelLiveSettingsWait(t *testing.T) {
	for _, area := range []string{"settings", "appearance", "layout", "modules", "preview-home"} {
		t.Run(area, func(t *testing.T) {
			t.Parallel()
			s, _, _, _, sessions, cookie, _ := newProfileCommitServer(t)
			start, release, entered := holdExportSiteSettings(t, s)
			endpoint := "https://example.test/admin/" + area + "/"
			handler := s.adminSiteSettings
			switch area {
			case "appearance":
				handler = s.adminAppearance
			case "layout":
				handler = s.adminLayout
				endpoint = "https://example.test/admin/appearance/layout/"
			case "modules":
				handler = s.adminModules
			case "preview-home":
				handler = s.appearancePreview
				endpoint = "https://example.test/admin/appearance/preview/?page=home"
			}
			if area == "preview-home" {
				s.repository = &appearancePreviewRepository{Repository: s.repository, after: start}
			} else {
				sessions.afterTouch = func(int) { sessions.afterTouch = nil; start() }
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest(http.MethodGet, endpoint, nil).WithContext(ctx)
			r.AddCookie(cookie)
			// Capture the normal request snapshot before the writer starts. Bypass
			// the already-tested route gate so the page builder itself must cancel.
			h := s.captureSiteTime(s.sessionState(http.HandlerFunc(handler)))
			done := make(chan bool, 1)
			go func() { w, aborted := serveWriteAuthorityRequest(t, h, r); done <- aborted && w.Body.Len() == 0 }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("settings writer did not start")
			}
			select {
			case <-done:
				t.Fatal("page passed held settings mutex")
			case <-time.After(25 * time.Millisecond):
			}
			cancel()
			select {
			case aborted := <-done:
				if !aborted {
					t.Error("cancelled page produced output")
				}
			case <-time.After(time.Second):
				t.Error("page retained cancelled request while settings persisted")
				release()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("page did not recover")
				}
			}
		})
	}
}

type settingsSidebarWaitRepository struct {
	content.Repository
	entered chan struct{}
}

func (repo *settingsSidebarWaitRepository) ListAdmin(ctx context.Context, query content.AdminQuery) (content.AdminList, error) {
	close(repo.entered)
	<-ctx.Done()
	return content.AdminList{}, ctx.Err()
}

func TestSettingsPagesCancelSidebarRead(t *testing.T) {
	for _, area := range []string{"settings", "appearance", "layout", "modules"} {
		t.Run(area, func(t *testing.T) {
			t.Parallel()
			s, h, _, _, _, cookie, _ := newProfileCommitServer(t)
			repo := &settingsSidebarWaitRepository{Repository: s.repository, entered: make(chan struct{})}
			s.repository = repo
			endpoint := "https://example.test/admin/" + area + "/"
			if area == "layout" {
				endpoint = "https://example.test/admin/appearance/layout/"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest(http.MethodGet, endpoint, nil).WithContext(ctx)
			r.AddCookie(cookie)
			done := make(chan bool, 1)
			go func() { w, aborted := serveWriteAuthorityRequest(t, h, r); done <- aborted && w.Body.Len() == 0 }()
			select {
			case <-repo.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("sidebar did not reach storage")
			}
			cancel()
			select {
			case aborted := <-done:
				if !aborted {
					t.Error("cancelled sidebar emitted response")
				}
			case <-time.After(200 * time.Millisecond):
				t.Error("sidebar detached its read budget from the request")
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("sidebar did not recover")
				}
			}
		})
	}
}
