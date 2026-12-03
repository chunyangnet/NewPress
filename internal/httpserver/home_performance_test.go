package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
)

type homeCountingRepository struct {
	content.Repository
	queries []content.PublishedQuery
}

func (r *homeCountingRepository) SearchPublished(ctx context.Context, query content.PublishedQuery) (content.PublishedPage, error) {
	r.queries = append(r.queries, query)
	return r.Repository.SearchPublished(ctx, query)
}

func TestHomeSharesRecentQueryWithoutChangingPaginationOrSelections(t *testing.T) {
	t.Parallel()
	s, _, _, repository, _, _ := newPersistentAdminTestServer(t)
	for i := range 36 {
		_, err := repository.Create(t.Context(), content.PostInput{
			Title: fmt.Sprintf("Performance article %02d", i), Slug: fmt.Sprintf("performance-%02d", i),
			Status: content.StatusPublish, Category: []string{"one", "two"}[i%2],
			PublishedAt: time.Now().Add(-time.Duration(100-i) * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	counted := &homeCountingRepository{Repository: repository}
	s.repository = counted
	values := s.themes.SettingsSnapshot().Values
	pageSize := s.siteSettings.Snapshot().Settings.Reading.HomePosts
	recent, err := repository.SearchPublished(t.Context(), content.PublishedQuery{Sort: "published", Limit: 24})
	if err != nil {
		t.Fatal(err)
	}
	ids := func(posts []content.Post) []int64 {
		result := make([]int64, len(posts))
		for i, post := range posts {
			result[i] = post.ID
		}
		return result
	}
	for _, tc := range []struct {
		path    string
		queries int
	}{
		{"/", 1}, {"/?view=list", 1}, {"/?sort=published", 1},
		{"/?page=2", 2}, {"/?category=one", 2}, {"/?q=article", 2},
		{"/?sort=updated", 2}, {"/?sort=oldest", 2},
	} {
		t.Run(tc.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "https://example.test"+tc.path, nil)
			_, query, page, err := discoveryQuery(request, "published", pageSize)
			if err != nil {
				t.Fatal(err)
			}
			want, err := repository.SearchPublished(t.Context(), query)
			if err != nil {
				t.Fatal(err)
			}
			counted.queries = nil
			view, err := s.homePage(request, values)
			if err != nil {
				t.Fatal(err)
			}
			if len(counted.queries) != tc.queries {
				t.Fatalf("queries = %+v, want %d", counted.queries, tc.queries)
			}
			if !slices.Equal(ids(view.Posts), ids(want.Items)) || view.Discovery.Total != want.Total || view.Discovery.Page != page || view.Discovery.To != min(query.Offset+query.Limit, want.Total) {
				t.Fatalf("feed pagination changed: %+v", view.Discovery)
			}
			if !slices.Equal(ids(view.Featured), ids(recent.Items[:min(6, len(recent.Items))])) || !slices.Equal(ids(view.Home.Recent), ids(recent.Items[:min(5, len(recent.Items))])) {
				t.Fatal("recommendations inherited a feed filter or offset")
			}
			if len(view.Posts) > 0 && len(view.Featured) > 0 {
				title := view.Featured[0].Title
				view.Posts[0].Title = "feed-only decoration"
				if view.Featured[0].Title != title {
					t.Fatal("feed decoration mutated the recommendation pool")
				}
			}
		})
	}
	// Hidden recommendation modules must not widen the feed query at all.
	for _, key := range []string{"recent", "authors", "hero", "spotlight", "categories", "focus_list", "image_grid"} {
		values["home_"+key+"_visibility"] = "hidden"
	}
	counted.queries = nil
	view, err := s.homePage(httptest.NewRequest(http.MethodGet, "https://example.test/", nil), values)
	if err != nil || len(counted.queries) != 1 || counted.queries[0].Limit != pageSize || len(view.Featured) != 0 {
		t.Fatalf("hidden modules still read recommendations: %v %+v", err, counted.queries)
	}
	// The renewed search banner includes editorial picks even on a search-only layout.
	values["home_search_banner_visibility"] = "both"
	for _, style := range []string{"classic", "liquid-glass", "renewed"} {
		values["visual_style"] = style
		counted.queries = nil
		view, err = s.homePage(httptest.NewRequest(http.MethodGet, "https://example.test/", nil), values)
		if err != nil || len(counted.queries) != 1 {
			t.Fatalf("%s search banner: %v %+v", style, err, counted.queries)
		}
		if got := len(view.Featured) > 0; got != (style == "renewed") {
			t.Errorf("%s search banner has featured posts = %t", style, got)
		}
	}

}

func TestHomeLayoutSnapshotRespectsPlacementAndFreshSettings(t *testing.T) {
	values := map[string]any{
		"home_top_order": "recent,feed", "home_aside_order": "hero", "sidebar_enabled": false,
		"home_custom_blocks": `[{"key":"custom_intro","title":"Intro","html":"<p>Welcome</p>","surface":true,"visibility":"mobile"}]`,
	}
	regions, requested := homeLayoutSnapshot(values)
	for _, region := range regions {
		for _, block := range region.Modules {
			if requested[block.Key] != homeRequested(values, block.Key) {
				t.Fatalf("incorrect visibility for %s", block.Key)
			}
		}
	}
	if !requested["recent"] || !requested["custom_intro"] || requested["hero"] || requested["authors"] {
		t.Fatal(requested)
	}
	values["sidebar_enabled"] = true
	_, fresh := homeLayoutSnapshot(values)
	if !fresh["hero"] || requested["hero"] {
		t.Fatal("layout snapshots must be request-scoped")
	}
}

func TestHomeSessionDeferralSetting(t *testing.T) {
	s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
	values := s.themes.SettingsSnapshot().Values
	if values["home_defer_session"] != true {
		t.Fatal("homepage session deferral should default on")
	}
	for _, enabled := range []bool{true, false} {
		values["home_defer_session"] = enabled
		if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) != 0 {
			t.Fatalf("save deferral: %v %v", err, fields)
		}
		response := serveCookieRequest(handler, http.MethodGet, "https://example.test/", nil, nil)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), fmt.Sprintf(`data-home-defer-session="%t"`, enabled)) {
			t.Fatalf("deferral %t missing from homepage", enabled)
		}
		if strings.Contains(response.Body.String(), "chunnel-home-session.js") {
			t.Fatal("optional account code blocks the initial document")
		}
	}
}

func BenchmarkHomeLayoutReads(b *testing.B) {
	values := map[string]any{"home_custom_blocks": `[{"key":"custom_intro","title":"Intro","html":"` + strings.Repeat("text ", 600) + `","surface":true,"visibility":"both"}]`}
	keys := []string{"recent", "authors", "hero", "spotlight", "categories", "notice_list", "reading_guide", "updated", "feed", "stats", "series", "tags", "community", "checkin"}
	b.Run("repeated-resolution", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			for _, key := range keys {
				_ = homeRequested(values, key)
			}
		}
	})
	b.Run("request-snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, requested := homeLayoutSnapshot(values)
			for _, key := range keys {
				_ = requested[key]
			}
		}
	})
}
