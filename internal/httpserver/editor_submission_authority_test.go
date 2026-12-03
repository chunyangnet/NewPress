package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

type submissionBoundaryWriter struct {
	http.ResponseWriter
	after func()
}

func (w *submissionBoundaryWriter) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	runAutosaveBoundary(&w.after)
}

func TestEditorSubmissionOutputAuthority(t *testing.T) {
	for _, route := range []string{"create", "edit"} {
		for _, mode := range []string{"saved", "replay", "validation"} {
			for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "outage", "cancel", "allowed", "scope-own", "scope-foreign"} {
				if route != "edit" && strings.HasPrefix(change, "scope-") {
					continue
				}
				t.Run(route+"/"+mode+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "submission-writer", "submission-writer@example.test", "Submission writer", "editor")
					form := url.Values{"csrf_token": {actor.CSRFToken}, "action": {"save"}, "title": {"Submission output"}, "type": {"post"}, "status": {"draft"}, "comment_status": {"open"}, "published_timezone": {"Asia/Shanghai"}, "published_source": {"canonical"}}
					path, key := "/admin/content/new/", "submission-output-key"
					var original content.Post
					if route == "edit" {
						var err error
						author := actor
						if change == "scope-foreign" {
							author = owner
						}
						original, err = s.repository.Create(t.Context(), content.PostInput{Title: "Original", AuthorID: author.UserID, AuthorName: author.Label(), Status: content.StatusDraft})
						if err != nil {
							t.Fatal(err)
						}
						path = fmt.Sprintf("/admin/content/%d/edit/", original.ID)
						form.Set("version", "1")
					}
					if mode == "replay" {
						first := editorSubmit(handler, cookie, path, key, form, nil)
						if first.Code != 200 {
							t.Fatal("initial commit failed", first.Code, first.Body.String())
						}
					}
					if mode == "validation" {
						form.Set("title", "")
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := httptest.NewRequest(http.MethodPost, "https://example.test"+path, strings.NewReader(form.Encode())).WithContext(ctx)
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					r.Header.Set("Origin", "https://example.test")
					r.Header.Set("Sec-Fetch-Site", "same-origin")
					r.Header.Set("X-NewPress-Editor", "1")
					r.Header.Set("Idempotency-Key", key)
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					response := httptest.NewRecorder()
					reached := false
					writer := &submissionBoundaryWriter{ResponseWriter: response, after: func() {
						reached = true
						switch change {
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("PRIVATE-SUBMISSION-SESSION-FAILURE")
						case "scope-own", "scope-foreign":
							_, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: user.Status, RoleSlugs: []string{"author"}})
							if err != nil {
								t.Fatal(err)
							}
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}}
					aborted := false
					func() {
						defer func() {
							if v := recover(); v != nil {
								if v != http.ErrAbortHandler {
									panic(v)
								}
								aborted = true
							}
						}()
						handler.ServeHTTP(writer, r)
					}()
					if !reached {
						t.Fatal("output boundary was not reached")
					}
					list, err := s.repository.ListAdmin(t.Context(), content.AdminQuery{Limit: 10})
					wantCount, wantVersion := 1, int64(1)
					if route == "edit" && mode != "validation" {
						wantVersion = 2
					}
					if route == "create" && mode == "validation" {
						wantCount = 0
					}
					if err != nil || list.Total != wantCount || (wantCount > 0 && list.Items[0].Version != wantVersion) {
						t.Fatal("output revocation changed commit semantics", list, err)
					}
					if change != "allowed" && change != "scope-own" {
						if !aborted || response.Body.Len() != 0 {
							t.Error("revoked output leaked a receipt or validation body", response.Code, aborted, response.Body.Len())
						}
						return
					}
					var doc struct {
						Saved, Replayed bool
						Error           string
					}
					wantStatus := 200
					if mode == "validation" {
						wantStatus = 422
					}
					if aborted || response.Code != wantStatus || json.Unmarshal(response.Body.Bytes(), &doc) != nil ||
						doc.Saved != (mode != "validation") || doc.Replayed != (mode == "replay") || (mode == "validation" && doc.Error != "validation_failed") {
						t.Fatal("valid output failed", response.Code, response.Body.String(), aborted)
					}
				})
			}
		}
	}
}
