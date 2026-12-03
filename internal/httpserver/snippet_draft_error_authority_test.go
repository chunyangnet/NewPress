package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
)

type snippetDraftErrorRepository struct {
	content.Repository
	after func()
	cause error
}

func (r *snippetDraftErrorRepository) PreviewSnippetDraft(context.Context, content.SnippetDraftRequest, content.SnippetAccess) (content.SnippetDraftPlan, error) {
	runAutosaveBoundary(&r.after)
	return content.SnippetDraftPlan{}, r.cause
}

func TestSnippetDraftFieldErrorAuthority(t *testing.T) {
	for _, boundary := range []string{"storage", "headers"} {
		for _, change := range []string{"logout", "permission", "allowed"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, _, _, owner := newProfileCommitServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "field-editor", "field@example.test", "Field editor", "editor")
				const private = "PRIVATE-SNIPPET-FIELD-DETAIL"
				reached := false
				after := func() { reached = true; autosaveAuthorityRevoke(t, manager, owner, user, cookie, change) }
				wrapper := &snippetDraftErrorRepository{Repository: s.repository, cause: &content.ValidationError{Fields: map[string]string{"content_source": private}}}
				if boundary == "storage" {
					wrapper.after = after
				}
				s.repository = wrapper
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/contents/1/snippet-draft/preview", strings.NewReader(`{"post_id":1,"version":1}`))
				for k, v := range authenticatedAPIHeaders(actor) {
					r.Header.Set(k, v)
				}
				r.AddCookie(cookie)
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
					t.Fatal("error boundary not reached")
				}
				if change == "allowed" {
					if aborted || response.Code != 422 || !strings.Contains(response.Body.String(), private) {
						t.Fatal("valid error unavailable", response.Code, aborted)
					}
					return
				}
				if boundary == "headers" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatal("error body leaked", response.Body.Len(), aborted)
					}
					return
				}
				want := 401
				if change == "permission" {
					want = 403
				}
				if aborted || response.Code != want || strings.Contains(response.Body.String(), private) {
					t.Fatal("revoked error leaked", response.Code, aborted)
				}
			})
		}
	}
}
