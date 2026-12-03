package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/contenthtml"
)

func TestSnippetDraftPreviewOutputAuthority(t *testing.T) {
	for _, boundary := range []string{"prepared", "headers", "stream"} {
		for _, change := range []string{"logout", "withdraw", "snippet-edit", "source-edit", "scope-own", "scope-foreign", "allowed"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, _, _, owner := newProfileCommitServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "snippet-output-editor", "output@example.test", "Output editor", "editor")
				base := s.repository
				snippet, err := base.SaveSnippet(t.Context(), 0, content.Mutation{}, content.SnippetInput{Title: "Shared", ContentSource: "<p>PRIVATE-SNIPPET-BODY</p>", Visibility: content.SnippetShared}, snippetAccess(owner))
				if err != nil {
					t.Fatal(err)
				}
				author := actor.UserID
				if change == "scope-foreign" {
					author = owner.UserID
				}
				post, err := base.Create(t.Context(), content.PostInput{Title: "Large source", AuthorID: author, ContentSource: "<p>" + strings.Repeat("SOURCE", 210000) + "</p>" + contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: 1})})
				if err != nil {
					t.Fatal(err)
				}
				reached := false
				changeState := func() {
					reached = true
					switch change {
					case "logout":
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, "logout")
					case "withdraw":
						_, err = base.WithdrawSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, snippetAccess(owner))
					case "snippet-edit":
						_, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, content.SnippetInput{Title: "Changed", ContentSource: "<p>changed</p>", Visibility: content.SnippetShared}, snippetAccess(owner))
					case "source-edit":
						_, err = base.Update(t.Context(), post.ID, content.Mutation{ExpectedVersion: post.Version}, content.PostInput{Title: "changed source", AuthorID: author, ContentSource: "<p>changed</p>"})
					case "scope-own", "scope-foreign":
						_, err = manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Status: user.Status, RoleSlugs: []string{"author"}})
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				u := content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
				body, _ := json.Marshal(u)
				r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("https://example.test/api/v1/admin/contents/%d/snippet-draft/preview", post.ID), strings.NewReader(string(body)))
				for k, v := range authenticatedAPIHeaders(actor) {
					r.Header.Set(k, v)
				}
				r.AddCookie(cookie)
				wrapper := &snippetDraftAuthorityRepository{Repository: base}
				if boundary == "prepared" {
					wrapper.afterPreview = changeState
				}
				s.repository = wrapper
				response := httptest.NewRecorder()
				var writer http.ResponseWriter = response
				if boundary == "headers" {
					writer = &submissionBoundaryWriter{ResponseWriter: response, after: changeState}
				}
				if boundary == "stream" {
					writer = &aiGenerationBoundaryWriter{ResponseRecorder: response, afterWrite: func([]byte) { runAutosaveBoundary(&changeState) }}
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
					t.Fatal("boundary not reached", response.Code, response.Body.Len())
				}
				if change == "allowed" || change == "scope-own" {
					if aborted || response.Code != 200 || !json.Valid(response.Body.Bytes()) || !strings.Contains(response.Body.String(), "PRIVATE-SNIPPET-BODY") {
						t.Fatal("valid large preview failed", response.Code, aborted, response.Body.Len())
					}
					return
				}
				if boundary == "prepared" {
					want := 404
					if change == "logout" {
						want = 401
					}
					if change == "snippet-edit" || change == "source-edit" {
						want = 412
					}
					if aborted || response.Code != want || strings.Contains(response.Body.String(), "PRIVATE-SNIPPET-BODY") {
						t.Fatal("prepared preview leaked", response.Code, aborted, response.Body.Len())
					}
				} else {
					want := 0
					if boundary == "stream" {
						want = privateResponseCheckBytes
					}
					if !aborted || response.Body.Len() != want || strings.Contains(response.Body.String(), "PRIVATE-SNIPPET-BODY") || json.Valid(response.Body.Bytes()) {
						t.Fatal("revoked preview not bounded", response.Body.Len(), want, aborted)
					}
				}
			})
		}
	}
}

func TestSnippetDraftCommittedReceiptOutputAuthority(t *testing.T) {
	for _, change := range []string{"logout", "deleted", "permission", "withdrawn-source", "allowed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			s, handler, manager, _, _, _, owner := newProfileCommitServer(t)
			user, cookie, actor := createAndLoginTestUser(t, manager, owner, "receipt-author", "receipt@example.test", "Receipt author", "author")
			base := s.repository
			snippet, err := base.SaveSnippet(t.Context(), 0, content.Mutation{}, content.SnippetInput{Title: "Shared", ContentSource: "<p>body</p>", Visibility: content.SnippetShared}, snippetAccess(owner))
			if err != nil {
				t.Fatal(err)
			}
			post, err := base.Create(t.Context(), content.PostInput{Title: "Source", AuthorID: actor.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: 1})})
			if err != nil {
				t.Fatal(err)
			}
			u := content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
			plan, err := base.PreviewSnippetDraft(t.Context(), u, snippetAccess(actor))
			if err != nil {
				t.Fatal(err)
			}
			u.Digest = plan.Digest
			u.RequestKey = strings.Repeat("b", 64)
			command, err := content.NewSnippetDraftSubmission(u, snippetAccess(actor))
			if err != nil {
				t.Fatal(err)
			}
			reached := false
			s.repository = &snippetDraftAuthorityRepository{Repository: base, afterSubmit: func() {
				reached = true
				result, e := base.FindSubmission(t.Context(), command.Key, command.Fingerprint)
				if e != nil {
					t.Fatal(e)
				}
				switch change {
				case "logout":
					autosaveAuthorityRevoke(t, manager, owner, user, cookie, "logout")
				case "deleted":
					_, err = base.ChangeStatus(t.Context(), result.Receipt.PostID, content.Mutation{ExpectedVersion: 1}, content.StatusTrash)
					if err == nil {
						_, err = base.BulkChangeStatus(t.Context(), content.BulkStatusChange{Items: []content.BulkMutation{{ID: result.Receipt.PostID, ExpectedVersion: 2}}, Status: content.StatusTrash, Delete: true})
					}
				case "permission":
					autosaveAuthorityRevoke(t, manager, owner, user, cookie, "permission")
				case "withdrawn-source":
					_, err = base.WithdrawSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, snippetAccess(owner))
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			body, _ := json.Marshal(u)
			r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("https://example.test/api/v1/admin/contents/%d/snippet-draft", post.ID), strings.NewReader(string(body)))
			for k, v := range authenticatedAPIHeaders(actor) {
				r.Header.Set(k, v)
			}
			r.AddCookie(cookie)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, r)
			want := 201
			switch change {
			case "logout":
				want = 401
			case "deleted":
				want = 409
			case "permission":
				want = 403
			}
			if !reached || response.Code != want {
				t.Fatal("receipt authority", reached, response.Code, response.Body.String())
			}
			if want != 201 && (response.Header().Get("Location") != "" || strings.Contains(response.Body.String(), "editor_url")) {
				t.Fatal("private receipt leaked")
			}
		})
	}
}
