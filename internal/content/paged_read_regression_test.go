package content

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/contenthtml"
)

func TestImportedSnippetImpactPage(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			var repo Repository = NewMemoryRepository(false)
			path := filepath.Join(t.TempDir(), "content.json")
			if backend == "file" {
				file, err := NewFileRepository(path, false)
				if err != nil {
					t.Fatal(err)
				}
				repo = file
			}
			snippet, err := repo.SaveSnippet(t.Context(), 0, Mutation{}, SnippetInput{"shared", "<p>body</p>", SnippetShared}, snippetManager())
			if err != nil {
				t.Fatal(err)
			}
			batch := importFixture()
			for i := range batch.Items {
				batch.Items[i].Input.ContentSource = contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: snippet.CurrentVersion})
				batch.Items[i].Input.AuthorID = int64(7 + i)
			}
			plan, err := repo.PreviewImport(t.Context(), batch)
			if err != nil {
				t.Fatal(err)
			}
			plan, err = repo.ApplyImport(t.Context(), batch, plan.Revision)
			if err != nil {
				t.Fatal(err)
			}
			check := func(repo Repository) {
				t.Helper()
				for _, tc := range []struct {
					access        SnippetAccess
					offset, total int
					wantID        int64
				}{
					{snippetManager(), 1, 2, plan.Items[1].PostID}, {snippetOwn(7), 0, 1, plan.Items[0].PostID},
				} {
					page, err := repo.SnippetImpacts(t.Context(), snippet.ID, tc.access, 1, tc.offset)
					if err != nil || page.Total != tc.total || len(page.Items) != 1 || page.Items[0].ID != tc.wantID || page.Items[0].References != 1 {
						t.Errorf("total=%d items=%v err=%v, want post %d of %d", page.Total, page.Items, err, tc.wantID, tc.total)
					}
				}
			}
			check(repo)
			if backend == "file" {
				file, err := NewFileRepository(path, false)
				if err != nil {
					t.Fatal(err)
				}
				check(file)
			}
		})
	}
}

func TestPagedReadCancellationWhileWriterHoldsLock(t *testing.T) {
	for _, method := range []string{"search", "legacy", "legacy-page", "admin", "page-authority", "page-headers"} {
		for _, backend := range []string{"memory", "file"} {
			t.Run(backend+"/"+method, func(t *testing.T) {
				t.Parallel()
				r := NewMemoryRepository(false)
				var repo Repository = r
				lock := &r.mu
				if backend == "file" {
					file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
					if err != nil {
						t.Fatal(err)
					}
					repo, lock = file, &file.mu
					if method == "search" {
						lock = &file.state.mu
					} // public search reads a committed snapshot
				}
				lock.Lock()
				defer lock.Unlock()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				started := &autosaveObservedContext{Context: ctx, entered: make(chan struct{})}
				done := make(chan error, 1)
				go func() {
					var err error
					switch method {
					case "search":
						_, err = repo.SearchPublished(started, PublishedQuery{})
					case "legacy":
						_, err = repo.ListPublished(started, 20)
					case "legacy-page":
						_, err = repo.ListPublishedPage(started, 20, 0)
					case "page-authority":
						_, err = repo.(PostStatesReader).GetPostStates(started, []int64{1})
					case "page-headers":
						_, err = repo.(PostHeadersReader).GetPostHeaders(started, []int64{1})
					case "admin":
						_, err = repo.ListAdmin(started, AdminQuery{})
					}
					done <- err
				}()
				<-started.entered
				cancel()
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("cancelled query still waiting for writer")
				}
			})
		}
	}
}
