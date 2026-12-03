package httpserver

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/comment"
)

// Simulate an operation deferred after the handler's final access check.
// The real FileStore still decides whether to publish the mutation.
type delayedCommentAuthorityStore struct {
	comment.Store
	before func()
	calls  int
}

func (s *delayedCommentAuthorityStore) enter() {
	s.calls++
	runAutosaveBoundary(&s.before)
}
func (s *delayedCommentAuthorityStore) ChangeStatus(ctx context.Context, id int64, m comment.Mutation, status string) (comment.Comment, error) {
	s.enter()
	return s.Store.ChangeStatus(ctx, id, m, status)
}
func (s *delayedCommentAuthorityStore) Delete(ctx context.Context, id int64, m comment.Mutation) error {
	s.enter()
	return s.Store.Delete(ctx, id, m)
}
func (s *delayedCommentAuthorityStore) BulkChangeStatus(ctx context.Context, change comment.BulkStatusChange) ([]comment.Comment, error) {
	s.enter()
	return s.Store.BulkChangeStatus(ctx, change)
}
func (s *delayedCommentAuthorityStore) Edit(ctx context.Context, id int64, m comment.Mutation, input comment.EditInput) (comment.Comment, error) {
	s.enter()
	return s.Store.Edit(ctx, id, m, input)
}
func (s *delayedCommentAuthorityStore) Reply(ctx context.Context, input comment.ReplyInput) (comment.Comment, error) {
	s.enter()
	return s.Store.Reply(ctx, input)
}
func (s *delayedCommentAuthorityStore) RestoreRevision(ctx context.Context, id, version int64, m comment.Mutation) (comment.Comment, error) {
	s.enter()
	return s.Store.RestoreRevision(ctx, id, version, m)
}

func TestCommentDelayedWriteAuthority(t *testing.T) {
	operations := []string{"form-status", "form-delete", "form-bulk", "form-edit", "form-reply", "form-restore", "api-status", "api-delete", "api-edit", "api-reply", "api-restore"}
	for _, operation := range operations {
		for _, change := range []string{"logout", "logout-with-fallback", "permission", "module", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, repository, fallback, owner := newPersistentAdminTestServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "comment-delayed", "comment-delayed@example.test", "Editor", "editor")
				post := createOwnedTestPost(t, repository, owner.UserID, owner.Label(), "comment-delayed", "PRIVATE-COMMENT-PARENT")
				path := filepath.Join(t.TempDir(), "comments.json")
				base, err := comment.NewFileStore(path, false)
				if err != nil {
					t.Fatal(err)
				}
				s.comments = base
				c := commentAuthorityFixture(t, s, post.ID)
				if strings.HasSuffix(operation, "delete") {
					c, err = base.ChangeStatus(t.Context(), c.ID, comment.Mutation{ExpectedVersion: c.Version}, comment.StatusTrash)
					if err != nil {
						t.Fatal(err)
					}
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				changed := false
				store := &delayedCommentAuthorityStore{Store: base, before: func() {
					changed = true
					switch change {
					case "cancel":
						cancel()
					case "module":
						accountAuthorityModule(t, s, "comments", false)
					default:
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}}
				s.comments = store
				method, endpoint, body, headers := commentAuthorityMutationInput(operation, c, actor)
				r := httptest.NewRequest(method, "https://example.test"+endpoint, strings.NewReader(body)).WithContext(ctx)
				r.AddCookie(cookie)
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				for key, value := range headers {
					r.Header.Set(key, value)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if !changed || store.calls != 1 {
					t.Fatal("deferred storage boundary not reached", store.calls, w.Code, w.Body.String())
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if change != "allowed" {
					if !bytes.Equal(before, after) {
						t.Error("revoked request committed comments, revisions or delivery events")
					}
					got, err := base.Get(t.Context(), c.ID)
					if err != nil || got != c {
						t.Error("revoked request changed current comment", got.Version, err)
					}
					if change == "cancel" {
						if !aborted {
							t.Error("cancelled request was not aborted")
						}
						return
					}
					want := http.StatusUnauthorized
					if strings.HasPrefix(operation, "form-") {
						want = http.StatusSeeOther
					}
					if change == "permission" {
						want = http.StatusForbidden
					}
					if change == "module" {
						want = http.StatusNotFound
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-COMMENT") || w.Header().Get("ETag") != "" {
						t.Fatal("revoked request response", aborted, w.Code, want)
					}
				} else {
					if aborted || w.Code >= 400 || bytes.Equal(before, after) {
						t.Fatal("authorized operation was lost", aborted, w.Code, w.Body.String())
					}
					reopened, err := comment.NewFileStore(path, false)
					if err != nil {
						t.Fatal("authorized write could not reopen", err)
					}
					memory, err := base.Snapshot(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					disk, err := reopened.Snapshot(t.Context())
					if err != nil || disk.Total != memory.Total || !disk.UpdatedAt.Equal(memory.UpdatedAt) {
						t.Fatal("authorized memory/file mismatch", err)
					}
				}
			})
		}
	}
}
