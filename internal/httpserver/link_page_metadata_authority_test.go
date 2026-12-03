package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

func TestLinkPageMetadataRechecksAfterBody(t *testing.T) {
	for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "csrf", "cancel", "session-outage", "allowed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			s, _, manager, _, fallback, owner := newPersistentAdminTestServer(t)
			var failSession func()
			if change == "session-outage" {
				m, _, sessions, c, p := dashboardAuthorityIdentity(t, s, nil)
				manager, fallback, owner = m, c, p
				fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
				sessions.SessionStore = fault
				failSession = func() { fault.fail.Store(true) }
			}
			user, cookie, actor := createAndLoginTestUser(t, manager, owner, "metadata-reader", "metadata-reader@example.test", "Metadata reader", "administrator")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// A rejected loopback URL keeps the original-code comparison offline.
			payload, _ := json.Marshal(map[string]any{"url": "https://127.0.0.1/", "expected_user_id": actor.UserID})
			r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-metadata", bytes.NewReader(payload)).WithContext(ctx)
			r.AddCookie(cookie)
			if change == "logout-with-fallback" {
				r.AddCookie(fallback)
			}
			r.Header.Set("Origin", "https://example.test")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-CSRF-Token", actor.CSRFToken)
			changed := false
			r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
				changed = true
				switch change {
				case "module":
					accountAuthorityModule(t, s, "links", false)
				case "csrf":
					r.Header.Set("X-CSRF-Token", "changed-token")
				case "cancel":
					cancel()
				case "session-outage":
					failSession()
				default:
					autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
				}
			}}
			w, aborted := commentAuthorityServe(s.routes(), r)
			if !changed {
				t.Fatal("body not read", w.Code)
			}
			if change == "cancel" {
				if !aborted || w.Body.Len() != 0 {
					t.Fatal("cancelled extraction completed", aborted, w.Code)
				}
				return
			}
			want := map[string]int{"logout": 401, "logout-with-fallback": 401, "suspension": 401, "permission": 403, "module": 404, "csrf": 403, "session-outage": 503, "allowed": 422}[change]
			if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
				t.Fatal("metadata authority response", aborted, w.Code, want)
			}
			if change == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
				t.Error("outage cookie or retry policy")
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("missing no-store")
			}
		})
	}
}

func TestLinkPageMetadataFailureResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		abort  bool
	}{
		{"child-timeout", context.DeadlineExceeded, 504, false},
		{"request-timeout", context.DeadlineExceeded, 0, true},
		{"cancel", context.Canceled, 0, true},
		{"unknown", errors.New("PRIVATE-METADATA-FAULT"), 503, false},
		{"invalid", linkpage.ErrInvalid, 422, false},
		{"session-outage", auth.ErrSessionUnavailable, 503, false},
		{"forbidden", auth.ErrSessionForbidden, 403, false},
		{"logged-out", auth.ErrSessionNotFound, 401, false},
		{"module-disabled", errLinkPageWriteDisabled, 404, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-metadata", nil)
			if tc.name == "request-timeout" {
				ctx, cancel := context.WithDeadline(r.Context(), time.Now().Add(-time.Second))
				defer cancel()
				r = r.WithContext(ctx)
			}
			w, aborted := commentAuthorityServe(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				s.linkPageMetadataError(w, r, tc.err)
			}), r)
			if aborted != tc.abort || !tc.abort && w.Code != tc.status || strings.Contains(w.Body.String(), "PRIVATE-") || tc.abort && w.Body.Len() != 0 {
				t.Fatal("metadata failure response", aborted, w.Code, tc.status, w.Body.String())
			}
			if tc.name == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
				t.Fatal("outage response changed session")
			}
		})
	}
}
