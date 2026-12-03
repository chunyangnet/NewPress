package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
)

type taxonomyBoundaryRepository struct {
	content.Repository
	beforeWrite, afterWrite, afterRead func()
	writeError                         error
}

func (r *taxonomyBoundaryRepository) CreateTerm(ctx context.Context, in content.TermInput) (content.Term, error) {
	runAutosaveBoundary(&r.beforeWrite)
	if r.writeError != nil {
		return content.Term{}, r.writeError
	}
	v, err := r.Repository.CreateTerm(ctx, in)
	runAutosaveBoundary(&r.afterWrite)
	return v, err
}
func (r *taxonomyBoundaryRepository) UpdateTerm(ctx context.Context, id int64, m content.TermMutation, in content.TermInput) (content.Term, error) {
	runAutosaveBoundary(&r.beforeWrite)
	if r.writeError != nil {
		return content.Term{}, r.writeError
	}
	v, err := r.Repository.UpdateTerm(ctx, id, m, in)
	runAutosaveBoundary(&r.afterWrite)
	return v, err
}
func (r *taxonomyBoundaryRepository) DeleteTerm(ctx context.Context, id int64, m content.TermMutation) error {
	runAutosaveBoundary(&r.beforeWrite)
	if r.writeError != nil {
		return r.writeError
	}
	err := r.Repository.DeleteTerm(ctx, id, m)
	runAutosaveBoundary(&r.afterWrite)
	return err
}
func (r *taxonomyBoundaryRepository) ListTerms(ctx context.Context, q content.TermQuery) (content.TermList, error) {
	v, err := r.Repository.ListTerms(ctx, q)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}
func (r *taxonomyBoundaryRepository) GetTermByID(ctx context.Context, id int64) (content.Term, error) {
	v, err := r.Repository.GetTermByID(ctx, id)
	runAutosaveBoundary(&r.afterRead)
	return v, err
}

func TestTaxonomyHTTPAuthority(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete", "list", "edit", "validation", "field-error"} {
		for _, boundary := range []string{"body", "storage", "committed", "headers"} {
			writing := operation == "create" || operation == "update" || operation == "delete"
			if boundary == "body" && !writing || boundary == "committed" && !writing || boundary == "headers" && writing {
				continue
			}
			for _, change := range []string{"allowed", "logout", "logout-with-fallback", "permission", "suspension", "outage", "cancel"} {
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "taxonomy-editor", "taxonomy@example.test", "Editor", "editor")
					base := s.repository
					term, err := base.CreateTerm(t.Context(), content.TermInput{Taxonomy: content.TaxonomyCategory, Name: "TAXONOMY-PRIVATE-CONTENT", Slug: "taxonomy-private"})
					if err != nil {
						t.Fatal(err)
					}
					before, err := base.ListTerms(t.Context(), content.TermQuery{Limit: 500})
					if err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					reached := false
					after := func() {
						reached = true
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						if change == "outage" {
							sessions.getErr = errors.New("private taxonomy storage error")
						}
						if change == "cancel" {
							cancel()
						}
					}
					wrapper := &taxonomyBoundaryRepository{Repository: base}
					if boundary == "storage" {
						if writing || operation == "field-error" {
							wrapper.beforeWrite = after
						} else {
							wrapper.afterRead = after
						}
					}
					if boundary == "committed" {
						wrapper.afterWrite = after
					}
					if operation == "field-error" {
						wrapper.writeError = &content.ValidationError{Fields: map[string]string{"name": "TAXONOMY-PRIVATE-FIELD"}}
					}
					s.repository = wrapper
					method, path, body := http.MethodGet, "/admin/taxonomy/", ""
					if operation == "edit" {
						path += fmt.Sprintf("?edit=%d", term.ID)
					}
					if writing || operation == "validation" || operation == "field-error" {
						method = http.MethodPost
						action := operation
						if !writing {
							action = "update"
						}
						id, version := term.ID, term.Version
						if action == "create" {
							id, version = 0, 0
						}
						in := content.TermInput{Taxonomy: content.TaxonomyCategory, Name: "CHANGED", Slug: "changed"}
						if operation == "validation" {
							in.Name = ""
						}
						body = taxonomyMutationValues(actor.CSRFToken, action, in, id, version).Encode()
					}
					r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body)).WithContext(ctx)
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					r.Header.Set("Origin", "https://example.test")
					r.Header.Set("Sec-Fetch-Site", "same-origin")
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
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
					if !reached {
						t.Fatal("boundary not reached", response.Code, response.Body.String())
					}
					afterState, err := base.ListTerms(t.Context(), content.TermQuery{Limit: 500})
					if err != nil {
						t.Fatal(err)
					}
					committed := writing && (change == "allowed" || boundary == "committed")
					if committed == reflect.DeepEqual(before, afterState) {
						t.Error("unexpected mutation state", committed)
					}
					if change == "allowed" {
						want := 200
						if writing {
							want = 303
						}
						if operation == "validation" || operation == "field-error" {
							want = 422
						}
						if aborted || response.Code != want {
							t.Fatal("allowed request failed", response.Code, want, aborted, response.Body.String())
						}
						return
					}
					if boundary == "headers" || change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Errorf("did not stop response: aborted=%v bytes=%d", aborted, response.Body.Len())
						}
						return
					}
					want := 401
					if change == "permission" {
						want = 403
					}
					if change == "outage" {
						want = 503
					}
					if aborted || response.Code != want || response.Header().Get("Location") != "" || strings.Contains(response.Body.String(), "TAXONOMY-PRIVATE") || strings.Contains(response.Body.String(), "private taxonomy storage") {
						t.Errorf("prepared output survived loss of authority: status=%d want=%d aborted=%v", response.Code, want, aborted)
					}
					if change == "outage" && (response.Header().Get("Retry-After") != "5" || response.Header().Get("Set-Cookie") != "") {
						t.Error("outage destroyed recoverable session")
					}
				})
			}
		}
	}
}
