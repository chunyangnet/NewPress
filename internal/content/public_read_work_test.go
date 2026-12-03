package content

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func publicReadWorkFixture(count int) *MemoryRepository {
	random := rand.New(rand.NewPCG(3154, 20261130))
	data := make([]byte, count)
	for i := range data {
		data[i] = byte(random.IntN(256))
	}
	r := paginationFixture(data)
	r.terms = []Term{
		{ID: 1, Taxonomy: TaxonomyCategory, Slug: "reading", Name: "深度 阅读", Version: 1},
		{ID: 2, Taxonomy: TaxonomyTag, Slug: "reading", Name: "Tag", Version: 1},
		{ID: 3, Taxonomy: TaxonomyCategory, Slug: "child", Name: "Child", ParentID: 1, Version: 1},
		{ID: 4, Taxonomy: TaxonomyCategory, Slug: "empty", Name: "Empty", ParentID: 999, ParentName: "legacy", Version: 1},
	}
	r.nextID, r.nextTermID = int64(count+1), 5
	for i := range r.posts {
		if i%7 == 0 {
			r.posts[i].Categories = []Term{r.terms[2]}
		}
		if i%11 == 0 {
			r.posts[i].Categories = []Term{{ID: 50, Slug: "reading", Name: "same slug, different identity"}}
		}
		if i%13 == 0 {
			r.posts[i].Tags = []Term{r.terms[0], r.terms[0], r.terms[1]}
		}
	}
	return r
}

func assertLegacyPublicReads(t *testing.T, r *MemoryRepository, store Repository) {
	t.Helper()
	for _, limit := range []int{-1, 0, 1, 3, 20, 100, 101, math.MaxInt} {
		for _, offset := range []int{-1, 0, 3, 99, len(r.posts), math.MaxInt} {
			want, err := r.referenceLegacyPublishedPage(t.Context(), limit, offset)
			if err != nil {
				t.Fatal(err)
			}
			got, err := store.ListPublishedPage(t.Context(), limit, offset)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("page limit=%d offset=%d got=%+v want=%+v err=%v", limit, offset, got, want, err)
			}
			for _, term := range r.terms {
				wantTerm, wantItems, wantTotal, wantErr := r.referenceLegacyPublishedByTerm(t.Context(), term.Taxonomy, term.Slug, limit, offset)
				gotTerm, gotItems, gotTotal, gotErr := store.ListPublishedByTerm(t.Context(), term.Taxonomy, term.Slug, limit, offset)
				if !errors.Is(gotErr, wantErr) || gotTerm != wantTerm || gotTotal != wantTotal || !reflect.DeepEqual(gotItems, wantItems) {
					t.Fatalf("term=%d limit=%d offset=%d got term=%+v total=%d items=%v err=%v; want term=%+v total=%d items=%v err=%v", term.ID, limit, offset, gotTerm, gotTotal, gotItems, gotErr, wantTerm, wantTotal, wantItems, wantErr)
				}
			}
		}
	}
}

func TestLegacyPublicReadMatchesOriginal(t *testing.T) {
	for _, count := range []int{0, 257} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			r := publicReadWorkFixture(count)
			assertLegacyPublicReads(t, r, r)
		})
	}
}

func TestLegacyPublicTermValidation(t *testing.T) {
	r := publicReadWorkFixture(257)
	for _, input := range [][2]string{{" CATEGORY ", " READING "}, {"TAG", "reading"}, {"", "reading"}, {"other", "reading"}, {TaxonomyCategory, "missing"}, {TaxonomyCategory, ""}, {TaxonomyCategory, "child"}, {TaxonomyCategory, "empty"}} {
		t.Run(input[0]+"/"+input[1], func(t *testing.T) {
			wantTerm, wantItems, wantTotal, wantErr := r.referenceLegacyPublishedByTerm(t.Context(), input[0], input[1], 3, 0)
			gotTerm, gotItems, gotTotal, gotErr := r.ListPublishedByTerm(t.Context(), input[0], input[1], 3, 0)
			if !errors.Is(gotErr, wantErr) || gotTerm != wantTerm || gotTotal != wantTotal || !reflect.DeepEqual(gotItems, wantItems) {
				t.Fatalf("term result changed: got=%+v/%d/%v want=%+v/%d/%v", gotTerm, gotTotal, gotErr, wantTerm, wantTotal, wantErr)
			}
		})
	}
}

func TestLegacyPublicReadDoesNotAliasState(t *testing.T) {
	for _, method := range []string{"page", "term"} {
		t.Run(method, func(t *testing.T) {
			r := publicReadWorkFixture(257)
			before := clonePost(r.posts[0])
			var items []Post
			var err error
			if method == "page" {
				var page PublishedPage
				page, err = r.ListPublishedPage(t.Context(), 100, 0)
				items = page.Items
			} else {
				_, items, _, err = r.ListPublishedByTerm(t.Context(), TaxonomyCategory, "reading", 100, 0)
			}
			if err != nil || len(items) == 0 {
				t.Fatal("empty fixture", err)
			}
			original := make([]Post, len(r.posts))
			for i := range r.posts {
				original[i] = clonePost(r.posts[i])
			}
			for i := range items {
				items[i].Title = "changed"
				items[i].Meta["nested"].(map[string]any)["value"] = "changed"
				if len(items[i].Categories) > 0 {
					items[i].Categories[0].Name = "changed"
				}
				if len(items[i].Tags) > 0 {
					items[i].Tags[0].Name = "changed"
				}
			}
			if !reflect.DeepEqual(r.posts, original) || !reflect.DeepEqual(r.posts[0], before) {
				t.Fatal("returned public page aliases repository state")
			}
		})
	}
}

type publicReadCancelChecks struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (ctx *publicReadCancelChecks) Err() error {
	ctx.remaining--
	if ctx.remaining <= 0 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestLegacyPublicReadCancellation(t *testing.T) {
	for _, method := range []string{"page", "list", "term"} {
		for _, at := range []string{"before", "clock", "scan"} {
			t.Run(method+"/"+at, func(t *testing.T) {
				r := publicReadWorkFixture(257)
				base, cancel := context.WithCancel(t.Context())
				defer cancel()
				var ctx context.Context = base
				switch at {
				case "before":
					cancel()
				case "clock":
					clock := r.now
					r.now = func() time.Time { cancel(); return clock() }
				case "scan":
					ctx = &publicReadCancelChecks{Context: base, cancel: cancel, remaining: 10}
				}
				var err error
				switch method {
				case "page":
					var page PublishedPage
					page, err = r.ListPublishedPage(ctx, 3, 0)
					if !reflect.DeepEqual(page, PublishedPage{}) {
						t.Fatal("partial page after cancellation")
					}
				case "list":
					var items []Post
					items, err = r.ListPublished(ctx, 3)
					if items != nil {
						t.Fatal("partial list after cancellation")
					}
				case "term":
					var term Term
					var items []Post
					var total int
					term, items, total, err = r.ListPublishedByTerm(ctx, TaxonomyCategory, "reading", 3, 0)
					if term != (Term{}) || items != nil || total != 0 {
						t.Fatal("partial term page after cancellation")
					}
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("ignored cancellation: %v", err)
				}
			})
		}
	}
}

func TestLegacyPublicReadFileReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content.json")
	file, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 24 {
		_, err := file.Create(t.Context(), PostInput{Title: fmt.Sprint("Post ", i), Slug: fmt.Sprint("public-read-", i), Status: []string{StatusPublish, StatusPrivate}[i%2], Category: []string{"One", "Two"}[i%2], TagNames: []string{"Shared"}, PublishedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatal(err)
		}
	}
	file, err = NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("compatibility", func(t *testing.T) { assertLegacyPublicReads(t, file.state, file) })
	for _, method := range []string{"page", "list", "term"} {
		t.Run(method+"-cancel-before-lock", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			file.mu.Lock()
			done := make(chan error, 1)
			go func() {
				var err error
				switch method {
				case "page":
					_, err = file.ListPublishedPage(ctx, 3, 0)
				case "list":
					_, err = file.ListPublished(ctx, 3)
				case "term":
					_, _, _, err = file.ListPublishedByTerm(ctx, TaxonomyCategory, "one", 3, 0)
				}
				done <- err
			}()
			select {
			case err := <-done:
				file.mu.Unlock()
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("file reader ignored cancellation: %v", err)
				}
			case <-time.After(2 * time.Second):
				file.mu.Unlock()
				<-done
				t.Fatal("already cancelled file read waited for a write lock")
			}
		})
	}
}

func TestLegacyPublicReadConcurrentChanges(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			var store Repository = NewMemoryRepository(false)
			if backend == "file" {
				file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				store = file
			}
			var mutations []BulkMutation
			for i := range 12 {
				post, err := store.Create(t.Context(), PostInput{Title: fmt.Sprint("Post ", i), Slug: fmt.Sprint("concurrent-public-read-", i), Status: StatusPublish, Category: "Reading", PublishedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
				if err != nil {
					t.Fatal(err)
				}
				mutations = append(mutations, BulkMutation{ID: post.ID, ExpectedVersion: post.Version})
			}
			var readers sync.WaitGroup
			start := make(chan struct{})
			for worker := range 4 {
				readers.Go(func() {
					<-start
					for range 30 {
						var page PublishedPage
						var err error
						if worker%2 == 0 {
							page, err = store.ListPublishedPage(t.Context(), 3, 0)
						} else {
							_, page.Items, page.Total, err = store.ListPublishedByTerm(t.Context(), TaxonomyCategory, "reading", 3, 0)
						}
						if err != nil || page.Total != 0 && page.Total != 12 || len(page.Items) != min(3, page.Total) {
							t.Error("partial public snapshot", page.Total, len(page.Items), err)
							continue
						}
						for i, post := range page.Items {
							if post.Status != StatusPublish || post.ID != int64(12-i) {
								t.Error("mixed visibility/order", post.ID, post.Status)
							}
						}
					}
				})
			}
			close(start)
			for i := range 10 {
				if _, err := store.BulkChangeStatus(t.Context(), BulkStatusChange{Items: mutations, Status: []string{StatusPrivate, StatusPublish}[i%2]}); err != nil {
					t.Error(err)
					break
				}
				for j := range mutations {
					mutations[j].ExpectedVersion++
				}
			}
			readers.Wait()
		})
	}
}

func BenchmarkLegacyPublicReadWork(b *testing.B) {
	for _, count := range []int{5000, 20000} {
		r := publicReadWorkFixture(count)
		for _, method := range []string{"page", "term"} {
			for _, offset := range []int{0, count / 2, count} {
				b.Run(fmt.Sprintf("records=%d/%s/offset=%d", count, method, offset), func(b *testing.B) {
					want, err := r.referenceLegacyPublishedPage(b.Context(), 3, offset)
					if method == "term" {
						_, want.Items, want.Total, err = r.referenceLegacyPublishedByTerm(b.Context(), TaxonomyCategory, "reading", 3, offset)
					}
					if err != nil {
						b.Fatal(err)
					}
					b.ReportAllocs()
					b.ResetTimer()
					for b.Loop() {
						var page PublishedPage
						if method == "page" {
							page, err = r.ListPublishedPage(b.Context(), 3, offset)
						} else {
							_, page.Items, page.Total, err = r.ListPublishedByTerm(b.Context(), TaxonomyCategory, "reading", 3, offset)
						}
						if err != nil || page.Total != want.Total || len(page.Items) != len(want.Items) {
							b.Fatal("page changed", err)
						}
						for i := range page.Items {
							if page.Items[i].ID != want.Items[i].ID {
								b.Fatal("page order changed")
							}
						}
					}
				})
			}
		}
	}
}

// Independent full-collection implementations captured before the optimization.
func (repository *MemoryRepository) referenceLegacyPublishedPage(_ context.Context, limit, offset int) (PublishedPage, error) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	now := repository.now()
	posts := make([]Post, 0, len(repository.posts))
	for _, post := range repository.posts {
		if post.Type == TypePost && PublicAt(post, now) {
			posts = append(posts, post)
		}
	}
	sort.SliceStable(posts, func(left, right int) bool {
		if posts[left].IsPinned() != posts[right].IsPinned() {
			return posts[left].IsPinned()
		}
		if posts[left].PublishedAt.Equal(posts[right].PublishedAt) {
			return posts[left].ID > posts[right].ID
		}
		return posts[left].PublishedAt.After(posts[right].PublishedAt)
	})
	total := len(posts)
	start := min(offset, total)
	end := min(start+limit, total)
	items := make([]Post, end-start)
	for index, post := range posts[start:end] {
		items[index] = clonePost(post)
	}
	return PublishedPage{Items: items, Total: total}, nil
}

func (repository *MemoryRepository) referenceLegacyPublishedByTerm(_ context.Context, taxonomy, slug string, limit, offset int) (Term, []Post, int, error) {
	taxonomy = strings.ToLower(strings.TrimSpace(taxonomy))
	slug = NormalizeTermSlug(slug)
	if !ValidTaxonomy(taxonomy) || !ValidTermSlug(slug) {
		return Term{}, nil, 0, ErrTermNotFound
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	term, ok := repository.termBySlugLocked(taxonomy, slug)
	if !ok {
		return Term{}, nil, 0, ErrTermNotFound
	}
	now := repository.now()
	items := make([]Post, 0)
	for _, post := range repository.posts {
		if post.Type != TypePost || !PublicAt(post, now) || !postHasTerm(post, term.ID) {
			continue
		}
		items = append(items, clonePost(post))
	}
	sort.SliceStable(items, func(left, right int) bool {
		if items[left].IsPinned() != items[right].IsPinned() {
			return items[left].IsPinned()
		}
		if items[left].PublishedAt.Equal(items[right].PublishedAt) {
			return items[left].ID > items[right].ID
		}
		return items[left].PublishedAt.After(items[right].PublishedAt)
	})
	total := len(items)
	start := min(offset, total)
	end := min(start+limit, total)
	term = repository.decorateTermLocked(term)
	term.Count = total
	return term, append([]Post(nil), items[start:end]...), total, nil
}
