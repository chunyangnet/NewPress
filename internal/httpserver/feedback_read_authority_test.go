package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/feedback"
)

const feedbackReadMarker = "PRIVATE-FEEDBACK-READ"

type feedbackReadSnapshotStore struct {
	feedback.Store
	after func()
}

func TestFeedbackReadRoleSlugsWithEqualCapabilities(t *testing.T) {
	for _, endpoint := range []string{"api-item", "page-item"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
			manager, users, _, _, owner := dashboardAuthorityIdentity(t, s, nil)
			roles := []auth.Role{{Slug: "read-one", Name: "First reader", Capabilities: []string{auth.CapabilityProfileWriteOwn}}, {Slug: "read-two", Name: "Second reader", Capabilities: []string{auth.CapabilityProfileWriteOwn}}}
			if err := users.EnsureRoles(t.Context(), roles); err != nil {
				t.Fatal(err)
			}
			user, cookie, principal := createAndLoginTestUser(t, manager, owner, "equal-cap-reader", "equal-cap-reader@example.test", "Reader", "read-one")
			base, item := feedbackReadFixture(t, s, owner, true)
			board, err := base.Get(t.Context(), "read-authority")
			if err != nil {
				t.Fatal(err)
			}
			settings := board.Settings
			settings.Permissions = []feedback.Grant{{Role: "read-one", Read: true, Moderate: true}}
			if _, err := base.Apply(t.Context(), board.Slug, feedbackActor(owner), feedback.Command{Action: "configure", Key: "equal-cap-reader-grants", Version: board.Version, Settings: &settings}, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			changed := false
			s.SetFeedbackStore(&feedbackReadSnapshotStore{Store: base, after: func() {
				changed = true
				if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: user.Status, RoleSlugs: []string{"read-two"}}); err != nil {
					t.Fatal(err)
				}
				current, err := manager.ResolveSession(t.Context(), cookie.Value)
				if err != nil || !slices.Equal(current.Capabilities, principal.Capabilities) || slices.Equal(current.RoleSlugs, principal.RoleSlugs) {
					t.Fatal("fixture must change only role slugs", err)
				}
			}})
			r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil)
			r.AddCookie(cookie)
			w, aborted := commentAuthorityServe(handler, r)
			if !changed || aborted || w.Code != 403 || strings.Contains(w.Body.String(), feedbackReadMarker) {
				t.Fatal("role-based access retained", changed, aborted, w.Code)
			}
		})
	}
}

func TestFeedbackReadDisabledModuleAdminAccess(t *testing.T) {
	for _, endpoint := range []string{"admin-directory", "admin-board"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			_, item := feedbackReadFixture(t, s, owner, true)
			accountAuthorityModule(t, s, "feedback", false)
			r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil)
			r.AddCookie(cookie)
			w, aborted := commentAuthorityServe(handler, r)
			if aborted || w.Code != 200 || !strings.Contains(w.Body.String(), feedbackReadMarker) {
				t.Fatal("disabled module settings inaccessible", aborted, w.Code)
			}
		})
	}
}

func (s *feedbackReadSnapshotStore) Get(ctx context.Context, slug string) (feedback.Board, error) {
	b, err := s.Store.Get(ctx, slug)
	runAutosaveBoundary(&s.after)
	return b, err
}

func (s *feedbackReadSnapshotStore) List(ctx context.Context) ([]feedback.Board, error) {
	b, err := s.Store.List(ctx)
	runAutosaveBoundary(&s.after)
	return b, err
}

func feedbackReadFixture(t *testing.T, s *Server, owner auth.Principal, private bool) (*feedback.FileStore, feedback.Result) {
	t.Helper()
	base, err := feedback.NewFileStore("")
	if err != nil {
		t.Fatal(err)
	}
	settings := feedback.Defaults()
	settings.Name = feedbackReadMarker + "-BOARD"
	now := time.Now().UTC()
	actor := feedbackActor(owner)
	if _, err = base.Apply(t.Context(), "read-authority", actor, feedback.Command{Action: "create", Key: "read-authority-create", Settings: &settings}, now); err != nil {
		t.Fatal(err)
	}
	result, err := base.Apply(t.Context(), "read-authority", actor, feedback.Command{Action: "submit", Key: "read-authority-submit", Version: 1, Title: feedbackReadMarker + "-TITLE", Body: feedbackReadMarker + "-BODY", Kind: "issue", Private: private}, now)
	if err != nil {
		t.Fatal(err)
	}
	s.SetFeedbackStore(base)
	return base, result
}

func feedbackReadPath(endpoint string, item int64) string {
	return map[string]string{
		"directory":       "/feedback/",
		"page-board":      "/feedback/read-authority/",
		"page-item":       fmt.Sprintf("/feedback/read-authority/items/%d", item),
		"api-board":       "/api/v1/feedback/read-authority",
		"api-item":        fmt.Sprintf("/api/v1/feedback/read-authority/items/%d", item),
		"admin-directory": "/admin/features/",
		"admin-board":     "/admin/features/?edit=read-authority",
	}[endpoint]
}

func TestFeedbackReadRechecksAfterSnapshot(t *testing.T) {
	for _, endpoint := range []string{"directory", "page-board", "page-item", "api-board", "api-item", "admin-directory", "admin-board"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "board-permission", "hidden", "allowed"} {
			if strings.HasPrefix(endpoint, "admin") && change == "module" {
				continue
			}
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
				user, cookie, _ := createAndLoginTestUser(t, manager, owner, "feedback-reader", "feedback-reader@example.test", "Feedback reader", "administrator")
				base, item := feedbackReadFixture(t, s, owner, true)
				changed := false
				s.SetFeedbackStore(&feedbackReadSnapshotStore{Store: base, after: func() {
					changed = true
					switch change {
					case "module":
						accountAuthorityModule(t, s, "feedback", false)
					case "board-permission", "hidden":
						b, err := base.Get(t.Context(), "read-authority")
						if err != nil {
							t.Fatal(err)
						}
						cmd := feedback.Command{Action: "visibility", Key: "read-authority-change", Version: b.Version, ItemID: item.ItemID, Visibility: "hidden"}
						if change == "board-permission" {
							settings := b.Settings
							settings.Permissions = nil
							cmd = feedback.Command{Action: "configure", Key: "read-authority-change", Version: b.Version, Settings: &settings}
						}
						if _, err := base.Apply(t.Context(), "read-authority", feedbackActor(owner), cmd, time.Now().UTC()); err != nil {
							t.Fatal(err)
						}
					default:
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}})
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+feedbackReadPath(endpoint, item.ItemID), nil)
				r.AddCookie(cookie)
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("snapshot not reached", w.Code)
				}
				want := map[string]int{"logout": 401, "logout-with-fallback": 401, "suspension": 401, "permission": 403, "module": 404, "board-permission": 409, "hidden": 409, "allowed": 200}[change]
				if aborted || w.Code != want {
					t.Error("read authority response", aborted, w.Code, want)
				}
				if change == "allowed" {
					if !strings.Contains(w.Body.String(), feedbackReadMarker) {
						t.Error("authorized view missing")
					}
				} else if strings.Contains(w.Body.String(), feedbackReadMarker) {
					t.Error("stale private snapshot exposed")
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("personalized response cache policy", w.Header().Get("Cache-Control"))
				}
			})
		}
	}
}
