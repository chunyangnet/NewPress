package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/contenthtml"
)

type snippetSettingsRepository struct {
	*snippetAuthorityRepository
	beforeSubmit, afterPreview func()
}

func (r *snippetSettingsRepository) Submit(ctx context.Context, u content.Submission) (content.SubmissionResult, error) {
	runAutosaveBoundary(&r.beforeSubmit)
	return r.Repository.Submit(ctx, u)
}
func (r *snippetSettingsRepository) PreviewSnippetDraft(ctx context.Context, u content.SnippetDraftRequest, a content.SnippetAccess) (content.SnippetDraftPlan, error) {
	v, err := r.Repository.PreviewSnippetDraft(ctx, u, a)
	runAutosaveBoundary(&r.afterPreview)
	return v, err
}

func TestSnippetSettingsPersistenceContention(t *testing.T) {
	for _, operation := range []string{"create", "save", "withdraw", "apply", "replay", "preview", "list", "detail", "draft-create", "draft-replay", "draft-preview"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, _, cookie, actor := newProfileCommitServer(t)
			base, a := s.repository, snippetAccess(actor)
			snippet, err := base.SaveSnippet(t.Context(), 0, content.Mutation{}, content.SnippetInput{Title: "shared", ContentSource: "<p>first</p>", Visibility: content.SnippetShared}, a)
			if err != nil {
				t.Fatal(err)
			}
			post, err := base.Create(t.Context(), content.PostInput{Title: "source", AuthorID: actor.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: snippet.CurrentVersion})})
			if err != nil {
				t.Fatal(err)
			}
			snippet, err = base.SaveSnippet(t.Context(), snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, content.SnippetInput{Title: "shared", ContentSource: "<p>second</p>", Visibility: content.SnippetShared}, a)
			if err != nil {
				t.Fatal(err)
			}
			u := content.SnippetUpdate{SnippetID: snippet.ID, SnippetVersion: snippet.Version, Items: []content.SnippetSelection{{ID: post.ID, Version: post.Version}}}
			plan, err := base.PreviewSnippetUpdate(t.Context(), u, a)
			if err != nil {
				t.Fatal(err)
			}
			u.Digest, u.RequestKey = plan.Digest, strings.Repeat("c", 64)
			if operation == "replay" {
				if _, err = base.ApplySnippetUpdate(t.Context(), u, a); err != nil {
					t.Fatal(err)
				}
			}
			draft := content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
			if strings.HasPrefix(operation, "draft-") {
				p, err := base.PreviewSnippetDraft(t.Context(), draft, a)
				if err != nil {
					t.Fatal(err)
				}
				draft.Digest, draft.RequestKey = p.Digest, strings.Repeat("d", 64)
				if operation == "draft-replay" {
					command, err := content.NewSnippetDraftSubmission(draft, a)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = base.Submit(t.Context(), command); err != nil {
						t.Fatal(err)
					}
				}
			}
			start, release, entered := holdExportSiteSettings(t, s)
			wrapper := &snippetSettingsRepository{snippetAuthorityRepository: &snippetAuthorityRepository{Repository: base}}
			method, path, body := http.MethodPost, fmt.Sprintf("/api/v1/admin/snippets/%d", snippet.ID), ""
			switch operation {
			case "create", "save":
				if operation == "create" {
					path = "/api/v1/admin/snippets"
				} else {
					method = http.MethodPut
				}
				body = `{"title":"new","content_source":"<p>new</p>","visibility":"shared"}`
				wrapper.beforeWrite = start
			case "withdraw":
				path += "/withdraw"
				wrapper.beforeWrite = start
			case "apply", "replay":
				path += "/apply"
				raw, _ := json.Marshal(u)
				body = string(raw)
				wrapper.beforeWrite = start
			case "preview":
				path += "/preview"
				raw, _ := json.Marshal(u)
				body = string(raw)
				wrapper.afterRead = start
			case "list":
				method, path = http.MethodGet, "/api/v1/admin/snippets"
				wrapper.afterRead = start
			case "detail":
				method = http.MethodGet
				wrapper.afterRead = start
			case "draft-create", "draft-replay", "draft-preview":
				path = fmt.Sprintf("/api/v1/admin/contents/%d/snippet-draft", post.ID)
				if operation == "draft-preview" {
					path += "/preview"
					wrapper.afterPreview = start
				} else {
					wrapper.beforeSubmit = start
				}
				raw, _ := json.Marshal(draft)
				body = string(raw)
			}
			s.repository = wrapper
			r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body))
			r.AddCookie(cookie)
			for k, v := range authenticatedAPIHeaders(actor) {
				r.Header.Set(k, v)
			}
			r.Header.Set("If-Match", snippetETag(snippet))
			done := startRegistrationWaitRequest(t, handler, r)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("settings writer was not reached")
			}
			var result registrationWaitResult
			select {
			case result = <-done:
			case <-time.After(2 * time.Second):
				t.Error("snippet authorization waited for settings persistence while retaining content resources")
				release()
				result = registrationWaitResponse(t, done)
			}
			release()
			if result.aborted || result.response.Code != 409 {
				t.Error("busy settings result", result.response.Code, result.aborted, result.response.Body.String())
			}
			got, err := base.GetSnippet(t.Context(), snippet.ID, a)
			if err != nil || got.Version != snippet.Version {
				t.Error("busy settings changed snippet", got.Version, err)
			}
			list, err := base.ListSnippets(t.Context(), a, 24, 0)
			if err != nil || list.Total != 1 {
				t.Error("busy settings created snippet", list.Total, err)
			}
			posts, err := base.ListAdmin(t.Context(), content.AdminQuery{Limit: 10})
			want := 1
			if operation == "draft-replay" {
				want = 2
			}
			if err != nil || posts.Total != want {
				t.Error("busy settings created draft", posts.Total, err)
			}
			current, err := base.GetByID(t.Context(), post.ID)
			version := post.Version
			if operation == "replay" {
				version++
			}
			if err != nil || current.Version != version {
				t.Error("busy settings changed post", current.Version, err)
			}
		})
	}
}

func TestSnippetAPIDisabledDuringSessionRefresh(t *testing.T) {
	s, handler, _, _, sessions, cookie, actor := newProfileCommitServer(t)
	base := s.repository
	reached := false
	s.repository = &snippetAuthorityRepository{Repository: base, beforeWrite: func() {
		sessions.afterTouch = func(int) {
			sessions.afterTouch = nil
			reached = true
			settings := s.siteSettings.Snapshot()
			settings.Settings.API.AdminContentEnabled = false
			if _, _, err := s.siteSettings.Save(settings.Revision, settings.Settings); err != nil {
				t.Fatal(err)
			}
		}
	}}
	r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/snippets", strings.NewReader(`{"title":"new","content_source":"<p>new</p>","visibility":"shared"}`))
	r.AddCookie(cookie)
	for k, v := range authenticatedAPIHeaders(actor) {
		r.Header.Set(k, v)
	}
	w, aborted := serveWriteAuthorityRequest(t, handler, r)
	if !reached || aborted || w.Code != 404 {
		t.Fatal("API switch lost during session refresh", reached, aborted, w.Code)
	}
	list, err := base.ListSnippets(t.Context(), snippetAccess(actor), 24, 0)
	if err != nil || list.Total != 0 {
		t.Fatal("API-disabled request committed", list.Total, err)
	}
}
