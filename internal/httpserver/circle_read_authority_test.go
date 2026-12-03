package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newpress.local/newpress/internal/community"
)

type circleReadSnapshotStore struct {
	community.Store
	after func()
}

// Retain the optimized interface while observing the final version read. Get
// counts detect accidental full-content reloads in the send/stream path.
type circleReadVersionStore struct {
	*community.FileStore
	afterVersions func()
	versionErr    error
	gets, reads   int
}

func (s *circleReadVersionStore) Get(ctx context.Context, slug string) (community.Circle, error) {
	s.gets++
	return s.FileStore.Get(ctx, slug)
}

func (s *circleReadVersionStore) ReadVersions(ctx context.Context, slugs []string) (map[string]int64, error) {
	s.reads++
	v, err := s.FileStore.ReadVersions(ctx, slugs)
	runAutosaveBoundary(&s.afterVersions)
	if s.versionErr != nil {
		return nil, s.versionErr
	}
	return v, err
}

func TestCircleReadOutputBoundaries(t *testing.T) {
	for _, endpoint := range []string{"api", "page", "admin"} {
		for _, boundary := range []string{"versions", "headers", "view", "allowed", "cancel", "store-outage", "session-outage"} {
			if endpoint == "api" && boundary == "view" {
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
				base := attachmentAuthorityCircle(t, s, owner)
				topic := attachmentAuthorityApply(t, base, community.Actor{ID: owner.UserID, Admin: true}, community.Command{Action: "topic", Title: "PRIVATE-CIRCLE-BOUNDARY-TITLE", Body: "PRIVATE-CIRCLE-BOUNDARY-BODY", Kind: "discussion"})
				store := &circleReadVersionStore{FileStore: base}
				s.SetCommunityStore(store)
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
						store.versionErr = errors.New("PRIVATE-STORE-FAILURE")
					case "session-outage":
						failSession()
					default:
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					}
				}
				paths := map[string]string{"api": "/api/v1/community/circles/authority/topics/", "page": "/community/authority/topics/", "admin": "/admin/circles/authority/topics/"}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+paths[endpoint]+fmt.Sprint(topic.TopicID), nil).WithContext(ctx)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				var output http.ResponseWriter = w
				switch boundary {
				case "headers":
					output = &aiEditorAuthorityHeaderWriter{ResponseWriter: w, after: after}
				case "view":
					if endpoint == "admin" {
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
				if store.gets != 1 {
					t.Errorf("projection fetched full circle %d times", store.gets)
				}
				if boundary == "allowed" {
					if aborted || w.Code != 200 || !strings.Contains(w.Body.String(), "PRIVATE-CIRCLE-BOUNDARY-TITLE") || store.reads < 2 {
						t.Fatal("authorized output failed", aborted, w.Code, store.reads)
					}
				} else if boundary == "headers" || boundary == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("output did not abort before private bytes", aborted, w.Code, w.Body.Len())
					}
				} else {
					want := http.StatusUnauthorized
					if boundary == "store-outage" || boundary == "session-outage" {
						want = http.StatusServiceUnavailable
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("unsafe rejection", aborted, w.Code, want)
					}
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("private cache policy missing")
				}
			})
		}
	}
}

func TestCircleReadDirectoryAndAnonymous(t *testing.T) {
	for _, endpoint := range []string{"api-directory", "admin-directory", "api-topic", "page-topic"} {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprint(endpoint, "/changed=", changed), func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
				base := attachmentAuthorityCircle(t, s, owner)
				admin := community.Actor{ID: owner.UserID, Admin: true}
				attachmentAuthorityApply(t, base, admin, community.Command{Action: "settings", Name: "PUBLIC-CIRCLE-READ", Visibility: "public", JoinPolicy: "open"})
				topic := attachmentAuthorityApply(t, base, admin, community.Command{Action: "topic", Title: "PUBLIC-CIRCLE-READ-TOPIC", Body: "Public body", Kind: "discussion"})
				s.SetCommunityStore(&circleReadSnapshotStore{Store: base, after: func() {
					if changed {
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "settings", Name: "Private now", Visibility: "members", JoinPolicy: "open"})
					}
				}})
				paths := map[string]string{"api-directory": "/api/v1/community/circles", "admin-directory": "/admin/circles/", "api-topic": fmt.Sprintf("/api/v1/community/circles/authority/topics/%d", topic.TopicID), "page-topic": fmt.Sprintf("/community/authority/topics/%d", topic.TopicID)}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+paths[endpoint], nil)
				if endpoint == "admin-directory" {
					r.AddCookie(cookie)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if changed {
					if aborted || w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "PUBLIC-CIRCLE-READ") {
						t.Fatal("stale directory or anonymous view returned", aborted, w.Code)
					}
				} else if aborted || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "PUBLIC-CIRCLE-READ") {
					t.Fatal("authorized directory or anonymous view failed", aborted, w.Code)
				}
			})
		}
	}
}

func TestCircleReadRevocationAbortsLargeResponse(t *testing.T) {
	for _, endpoint := range []string{"api", "page", "admin"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Parallel()
			s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
			base := attachmentAuthorityCircle(t, s, owner)
			actor := community.Actor{ID: owner.UserID, Admin: true}
			topic := attachmentAuthorityApply(t, base, actor, community.Command{Action: "topic", Title: "Large topic", Body: strings.Repeat("<", 9000), Kind: "discussion"})
			for range 25 {
				attachmentAuthorityApply(t, base, actor, community.Command{Action: "reply", TopicID: topic.TopicID, Body: strings.Repeat("<", 5800)})
			}
			store := &circleReadVersionStore{FileStore: base}
			s.SetCommunityStore(store)
			paths := map[string]string{"api": "/api/v1/community/circles/authority/topics/", "page": "/community/authority/topics/", "admin": "/admin/circles/authority/topics/"}
			r := httptest.NewRequest(http.MethodGet, "https://example.test"+paths[endpoint]+fmt.Sprint(topic.TopicID), nil)
			r.AddCookie(cookie)
			w := &aiGenerationBoundaryWriter{ResponseRecorder: httptest.NewRecorder()}
			changed := false
			w.afterWrite = func([]byte) {
				if !changed {
					changed = true
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Error(err)
					}
				}
			}
			aborted := serveAIGenerationBoundary(handler, w, r)
			if !changed || !aborted || w.Body.Len() != privateResponseCheckBytes || store.gets != 1 {
				t.Fatal("stream did not stop at bounded checkpoint", changed, aborted, w.Body.Len(), store.gets)
			}
		})
	}
}

func (s *circleReadSnapshotStore) Get(ctx context.Context, slug string) (community.Circle, error) {
	c, err := s.Store.Get(ctx, slug)
	runAutosaveBoundary(&s.after)
	return c, err
}

func (s *circleReadSnapshotStore) List(ctx context.Context) ([]community.Circle, error) {
	c, err := s.Store.List(ctx)
	runAutosaveBoundary(&s.after)
	return c, err
}

func TestCircleReadRechecksAfterSnapshot(t *testing.T) {
	for _, endpoint := range []string{"api-circle", "api-topic", "page-topic", "admin-circle", "admin-topic"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "member-removed", "hidden", "allowed"} {
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
				role := "administrator"
				if change == "member-removed" || change == "hidden" {
					role = "subscriber"
				}
				user, cookie, principal := createAndLoginTestUser(t, manager, owner, "circle-reader", "circle-reader@example.test", "Circle reader", role)
				base := attachmentAuthorityCircle(t, s, owner)
				admin := community.Actor{ID: owner.UserID, Admin: true}
				if role == "subscriber" {
					attachmentAuthorityApply(t, base, community.Actor{ID: user.ID}, community.Command{Action: "join"})
					if strings.HasPrefix(endpoint, "admin") {
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "member", UserID: user.ID, Role: "moderator"})
					}
				}
				topic := attachmentAuthorityApply(t, base, admin, community.Command{Action: "topic", Title: "PRIVATE-CIRCLE-READ-TITLE", Body: "PRIVATE-CIRCLE-READ-BODY", Kind: "discussion"})
				changed := false
				s.SetCommunityStore(&circleReadSnapshotStore{Store: base, after: func() {
					changed = true
					if change == "member-removed" {
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "remove_member", UserID: principal.UserID})
					} else if change == "hidden" {
						yes := true
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "hide_topic", TopicID: topic.TopicID, Enabled: &yes})
					} else if change == "module" {
						accountAuthorityModule(t, s, "community", false)
					} else {
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}})
				paths := map[string]string{"api-circle": "/api/v1/community/circles/authority", "api-topic": fmt.Sprintf("/api/v1/community/circles/authority/topics/%d", topic.TopicID), "page-topic": fmt.Sprintf("/community/authority/topics/%d", topic.TopicID), "admin-circle": "/admin/circles/authority/", "admin-topic": fmt.Sprintf("/admin/circles/authority/topics/%d", topic.TopicID)}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+paths[endpoint], nil)
				r.AddCookie(cookie)
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("snapshot boundary not reached", w.Code)
				}
				if change == "allowed" {
					if aborted || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "PRIVATE-CIRCLE-READ-TITLE") {
						t.Fatal("authorized read failed", aborted, w.Code, w.Body.String())
					}
					return
				}
				// A concurrent circle change invalidates the prepared view even
				// for moderators who could still request its current version.
				if aborted || w.Code < 300 || strings.Contains(w.Body.String(), "PRIVATE-CIRCLE-READ") {
					t.Fatal("stale private projection was returned", aborted, w.Code)
				}
			})
		}
	}
}
