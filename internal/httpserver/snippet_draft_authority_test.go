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

type snippetDraftAuthorityRepository struct {
	content.Repository
	afterPreview, beforeSubmit, afterSubmit func()
}

func (r *snippetDraftAuthorityRepository) PreviewSnippetDraft(ctx context.Context, u content.SnippetDraftRequest, a content.SnippetAccess) (content.SnippetDraftPlan, error) {
	plan, err := r.Repository.PreviewSnippetDraft(ctx, u, a)
	runAutosaveBoundary(&r.afterPreview)
	return plan, err
}

func (r *snippetDraftAuthorityRepository) Submit(ctx context.Context, u content.Submission) (content.SubmissionResult, error) {
	runAutosaveBoundary(&r.beforeSubmit)
	result, err := r.Repository.Submit(ctx, u)
	runAutosaveBoundary(&r.afterSubmit)
	return result, err
}

func TestSnippetDraftAuthorityBoundaries(t *testing.T) {
	for _, operation := range []string{"preview", "create", "replay"} {
		for _, boundary := range []string{"body", "storage", "headers"} {
			for _, change := range []string{"logout", "fallback", "permission", "suspension", "outage", "cancel", "api-disabled", "scope-own", "scope-foreign", "allowed"} {
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "snippet-draft-editor", "snippet-draft@example.test", "Draft editor", "editor")
					base := s.repository
					snippet, err := base.SaveSnippet(t.Context(), 0, content.Mutation{}, content.SnippetInput{Title: "Shared body", ContentSource: "<p>PRIVATE-DRAFT-PREVIEW</p>", Visibility: content.SnippetShared}, snippetAccess(owner))
					if err != nil {
						t.Fatal(err)
					}
					author := actor
					if change == "scope-foreign" {
						author = owner
					}
					post, err := base.Create(t.Context(), content.PostInput{Title: "Source", AuthorID: author.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: 1})})
					if err != nil {
						t.Fatal(err)
					}
					u := content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
					plan, err := base.PreviewSnippetDraft(t.Context(), u, snippetAccess(actor))
					if err != nil {
						t.Fatal(err)
					}
					if operation != "preview" {
						u.Digest, u.RequestKey = plan.Digest, strings.Repeat("e", 64)
					}
					if operation == "replay" {
						command, err := content.NewSnippetDraftSubmission(u, snippetAccess(actor))
						if err != nil {
							t.Fatal(err)
						}
						if _, err = base.Submit(t.Context(), command); err != nil {
							t.Fatal(err)
						}
					}
					body, _ := json.Marshal(u)
					path := fmt.Sprintf("https://example.test/api/v1/admin/contents/%d/snippet-draft", post.ID)
					if operation == "preview" {
						path += "/preview"
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body))).WithContext(ctx)
					for k, v := range authenticatedAPIHeaders(actor) {
						r.Header.Set(k, v)
					}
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
							sessions.getErr = errors.New("PRIVATE-DRAFT-SESSION-OUTAGE")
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
					wrapper := &snippetDraftAuthorityRepository{Repository: base}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					}
					if boundary == "storage" {
						if operation == "preview" {
							wrapper.afterPreview = after
						} else {
							wrapper.beforeSubmit = after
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
					allowed := change == "allowed" || change == "scope-own" || change == "scope-foreign" && operation == "replay" || change == "scope-foreign" && operation == "create" && boundary == "headers"
					all, err := base.ListAdmin(t.Context(), content.AdminQuery{Limit: 10})
					want := 1
					if operation == "replay" || operation == "create" && (allowed || boundary == "headers") {
						want = 2
					}
					if err != nil || all.Total != want {
						t.Error("revocation changed commit boundary", all.Total, want, err)
					}
					if allowed {
						wantStatus := 201
						if operation == "preview" {
							wantStatus = 200
						}
						if aborted || response.Code != wantStatus || !json.Valid(response.Body.Bytes()) {
							t.Fatal("valid request failed", response.Code, aborted, response.Body.String())
						}
						return
					}
					if boundary == "headers" || change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Error("revoked response not aborted before private body", response.Code, aborted, response.Body.Len())
						}
						return
					}
					wantStatus := 401
					if change == "permission" {
						wantStatus = 403
					}
					if change == "scope-foreign" || change == "api-disabled" {
						wantStatus = 404
					}
					if change == "outage" {
						wantStatus = 503
					}
					if aborted || response.Code != wantStatus || strings.Contains(response.Body.String(), "PRIVATE-DRAFT") || response.Header().Get("Location") != "" {
						t.Error("revoked request exposed result", response.Code, wantStatus, aborted, response.Body.String())
					}
					if change == "outage" && (response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5") {
						t.Error("outage destroyed session or omitted retry", response.Header())
					}
				})
			}
		}
	}
}
