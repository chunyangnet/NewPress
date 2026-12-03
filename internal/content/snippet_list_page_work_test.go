package content

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

func snippetListPageFixture(size int) *MemoryRepository {
	r := NewMemoryRepository(false)
	for i := 0; i < size; i++ {
		visibility := [...]string{SnippetShared, SnippetPrivate, SnippetWithdrawn}[i%3]
		r.snippets = append(r.snippets, SnippetRecord{Snippet: Snippet{ID: int64(i + 1), Visibility: visibility}})
	}
	return r
}

func TestSnippetListVisiblePage(t *testing.T) {
	r := snippetListPageFixture(10)
	for _, tc := range []struct {
		name                 string
		access               SnippetAccess
		limit, offset, total int
		ids                  []int64
	}{
		{"reader first", snippetOwn(7), 2, -1, 4, []int64{10, 7}},
		{"reader middle", snippetOwn(7), 2, 1, 4, []int64{7, 4}},
		{"reader last", snippetOwn(7), 2, 3, 4, []int64{1}},
		{"reader past", snippetOwn(7), 2, math.MaxInt, 4, []int64{}},
		{"manager first", snippetManager(), 3, 0, 10, []int64{10, 9, 8}},
		{"manager last", snippetManager(), 3, 9, 10, []int64{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.ListSnippets(t.Context(), tc.access, tc.limit, tc.offset)
			var ids []int64
			for _, item := range got.Items {
				ids = append(ids, item.ID)
			}
			if err != nil || got.Total != tc.total || got.Items == nil || !slices.Equal(ids, tc.ids) {
				t.Fatalf("got total=%d ids=%v nil=%t err=%v", got.Total, ids, got.Items == nil, err)
			}
		})
	}
}

func BenchmarkSnippetListPageWork(b *testing.B) {
	for _, size := range []int{24, MaxSnippets} {
		r := snippetListPageFixture(size)
		for _, offset := range []int{0, size - 1, size} {
			b.Run(fmt.Sprintf("size=%d/offset=%d", size, offset), func(b *testing.B) {
				a := snippetManager()
				ctx := b.Context()
				b.ReportAllocs()
				for b.Loop() {
					page, err := r.ListSnippets(ctx, a, 24, offset)
					if err != nil || page.Total != size || len(page.Items) != min(24, size-offset) {
						b.Fatal(page.Total, len(page.Items), err)
					}
				}
			})
		}
	}
}
