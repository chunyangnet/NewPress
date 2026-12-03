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

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/contenthtml"
)

type snippetAuthorityRepository struct {
	content.Repository
	beforeWrite, afterRead func()
}

func (r *snippetAuthorityRepository) SaveSnippet(ctx context.Context, id int64, m content.Mutation, in content.SnippetInput, a content.SnippetAccess) (content.Snippet, error) {
	runAutosaveBoundary(&r.beforeWrite)
	return r.Repository.SaveSnippet(ctx, id, m, in, a)
}
func (r *snippetAuthorityRepository) WithdrawSnippet(ctx context.Context, id int64, m content.Mutation, a content.SnippetAccess) (content.Snippet, error) {
	runAutosaveBoundary(&r.beforeWrite)
	return r.Repository.WithdrawSnippet(ctx, id, m, a)
}
func (r *snippetAuthorityRepository) ApplySnippetUpdate(ctx context.Context, u content.SnippetUpdate, a content.SnippetAccess) (content.SnippetResult, error) {
	runAutosaveBoundary(&r.beforeWrite)
	return r.Repository.ApplySnippetUpdate(ctx, u, a)
}
func (r *snippetAuthorityRepository) PreviewSnippetUpdate(ctx context.Context, u content.SnippetUpdate, a content.SnippetAccess) (content.SnippetPlan, error) {
	v, err := r.Repository.PreviewSnippetUpdate(ctx, u, a)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}
func (r *snippetAuthorityRepository) ListSnippets(ctx context.Context, a content.SnippetAccess, limit, offset int) (content.SnippetList, error) {
	v, err := r.Repository.ListSnippets(ctx, a, limit, offset)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}
func (r *snippetAuthorityRepository) GetSnippet(ctx context.Context, id int64, a content.SnippetAccess) (content.SnippetRecord, error) {
	v, err := r.Repository.GetSnippet(ctx, id, a)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}
func (r *snippetAuthorityRepository) GetSnippetPage(ctx context.Context, id int64, a content.SnippetAccess, before int64, limit int) (content.SnippetPage, error) {
	v, err := r.Repository.GetSnippetPage(ctx, id, a, before, limit)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}
func (r *snippetAuthorityRepository) SnippetImpacts(ctx context.Context, id int64, a content.SnippetAccess, limit, offset int) (content.SnippetImpacts, error) {
	v, err := r.Repository.SnippetImpacts(ctx, id, a, limit, offset)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}

func TestSnippetAuthorityBoundaries(t *testing.T) {
	for _, operation := range []string{"create", "save", "withdraw", "withdraw-replay", "preview", "apply", "replay", "list", "detail", "summary", "impacts", "page-list", "page-edit"} {
		for _, boundary := range []string{"body", "storage", "headers"} {
			writing := operation == "create" || operation == "save" || strings.HasPrefix(operation, "withdraw") || operation == "apply" || operation == "replay"
			if boundary == "body" && !writing && operation != "preview" {
				continue
			}
			for _, change := range []string{"allowed", "logout", "fallback", "permission", "outage", "cancel", "api-disabled", "scope-own", "scope-foreign"} {
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "snippet-editor", "snippet-editor@example.test", "Editor", "editor")
					base := s.repository
					a := snippetAccess(actor)
					snippet, err := base.SaveSnippet(t.Context(), 0, content.Mutation{}, content.SnippetInput{Title: "PRIVATE-SNIPPET-HISTORY", ContentSource: "<p>PRIVATE-SNIPPET-HISTORY</p>", Visibility: content.SnippetPrivate}, a)
					if err != nil {
						t.Fatal(err)
					}
					snippet, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, content.SnippetInput{Title: "PRIVATE-SNIPPET-TITLE", ContentSource: "<p>PRIVATE-SNIPPET-BODY</p>", Visibility: content.SnippetShared}, a)
					if err != nil {
						t.Fatal(err)
					}
					author := actor.UserID
					if change == "scope-foreign" {
						author = owner.UserID
					}
					post, err := base.Create(t.Context(), content.PostInput{Title: "PRIVATE-SNIPPET-POST", AuthorID: author, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: snippet.CurrentVersion})})
					if err != nil {
						t.Fatal(err)
					}
					snippet, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, content.SnippetInput{Title: "PRIVATE-SNIPPET-TITLE", ContentSource: "<p>PRIVATE-SNIPPET-NEW-BODY</p>", Visibility: content.SnippetShared}, a)
					if err != nil {
						t.Fatal(err)
					}
					u := content.SnippetUpdate{SnippetID: snippet.ID, SnippetVersion: snippet.Version, Items: []content.SnippetSelection{{ID: post.ID, Version: post.Version}}}
					plan, err := base.PreviewSnippetUpdate(t.Context(), u, a)
					if err != nil {
						t.Fatal(err)
					}
					u.Digest, u.RequestKey = plan.Digest, strings.Repeat("d", 64)
					if operation == "replay" {
						if _, err = base.ApplySnippetUpdate(t.Context(), u, a); err != nil {
							t.Fatal(err)
						}
					}
					if operation == "withdraw-replay" {
						snippet, err = base.WithdrawSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, a)
						if err != nil {
							t.Fatal(err)
						}
					}
					method, path, body := http.MethodGet, fmt.Sprintf("/api/v1/admin/snippets/%d", snippet.ID), ""
					switch operation {
					case "create", "save":
						method = http.MethodPut
						if operation == "create" {
							method, path = http.MethodPost, "/api/v1/admin/snippets"
						}
						body = `{"title":"PRIVATE-SNIPPET-SAVED","content_source":"<p>updated</p>","visibility":"shared"}`
					case "withdraw", "withdraw-replay":
						method, path = http.MethodPost, path+"/withdraw"
					case "preview", "apply", "replay":
						method = http.MethodPost
						action := operation
						if action == "replay" {
							action = "apply"
						}
						path += "/" + action
						raw, _ := json.Marshal(u)
						body = string(raw)
					case "list":
						path = "/api/v1/admin/snippets"
					case "summary":
						path += "?view=summary"
					case "impacts":
						path += "/impacts"
					case "page-list":
						path = "/admin/snippets/"
					case "page-edit":
						path = fmt.Sprintf("/admin/snippets/?edit=%d", snippet.ID)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body)).WithContext(ctx)
					for k, v := range authenticatedAPIHeaders(actor) {
						r.Header.Set(k, v)
					}
					r.Header.Set("If-Match", snippetETag(snippet))
					r.AddCookie(cookie)
					if change == "fallback" {
						r.AddCookie(fallback)
					}
					reached := false
					after := func() {
						reached = true
						switch change {
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("PRIVATE-SNIPPET-OUTAGE")
						case "api-disabled":
							settings := s.siteSettings.Snapshot()
							settings.Settings.API.AdminContentEnabled = false
							if _, _, err := s.siteSettings.Save(settings.Revision, settings.Settings); err != nil {
								t.Fatal(err)
							}
						case "scope-own", "scope-foreign":
							if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Status: user.Status, RoleSlugs: []string{"author"}}); err != nil {
								t.Fatal(err)
							}
						case "fallback":
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, "logout-with-fallback")
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}
					wrapper := &snippetAuthorityRepository{Repository: base}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					}
					if boundary == "storage" {
						if writing {
							wrapper.beforeWrite = after
						} else {
							wrapper.afterRead = after
						}
					}
					s.repository = wrapper
					response := httptest.NewRecorder()
					var writer http.ResponseWriter = response
					if boundary == "headers" {
						writer = &submissionBoundaryWriter{ResponseWriter: response, after: after}
					}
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
						t.Fatal("boundary not reached", response.Code, response.Body.String())
					}
					page := strings.HasPrefix(operation, "page-")
					allowed := change == "allowed" || change == "api-disabled" && page
					if strings.HasPrefix(change, "scope-") {
						allowed = operation == "replay" || operation == "apply" && (change == "scope-own" || boundary == "headers") || operation == "preview" && change == "scope-own"
					}
					got, err := base.GetSnippet(t.Context(), snippet.ID, a)
					if err != nil {
						t.Fatal(err)
					}
					wantVersion := snippet.Version
					if (operation == "save" || operation == "withdraw") && (allowed || boundary == "headers") {
						wantVersion++
					}
					if got.Version != wantVersion {
						t.Error("unexpected snippet commit", got.Version, wantVersion)
					}
					list, err := base.ListSnippets(t.Context(), a, 100, 0)
					wantTotal := 1
					if operation == "create" && (allowed || boundary == "headers") {
						wantTotal++
					}
					if err != nil || list.Total != wantTotal {
						t.Error("unexpected create", list.Total, wantTotal, err)
					}
					current, err := base.GetByID(t.Context(), post.ID)
					wantPost := post.Version
					if operation == "replay" || operation == "apply" && (allowed || boundary == "headers") {
						wantPost++
					}
					if err != nil || current.Version != wantPost {
						t.Error("unexpected post commit", current.Version, wantPost, err)
					}
					if allowed {
						want := 200
						if operation == "create" {
							want = 201
						}
						if aborted || response.Code != want || !page && !json.Valid(response.Body.Bytes()) {
							t.Fatal("valid request rejected", response.Code, aborted, response.Body.String())
						}
						return
					}
					if boundary == "headers" || change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Error("private bytes escaped", response.Code, aborted, response.Body.Len())
						}
						return
					}
					want := 401
					if change == "permission" || strings.HasPrefix(change, "scope-") {
						want = 403
					}
					if change == "outage" {
						want = 503
					}
					if change == "api-disabled" {
						want = 404
					}
					if aborted || response.Code != want || strings.Contains(response.Body.String(), "PRIVATE-SNIPPET") || response.Header().Get("ETag") != "" || response.Header().Get("Location") != "" {
						t.Error("revoked output", response.Code, want, aborted, response.Body.String())
					}
					if change == "outage" && (response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5") {
						t.Error("outage response", response.Header())
					}
				})
			}
		}
	}
}
