package httpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/linkpage"
	"newpress.local/newpress/internal/objectstorage"
	"newpress.local/newpress/internal/plugin"
)

type linkPageReadVersionStore struct {
	*linkpage.FileStore
	afterVersions func()
	versionErr    error
	gets, reads   int
}

func TestLinkPageIconTransportRevocation(t *testing.T) {
	for _, change := range []string{"logout", "module", "item-hidden"} {
		t.Run(change, func(t *testing.T) {
			s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
			base, item, png := linkPageReadFixture(t, s, owner, false)
			var changed atomic.Bool
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(&aiEditorAuthorityHeaderWriter{ResponseWriter: w, after: func() {
					w.(http.Flusher).Flush()
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					} else {
						linkPageReadChange(t, s, base, owner, item, change)
					}
					changed.Store(true)
				}}, r)
			}))
			defer local.Close()
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, local.URL+linkPageReadPath("icon", item.ID), nil)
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
			if !changed.Load() || response.StatusCode != 200 || len(body) != 0 || !errors.Is(err, io.ErrUnexpectedEOF) || response.ContentLength != int64(len(png)) || response.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("revoked icon transport", changed.Load(), response.StatusCode, len(body), err, response.ContentLength)
			}
		})
	}
}

func TestLinkPageCloudIconReadAuthority(t *testing.T) {
	for _, change := range []string{"logout", "module", "item-hidden", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
			base, item, _ := linkPageReadFixture(t, s, owner, false)
			dav := &storageAuthorityDAV{objects: map[string]string{}}
			configureStorageAuthorityDAV(t, s, dav)
			if err := s.plugins.SetEnabled(plugin.ObjectStorage, true); err != nil {
				t.Fatal(err)
			}
			s.objectStorage.SetLinkPages(base)
			status, err := s.objectStorage.Status()
			if err != nil {
				t.Fatal(err)
			}
			config := status.Settings.Settings
			config.Profiles[0].PublicURL = "https://cdn.example.com/PRIVATE-CLOUD-LINK"
			config.UploadRoutes = map[string]objectstorage.UploadRoute{"link-logo": {Target: "test", Mode: "redirect"}}
			if _, err := s.objectStorage.Save(config, nil); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); s.objectStorage.Run(ctx) }()
			defer func() {
				cancel()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("cloud worker did not stop")
				}
			}()
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			target := ""
			for target == "" {
				if u, ok := s.objectStorage.LinkRedirectURL(t.Context(), "read-authority", item); ok {
					target = u
					break
				}
				select {
				case <-tick.C:
				case <-deadline.C:
					v, _ := s.objectStorage.Status()
					t.Fatal("cloud fixture not synchronized", v.LastError, v.Counts)
				}
			}
			s.SetLinkPageStore(&linkPageReadVersionStore{FileStore: base, afterVersions: func() {
				if change == "logout" {
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Error(err)
					}
				} else if change == "module" {
					accountAuthorityModule(t, s, "links", false)
				}
			}})
			if change == "item-hidden" {
				s.SetLinkPageStore(&linkPageReadSnapshotStore{Store: base, after: func() { linkPageReadChange(t, s, base, owner, item, change) }})
			}
			r := httptest.NewRequest(http.MethodGet, "https://example.test"+linkPageReadPath("icon", item.ID), nil)
			r.AddCookie(cookie)
			w, aborted := commentAuthorityServe(handler, r)
			want := map[string]int{"logout": 401, "module": 404, "item-hidden": 409, "allowed": 307}[change]
			if aborted || w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("cloud icon response", aborted, w.Code, want)
			}
			if change == "allowed" {
				if w.Header().Get("Location") != target || w.Body.Len() != 0 {
					t.Fatal("cloud redirect missing")
				}
			} else if w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "PRIVATE-CLOUD-LINK") {
				t.Fatal("revoked cloud location released")
			}
		})
	}
}

func (s *linkPageReadVersionStore) Get(ctx context.Context, slug string) (linkpage.Board, error) {
	s.gets++
	return s.FileStore.Get(ctx, slug)
}
func (s *linkPageReadVersionStore) ReadVersions(ctx context.Context, slugs []string) (map[string]int64, error) {
	s.reads++
	v, err := s.FileStore.ReadVersions(ctx, slugs)
	runAutosaveBoundary(&s.afterVersions)
	if s.versionErr != nil {
		return nil, s.versionErr
	}
	return v, err
}

func TestLinkPageReadOutputBoundaries(t *testing.T) {
	for _, endpoint := range []string{"page", "admin-board", "icon", "media-icon"} {
		for _, boundary := range []string{"versions", "headers", "view", "allowed", "cancel", "store-outage", "session-outage"} {
			if boundary == "view" && strings.Contains(endpoint, "icon") || boundary == "headers" && endpoint == "media-icon" {
				continue
			}
			t.Run(endpoint+"/"+boundary, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
				var failSession func()
				if boundary == "session-outage" {
					m, _, sessions, c, p := dashboardAuthorityIdentity(t, s, nil)
					manager, cookie, owner = m, c, p
					fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
					sessions.SessionStore = fault
					failSession = func() { fault.fail.Store(true) }
				}
				base, item, png := linkPageReadFixture(t, s, owner, endpoint == "media-icon")
				store := &linkPageReadVersionStore{FileStore: base}
				s.SetLinkPageStore(store)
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
						store.versionErr = errors.New("PRIVATE-LINK-STORAGE-FAULT")
					case "session-outage":
						failSession()
					default:
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					}
				}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+linkPageReadPath(endpoint, item.ID), nil).WithContext(ctx)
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
					t.Fatal("boundary not reached", w.Code)
				}
				if store.gets != 1 {
					t.Error("unnecessary full board reads", store.gets)
				}
				if boundary == "allowed" {
					want := 200
					if endpoint == "media-icon" {
						want = 307
					}
					if aborted || w.Code != want || store.reads < 1 {
						t.Fatal("allowed output failed", aborted, w.Code, store.reads)
					}
					if endpoint == "icon" && !bytes.Equal(w.Body.Bytes(), png) {
						t.Error("allowed icon changed")
					}
				} else if boundary == "headers" || boundary == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("revoked output not aborted", aborted, w.Code, w.Body.Len())
					}
				} else {
					want := 401
					if boundary == "store-outage" || boundary == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") || w.Header().Get("Location") != "" {
						t.Fatal("unsafe rejection", aborted, w.Code, want)
					}
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("missing cache policy")
				}
				if boundary == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
					t.Error("outage cookie/retry policy")
				}
			})
		}
	}
}

func TestLinkPageIconHEAD(t *testing.T) {
	for _, endpoint := range []string{"icon", "media-icon"} {
		t.Run(endpoint, func(t *testing.T) {
			s, handler, _, _, _, owner := newPersistentAdminTestServer(t)
			_, item, png := linkPageReadFixture(t, s, owner, endpoint == "media-icon")
			r := httptest.NewRequest(http.MethodHead, "https://example.test"+linkPageReadPath(endpoint, item.ID), nil)
			w, aborted := commentAuthorityServe(handler, r)
			want := 200
			if endpoint == "media-icon" {
				want = 307
			}
			if aborted || w.Code != want || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("HEAD semantics", aborted, w.Code, w.Body.Len())
			}
			if endpoint == "icon" && (w.Header().Get("Content-Type") != "image/png" || len(png) == 0) {
				t.Fatal("HEAD icon metadata missing")
			}
		})
	}
}
