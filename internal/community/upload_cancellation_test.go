package community

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type communityCancelCommitStore struct {
	Store
	phase  string
	cancel context.CancelFunc
}

func (s *communityCancelCommitStore) Apply(ctx context.Context, slug string, actor Actor, cmd Command, now time.Time) (Result, error) {
	if s.phase == "before-commit" {
		s.cancel()
		return Result{}, ctx.Err()
	}
	result, err := s.Store.Apply(ctx, slug, actor, cmd, now)
	if err != nil {
		return result, err
	}
	s.cancel()
	if s.phase == "lost-ack" {
		return Result{}, ctx.Err()
	}
	return result, nil
}

// Cancellation from a generic metadata store does not prove whether the write
// committed. Keep the object and bound staging until the same key is retried.
func TestCommunityUploadCancelledCommitRecovery(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, phase := range []string{"before-commit", "lost-ack", "after-commit"} {
			t.Run(fmt.Sprintf("disk=%v/%s", disk, phase), func(t *testing.T) {
				store, files, root, now := communityLockFixture(t, disk)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				wrapper := &communityCancelCommitStore{Store: store, phase: phase, cancel: cancel}
				owner := Actor{ID: 1, Admin: true}
				file, _, err := files.Upload(ctx, wrapper, "locks", owner, "lock-cancel-commit", 3, "draft.txt", strings.NewReader("draft"), now)
				if !errors.Is(err, context.Canceled) || files.uncertain != file.ID || file.ID == "" {
					t.Fatal("cancelled commit lost recovery state", err, files.uncertain)
				}
				if data, err := files.Read(t.Context(), file); err != nil || string(data) != "draft" {
					t.Fatal("uncertain commit deleted object", err)
				}
				circle, err := store.Get(t.Context(), "locks")
				if err != nil {
					t.Fatal(err)
				}
				_, committed := AttachmentByID(circle, file.ID)
				if committed != (phase != "before-commit") {
					t.Fatal("fixture did not reach expected commit boundary")
				}
				before := communityState(t, store, files, root)
				other, _, err := files.Upload(t.Context(), store, "locks", owner, "lock-unrelated-upload", circle.Version, "other.txt", strings.NewReader("other"), now)
				if err == nil || other.ID != "" {
					t.Fatal("uncertainty allowed another object to stage", err)
				}
				if after := communityState(t, store, files, root); string(before) != string(after) {
					t.Fatal("rejected unrelated upload changed state")
				}
				file, result, err := files.Upload(t.Context(), store, "locks", owner, "lock-cancel-commit", 3, "draft.txt", strings.NewReader("draft"), now)
				if err != nil || result.Replay != committed || files.uncertain != "" {
					t.Fatal("same-key retry failed", result, err, files.uncertain)
				}
				circle, err = store.Get(t.Context(), "locks")
				if err != nil || len(circle.Attachments) != 1 || circle.Version != 4 {
					t.Fatal("retry duplicated metadata or lost attachment", err)
				}
				if disk {
					store, err = NewFileStore(store.path, store.audit)
					if err != nil {
						t.Fatal(err)
					}
					files, err = NewFiles(files.root)
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := files.Reconcile(t.Context(), store); err != nil {
					t.Fatal("recovery failed", err)
				}
				if data, err := files.Read(t.Context(), file); err != nil || string(data) != "draft" {
					t.Fatal("recovery removed committed object", err)
				}
			})
		}
	}
}
