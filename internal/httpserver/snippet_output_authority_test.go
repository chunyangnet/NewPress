package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

func TestSnippetHistoryOutputAuthority(t *testing.T) {
	for _, boundary := range []string{"storage", "headers", "stream"} {
		for _, change := range []string{"allowed", "logout", "withdraw", "reshare", "downgrade"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, _, _, owner := newProfileCommitServer(t)
				role := "author"
				if change == "downgrade" {
					role = "editor"
				}
				user, cookie, _ := createAndLoginTestUser(t, manager, owner, "history-reader", "history@example.test", "Reader", role)
				base := s.repository
				var snippet content.Snippet
				for i := 0; i < 7; i++ {
					visibility := content.SnippetShared
					if i == 0 && change == "downgrade" {
						visibility = content.SnippetPrivate
					}
					var err error
					snippet, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, content.SnippetInput{Title: "History", ContentSource: "<p>" + strings.Repeat("H", 100000) + "PRIVATE-HISTORY-TAIL</p>", Visibility: visibility}, snippetAccess(owner))
					if err != nil {
						t.Fatal(err)
					}
				}
				reached := false
				after := func() {
					reached = true
					switch change {
					case "logout":
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, "logout")
					case "downgrade":
						if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Status: user.Status, RoleSlugs: []string{"author"}}); err != nil {
							t.Fatal(err)
						}
					case "withdraw", "reshare":
						withdrawn, err := base.WithdrawSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, snippetAccess(owner))
						if err != nil {
							t.Fatal(err)
						}
						if change == "reshare" {
							if _, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: withdrawn.Version}, content.SnippetInput{Title: "Reshared", ContentSource: "<p>new sharing generation</p>", Visibility: content.SnippetShared}, snippetAccess(owner)); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				wrapper := &snippetAuthorityRepository{Repository: base}
				if boundary == "storage" {
					wrapper.afterRead = after
				}
				s.repository = wrapper
				r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://example.test/api/v1/admin/snippets/%d", snippet.ID), nil)
				r.AddCookie(cookie)
				response := httptest.NewRecorder()
				var writer http.ResponseWriter = response
				if boundary == "headers" {
					writer = &submissionBoundaryWriter{ResponseWriter: response, after: after}
				}
				if boundary == "stream" {
					writer = &aiGenerationBoundaryWriter{ResponseRecorder: response, afterWrite: func([]byte) { runAutosaveBoundary(&after) }}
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
					t.Fatal("output boundary not reached", response.Code)
				}
				if change == "allowed" {
					if aborted || response.Code != 200 || !json.Valid(response.Body.Bytes()) || response.Body.Len() < privateResponseCheckBytes {
						t.Fatal("history unavailable", response.Code, aborted, response.Body.Len())
					}
					return
				}
				if boundary == "storage" {
					want := 404
					if change == "logout" {
						want = 401
					}
					if change == "reshare" {
						want = 412
					}
					if change == "downgrade" {
						want = 403
					}
					if aborted || response.Code != want || strings.Contains(response.Body.String(), "PRIVATE-HISTORY") || response.Header().Get("ETag") != "" {
						t.Fatal("prepared history leaked", response.Code, want, aborted)
					}
				} else {
					want := 0
					if boundary == "stream" {
						want = privateResponseCheckBytes
					}
					if !aborted || response.Body.Len() != want || json.Valid(response.Body.Bytes()) {
						t.Fatal("history stream not stopped", response.Body.Len(), want, aborted)
					}
				}
			})
		}
	}
}

type snippetFieldErrorRepository struct {
	content.Repository
	after func()
}

func (r *snippetFieldErrorRepository) PreviewSnippetUpdate(context.Context, content.SnippetUpdate, content.SnippetAccess) (content.SnippetPlan, error) {
	runAutosaveBoundary(&r.after)
	return content.SnippetPlan{}, &content.ValidationError{Fields: map[string]string{"items": "PRIVATE-SNIPPET-FIELD-DETAIL"}}
}

func TestSnippetFieldErrorAuthority(t *testing.T) {
	for _, boundary := range []string{"storage", "headers"} {
		for _, change := range []string{"allowed", "logout", "permission"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, _, _, owner := newProfileCommitServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "error-editor", "error@example.test", "Editor", "editor")
				after := func() { autosaveAuthorityRevoke(t, manager, owner, user, cookie, change) }
				wrapper := &snippetFieldErrorRepository{Repository: s.repository}
				if boundary == "storage" {
					wrapper.after = after
				}
				s.repository = wrapper
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/snippets/1/preview", strings.NewReader(`{"snippet_id":1,"snippet_version":1,"items":[{"id":1,"version":1}]}`))
				r.AddCookie(cookie)
				for k, v := range authenticatedAPIHeaders(actor) {
					r.Header.Set(k, v)
				}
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
				if change == "allowed" {
					if aborted || response.Code != 422 || !strings.Contains(response.Body.String(), "PRIVATE-SNIPPET-FIELD-DETAIL") {
						t.Fatal("valid field error rejected", response.Code, aborted)
					}
				} else if boundary == "headers" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatal("private field detail leaked", aborted, response.Body.String())
					}
				} else {
					want := 401
					if change == "permission" {
						want = 403
					}
					if aborted || response.Code != want || strings.Contains(response.Body.String(), "PRIVATE-SNIPPET") {
						t.Fatal("field error not protected", response.Code, aborted)
					}
				}
			})
		}
	}
}
