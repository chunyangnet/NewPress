package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"newpress.local/newpress/internal/cdn"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/engagement"
)

type batchReadCountingRepository struct {
	content.Repository
	singleReads int
	batchReads  int
}

func (r *batchReadCountingRepository) GetByID(ctx context.Context, id int64) (content.Post, error) {
	r.singleReads++
	return r.Repository.GetByID(ctx, id)
}

func (r *batchReadCountingRepository) GetByIDs(ctx context.Context, ids []int64) ([]content.Post, error) {
	r.batchReads++
	return r.Repository.GetByIDs(ctx, ids)
}

func TestAdminSeriesAndSEOUseBatchPostReads(t *testing.T) {
	s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
	first, err := s.repository.Create(t.Context(), content.PostInput{Title: "Batch first", Slug: "batch-page-first", AuthorID: owner.UserID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.repository.Create(t.Context(), content.PostInput{Title: "Batch second", Slug: "batch-page-second", AuthorID: owner.UserID})
	if err != nil {
		t.Fatal(err)
	}
	series, err := s.repository.SaveSeries(t.Context(), 0, content.Mutation{}, content.SeriesInput{
		Kind: content.SeriesKindSequence, Status: content.StatusDraft, Title: "Batch series", Slug: "batch-series",
		PostIDs: []int64{second.ID, first.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.repository.SaveRedirect(t.Context(), 0, content.Mutation{}, content.RedirectInput{Path: "/2020/batch-old.html", PostID: first.ID}); err != nil {
		t.Fatal(err)
	}

	counted := &batchReadCountingRepository{Repository: s.repository}
	s.repository = counted
	seriesPage := serveContentAPI(handler, cookie, http.MethodGet, fmt.Sprintf("https://example.test/admin/series/?edit=%d", series.ID), "", nil)
	if seriesPage.Code != http.StatusOK || counted.batchReads != 1 || counted.singleReads != 0 {
		t.Fatalf("series edit reads: status=%d single=%d batch=%d", seriesPage.Code, counted.singleReads, counted.batchReads)
	}

	counted.singleReads, counted.batchReads = 0, 0
	seoPage := serveContentAPI(handler, cookie, http.MethodGet, "https://example.test/admin/seo/", "", nil)
	if seoPage.Code != http.StatusOK || counted.batchReads != 1 || counted.singleReads != 0 {
		t.Fatalf("SEO list reads: status=%d single=%d batch=%d", seoPage.Code, counted.singleReads, counted.batchReads)
	}
}

// Mirrors the production CDN and AI wrappers while counting reads at the store.
type socialHeaderCounter struct {
	content.Repository
	headers, full int
}

func (r *socialHeaderCounter) GetPostHeaders(ctx context.Context, ids []int64) (map[int64]content.PostHeader, error) {
	r.headers++
	return content.ReadPostHeaders(ctx, r.Repository, ids)
}

func (r *socialHeaderCounter) GetByID(ctx context.Context, id int64) (content.Post, error) {
	r.full++
	return r.Repository.GetByID(ctx, id)
}

func TestSocialReadsUseHeadersThroughProductionWrappers(t *testing.T) {
	s, handler, _, repo, cookie, owner := newPersistentAdminTestServer(t)
	var ids []int64
	for _, status := range []string{content.StatusPublish, content.StatusPrivate, content.StatusPublish} {
		post, err := repo.Create(t.Context(), content.PostInput{Title: fmt.Sprintf("Header %d", len(ids)), Slug: fmt.Sprintf("header-read-%d", len(ids)), Status: status, AuthorID: owner.UserID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, post.ID)
	}
	counted := &socialHeaderCounter{Repository: repo}
	s.repository = &aiContentEvents{Repository: cdn.WrapRepository(counted, nil), s: s}
	states := serveContentAPI(handler, cookie, "GET", fmt.Sprintf("https://example.test/api/v1/social/engagement?posts=%d,%d,%d,999999999", ids[2], ids[1], ids[0]), "", nil)
	var result map[string][]engagement.State
	if states.Code != http.StatusOK || json.Unmarshal(states.Body.Bytes(), &result) != nil {
		t.Fatalf("states HTTP %d: %s", states.Code, states.Body)
	}
	if got := result[engagement.Like]; len(got) != 2 || got[0].TargetID != ids[2] || got[1].TargetID != ids[0] || counted.headers != 1 || counted.full != 0 {
		t.Fatalf("states=%+v header reads=%d full=%d", got, counted.headers, counted.full)
	}
	counted.headers = 0
	headers := map[string]string{"Origin": "https://example.test", "Content-Type": "application/json", "X-CSRF-Token": owner.CSRFToken}
	body := fmt.Sprintf(`{"account_id":%d,"preview":true,"likes":[%d,%d,%d,999999999]}`, owner.UserID, ids[0], ids[0], ids[1])
	preview := serveContentAPI(handler, cookie, "POST", "https://example.test/api/v1/social/import", body, headers)
	var summary struct{ Added, Skipped int }
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &summary) != nil || summary.Added != 1 || summary.Skipped != 2 || counted.headers != 1 || counted.full != 0 {
		t.Fatalf("preview HTTP %d %s header reads=%d full=%d", preview.Code, preview.Body, counted.headers, counted.full)
	}
}
