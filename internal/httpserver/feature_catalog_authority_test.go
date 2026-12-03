package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/feedback"
)

func TestFeatureCatalogLinkSnapshot(t *testing.T) {
	for _, change := range []string{"board-hidden", "item-hidden", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			base, item, _ := linkPageReadFixture(t, s, owner, false)
			s.SetLinkPageStore(&linkPageReadSnapshotStore{Store: base, after: func() {
				if change != "allowed" {
					linkPageReadChange(t, s, base, owner, item, change)
				}
			}})
			r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/features/", nil)
			r.AddCookie(cookie)
			w, aborted := commentAuthorityServe(handler, r)
			want := 409
			if change == "allowed" {
				want = 200
			}
			if aborted || w.Code != want || (change == "allowed") != strings.Contains(w.Body.String(), linkPageReadMarker) {
				t.Fatal("catalog mixed snapshot", aborted, w.Code, want)
			}
		})
	}
}

func TestFeatureCatalogOutputAuthority(t *testing.T) {
	for _, boundary := range []string{"versions", "headers", "view", "cancel", "store-outage", "session-outage", "allowed"} {
		t.Run(boundary, func(t *testing.T) {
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
			base, _, _ := linkPageReadFixture(t, s, owner, false)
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
					store.versionErr = errors.New("PRIVATE-CATALOG-FAULT")
				case "session-outage":
					failSession()
				default:
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Error(err)
					}
				}
			}
			w := httptest.NewRecorder()
			var out http.ResponseWriter = w
			switch boundary {
			case "headers":
				out = &aiEditorAuthorityHeaderWriter{ResponseWriter: w, after: after}
			case "view":
				s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: after}
			default:
				store.afterVersions = after
			}
			r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/features/", nil).WithContext(ctx)
			r.AddCookie(cookie)
			aborted := serveAIGenerationBoundary(handler, out, r)
			if !changed || store.gets != 0 {
				t.Fatal("catalog boundary or full read", changed, store.gets)
			}
			if boundary == "headers" || boundary == "cancel" {
				if !aborted || w.Body.Len() != 0 {
					t.Fatal("revoked catalog completed", aborted, w.Code)
				}
				return
			}
			want := 401
			if boundary == "allowed" {
				want = 200
			} else if boundary == "store-outage" || boundary == "session-outage" {
				want = 503
			}
			if aborted || w.Code != want || (boundary == "allowed") != strings.Contains(w.Body.String(), linkPageReadMarker) {
				t.Fatal("catalog output", aborted, w.Code, want)
			}
			if strings.Contains(w.Body.String(), "PRIVATE-CATALOG-FAULT") || w.Header().Get("Cache-Control") != "no-store" {
				t.Error("unsafe catalog error")
			}
			if boundary == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
				t.Error("outage policy")
			}
		})
	}
}

func TestFeatureCatalogFeedbackEditorIgnoresUnrelatedLinks(t *testing.T) {
	s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
	base, _, _ := linkPageReadFixture(t, s, owner, false)
	store := &linkPageReadVersionStore{FileStore: base, versionErr: errors.New("unrelated link storage unavailable")}
	s.SetLinkPageStore(store)
	settings := feedback.Defaults()
	if _, err := s.feedback.Apply(t.Context(), "read-authority", feedbackActor(owner), feedback.Command{Action: "create", Key: "separate-feedback-editor", Settings: &settings}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/features/?edit=read-authority", nil)
	r.AddCookie(cookie)
	w, aborted := commentAuthorityServe(handler, r)
	if aborted || w.Code != 200 || store.gets != 0 || store.reads != 0 || strings.Contains(w.Body.String(), linkPageReadMarker) {
		t.Fatal("unrelated links blocked feedback editor", aborted, w.Code, store.reads)
	}
}
