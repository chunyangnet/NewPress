package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func holdAISettingsWriter(t *testing.T, s *Server) func() {
	t.Helper()
	settings := s.aiSettings.Snapshot()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	denied := errors.New("hold-only AI settings fixture")
	saved := make(chan error, 1)
	go func() {
		_, err := s.aiSettings.SaveChecked(settings, func() error {
			close(entered)
			<-release
			return denied
		})
		saved <- err
	}()
	t.Cleanup(func() {
		unlock()
		select {
		case err := <-saved:
			if !errors.Is(err, denied) {
				t.Error("writer unexpectedly saved", err)
			}
			if s.aiSettings.Snapshot().Revision != settings.Revision {
				t.Error("cancelled waiter changed settings")
			}
		case <-time.After(time.Second):
			t.Error("writer did not stop")
		}
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("AI settings writer never entered")
	}
	return unlock
}

func TestAISettingsRequestWaitHonorsCancellation(t *testing.T) {
	for _, operation := range []string{"connections", "settings", "settings-save", "models", "generate", "images", "balance", "workbench", "usage", "feature-ai", "feature-ai-usage"} {
		for _, reason := range []string{"cancel", "deadline"} {
			t.Run(operation+"/"+reason, func(t *testing.T) {
				s, _, _, _, _, cookie, actor := newProfileCommitServer(t)
				_, input := aiAdminAuthoritySettings(t, s)
				var upstream atomic.Int32
				setAIResponse(s, 200, "application/json", `{"data":[{"id":"unexpected"}]}`, func(*http.Request) { upstream.Add(1) })
				release := holdAISettingsWriter(t, s)
				ctx, cancel := context.WithCancel(t.Context())
				if reason == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 180*time.Millisecond)
				}
				defer cancel()
				method, route, handler, body := http.MethodGet, operation, s.adminAIConnections, ""
				switch operation {
				case "settings":
					handler = s.adminAISettings
				case "settings-save":
					method, route, handler, body = http.MethodPost, "settings", s.adminAISettingsSave, input
				case "models":
					method, handler, body = http.MethodPost, s.adminAIModels, `{"provider_id":"authority"}`
				case "generate":
					method, handler, body = http.MethodPost, s.adminAIGenerate, `{"provider_id":"authority"}`
				case "images":
					method, handler, body = http.MethodPost, s.adminAIImages, `{"provider_id":"authority"}`
				case "balance":
					method, handler, body = http.MethodPost, s.adminAIBalance, `{"provider_id":"authority"}`
				case "workbench":
					handler = s.adminAIWorkbench
				case "usage":
					handler = s.adminAIUsage
				case "feature-ai", "feature-ai-usage":
					handler = s.adminFeatureStatusAPI
				}
				r := aiAdminAuthorityRequest(method, route, cookie, actor, ctx, body)
				if operation == "feature-ai" || operation == "feature-ai-usage" {
					feature := "ai"
					if operation == "feature-ai-usage" {
						feature = "ai-usage"
					}
					r = httptest.NewRequest(http.MethodGet, "https://example.test/api/v1/admin/feature-status?feature="+feature, nil).WithContext(ctx)
					r.AddCookie(cookie)
				}
				h := s.captureSiteTime(s.sessionState(http.HandlerFunc(handler)))
				done := make(chan bool, 1)
				go func() {
					w, aborted := serveWriteAuthorityRequest(t, h, r)
					done <- aborted && w.Body.Len() == 0
				}()
				select {
				case <-done:
					t.Fatal("request passed held AI settings writer")
				case <-time.After(40 * time.Millisecond):
				}
				if reason == "cancel" {
					cancel()
				}
				select {
				case aborted := <-done:
					if !aborted {
						t.Error("cancelled AI request emitted output")
					}
				case <-time.After(500 * time.Millisecond):
					t.Error("AI request ignored cancellation while settings writer remained held")
					release()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Fatal("request did not recover")
					}
				}
				if upstream.Load() != 0 {
					t.Error("cancelled settings waiter contacted upstream")
				}
				release()
				retry := aiAdminAuthorityRequest(http.MethodGet, "connections", cookie, actor, t.Context(), "")
				w, aborted := serveWriteAuthorityRequest(t, s.captureSiteTime(s.sessionState(http.HandlerFunc(s.adminAIConnections))), retry)
				if aborted || w.Code != http.StatusOK {
					t.Error("normal connection read failed after cancellation", w.Code, aborted)
				}
			})
		}
	}
}
