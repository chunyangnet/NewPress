package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/community"
)

func TestCirclePreviewCancellationAndOutage(t *testing.T) {
	for _, boundary := range []string{"body", "snapshot", "versions"} {
		for _, change := range []string{"cancel", "session-outage", "store-outage"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
				_, _, sessions, cookie, owner := dashboardAuthorityIdentity(t, s, nil)
				fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
				sessions.SessionStore = fault
				base := attachmentAuthorityCircle(t, s, owner)
				versionStore := &circleReadVersionStore{FileStore: base}
				snapshotStore := &communityOutputCircleStore{Store: base}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				changed := false
				after := func() {
					changed = true
					switch change {
					case "cancel":
						cancel()
					case "session-outage":
						fault.fail.Store(true)
					case "store-outage":
						versionStore.versionErr = errors.New("PRIVATE-PREVIEW-STORE-ERROR")
						snapshotStore.getErr = versionStore.versionErr
					}
				}
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/community/circles/authority/preview", strings.NewReader(`{"body":"PRIVATE-PREVIEW-TEXT","format":"plain","attachments":[]}`)).WithContext(ctx)
				r.AddCookie(cookie)
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-CSRF-Token", owner.CSRFToken)
				switch boundary {
				case "body":
					s.SetCommunityStore(snapshotStore)
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
				case "snapshot":
					snapshotStore.afterGet = after
					s.SetCommunityStore(snapshotStore)
				case "versions":
					versionStore.afterVersions = after
					s.SetCommunityStore(versionStore)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("preview failure boundary not reached", w.Code)
				}
				if change == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("cancelled preview returned bytes", aborted, w.Code, w.Body.Len())
					}
				} else if aborted || w.Code != 503 || strings.Contains(w.Body.String(), "PRIVATE-") || len(w.Result().Cookies()) != 0 {
					t.Fatal("preview failure leaked data or reset cookies", aborted, w.Code)
				}
				if boundary == "versions" && versionStore.gets != 1 {
					t.Fatal("preview copied full circle again", versionStore.gets)
				}
			})
		}
	}
}

func TestCirclePreviewRechecksAuthority(t *testing.T) {
	for _, boundary := range []string{"body", "snapshot", "headers"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "member-removed", "hidden-attachment", "allowed", "downgraded-member"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
				role := "administrator"
				if change == "member-removed" || change == "hidden-attachment" {
					role = "subscriber"
				}
				user, cookie, reader := createAndLoginTestUser(t, manager, owner, "preview-reader", "preview-reader@example.test", "Preview reader", role)
				base := attachmentAuthorityCircle(t, s, owner)
				admin := community.Actor{ID: owner.UserID, Admin: true}
				if role == "subscriber" || change == "downgraded-member" {
					attachmentAuthorityApply(t, base, community.Actor{ID: reader.UserID}, community.Command{Action: "join"})
				}
				c, _ := base.Get(t.Context(), "authority")
				file, _, err := s.circleFiles.Upload(t.Context(), base, c.Slug, admin, "preview-private-file", c.Version, "private.txt", strings.NewReader("Private file"), time.Now().UTC())
				if err != nil {
					t.Fatal(err)
				}
				topic := attachmentAuthorityApply(t, base, admin, community.Command{Action: "topic", Title: "Attachment topic", Body: "Body", Kind: "discussion", Attachments: []string{file.ID}})
				changed := false
				after := func() {
					changed = true
					switch change {
					case "module":
						accountAuthorityModule(t, s, "community", false)
					case "member-removed":
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "remove_member", UserID: reader.UserID})
					case "hidden-attachment":
						yes := true
						attachmentAuthorityApply(t, base, admin, community.Command{Action: "hide_topic", TopicID: topic.TopicID, Enabled: &yes})
					case "downgraded-member":
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, "permission")
					default:
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}
				payload, _ := json.Marshal(map[string]any{"body": "**PREVIEW-AUTHORITY-MARKER**", "format": "markdown", "attachments": []string{file.ID}})
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/community/circles/authority/preview", strings.NewReader(string(payload)))
				r.AddCookie(cookie)
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-CSRF-Token", reader.CSRFToken)
				w := httptest.NewRecorder()
				var output http.ResponseWriter = w
				switch boundary {
				case "body":
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
				case "snapshot":
					s.SetCommunityStore(&circleReadSnapshotStore{Store: base, after: after})
				case "headers":
					output = &aiEditorAuthorityHeaderWriter{ResponseWriter: w, after: after}
				}
				aborted := serveAIGenerationBoundary(handler, output, r)
				if !changed {
					t.Fatal("preview boundary not reached", w.Code)
				}
				if change == "allowed" || change == "downgraded-member" {
					if aborted || w.Code != 200 || !strings.Contains(w.Body.String(), "PREVIEW-AUTHORITY-MARKER") {
						t.Fatal("authorized preview failed", aborted, w.Code)
					}
				} else if boundary == "headers" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("preview continued after headers", aborted, w.Code, w.Body.Len())
					}
				} else {
					want := http.StatusUnauthorized
					if change == "permission" || change == "member-removed" || change == "hidden-attachment" {
						want = http.StatusForbidden
					}
					if change == "module" {
						want = http.StatusNotFound
					}
					if boundary == "snapshot" && (change == "member-removed" || change == "hidden-attachment") {
						want = http.StatusConflict
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PREVIEW-AUTHORITY-MARKER") {
						t.Fatal(fmt.Sprintf("stale preview: aborted=%t status=%d want=%d", aborted, w.Code, want))
					}
				}
			})
		}
	}
}
