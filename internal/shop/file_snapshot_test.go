package shop

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Signals when the operation starts observing cancellation, so the held writer
// is released only after the waiting caller has had to contend for admission.
type shopWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *shopWaitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestFileShopCancellationWhileAnotherUpdateIsOpen(t *testing.T) {
	b, err := NewFileBackend("")
	if err != nil {
		t.Fatal(err)
	}
	entered, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	defer func() {
		close(release)
		if err := <-holderDone; err != nil {
			t.Error(err)
		}
	}()
	go func() {
		holderDone <- b.Update(t.Context(), func(*State) error { close(entered); <-release; return nil })
	}()
	<-entered
	for _, action := range []string{"read", "update"} {
		t.Run(action, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &shopWaitingContext{Context: parent, waiting: make(chan struct{})}
			done := make(chan error, 1)
			go func() {
				if action == "read" {
					_, err := b.Read(ctx)
					done <- err
					return
				}
				done <- b.Update(ctx, func(*State) error { return errors.New("called a cancelled mutation") })
			}()
			select {
			case <-ctx.waiting:
			case <-time.After(3 * time.Second):
				t.Fatal("caller did not observe cancellation while waiting")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("cancelled caller is still waiting for the writer")
			}
		})
	}
}

func TestFileShopNormalizedSnapshotPreservesDiskAndIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.json")
	backend, err := NewFileBackend(path)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Backend: backend}
	c := InitialState().Catalog
	p := item("book", "cdk", "direct")
	p.Codes = []string{"ONCE"}
	c.Products = []Product{p}
	saved, err := s.SaveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	saved.Products[0].Codes[0] = "caller change"
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	formatted := append(original, '\n')
	if err = os.WriteFile(path, formatted, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewFileBackend(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := reopened.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first.Catalog.Products[0].Codes[0] = "read change"
	if err = reopened.Update(t.Context(), func(st *State) error {
		if st.Catalog.Products[0].Codes[0] != "ONCE" {
			t.Fatal("retained caller alias")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(current, formatted) {
		t.Fatal("unchanged transaction rewrote the disk snapshot", err)
	}
	if err = os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.Read(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("external replacement: %v", err)
	}
}
