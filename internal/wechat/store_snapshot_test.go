package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileStoreCancellationWhileWaiting(t *testing.T) {
	store, err := NewFileStore("")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"config", "view", "update"} {
		t.Run(op, func(t *testing.T) {
			store.mu.Lock()
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch op {
				case "config":
					_, err = store.ViewConfig(ctx)
				case "view":
					_, err = store.View(ctx)
				case "update":
					err = store.Update(ctx, func(*State) error { return errors.New("unexpected mutation") })
				}
				done <- err
			}()
			<-ctx.Done()
			select {
			case e := <-done:
				store.mu.Unlock()
				if !errors.Is(e, context.DeadlineExceeded) {
					t.Fatalf("%s returned %v", op, e)
				}
			case <-time.After(time.Second):
				store.mu.Unlock()
				<-done
				t.Fatalf("%s required the lock holder to release after its deadline", op)
			}
		})
	}
}

func TestFileStoreCanceledUpdateDoesNotPublish(t *testing.T) {
	for _, target := range []string{"file", "memory"} {
		t.Run(target, func(t *testing.T) {
			var name string
			if target == "file" {
				name = filepath.Join(t.TempDir(), "wechat.json")
			}
			store, err := NewFileStore(name)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err = store.Update(ctx, func(s *State) error { s.Config.Version++; cancel(); return nil })
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled update: %v", err)
			}
			after, err := store.ViewConfig(t.Context())
			if err != nil || after.Version != 1 {
				t.Errorf("published version=%d, err=%v", after.Version, err)
			}
			if target == "file" {
				if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("canceled update wrote a primary file: %v", err)
				}
			}
		})
	}
}

func TestFileStoreBoundedSnapshot(t *testing.T) {
	payload, err := json.Marshal(NewState())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("growing file", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "account.json")
		if err := os.WriteFile(name, payload, 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(name, os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		before, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(bytes.Repeat([]byte(" "), 4096), before.Size()); err != nil {
			t.Fatal(err)
		}
		if _, err := readStateSnapshot(f, before); err == nil {
			t.Fatal("accepted a file that grew since opening")
		}
		consumed, err := f.Seek(0, io.SeekCurrent)
		if err != nil || consumed > before.Size()+1 {
			t.Fatalf("read %d bytes from original %d-byte file: %v", consumed, before.Size(), err)
		}
	})
	t.Run("capacity boundary", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "account.json")
		body := bytes.Repeat([]byte(" "), maxStateBytes)
		copy(body, payload)
		if err := os.WriteFile(name, body, 0600); err != nil {
			t.Fatal(err)
		}
		store, err := NewFileStore(name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := store.ViewConfig(t.Context())
		if err != nil || cfg.Version != 1 {
			t.Fatalf("boundary snapshot version %d: %v", cfg.Version, err)
		}
		if err := os.Truncate(name, maxStateBytes+1); err != nil {
			t.Fatal(err)
		}
		if _, err := NewFileStore(name); err == nil {
			t.Fatal("accepted an oversized state file")
		}
	})
}
