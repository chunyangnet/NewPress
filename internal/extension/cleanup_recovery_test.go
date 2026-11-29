package extension

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInterruptedCommittedCleanupNeverRestoresPartialOldVersion(t *testing.T) {
	for _, phase := range []string{"retired", "commit marker removed", "old partly removed", "journals removed"} {
		t.Run(phase, func(t *testing.T) {
			root, tx := transactionFixture(t)
			target := filepath.Join(root, "sample")
			if err := os.Rename(target, filepath.Join(tx.dir, "old")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tx.Stage, target); err != nil {
				t.Fatal(err)
			}
			if err := WriteJSON(filepath.Join(tx.dir, "committed.json"), journal{1, "sample"}); err != nil {
				t.Fatal(err)
			}
			// Retirement is the durable boundary before any recursive delete.
			cleanup, err := tx.retire()
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(filepath.Base(cleanup), ".ota-") {
				t.Fatal("a previous core version would interpret cleanup as a pending transaction")
			}
			if phase != "retired" {
				if err := os.Remove(filepath.Join(cleanup, "committed.json")); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "old partly removed" || phase == "journals removed" {
				if err := os.Remove(filepath.Join(cleanup, "old", "content")); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "journals removed" {
				if err := os.Remove(filepath.Join(cleanup, "transaction.json")); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := Recover(root); err != nil {
					t.Fatal("interrupted cleanup blocked recovery", err)
				}
				if content, err := os.ReadFile(filepath.Join(target, "content")); err != nil || string(content) != "new" {
					t.Fatal("committed version was replaced by a partial backup", string(content), err)
				}
			}
			if _, err := os.Stat(cleanup); !os.IsNotExist(err) {
				t.Fatal("cleanup directory was not removed", err)
			}
			next, err := Begin(root, "sample")
			if err != nil {
				t.Fatal("cleanup blocked a subsequent update", err)
			}
			next.Close()
		})
	}
}

func TestRetiredCleanupCoexistsWithNextUncommittedUpdate(t *testing.T) {
	root, tx := transactionFixture(t)
	target := filepath.Join(root, "sample")
	if err := os.Rename(target, filepath.Join(tx.dir, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tx.Stage, target); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(filepath.Join(tx.dir, "committed.json"), journal{1, "sample"}); err != nil {
		t.Fatal(err)
	}
	cleanup, err := tx.retire()
	if err != nil {
		t.Fatal(err)
	}
	next, err := Begin(root, "sample")
	if err != nil {
		t.Fatal("retired cleanup prevented the next update", err)
	}
	if err := os.WriteFile(filepath.Join(next.Stage, "content"), []byte("uncommitted"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, filepath.Join(next.dir, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next.Stage, target); err != nil {
		t.Fatal(err)
	}
	if err := Recover(root); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(filepath.Join(target, "content")); err != nil || string(content) != "new" {
		t.Fatal("recovery mixed two different update transactions", string(content), err)
	}
	for _, dir := range []string{cleanup, next.dir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("transaction cleanup left behind", dir, err)
		}
	}
}

func TestInterruptedRollbackCleanupKeepsRestoredInstallation(t *testing.T) {
	root, tx := transactionFixture(t)
	target := filepath.Join(root, "sample")
	if err := os.Rename(target, filepath.Join(tx.dir, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tx.Stage, target); err != nil {
		t.Fatal(err)
	}
	// Recovery has restored old, then the process stops halfway through cleanup.
	if err := os.Rename(target, filepath.Join(tx.dir, "failed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(tx.dir, "old"), target); err != nil {
		t.Fatal(err)
	}
	cleanup, err := tx.retire()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cleanup, "transaction.json")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Recover(root); err != nil {
			t.Fatal(err)
		}
		if content, err := os.ReadFile(filepath.Join(target, "content")); err != nil || string(content) != "old" {
			t.Fatal("cleanup replaced the restored installation", string(content), err)
		}
	}
}
