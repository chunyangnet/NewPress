package content

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestGetByIDsPreservesOrderDuplicatesAndMissingSemantics(t *testing.T) {
	for _, mode := range []string{"memory", "file"} {
		t.Run(mode, func(t *testing.T) {
			var repository Repository = NewMemoryRepository(false)
			if mode == "file" {
				file, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				repository = file
			}
			first, err := repository.Create(t.Context(), PostInput{Title: "First", Slug: "batch-first"})
			if err != nil {
				t.Fatal(err)
			}
			second, err := repository.Create(t.Context(), PostInput{Title: "Second", Slug: "batch-second"})
			if err != nil {
				t.Fatal(err)
			}

			got, err := repository.GetByIDs(t.Context(), []int64{second.ID, first.ID, second.ID})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 || !slices.Equal([]int64{got[0].ID, got[1].ID, got[2].ID}, []int64{second.ID, first.ID, second.ID}) {
				t.Fatalf("batch order or duplicates changed: %+v", got)
			}
			got[0].Title = "caller mutation"
			again, err := repository.GetByIDs(t.Context(), []int64{second.ID})
			if err != nil || again[0].Title != second.Title {
				t.Fatalf("batch result aliases stored content: %+v %v", again, err)
			}
			if empty, err := repository.GetByIDs(t.Context(), nil); err != nil || len(empty) != 0 {
				t.Fatalf("empty batch = %+v, %v", empty, err)
			}
			if missing, err := repository.GetByIDs(t.Context(), []int64{first.ID, second.ID + 100}); !errors.Is(err, ErrNotFound) || missing != nil {
				t.Fatalf("missing batch returned %+v, %v", missing, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if got, err := repository.GetByIDs(ctx, []int64{first.ID}); !errors.Is(err, context.Canceled) || got != nil {
				t.Fatalf("cancelled batch returned %+v, %v", got, err)
			}
		})
	}
}
