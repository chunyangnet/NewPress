package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

type settingsProjectionCommentsBoundary struct {
	comment.Store
	after func()
}

func (s *settingsProjectionCommentsBoundary) Snapshot(ctx context.Context) (comment.Snapshot, error) {
	result, err := s.Store.Snapshot(ctx)
	runAutosaveBoundary(&s.after)
	return result, err
}

// Start a writer after the page has captured its initial snapshots.
// Cancellation must release the request before that writer finishes.
func TestSettingsProjectionLateReadCancels(t *testing.T) {
	for _, area := range []string{"feature-status", "feature-catalog", "appearance-layout", "layout-editor"} {
		t.Run(area, func(t *testing.T) {
			s, _, _, _, sessions, cookie, _ := newProfileCommitServer(t)
			start, release, entered := holdExportSiteSettings(t, s)
			handler := s.adminFeatureStatusAPI
			endpoint := "https://example.test/api/v1/admin/feature-status?feature=navigation"
			if area == "feature-status" || area == "feature-catalog" {
				sessions.afterTouch = func(int) { sessions.afterTouch = nil; start() }
				if area == "feature-catalog" {
					handler = s.adminFeatures
					endpoint = "https://example.test/admin/features/"
				}
			} else {
				s.comments = &settingsProjectionCommentsBoundary{Store: s.comments, after: start}
				handler = s.adminAppearance
				endpoint = "https://example.test/admin/appearance/"
				if area == "layout-editor" {
					handler = s.adminLayout
					endpoint = "https://example.test/admin/appearance/layout/"
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest(http.MethodGet, endpoint, nil).WithContext(ctx)
			r.AddCookie(cookie)
			h := s.captureSiteTime(s.sessionState(http.HandlerFunc(handler)))
			done := make(chan bool, 1)
			go func() { w, aborted := serveWriteAuthorityRequest(t, h, r); done <- aborted && w.Body.Len() == 0 }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("late writer did not start")
			}
			select {
			case <-done:
				t.Fatal("page passed held settings writer")
			case <-time.After(75 * time.Millisecond):
			}
			cancel()
			select {
			case aborted := <-done:
				if !aborted {
					t.Error("cancelled projection sent response")
				}
			case <-time.After(300 * time.Millisecond):
				t.Error("late settings projection ignored cancellation while writer remained locked")
				release()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("request did not recover after release")
				}
			}
			release()
			assertProjectionRequestRecovers(t, h, r)
		})
	}
}

func TestFeatureStatusSettingsBudgetWhileWriterWaits(t *testing.T) {
	s, _, _, _, _, _, _ := newProfileCommitServer(t)
	start, release, _ := holdExportSiteSettings(t, s)
	start()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan adminFeatureStatus, 1)
	go func() { done <- s.featureStatus(ctx, "navigation", "", adminView{}) }()
	select {
	case got := <-done:
		if ctx.Err() == nil || got.Overview.State != "error" || len(got.Items) != 1 || got.Items[0].Effective {
			t.Fatal("expired settings returned a ready projection", got.Overview)
		}
	case <-time.After(500 * time.Millisecond):
		t.Error("feature status ignored its own deadline")
		release()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("projection did not recover")
		}
	}
}

func TestFeatureStatusThemeReadsHonorCancellation(t *testing.T) {
	for _, kind := range []string{"layout", "checkin", "template"} {
		t.Run(kind, func(t *testing.T) {
			s, _, _, _, _, _, _ := newProfileCommitServer(t)
			// Make the theme read the remaining dependency for check-in status.
			s.progression, s.currency = nil, nil
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			var items []featureStatusItem
			switch kind {
			case "layout":
				items = s.presentationFeatureStatus(ctx, "layout")
			case "checkin":
				items = []featureStatusItem{s.homeCheckInFeatureStatus(ctx)}
			case "template":
				items = []featureStatusItem{s.pageFeatureStatus(ctx, "feedback", "", nil)}
			}
			v := adminFeatureStatus{Feature: kind, Items: items}
			finishFeatureStatus(&v, adminView{})
			if v.Overview.State != "error" || v.Items[0].Effective {
				t.Fatal("cancelled theme read reported available configuration", v.Overview)
			}
		})
	}
}

type homepageSelectionWaitRepository struct {
	content.Repository
	after func()
}

func (repo *homepageSelectionWaitRepository) SearchPublished(ctx context.Context, q content.PublishedQuery) (content.PublishedPage, error) {
	result, err := repo.Repository.SearchPublished(ctx, q)
	if len(q.PostIDs) > 0 {
		runAutosaveBoundary(&repo.after)
	}
	return result, err
}

func TestHomepageCancelsSettingsWaitAfterSelectedContent(t *testing.T) {
	for _, page := range []string{"public", "preview"} {
		t.Run(page, func(t *testing.T) {
			s, _, _, _, _, cookie, _ := newProfileCommitServer(t)
			post, err := s.repository.Create(t.Context(), content.PostInput{Title: "public selection", Slug: "wait-selection", Status: content.StatusPublish})
			if err != nil {
				t.Fatal(err)
			}
			values := s.themes.SettingsSnapshot().Values
			values["home_featured_ids"] = fmt.Sprint(post.ID)
			if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) > 0 {
				t.Fatal(err, fields)
			}
			start, release, entered := holdExportSiteSettings(t, s)
			s.repository = &homepageSelectionWaitRepository{Repository: s.repository, after: start}
			handler := func(w http.ResponseWriter, r *http.Request) {
				data, err := s.homePage(r, values)
				if err != nil || r.Context().Err() != nil {
					panic(http.ErrAbortHandler)
				}
				s.render(w, 200, "home", data)
			}
			endpoint := "https://example.test/"
			if page == "preview" {
				handler = s.appearancePreview
				endpoint = "https://example.test/admin/appearance/preview/?page=home"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest(http.MethodGet, endpoint, nil).WithContext(ctx)
			r.AddCookie(cookie)
			h := s.captureSiteTime(s.sessionState(http.HandlerFunc(handler)))
			done := make(chan bool, 1)
			go func() { w, aborted := serveWriteAuthorityRequest(t, h, r); done <- aborted && w.Body.Len() == 0 }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("selected content did not start writer")
			}
			select {
			case <-done:
				t.Fatal("page passed held late settings writer")
			case <-time.After(50 * time.Millisecond):
			}
			cancel()
			select {
			case aborted := <-done:
				if !aborted {
					t.Error("cancelled homepage emitted output")
				}
			case <-time.After(300 * time.Millisecond):
				t.Error("homepage retained request after selected content")
				release()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("homepage did not recover")
				}
			}
			release()
			assertProjectionRequestRecovers(t, h, r)
		})
	}
}

func assertProjectionRequestRecovers(t *testing.T, h http.Handler, original *http.Request) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	w, aborted := serveWriteAuthorityRequest(t, h, original.Clone(ctx))
	if aborted || w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatal("ordinary request failed after cancelled waiter", w.Code, aborted)
	}
}
