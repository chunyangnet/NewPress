package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/feedback"
)

type feedbackReadVersionStore struct {
	*feedback.FileStore
	afterVersions func()
	versionErr    error
	gets, reads   int
}

func (s *feedbackReadVersionStore) Get(ctx context.Context, slug string) (feedback.Board, error) {
	s.gets++
	return s.FileStore.Get(ctx, slug)
}
func (s *feedbackReadVersionStore) ReadVersions(ctx context.Context, slugs []string) (map[string]int64, error) {
	s.reads++
	v, err := s.FileStore.ReadVersions(ctx, slugs)
	runAutosaveBoundary(&s.afterVersions)
	if s.versionErr != nil {
		return nil, s.versionErr
	}
	return v, err
}

func TestFeedbackReadOutputBoundaries(t *testing.T) {
	for _, endpoint := range []string{"api-item", "page-item", "admin-board"} {
		for _, boundary := range []string{"versions", "headers", "view", "allowed", "cancel", "store-outage", "session-outage"} {
			if endpoint == "api-item" && boundary == "view" {
				continue
			}
			t.Run(endpoint+"/"+boundary, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
				var failSession func()
				if boundary == "session-outage" {
					var sessions *privateReadSessionStore
					manager, _, sessions, cookie, owner = dashboardAuthorityIdentity(t, s, nil)
					fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
					sessions.SessionStore = fault
					failSession = func() { fault.fail.Store(true) }
				}
				base, item := feedbackReadFixture(t, s, owner, true)
				store := &feedbackReadVersionStore{FileStore: base}
				s.SetFeedbackStore(store)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				changed := false
				after := func() {
					changed = true
					switch boundary {
					case "allowed":
					case "cancel":
						cancel()
					case "store-outage":
						store.versionErr = errors.New("PRIVATE-FEEDBACK-STORAGE-FAULT")
					case "session-outage":
						failSession()
					default:
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					}
				}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil).WithContext(ctx)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				var output http.ResponseWriter = w
				switch boundary {
				case "headers":
					output = &aiEditorAuthorityHeaderWriter{ResponseWriter: w, after: after}
				case "view":
					if endpoint == "admin-board" {
						s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: after}
					} else {
						s.navigation = &navigationAuthorityStore{Store: s.navigation, afterSnapshot: after}
					}
				default:
					store.afterVersions = after
				}
				aborted := serveAIGenerationBoundary(handler, output, r)
				if !changed {
					t.Fatal("output boundary not reached", w.Code)
				}
				wantGets := 1
				if endpoint == "admin-board" {
					wantGets = 0
				}
				if store.gets != wantGets {
					t.Error("unnecessary full board read", store.gets, wantGets)
				}
				if boundary == "allowed" {
					if aborted || w.Code != 200 || !strings.Contains(w.Body.String(), feedbackReadMarker) || store.reads < 2 {
						t.Fatal("allowed output", aborted, w.Code, store.reads)
					}
				} else if boundary == "headers" || boundary == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("private output not aborted", aborted, w.Code, w.Body.Len())
					}
				} else {
					want := 401
					if boundary == "store-outage" || boundary == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("unsafe rejection", aborted, w.Code, want)
					}
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("missing private cache policy")
				}
				if boundary == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
					t.Error("outage revoked cookie or omitted retry")
				}
			})
		}
	}
}

func TestFeedbackReadAnonymousChanges(t *testing.T) {
	for _, endpoint := range []string{"directory", "api-item", "page-item"} {
		for _, change := range []string{"permissions", "hidden", "module", "allowed"} {
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, _, owner := newPersistentAdminTestServer(t)
				base, item := feedbackReadFixture(t, s, owner, false)
				s.SetFeedbackStore(&feedbackReadSnapshotStore{Store: base, after: func() {
					if change == "allowed" {
						return
					}
					if change == "module" {
						accountAuthorityModule(t, s, "feedback", false)
						return
					}
					b, err := base.Get(t.Context(), "read-authority")
					if err != nil {
						t.Fatal(err)
					}
					cmd := feedback.Command{Action: "visibility", Key: "anonymous-hide-feedback", Version: b.Version, ItemID: item.ItemID, Visibility: "hidden"}
					if change == "permissions" {
						settings := b.Settings
						settings.Permissions = nil
						cmd = feedback.Command{Action: "configure", Key: "anonymous-change-permission", Version: b.Version, Settings: &settings}
					}
					if _, err := base.Apply(t.Context(), "read-authority", feedbackActor(owner), cmd, time.Now().UTC()); err != nil {
						t.Fatal(err)
					}
				}})
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil)
				w, aborted := commentAuthorityServe(handler, r)
				want := 409
				if change == "module" {
					want = 404
				} else if change == "allowed" {
					want = 200
				}
				if aborted || w.Code != want {
					t.Fatal("anonymous response", aborted, w.Code, want)
				}
				if (change == "allowed") != strings.Contains(w.Body.String(), feedbackReadMarker) {
					t.Fatal("anonymous snapshot visibility")
				}
			})
		}
	}
}

func feedbackReadLargeReplies(t *testing.T, base *feedback.FileStore, actor feedback.Actor, item feedback.Result) {
	t.Helper()
	version := item.Version
	for i := range 80 {
		cmd := feedback.Command{Action: "reply", Key: fmt.Sprintf("large-feedback-read-%04d", i), Version: version, ItemID: item.ItemID, Body: strings.Repeat("<", 5900)}
		if i >= 30 {
			cmd.Action, cmd.Body, cmd.Status = "status", strings.Repeat("<", 1900), "progress"
			if i%2 == 0 {
				cmd.Status = "planned"
			}
		}
		result, err := base.Apply(t.Context(), "read-authority", actor, cmd, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		version = result.Version
	}
}

func TestFeedbackReadRevocationAbortsLargeResponse(t *testing.T) {
	for _, endpoint := range []string{"api-item", "page-item"} {
		for _, change := range []string{"logout", "module", "hidden"} {
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
				base, item := feedbackReadFixture(t, s, owner, true)
				feedbackReadLargeReplies(t, base, feedbackActor(owner), item)
				store := &feedbackReadVersionStore{FileStore: base}
				s.SetFeedbackStore(store)
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil)
				r.AddCookie(cookie)
				w := &aiGenerationBoundaryWriter{ResponseRecorder: httptest.NewRecorder()}
				changed := false
				w.afterWrite = func([]byte) {
					if changed {
						return
					}
					changed = true
					switch change {
					case "logout":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					case "module":
						accountAuthorityModule(t, s, "feedback", false)
					case "hidden":
						b, err := base.Get(t.Context(), "read-authority")
						if err != nil {
							t.Fatal(err)
						}
						if _, err := base.Apply(t.Context(), "read-authority", feedbackActor(owner), feedback.Command{Action: "visibility", Key: "stream-hidden-feedback", Version: b.Version, ItemID: item.ItemID, Visibility: "hidden"}, time.Now().UTC()); err != nil {
							t.Error(err)
						}
					}
				}
				aborted := serveAIGenerationBoundary(handler, w, r)
				if !changed || !aborted || w.Body.Len() != privateResponseCheckBytes || store.gets != 1 {
					t.Fatal("large response did not stop", changed, aborted, w.Body.Len(), store.gets)
				}
			})
		}
	}
}

func TestFeedbackReadModuleDisableAbortsTransport(t *testing.T) {
	for _, endpoint := range []string{"api-item", "page-item"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			base, item := feedbackReadFixture(t, s, owner, true)
			feedbackReadLargeReplies(t, base, feedbackActor(owner), item)
			var changed atomic.Bool
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(&storageAfterWrite{ResponseWriter: w, after: func() {
					w.(http.Flusher).Flush()
					accountAuthorityModule(t, s, "feedback", false)
					changed.Store(true)
				}}, r)
			}))
			defer local.Close()
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, local.URL+feedbackReadPath(endpoint, item.ItemID), nil)
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(cookie)
			response, err := local.Client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if !changed.Load() || response.StatusCode != 200 || len(body) != privateResponseCheckBytes || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal("transport completed revoked output", changed.Load(), response.StatusCode, len(body), err)
			}
		})
	}
}
