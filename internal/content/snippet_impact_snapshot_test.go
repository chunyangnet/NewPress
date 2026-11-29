package content

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

type snippetImpactSnapshotResult struct {
	page SnippetImpacts
	err  error
}

func snippetImpactSnapshotReceive[T any](t *testing.T, results <-chan T) T {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("snapshot operation did not finish")
		var zero T
		return zero
	}
}

// The control run verifies the former file-lock wait separately from the new
// nonblocking contract. Both sides execute the same mutations and result checks.
func snippetImpactSnapshotControl() bool {
	return os.Getenv("NEWPRESS_SNIPPET_IMPACT_SNAPSHOT_CONTROL") == "1"
}

func TestSnippetImpactSnapshotReaderAndCommit(t *testing.T) {
	for _, change := range []string{"edit", "own-edit", "apply", "new-version", "withdraw", "reshare", "delete", "autosave", "failed-replace"} {
		t.Run(change, func(t *testing.T) {
			file := snippetImpactFile(t, snippetImpactFixture(t, 71, 3))
			a := snippetManager()
			post, err := file.GetByID(t.Context(), 4)
			if err != nil {
				t.Fatal(err)
			}
			if change == "own-edit" || change == "withdraw" {
				a = snippetOwn(7)
			}
			if change == "delete" {
				post, err = file.ChangeStatus(t.Context(), post.ID, Mutation{ExpectedVersion: post.Version}, StatusTrash)
				if err != nil {
					t.Fatal(err)
				}
			}
			if change == "reshare" {
				if _, err := file.WithdrawSnippet(t.Context(), 1, Mutation{ExpectedVersion: 3}, snippetManager()); err != nil {
					t.Fatal(err)
				}
			}
			old := file.searchState.Load()
			digest := autosaveMixedDigest(t, old)
			before, err := file.SnippetImpacts(t.Context(), 1, a, 24, 0)
			if err != nil {
				t.Fatal(err)
			}
			if change == "failed-replace" {
				if err := os.Mkdir(file.path+".bak", 0700); err != nil {
					t.Fatal(err)
				}
			}
			paused := newPausedSearchContext(t.Context())
			defer paused.release()
			reads := make(chan snippetImpactSnapshotResult, 1)
			go func() {
				page, err := file.SnippetImpacts(paused, 1, a, 24, 0)
				reads <- snippetImpactSnapshotResult{page, err}
			}()
			snippetImpactSnapshotReceive(t, paused.entered)
			writes := make(chan error, 1)
			started := make(chan struct{})
			go func() {
				close(started)
				var err error
				switch change {
				case "edit", "own-edit", "failed-replace":
					_, err = file.Update(t.Context(), post.ID, Mutation{ExpectedVersion: post.Version}, PostInput{
						Title: "changed", Slug: post.Slug, Status: post.Status, AuthorID: post.AuthorID, ContentSource: "<p>removed references</p>"})
				case "apply":
					update := SnippetUpdate{SnippetID: 1, SnippetVersion: before.Snippet.Version,
						Items: []SnippetSelection{{ID: post.ID, Version: post.Version}}}
					var plan SnippetPlan
					plan, err = file.PreviewSnippetUpdate(t.Context(), update, snippetManager())
					if err == nil {
						update.Digest, update.RequestKey = plan.Digest, fmt.Sprintf("%064d", 1)
						_, err = file.ApplySnippetUpdate(t.Context(), update, snippetManager())
					}
				case "new-version", "reshare":
					_, err = file.SaveSnippet(t.Context(), 1, Mutation{ExpectedVersion: before.Snippet.Version},
						SnippetInput{Title: "next version", ContentSource: "<p>next body</p>", Visibility: SnippetShared}, snippetManager())
				case "withdraw":
					_, err = file.WithdrawSnippet(t.Context(), 1, Mutation{ExpectedVersion: before.Snippet.Version}, snippetManager())
				case "delete":
					_, err = file.BulkChangeStatus(t.Context(), BulkStatusChange{Delete: true, Status: StatusTrash,
						Items: []BulkMutation{{ID: post.ID, ExpectedVersion: post.Version}}})
				case "autosave":
					_, err = file.SaveAutosave(t.Context(), Autosave{PostID: post.ID, OwnerKey: "user:7", SourceVersion: post.Version,
						Snapshot: post, ExpiresAt: time.Now().Add(time.Hour)})
				}
				writes <- err
			}()
			<-started
			if snippetImpactSnapshotControl() {
				select {
				case err := <-writes:
					t.Fatal("control write unexpectedly passed a paused reader", err)
				case <-time.After(200 * time.Millisecond):
				}
				paused.release()
			}
			err = snippetImpactSnapshotReceive(t, writes)
			if (err != nil) != (change == "failed-replace") {
				t.Fatal("mutation outcome", err)
			}
			if autosaveMixedDigest(t, old) != digest {
				t.Fatal("later write changed captured state")
			}
			current := file.searchState.Load()
			if (current == old) != (change == "failed-replace") {
				t.Fatal("publication did not follow durable result")
			}
			want, wantErr := referenceSnippetImpacts(current, t.Context(), 1, a, 24, 0)
			after, err := file.SnippetImpacts(t.Context(), 1, a, 24, 0)
			if !errors.Is(err, wantErr) || !reflect.DeepEqual(after, want) {
				t.Fatal("new request differs from committed state", err, wantErr)
			}
			switch change {
			case "edit", "own-edit", "delete":
				if err != nil || after.Total != before.Total-1 {
					t.Fatal("removed article remains in new result", err)
				}
			case "withdraw":
				if !errors.Is(err, ErrNotFound) {
					t.Fatal("withdrawn snippet readable to author", err)
				}
			case "new-version", "reshare":
				if after.Snippet.CurrentVersion != before.Snippet.Version+1 || after.Snippet.Visibility != SnippetShared {
					t.Fatal("snippet head did not advance")
				}
				if change == "reshare" && after.Snippet.SharedSince != after.Snippet.CurrentVersion {
					t.Fatal("reshare revived an old shared period")
				}
			case "apply":
				for _, item := range after.Items {
					if item.ID == post.ID && (item.Version != post.Version+1 || item.Changes != 0 || !reflect.DeepEqual(item.Versions, []int64{3})) {
						t.Fatal("explicit update did not replace references", item)
					}
				}
			case "autosave", "failed-replace":
				if !reflect.DeepEqual(after, before) {
					t.Fatal("unchanged canonical page differs")
				}
			}
			paused.release()
			got := snippetImpactSnapshotReceive(t, reads)
			if got.err != nil || !reflect.DeepEqual(got.page, before) {
				t.Fatal("captured page mixed states", got.err)
			}
			got.page.Items[0].Versions[0] = -1
			if autosaveMixedDigest(t, old) != digest {
				t.Fatal("returned versions alias stored state")
			}
			reopened, err := NewFileRepository(file.path, false)
			if err != nil {
				t.Fatal(err)
			}
			persisted, err := reopened.SnippetImpacts(t.Context(), 1, a, 24, 0)
			if !errors.Is(err, wantErr) || !reflect.DeepEqual(persisted, want) {
				t.Fatal("reopened page differs", err)
			}
		})
	}
}

func TestSnippetImpactSnapshotWriterPreparation(t *testing.T) {
	for _, outcome := range []string{"commit", "cancel", "failed-replace"} {
		t.Run(outcome, func(t *testing.T) {
			file := snippetImpactFile(t, snippetImpactFixture(t, 41, 3))
			before, err := file.SnippetImpacts(t.Context(), 1, snippetManager(), 24, 0)
			if err != nil {
				t.Fatal(err)
			}
			old := file.searchState.Load()
			digest := autosaveMixedDigest(t, old)
			if outcome == "failed-replace" {
				if err := os.Mkdir(file.path+".bak", 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			prepared, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			finish := func() { once.Do(func() { close(release) }) }
			defer finish()
			writes := make(chan error, 1)
			go func() {
				_, err := fileContentChange(ctx, file, func(candidate *MemoryRepository) (Snippet, error) {
					value, err := candidate.SaveSnippet(ctx, 1, Mutation{ExpectedVersion: 3},
						SnippetInput{Title: "pending", ContentSource: "<p>pending</p>", Visibility: SnippetShared}, snippetManager())
					close(prepared)
					<-release
					return value, err
				})
				writes <- err
			}()
			snippetImpactSnapshotReceive(t, prepared)
			reads := make(chan snippetImpactSnapshotResult, 1)
			go func() {
				page, err := file.SnippetImpacts(t.Context(), 1, snippetManager(), 24, 0)
				reads <- snippetImpactSnapshotResult{page, err}
			}()
			if snippetImpactSnapshotControl() {
				select {
				case <-reads:
					t.Fatal("control query passed a prepared writer")
				case <-time.After(200 * time.Millisecond):
				}
			} else {
				got := snippetImpactSnapshotReceive(t, reads)
				if got.err != nil || !reflect.DeepEqual(got.page, before) {
					t.Fatal("read exposed uncommitted candidate", got.err)
				}
			}
			if outcome == "cancel" {
				cancel()
			}
			finish()
			err = snippetImpactSnapshotReceive(t, writes)
			if (err == nil) != (outcome == "commit") || outcome == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("write outcome", err)
			}
			want, err := referenceSnippetImpacts(file.searchState.Load(), t.Context(), 1, snippetManager(), 24, 0)
			if err != nil {
				t.Fatal(err)
			}
			if snippetImpactSnapshotControl() {
				got := snippetImpactSnapshotReceive(t, reads)
				if got.err != nil || !reflect.DeepEqual(got.page, want) {
					t.Fatal("control read after release", got.err)
				}
			}
			if (file.searchState.Load() == old) != (outcome != "commit") || autosaveMixedDigest(t, old) != digest {
				t.Fatal("failed candidate changed published state")
			}
			if outcome != "commit" && !reflect.DeepEqual(want, before) {
				t.Fatal("failed or cancelled candidate changed page")
			}
		})
	}
}

func TestSnippetImpactSnapshotCancellationAndAccess(t *testing.T) {
	file := snippetImpactFile(t, snippetImpactFixture(t, 9, 2))
	for _, query := range []struct {
		name string
		a    SnippetAccess
		id   int64
		err  error
	}{{"cancelled", snippetManager(), 1, context.Canceled}, {"permission", SnippetAccess{}, 1, ErrSnippetPermission},
		{"missing", snippetManager(), 100, ErrNotFound}} {
		t.Run(query.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			file.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(file.mu.Unlock) }
			defer unlock()
			results := make(chan error, 1)
			go func() {
				_, err := file.SnippetImpacts(ctx, query.id, query.a, 24, 0)
				results <- err
			}()
			if snippetImpactSnapshotControl() {
				select {
				case <-results:
					t.Fatal("control bypassed file lock")
				case <-time.After(200 * time.Millisecond):
				}
				unlock()
			}
			if err := snippetImpactSnapshotReceive(t, results); !errors.Is(err, query.err) {
				t.Fatal("error precedence changed", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	paused := newPausedSearchContext(ctx)
	defer paused.release()
	defer cancel()
	results := make(chan error, 1)
	go func() {
		_, err := file.SnippetImpacts(paused, 1, snippetManager(), 24, 0)
		results <- err
	}()
	snippetImpactSnapshotReceive(t, paused.entered)
	cancel()
	if err := snippetImpactSnapshotReceive(t, results); !errors.Is(err, context.Canceled) {
		t.Fatal("captured query ignored cancellation", err)
	}
}
