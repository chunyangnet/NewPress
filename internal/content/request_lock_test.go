package content

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func TestCanceledContentRequestReturnsWhileWriterHoldsLock(t *testing.T) {
	batch := importFixture()
	for _, store := range []string{"memory", "file"} {
		t.Run(store, func(t *testing.T) {
			memory := NewMemoryRepository(false)
			var repo Repository = memory
			mu := &memory.mu
			if store == "file" {
				file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				repo, mu = file, &file.mu
			}
			plan, err := repo.PreviewImport(t.Context(), batch)
			if err != nil {
				t.Fatal(err)
			}
			calls := map[string]func(context.Context) error{
				"read-post": func(ctx context.Context) error { _, err := repo.GetByID(ctx, 1); return err },
				"create-post": func(ctx context.Context) error {
					_, err := repo.Create(ctx, PostInput{Title: "Canceled post", Slug: "canceled-post"})
					return err
				},
				"post-state":     func(ctx context.Context) error { _, err := ReadPostState(ctx, repo, 1); return err },
				"autosave-state": func(ctx context.Context) error { _, err := ReadAutosaveState(ctx, repo, 1, "user:1"); return err },
				"media-snapshots": func(ctx context.Context) error {
					return repo.WalkMediaSnapshots(ctx, func(MediaSnapshot) error { return nil })
				},
				"import-preview": func(ctx context.Context) error { _, err := repo.PreviewImport(ctx, batch); return err },
				"import-apply":   func(ctx context.Context) error { _, err := repo.ApplyImport(ctx, batch, plan.Revision); return err },
			}
			for name, call := range calls {
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						ctx, cancel := context.WithCancel(t.Context())
						mu.Lock()
						done := make(chan error, 1)
						go func() { done <- call(ctx) }()
						synctest.Wait()
						cancel()
						synctest.Wait()
						select {
						case err := <-done:
							if !errors.Is(err, context.Canceled) {
								t.Errorf("got %v, want context.Canceled", err)
							}
						default:
							t.Error("canceled request is still waiting for the writer")
						}
						mu.Unlock()
					})
				})
			}
			posts, err := repo.ListAdmin(t.Context(), AdminQuery{})
			if err != nil || posts.Total != 0 {
				t.Fatalf("canceled request changed content: total=%d, err=%v", posts.Total, err)
			}
		})
	}
}
