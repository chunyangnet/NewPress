package content

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/contenthtml"
)

// Preserve the full collection algorithm independently of the bounded window.
func referenceSnippetImpacts(r *MemoryRepository, ctx context.Context, id int64, a SnippetAccess, limit, offset int) (SnippetImpacts, error) {
	if err := CheckSnippetAccess(a, true); err != nil {
		return SnippetImpacts{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, _, err := r.snippetLocked(id)
	if err != nil || !SnippetReadable(s.Snippet, a) {
		return SnippetImpacts{}, ErrNotFound
	}
	items := []SnippetImpact{}
	for _, p := range r.posts {
		if err := ctx.Err(); err != nil {
			return SnippetImpacts{}, err
		}
		if SnippetPostWritable(p, a) {
			impact := indexedSnippetImpact(p, id, s.CurrentVersion, r.snippetPostCounts[p.ID])
			if impact.References > 0 {
				items = append(items, impact)
			}
		}
	}
	slices.SortFunc(items, func(a, b SnippetImpact) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	if limit <= 0 {
		limit = 24
	}
	limit, offset = min(limit, 100), max(0, offset)
	start := min(offset, len(items))
	return SnippetImpacts{s.Snippet, items[start:min(start+limit, len(items))], len(items)}, ctx.Err()
}

func snippetImpactFixture(t *testing.T, posts, versions int) *MemoryRepository {
	t.Helper()
	r := contentHistoryLoadingFixture(t, posts, 0, 0)
	for id := int64(1); id <= 3; id++ {
		var record SnippetRecord
		for version := range versions {
			var err error
			record, err = NextSnippetRecord(record, id, Mutation{ExpectedVersion: record.Version},
				SnippetInput{Title: fmt.Sprintf("snippet %d version %d", id, version+1), ContentSource: "<p>shared body</p>", Visibility: SnippetShared}, snippetManager(), r.now())
			if err != nil {
				t.Fatal(err)
			}
		}
		r.snippets = append(r.snippets, record)
	}
	r.nextSnippetID, r.contentSchema = 4, 2
	for i := range r.posts {
		post := &r.posts[i]
		post.AuthorID = int64(7 + i%3)
		post.Status = []string{StatusDraft, StatusPrivate, StatusPublish, StatusPending, StatusFuture, StatusTrash}[i%6]
		if post.Status == StatusFuture {
			post.PublishedAt = r.now().Add(time.Hour)
		}
		var body strings.Builder
		body.WriteString("<p>article body</p>")
		if i%7 != 0 {
			for version := versions; version > 0; version-- {
				body.WriteString(strings.Repeat(contenthtml.SnippetShell(contenthtml.SnippetKey{ID: 1, Version: int64(version)}), 1+i%3))
			}
		}
		if i%5 == 0 {
			body.WriteString(contenthtml.SnippetShell(contenthtml.SnippetKey{ID: 2, Version: 1}))
		}
		post.ContentSource = body.String()
		post.ContentHTML = contenthtml.Sanitize(post.ContentSource)
		r.indexSnippetReferencesLocked(*post)
	}
	return r
}

func snippetImpactFile(t *testing.T, r *MemoryRepository) *FileRepository {
	t.Helper()
	path := filepath.Join(t.TempDir(), "content.json")
	if err := os.WriteFile(path, contentCandidateBytes(t, r), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestSnippetImpactWindowMatchesFullCollection(t *testing.T) {
	r := snippetImpactFixture(t, 173, 5)
	for _, post := range r.posts {
		for _, id := range []int64{1, 2, 3} {
			if got, want := indexedSnippetImpact(post, id, 5, r.snippetPostCounts[post.ID]), SnippetPostImpact(post, id, 5); !reflect.DeepEqual(got, want) {
				t.Fatal("fixture index disagrees with source", post.ID, id)
			}
		}
	}
	random := rand.New(rand.NewPCG(20261129, 12))
	for _, order := range []string{"ascending", "descending", "shuffled"} {
		t.Run(order, func(t *testing.T) {
			if order == "descending" {
				slices.Reverse(r.posts)
			} else if order == "shuffled" {
				random.Shuffle(len(r.posts), func(i, j int) { r.posts[i], r.posts[j] = r.posts[j], r.posts[i] })
			}
			file := snippetImpactFile(t, r)
			for _, access := range []SnippetAccess{snippetManager(), snippetOwn(7), snippetOwn(8), snippetOwn(100)} {
				for _, id := range []int64{1, 2, 3} {
					for _, page := range [][2]int{{0, -1}, {1, 0}, {24, 0}, {100, 1}, {1000, 0}, {24, 40}, {24, 148}, {24, 173}, {24, math.MaxInt}} {
						want, err := referenceSnippetImpacts(r, t.Context(), id, access, page[0], page[1])
						if err != nil {
							t.Fatal(err)
						}
						for _, store := range []SnippetRepository{r, file} {
							got, err := store.SnippetImpacts(t.Context(), id, access, page[0], page[1])
							if err != nil || !reflect.DeepEqual(got, want) || got.Items == nil {
								t.Fatalf("%s id=%d access=%+v page=%v changed: got=%+v want=%+v err=%v", order, id, access, page, got, want, err)
							}
						}
					}
				}
			}
		})
	}
}

func TestSnippetImpactWindowOwnershipAndPermission(t *testing.T) {
	r := snippetImpactFixture(t, 71, 4)
	file := snippetImpactFile(t, r)
	want, err := referenceSnippetImpacts(r, t.Context(), 1, snippetManager(), 24, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range []SnippetRepository{r, file} {
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				for range 12 {
					page, err := store.SnippetImpacts(t.Context(), 1, snippetManager(), 24, 0)
					if err != nil || !reflect.DeepEqual(page, want) {
						t.Error("concurrent complete page changed", err)
						return
					}
					page.Items[0].Title = "caller-owned"
					page.Items[0].Versions[0] = -1
				}
			})
		}
		group.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := store.SnippetImpacts(ctx, 1, snippetManager(), 24, 0); !errors.Is(err, context.Canceled) {
			t.Fatal("cancellation", err)
		}
		if _, err := store.SnippetImpacts(t.Context(), 1, SnippetAccess{}, 24, 0); !errors.Is(err, ErrSnippetPermission) {
			t.Fatal("permission", err)
		}
		if _, err := store.SnippetImpacts(t.Context(), 100, snippetManager(), 24, 0); !errors.Is(err, ErrNotFound) {
			t.Fatal("missing snippet", err)
		}
		current, err := store.GetSnippet(t.Context(), 1, snippetManager())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.WithdrawSnippet(t.Context(), 1, Mutation{ExpectedVersion: current.Version}, snippetManager()); err != nil {
			t.Fatal(err)
		}
		if _, err := store.SnippetImpacts(t.Context(), 1, snippetOwn(7), 24, 0); !errors.Is(err, ErrNotFound) {
			t.Fatal("withdrawal", err)
		}
	}
}

func FuzzSnippetImpactWindow(f *testing.F) {
	for _, seed := range []struct {
		order         []byte
		limit, offset int
	}{{[]byte{3, 2, 1}, 24, 0}, {[]byte{7, 1, 9, 2}, 1, 1}, {[]byte{}, -1, math.MaxInt}} {
		f.Add(seed.order, seed.limit, seed.offset)
	}
	f.Fuzz(func(t *testing.T, order []byte, limit, offset int) {
		if len(order) > 256 {
			t.Skip()
		}
		r := NewMemoryRepository(false)
		r.snippets = []SnippetRecord{{Snippet: Snippet{ID: 1, CurrentVersion: 2, Visibility: SnippetShared}}}
		for i, v := range order {
			post := Post{ID: int64(i + 1), Version: 3, Title: fmt.Sprint(v), AuthorID: int64(v%3 + 7)}
			if v%5 != 0 {
				post.ContentSource = strings.Repeat(contenthtml.SnippetShell(contenthtml.SnippetKey{ID: 1, Version: int64(v%3 + 1)}), int(v%7)+1)
			}
			r.posts = append(r.posts, post)
			r.indexSnippetReferencesLocked(post)
		}
		slices.SortFunc(r.posts, func(a, b Post) int { return strings.Compare(a.Title, b.Title) })
		for _, a := range []SnippetAccess{snippetManager(), snippetOwn(7)} {
			want, err := referenceSnippetImpacts(r, t.Context(), 1, a, limit, offset)
			got, gotErr := r.SnippetImpacts(t.Context(), 1, a, limit, offset)
			if err != nil || gotErr != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("ordering, page or counts changed", err, gotErr)
			}
		}
	})
}
