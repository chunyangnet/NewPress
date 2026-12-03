package content

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"newpress.local/newpress/internal/activity"
)

// The operation must finish while another writer still owns the store.
func TestActivityDeliveryCancellationWhileWaiting(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			var source activity.Source
			var lock *storeRWMutex
			if backend == "memory" {
				m := NewMemoryRepository(false)
				source, lock = m, &m.mu
			} else {
				f, err := NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
				source, lock = f, &f.mu
			}
			synctest.Test(t, func(t *testing.T) {
				lock.Lock()
				defer lock.Unlock()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 3)
				go func() { _, err := source.PendingActivity(ctx, time.Now(), 10); result <- err }()
				go func() { _, err := source.PendingActivityAfter(ctx, time.Now(), 10, ""); result <- err }()
				go func() { result <- source.AckActivity(ctx, "unacknowledged") }()
				synctest.Wait()
				cancel()
				synctest.Wait()
				for range 3 {
					select {
					case err := <-result:
						if !errors.Is(err, context.Canceled) {
							t.Errorf("got %v, want cancellation", err)
						}
					default:
						t.Fatal("cancelled delivery still waits for the store writer")
					}
				}
			})
		})
	}
}

func TestDuplicateActivityAckKeepsCommittedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content.json")
	repo, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.Create(t.Context(), PostInput{Title: "A delivery", Slug: "a-delivery", Status: StatusPublish, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	events, err := repo.PendingActivityAfter(t.Context(), time.Now(), 10, "")
	if err != nil || len(events) != 1 {
		t.Fatalf("expected one event, got %d, %v", len(events), err)
	}
	if err = repo.AckActivity(t.Context(), events[0].Key); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(946684800, 0)
	if err = os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	committed, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.AckActivity(t.Context(), events[0].Key); err != nil {
		t.Fatal(err)
	}
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !current.ModTime().Equal(committed.ModTime()) || !os.SameFile(committed, current) {
		t.Error("duplicate acknowledgement replaced the committed file")
	}
	reopened, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := reopened.PendingActivityAfter(t.Context(), time.Now(), 10, "")
	if err != nil || len(pending) != 0 {
		t.Fatalf("acknowledged event returned after reopening: %d, %v", len(pending), err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err = repo.AckActivity(t.Context(), events[0].Key); err == nil {
		t.Fatal("replay ignored an external file change")
	}
}
