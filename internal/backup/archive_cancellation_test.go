package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCancelledArchiveOperationsSkipDirectoryTree(t *testing.T) {
	fixture := fixtureSite(t, false)
	// Use enough directory headers to fill the ZIP writer's internal buffer.
	for i := 0; i < 120; i++ {
		if err := os.Mkdir(filepath.Join(fixture.cfg.DataDir, fmt.Sprintf("empty-%03d", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(fixture.parent, "site.zip")
	if _, err := Create(t.Context(), fixture.cfg, path); err != nil {
		t.Fatal(err)
	}
	a, err := openArchive(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.file.Close()
	roots, err := sources(fixture.cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	t.Run("extract", func(t *testing.T) {
		dest := t.TempDir()
		if _, err := a.verify(ctx, dest); !errors.Is(err, context.Canceled) {
			t.Fatalf("extract returned %v", err)
		}
		if children, err := os.ReadDir(dest); err != nil || len(children) != 0 {
			t.Fatalf("canceled extraction created %d entries: %v", len(children), err)
		}
	})
	t.Run("create", func(t *testing.T) {
		output, err := os.Create(filepath.Join(t.TempDir(), "staging.zip"))
		if err != nil {
			t.Fatal(err)
		}
		defer output.Close()
		if err := writeArchive(ctx, output, roots, a.manifest); !errors.Is(err, context.Canceled) {
			t.Fatalf("writeArchive returned %v", err)
		}
		info, err := output.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != 0 {
			t.Fatalf("canceled archive wrote %d bytes to staging", info.Size())
		}
	})
}
