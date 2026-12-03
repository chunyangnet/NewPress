package virtualcurrency

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
)

// A session check can wait on a different file or database. An independent
// process may publish new currency state during that wait; the original
// writer must still run its optimistic file check after authorization.
func TestCurrencyFileConflictDuringAuthorization(t *testing.T) {
	t.Run("ledger", func(t *testing.T) {
		s := lookupLedger(t, "file", 100)
		before := cloneState(s.data)
		other, err := NewFileStore(s.path)
		if err != nil {
			t.Fatal(err)
		}
		var published []byte
		checks := 0
		ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
			checks++
			_, err := other.Adjust(t.Context(), Adjustment{ActorID: 9, UserID: 2, Delta: 3, ExpectedVersion: before.Settings.Version, RequestID: "authority-concurrent-credit", Reason: "independent writer"})
			if err != nil {
				return err
			}
			published, err = os.ReadFile(s.path)
			return err
		})
		next := before.Settings
		next.Name = "Stale candidate"
		_, err = s.UpdateSettings(ctx, next.Version, next)
		if checks != 1 || !errors.Is(err, ErrStoreUnavailable) || !reflect.DeepEqual(before, s.data) {
			t.Errorf("stale writer published after authorization wait: err=%v checks=%d memory_changed=%v", err, checks, !reflect.DeepEqual(before, s.data))
		}
		after, err := os.ReadFile(s.path)
		if err != nil || string(after) != string(published) {
			t.Error("independent committed credit was overwritten", err)
		}
		reloaded, err := NewFileStore(s.path)
		if err != nil || !reflect.DeepEqual(other.data, reloaded.data) {
			t.Error("reopened ledger lost independent commit", err)
		}
	})
	t.Run("catalog", func(t *testing.T) {
		c := catalogRequestFixture(t, "file")
		seed := catalogRequestInput()
		seed.Key, seed.RequestID = "seed", "authority-conflict-seed"
		if _, _, err := c.Create(t.Context(), seed); err != nil {
			t.Fatal(err)
		}
		before := c.data
		var published []byte
		var other *FileCatalog
		checks := 0
		ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
			checks++
			if checks != 2 {
				return nil
			} // first child preparation, then catalog commit
			var err error
			other, err = NewFileCatalog(c.root)
			if err != nil {
				return err
			}
			input := catalogRequestInput()
			input.Key, input.RequestID = "gold", "authority-concurrent-create"
			if _, _, err = other.Create(t.Context(), input); err != nil {
				return err
			}
			published, err = os.ReadFile(c.path)
			return err
		})
		_, _, err := c.Create(ctx, catalogRequestInput())
		if checks != 2 || !errors.Is(err, ErrStoreUnavailable) || !reflect.DeepEqual(before, c.data) {
			t.Errorf("stale catalog published after authorization wait: err=%v checks=%d memory_changed=%v", err, checks, !reflect.DeepEqual(before, c.data))
		}
		after, err := os.ReadFile(c.path)
		if err != nil || string(after) != string(published) {
			t.Error("independent catalog commit was overwritten", err)
		}
		reloaded, err := NewFileCatalog(c.root)
		if err != nil {
			t.Fatal(err)
		}
		if other == nil || !reflect.DeepEqual(other.data, reloaded.data) {
			t.Fatal("reopened catalog lost independent commit")
		}
		if _, replayed, err := reloaded.Create(t.Context(), catalogRequestInput()); err != nil || replayed {
			t.Fatal("empty unpublished ledger was not recoverable", err)
		}
	})
}
