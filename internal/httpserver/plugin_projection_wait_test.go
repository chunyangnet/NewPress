package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/plugin"
)

func TestPluginProjectionWaitCancellation(t *testing.T) {
	for _, operation := range []string{"queue-feature-api", "queue-view", "plugin-api", "plugin-page", "ai-page", "ai-lease", "admin-sidebar", "public-fragments", "public-budget", "automation-state", "system-collection"} {
		t.Run(operation, func(t *testing.T) {
			s, _, _, _, _, cookie, actor := newProfileCommitServer(t)
			enableWritingFixture(t, s)
			settings := s.aiSettings.Snapshot()
			before, err := s.aiJobs.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			entered, gate, stopped := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			defer release()
			go func() {
				stopped <- s.plugins.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
					close(entered)
					<-gate
					return nil
				})
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("fixture did not acquire real plugin data lock")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			path := "/api/v1/admin/feature-status?feature=ai-queue"
			switch operation {
			case "plugin-page":
				path = "/admin/plugins/"
			case "plugin-api":
				path = "/api/v1/plugins"
			case "ai-page":
				path = "/admin/plugins/ai-pro-max/"
			}
			r := httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil).WithContext(ctx)
			r.AddCookie(cookie)
			done := make(chan bool, 1)
			go func() {
				switch operation {
				case "ai-lease":
					_, err := s.aiProMaxLeaseContext(ctx)
					done <- errors.Is(err, context.Canceled)
					return
				case "automation-state":
					state, ok := s.automationStateContext(ctx)
					done <- !ok && len(state.Jobs) == 0 && state.Epoch == ""
					return
				case "system-collection":
					report := s.collectSystemStatus(ctx)
					done <- report.CollectedAt.IsZero() && len(report.Groups) == 0
					return
				case "public-fragments", "public-budget":
					fragments := s.pluginRender(ctx, content.Post{Type: content.TypePost, Status: content.StatusPublish, PublishedAt: time.Now().Add(-time.Hour)})
					done <- len(fragments) == 0
					return
				}
				if operation == "queue-view" {
					view := s.writingQueueView(r, actor, false, true, settings)
					done <- !view.Ready
					return
				}
				handler := s.adminFeatureStatusAPI
				switch operation {
				case "plugin-api":
					handler = s.pluginsAPI
				case "plugin-page":
					handler = s.adminPlugins
				case "ai-page":
					handler = s.adminAIProMaxPage
				case "admin-sidebar":
					handler = func(http.ResponseWriter, *http.Request) { s.adminViewContext(ctx, "plugins", actor, false) }
				}
				w, aborted := serveWriteAuthorityRequest(t, s.captureSiteTime(s.sessionState(http.HandlerFunc(handler))), r)
				done <- aborted && w.Body.Len() == 0
			}()
			select {
			case <-done:
				t.Fatal("request did not reach plugin lock wait")
			case <-time.After(50 * time.Millisecond):
			}
			if operation != "public-budget" {
				cancel()
			}
			select {
			case discarded := <-done:
				if !discarded {
					t.Error("cancelled plugin read returned a ready projection")
				}
			case <-time.After(500 * time.Millisecond):
				t.Error("cancelled plugin reader remained blocked on lifecycle lock")
				release()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("plugin reader did not recover")
				}
			}
			release()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("plugin holder did not exit")
			}
			after, err := s.aiJobs.Snapshot()
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("read changed queue state", err)
			}
			if lease, err := s.aiProMaxLeaseContext(t.Context()); err != nil || !lease.active() {
				t.Fatal("lease retry failed", err)
			}
			if items, err := s.plugins.ListContext(t.Context()); err != nil || len(items) == 0 {
				t.Fatal("plugin list retry failed", err)
			}
		})
	}
}

func TestAILeaseContextCancelsModuleWait(t *testing.T) {
	s, _, _, _, _, _, _ := newProfileCommitServer(t)
	enableWritingFixture(t, s)
	start, release, entered := holdExportSiteSettings(t, s)
	defer release()
	start()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("settings holder did not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.aiProMaxLeaseContext(ctx); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("acquisition escaped settings lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("module acquisition lost cancellation", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("AI request waited for settings owner")
	}
	release()
	if lease, err := s.aiProMaxLeaseContext(t.Context()); err != nil || !lease.active() {
		t.Fatal("lease did not recover", err)
	}
}
