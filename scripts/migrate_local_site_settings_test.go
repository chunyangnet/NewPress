package main

import (
	"bytes"
	"newpress.local/newpress/internal/site"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateProducesLoadableCandidateAndPreservesOriginal(t *testing.T) {
	m, err := site.NewManager("", site.DefaultSettings("Original title", "Tagline"))
	if err != nil {
		t.Fatal(err)
	}
	var source bytes.Buffer
	if err = m.Export(&source); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "source.json")
	out := filepath.Join(dir, "out")
	if err = os.WriteFile(input, source.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = migrate(input, out); err != nil {
		t.Fatal(err)
	}
	result, err := site.NewManager(filepath.Join(out, "site-settings.migrated.json"), site.Settings{})
	if err != nil || result.Snapshot().Revision != m.Snapshot().Revision {
		t.Fatalf("reopen: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(out, "site-settings.original-*.json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("backups %v %v", matches, err)
	}
	for _, p := range []string{input, matches[0]} {
		b, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(b, source.Bytes()) {
			t.Fatalf("original bytes changed: %v", err)
		}
	}
}
func TestMigrateRejectsInvalidInputBeforeWriting(t *testing.T) {
	for name, raw := range map[string][]byte{"oversized": bytes.Repeat([]byte{' '}, site.MaxDocumentBytes+1), "duplicate": []byte(`{"settings":{},"settings":{}}`)} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			input, out := filepath.Join(d, "input"), filepath.Join(d, "out")
			if err := os.WriteFile(input, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := migrate(input, out); err == nil {
				t.Fatal("invalid input accepted")
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("output from invalid input: %v", err)
			}
		})
	}
}
