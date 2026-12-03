package content

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func collectionListWorkFixture(n, chapters int) *MemoryRepository {
	r := NewMemoryRepository(false)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	for i := range chapters {
		status := StatusPublish
		if i%3 == 1 {
			status = StatusPrivate
		}
		r.posts = append(r.posts, Post{ID: int64(i + 1), Type: TypePost, Status: status, PublishedAt: now})
	}
	for i := range n {
		// The on-disk format enforces unique IDs but does not require ID order.
		id := int64(i/2 + 1)
		if i%2 != 0 {
			id = int64(n - i/2)
		}
		item := Series{ID: id, SeriesInput: SeriesInput{Title: fmt.Sprintf("Collection %d", id), Kind: SeriesKindTopic, Status: StatusPublish}}
		if id%3 == 0 {
			item.Status = StatusDraft
		}
		for j := range chapters {
			item.PostIDs = append(item.PostIDs, int64(chapters-j))
		}
		r.series = append(r.series, item)
		r.redirects = append(r.redirects, Redirect{ID: id, RedirectInput: RedirectInput{Path: fmt.Sprintf("/archive/%d", id)}})
	}
	return r
}

func TestCollectionListVisiblePage(t *testing.T) {
	r := collectionListWorkFixture(9, 3)
	r.series[0].PostIDs = nil // A published collection with no chapters still counts.
	for _, tc := range []struct {
		q     SeriesQuery
		ids   []int64
		total int
	}{
		{SeriesQuery{PublicOnly: true, Limit: 2, Offset: 2}, []int64{5, 4}, 6},
		{SeriesQuery{PublicOnly: true, Limit: 2, Offset: 5}, []int64{1}, 6},
		{SeriesQuery{PublicOnly: true, Limit: 2, PostID: 2}, []int64{}, 0},
		{SeriesQuery{PublicOnly: true, Limit: 2, PostID: 1}, []int64{8, 7}, 5},
		{SeriesQuery{PublicOnly: true, Limit: 2, PostID: 42}, []int64{}, 0},
		{SeriesQuery{PublicOnly: true, Limit: 1, Offset: 9}, []int64{}, 6},
		{SeriesQuery{Limit: 2, Offset: 7}, []int64{2, 1}, 9},
	} {
		page, err := r.ListSeries(t.Context(), tc.q)
		if err != nil || page.Items == nil || len(page.Items) != len(tc.ids) || page.Total != tc.total {
			t.Fatalf("series %v: total=%d, ids=%v, err=%v", tc.q, page.Total, page.Items, err)
		}
		for i, item := range page.Items {
			want := []int64{3, 2, 1}
			if tc.q.PublicOnly {
				want = []int64{3, 1}
			}
			if item.ID == 1 {
				want = []int64{}
			}
			if item.ID != tc.ids[i] || !slices.Equal(item.PostIDs, want) || item.PostIDs == nil {
				t.Fatalf("series %v: %v", tc.q, item)
			}
			if len(item.PostIDs) > 0 {
				item.PostIDs[0] = 42
			} // A returned chapter slice must be independent.
		}
	}
	for _, tc := range []struct {
		q     RedirectQuery
		ids   []int64
		total int
	}{
		{RedirectQuery{Limit: 2, Offset: 4}, []int64{5, 4}, 9},
		{RedirectQuery{Limit: 2, Offset: 9}, []int64{}, 9},
		{RedirectQuery{Search: "ARCHIVE/3"}, []int64{3}, 1},
	} {
		page, err := r.ListRedirects(t.Context(), tc.q)
		var ids []int64
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		if err != nil || page.Items == nil || page.Total != tc.total || !slices.Equal(ids, tc.ids) {
			t.Fatalf("redirect %v: %v %v", tc.q, page, err)
		}
	}
}

func BenchmarkCollectionListPageWork(b *testing.B) {
	for _, size := range []int{24, 1000} {
		r := collectionListWorkFixture(size, 60)
		for _, offset := range []int{0, size} {
			for _, scope := range []string{"redirect", "series-admin", "series-public"} {
				b.Run(fmt.Sprintf("%s/size=%d/offset=%d", scope, size, offset), func(b *testing.B) {
					b.ReportAllocs()
					ctx := b.Context()
					for b.Loop() {
						if scope == "redirect" {
							list, err := r.ListRedirects(ctx, RedirectQuery{Limit: 24, Offset: offset})
							if err != nil || list.Total != size {
								b.Fatal(list.Total, err)
							}
						} else {
							public := scope == "series-public"
							list, err := r.ListSeries(ctx, SeriesQuery{PublicOnly: public, Limit: 24, Offset: offset})
							want := size
							if public {
								want -= size / 3
							}
							if err != nil || list.Total != want {
								b.Fatal(list.Total, err)
							}
						}
					}
				})
			}
		}
	}
}
