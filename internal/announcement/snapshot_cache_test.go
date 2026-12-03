package announcement

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRepeatedSnapshotsTrackExternalDocumentBytes(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	makeDocument := func(title string) (State, []byte) {
		state := State{Schema: 1, NextID: 2, Items: []Item{{ID: 1, Title: title, Date: now, Published: true}}}
		state.Revision = revision(state)
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		return state, raw
	}
	first, firstRaw := makeDocument("First")
	next, nextRaw := makeDocument("Other")
	corrupt := bytes.Replace(nextRaw, []byte(`"Other"`), []byte(`"Wrong"`), 1)
	if len(firstRaw) != len(nextRaw) || bytes.Equal(corrupt, nextRaw) || len(corrupt) != len(nextRaw) {
		t.Fatal("documents must have distinct bytes and identical sizes")
	}
	for _, backend := range []string{"file", "repository"} {
		t.Run(backend, func(t *testing.T) {
			var store *Store
			var err error
			var replace func([]byte) error
			if backend == "file" {
				path := filepath.Join(t.TempDir(), "notices.json")
				replace = func(raw []byte) error {
					if raw == nil {
						return os.Remove(path)
					}
					if err := os.WriteFile(path, raw, 0600); err != nil {
						return err
					}
					return os.Chtimes(path, now, now)
				}
				if err := replace(firstRaw); err != nil {
					t.Fatal(err)
				}
				store, err = NewFileStore(path)
			} else {
				repository := &documentRepository{raw: bytes.Clone(firstRaw)}
				replace = func(raw []byte) error { repository.raw = bytes.Clone(raw); return nil }
				store, err = NewRepositoryStore(ctx, repository)
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(want State) {
				t.Helper()
				got, err := store.Snapshot(ctx)
				if err != nil || got.Revision != want.Revision || len(got.Items) != 1 || got.Items[0].Title != want.Items[0].Title {
					t.Fatalf("snapshot=%v err=%v", got, err)
				}
				got.Items[0].Title = "client change"
			}
			check(first)
			check(first)
			if err := replace(nextRaw); err != nil {
				t.Fatal(err)
			}
			check(next)
			if err := replace(corrupt); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Snapshot(ctx); err == nil {
				t.Fatal("accepted modified bytes with the old embedded revision")
			}
			if err := replace(nil); err != nil {
				t.Fatal(err)
			}
			empty, err := store.Snapshot(ctx)
			if err != nil || len(empty.Items) != 0 || empty.Revision != initial().Revision {
				t.Fatal(empty, err)
			}
			if err := replace(nextRaw); err != nil {
				t.Fatal(err)
			}
			check(next)
		})
	}
}
