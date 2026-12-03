package content

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSeriesAndRedirectOperationsHonorCancelledContextsBeforeLock(t *testing.T) {
	for _, mode := range []string{"memory", "file"} {
		t.Run(mode, func(t *testing.T) {
			var repository Repository
			var release func()
			if mode == "memory" {
				memory := NewMemoryRepository(false)
				if err := memory.mu.LockContext(context.Background()); err != nil {
					t.Fatal(err)
				}
				release = memory.mu.Unlock
				repository = memory
			} else {
				file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				if err := file.mu.LockContext(context.Background()); err != nil {
					t.Fatal(err)
				}
				release = file.mu.Unlock
				repository = file
			}
			defer release()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			checks := []struct {
				name string
				call func(context.Context) error
			}{
				{"list series", func(ctx context.Context) error { _, err := repository.ListSeries(ctx, SeriesQuery{}); return err }},
				{"get series", func(ctx context.Context) error { _, err := repository.GetSeries(ctx, 1); return err }},
				{"save series", func(ctx context.Context) error {
					_, err := repository.SaveSeries(ctx, 0, Mutation{}, SeriesInput{Kind: SeriesKindTopic, Status: StatusDraft, Title: "x", Slug: "x"})
					return err
				}},
				{"delete series", func(ctx context.Context) error { return repository.DeleteSeries(ctx, 1, Mutation{ExpectedVersion: 1}) }},
				{"get posts", func(ctx context.Context) error { _, err := repository.GetByIDs(ctx, []int64{1}); return err }},
				{"list redirects", func(ctx context.Context) error { _, err := repository.ListRedirects(ctx, RedirectQuery{}); return err }},
				{"get redirect", func(ctx context.Context) error { _, err := repository.GetRedirect(ctx, 1); return err }},
				{"save redirect", func(ctx context.Context) error {
					_, err := repository.SaveRedirect(ctx, 0, Mutation{}, RedirectInput{Path: "/legacy/", PostID: 1})
					return err
				}},
				{"delete redirect", func(ctx context.Context) error {
					return repository.DeleteRedirect(ctx, 1, Mutation{ExpectedVersion: 1})
				}},
				{"resolve redirect", func(ctx context.Context) error { _, err := repository.ResolveRedirect(ctx, "/legacy/"); return err }},
			}
			for _, check := range checks {
				t.Run(check.name, func(t *testing.T) {
					done := make(chan error, 1)
					go func() { done <- check.call(ctx) }()
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("got %v, want context.Canceled", err)
						}
					case <-time.After(250 * time.Millisecond):
						t.Fatal("cancelled operation waited for a store lock")
					}
				})
			}
		})
	}
}

func TestSeriesAndRedirectOperationsCancelWhileWaitingForStore(t *testing.T) {
	for _, mode := range []string{"memory", "file"} {
		t.Run(mode, func(t *testing.T) {
			var repository Repository
			var unlock func()
			if mode == "memory" {
				memory := NewMemoryRepository(false)
				if err := memory.mu.LockContext(context.Background()); err != nil {
					t.Fatal(err)
				}
				repository, unlock = memory, memory.mu.Unlock
			} else {
				file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				if err := file.mu.LockContext(context.Background()); err != nil {
					t.Fatal(err)
				}
				repository, unlock = file, file.mu.Unlock
			}
			defer unlock()
			calls := []func(context.Context) error{
				func(ctx context.Context) error { _, err := repository.ListSeries(ctx, SeriesQuery{}); return err },
				func(ctx context.Context) error { _, err := repository.GetSeries(ctx, 1); return err },
				func(ctx context.Context) error {
					_, err := repository.SaveSeries(ctx, 0, Mutation{}, SeriesInput{Kind: SeriesKindTopic, Status: StatusDraft, Title: "x", Slug: "x"})
					return err
				},
				func(ctx context.Context) error { _, err := repository.ListRedirects(ctx, RedirectQuery{}); return err },
				func(ctx context.Context) error { _, err := repository.GetRedirect(ctx, 1); return err },
				func(ctx context.Context) error {
					_, err := repository.SaveRedirect(ctx, 0, Mutation{}, RedirectInput{Path: "/legacy/", PostID: 1})
					return err
				},
				func(ctx context.Context) error { _, err := repository.ResolveRedirect(ctx, "/legacy/"); return err },
			}
			for index, call := range calls {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
				err := call(ctx)
				cancel()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("call %d returned %v while store lock was held", index, err)
				}
			}
		})
	}
}
