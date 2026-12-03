package content

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// Keep the former algorithm as an independent compatibility oracle for counts,
// filtering, hierarchy, ordering, and pagination, including defensive bad links.
func referenceTermList(r *MemoryRepository, query TermQuery) (TermList, error) {
	query, err := NormalizeTermQuery(query)
	if err != nil {
		return TermList{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	needle := strings.ToLower(query.Search)
	items := make([]Term, 0, len(r.terms))
	counts := map[string]int{TaxonomyCategory: 0, TaxonomyTag: 0}
	for _, source := range r.terms {
		counts[source.Taxonomy]++
		if query.Taxonomy != "" && source.Taxonomy != query.Taxonomy {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(source.Name+"\n"+source.Slug+"\n"+source.Description), needle) {
			continue
		}
		items = append(items, r.decorateTermLocked(source))
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Taxonomy != items[j].Taxonomy {
			return items[i].Taxonomy == TaxonomyCategory
		}
		left, right := referenceTermSortPath(r, items[i]), referenceTermSortPath(r, items[j])
		if left == right {
			return items[i].ID < items[j].ID
		}
		return left < right
	})
	total := len(items)
	start := min(query.Offset, total)
	end := min(start+query.Limit, total)
	return TermList{Items: append([]Term(nil), items[start:end]...), Total: total, Counts: counts}, nil
}

func referenceTermSortPath(r *MemoryRepository, term Term) string {
	parts := []string{strings.ToLower(term.Name)}
	seen := map[int64]bool{term.ID: true}
	for term.ParentID > 0 && len(parts) < 20 {
		parent, ok := r.termByIDLocked(term.ParentID)
		if !ok || seen[parent.ID] {
			break
		}
		seen[parent.ID] = true
		parts = append(parts, strings.ToLower(parent.Name))
		term = parent
	}
	for left, right := 0, len(parts)-1; left < right; left, right = left+1, right-1 {
		parts[left], parts[right] = parts[right], parts[left]
	}
	return strings.Join(parts, "\x00")
}

func termListWorkFixture(terms, posts int, hierarchy bool) *MemoryRepository {
	r := NewMemoryRepository(false)
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	r.terms = nil
	for i := range terms {
		taxonomy := TaxonomyCategory
		if i >= terms/2 {
			taxonomy = TaxonomyTag
		}
		term := Term{ID: int64(i + 1), Taxonomy: taxonomy, Name: fmt.Sprintf("Term %04d É 中文", (i*37)%terms), Slug: fmt.Sprintf("term-%d", i), Description: "Searchable description", Version: 1}
		if hierarchy && i > 0 && i < terms/2 && i%8 != 0 {
			term.ParentID = int64(i)
		}
		r.terms = append(r.terms, term)
	}
	for i := range posts {
		post := Post{ID: int64(i + 1), Type: TypePost, Status: StatusPublish, PublishedAt: now.Add(-time.Hour),
			Categories: []Term{r.terms[i%(terms/2)], r.terms[(i+1)%(terms/2)]}, Tags: []Term{r.terms[terms/2+i%(terms-terms/2)]}}
		switch i % 13 {
		case 0:
			post.Status = StatusDraft
		case 1:
			post.Status = StatusPrivate
		case 2:
			post.Status = StatusTrash
		case 3:
			post.Type = TypePage
		case 4:
			post.Type = TypeFlash
		case 5:
			post.Status, post.PublishedAt = StatusFuture, now.Add(time.Hour)
		case 6:
			post.Status = StatusFuture
		case 7:
			post.PublishedAt = time.Time{}
		}
		if i%19 == 0 {
			// postHasTerm counted a post once even for repeated/cross-field IDs.
			post.Categories = append(post.Categories, post.Categories[0])
			post.Tags = append(post.Tags, post.Categories[0])
		}
		r.posts = append(r.posts, post)
	}
	return r
}

func TestTermListWorkMatchesReference(t *testing.T) {
	for _, hierarchy := range []bool{false, true} {
		t.Run(fmt.Sprint("hierarchy=", hierarchy), func(t *testing.T) {
			r := termListWorkFixture(120, 1200, hierarchy)
			if hierarchy {
				// Preserve bounded traversal semantics on inconsistent legacy data.
				r.terms[0].ParentID = 2
				r.terms[1].ParentID = 1
				r.terms[8].ParentID = 99999
				for i := 20; i < 47; i++ {
					r.terms[i].ParentID = int64(i)
				}
				r.terms[50].Name, r.terms[51].Name = "SAME", "same"
			}
			rng := rand.New(rand.NewPCG(42, 99))
			rng.Shuffle(len(r.terms), func(i, j int) { r.terms[i], r.terms[j] = r.terms[j], r.terms[i] })
			queries := []TermQuery{{}, {Taxonomy: TaxonomyCategory, Limit: 17}, {Taxonomy: TaxonomyTag, Offset: 11, Limit: 13},
				{Search: "  É 中  ", Limit: 500}, {Search: "TERM-1", Offset: 3}, {Search: "description", Limit: 500}, {Search: "absent"},
				{Limit: 1, Offset: 119}, {Limit: 500, Offset: 120}, {Limit: 500, Offset: int(^uint(0) >> 1)}, {Limit: -1, Offset: -2}}
			for i, query := range queries {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					want, err := referenceTermList(r, query)
					if err != nil {
						t.Fatal(err)
					}
					got, err := r.ListTerms(t.Context(), query)
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("query=%+v\ngot=%+v\nwant=%+v\nerror=%v", query, got, want, err)
					}
					if len(got.Items) > 0 {
						got.Items[0].Name = "client mutation"
						again, err := r.ListTerms(t.Context(), query)
						if err != nil || !reflect.DeepEqual(again, want) {
							t.Fatalf("client mutation reached stored terms: %+v %v", again, err)
						}
					}
				})
			}
		})
	}
}

func TestTermListSingleVisibilityInstant(t *testing.T) {
	r := NewMemoryRepository(false)
	r.terms = []Term{{ID: 1, Taxonomy: TaxonomyCategory, Name: "One", Slug: "one"}, {ID: 2, Taxonomy: TaxonomyCategory, Name: "Two", Slug: "two"}}
	published := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	r.posts = []Post{{ID: 1, Type: TypePost, Status: StatusFuture, PublishedAt: published, Categories: append([]Term(nil), r.terms...)}}
	calls := 0
	r.now = func() time.Time {
		calls++
		if calls == 1 {
			return published.Add(-time.Nanosecond)
		}
		return published
	}
	page, err := r.ListTerms(t.Context(), TermQuery{})
	if err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	if page.Items[0].Count != page.Items[1].Count {
		t.Fatalf("one response mixed publication instants: counts=%d/%d clock reads=%d", page.Items[0].Count, page.Items[1].Count, calls)
	}
	r.now = func() time.Time { return published }
	page, err = r.ListTerms(t.Context(), TermQuery{})
	if err != nil || page.Items[0].Count != 1 || page.Items[1].Count != 1 {
		t.Fatalf("later reads must see newly due content: %+v %v", page, err)
	}
}

func TestTermListHonorsCancellation(t *testing.T) {
	for _, at := range []string{"before", "during-count"} {
		t.Run(at, func(t *testing.T) {
			r := termListWorkFixture(100, 1000, true)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if at == "before" {
				cancel()
			} else {
				now := r.now
				r.now = func() time.Time { cancel(); return now() }
			}
			page, err := r.ListTerms(ctx, TermQuery{})
			if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(page, TermList{}) {
				t.Fatalf("cancelled read produced data: total=%d err=%v", page.Total, err)
			}
		})
	}
}

func TestFileTermListMatchesMemoryAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content.json")
	r, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		_, err = r.Create(t.Context(), PostInput{Title: fmt.Sprint("Post ", i), Slug: fmt.Sprint("term-work-", i), Status: []string{StatusPublish, StatusPrivate}[i%2], Category: []string{"One", "Two"}[i%2], TagNames: []string{"Shared"}, PublishedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err = NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	want, err := referenceTermList(r.state, TermQuery{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.ListTerms(t.Context(), TermQuery{})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%+v want=%+v err=%v", got, want, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = r.ListTerms(ctx, TermQuery{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("file reader ignored cancellation: %v", err)
	}
}

func BenchmarkTermListWork(b *testing.B) {
	for _, size := range []struct {
		terms, posts int
		hierarchy    bool
	}{{50, 1000, false}, {500, 10000, false}, {1000, 50000, false}, {500, 10000, true}} {
		b.Run(fmt.Sprintf("terms=%d/posts=%d/hierarchy=%v", size.terms, size.posts, size.hierarchy), func(b *testing.B) {
			r := termListWorkFixture(size.terms, size.posts, size.hierarchy)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				page, err := r.ListTerms(context.Background(), TermQuery{Taxonomy: TaxonomyCategory, Limit: 100})
				if err != nil || page.Total != size.terms/2 {
					b.Fatal(page.Total, err)
				}
			}
		})
	}
}
