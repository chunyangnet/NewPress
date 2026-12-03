package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
)

type appearancePreviewRepository struct {
	content.Repository
	after func()
}

func (repo *appearancePreviewRepository) SearchPublished(ctx context.Context, query content.PublishedQuery) (content.PublishedPage, error) {
	result, err := repo.Repository.SearchPublished(ctx, query)
	runAutosaveBoundary(&repo.after)
	return result, err
}

func (repo *appearancePreviewRepository) ListPublished(ctx context.Context, limit int) ([]content.Post, error) {
	result, err := repo.Repository.ListPublished(ctx, limit)
	runAutosaveBoundary(&repo.after)
	return result, err
}

func TestAppearancePreviewRechecksOriginalAuthority(t *testing.T) {
	for _, page := range []string{"home", "article"} {
		for _, boundary := range []string{"body", "content", "headers", "get-content", "get-headers"} {
			for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "outage", "cancel", "allowed"} {
				t.Run(page+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "appearance-preview-reader", "appearance-preview@example.test", "Preview reader", "administrator")
					if _, err := s.repository.Create(t.Context(), content.PostInput{Title: "Preview article", Slug: "preview-authority", Status: content.StatusPublish}); err != nil {
						t.Fatal(err)
					}
					beforeSite, beforeTheme := s.siteSettings.Snapshot(), s.themes.SettingsSnapshot()
					form := url.Values{"csrf_token": {actor.CSRFToken}}
					for key, value := range beforeTheme.Values {
						form.Set(key, fmt.Sprint(value))
					}
					form.Set("hero_title", "PRIVATE-PREVIEW-CANDIDATE")
					form.Set("paper_color", "#19ab57")
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := httptest.NewRequest(http.MethodPost, "https://example.test/admin/appearance/preview/?page="+page, strings.NewReader(form.Encode())).WithContext(ctx)
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					r.Header.Set("Origin", "https://example.test")
					get := strings.HasPrefix(boundary, "get-")
					if get {
						r.Method, r.Body, r.ContentLength = http.MethodGet, http.NoBody, 0
					}
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					reached := false
					after := func() {
						reached = true
						switch change {
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("PRIVATE-PREVIEW-SESSION-FAILURE")
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					}
					if boundary == "content" || boundary == "get-content" {
						s.repository = &appearancePreviewRepository{Repository: s.repository, after: after}
					}
					response := httptest.NewRecorder()
					var writer http.ResponseWriter = response
					if boundary == "headers" || boundary == "get-headers" {
						writer = &settingsExportBoundaryWriter{ResponseWriter: response, after: after}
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
						t.Fatal("preview boundary not reached", response.Code)
					}
					if !reflect.DeepEqual(beforeSite, s.siteSettings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
						t.Error("preview persisted settings")
					}
					body := response.Body.String()
					if change == "allowed" {
						var doc map[string]string
						if aborted || response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &doc) != nil || doc["html"] == "" || doc["css"] == "" || (!get && !strings.Contains(doc["css"], "#19ab57")) {
							t.Fatal("valid preview failed", response.Code, aborted)
						}
						return
					}
					if boundary == "headers" || boundary == "get-headers" || change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Error("invalid preview was not aborted before body", response.Code, aborted, response.Body.Len())
						}
						return
					}
					want := 303
					if change == "permission" {
						want = 403
					}
					if change == "outage" {
						want = 503
					}
					if aborted || response.Code != want || strings.Contains(body, `"html"`) || strings.Contains(body, "#19ab57") || strings.Contains(body, "PRIVATE-PREVIEW") {
						t.Error("revoked preview disclosed output", response.Code, aborted)
					}
				})
			}
		}
	}
}
