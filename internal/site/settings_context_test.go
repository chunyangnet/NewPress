package site

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/settingswrite"
)

func TestSiteSettingsContextAtResourceGuard(t *testing.T) {
	for _, action := range []string{"save", "reset", "import", "noop"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "site.json")
			m, err := NewManager(path, DefaultSettings("Before", "Before"))
			if err != nil {
				t.Fatal(err)
			}
			before := m.Snapshot()
			beforeBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var exported bytes.Buffer
			if err := m.Export(&exported); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			released := false
			m.SetSaveGuardContext(func(bound context.Context, _ Settings) (func(), map[string]string, error) {
				if bound != ctx {
					t.Error("request context lost")
				}
				cancel()
				return func() { released = true }, nil, nil
			})
			switch action {
			case "save", "noop":
				candidate := before.Settings
				if action == "save" {
					candidate.Identity.Title = "After"
				}
				_, _, err = m.SaveContext(ctx, before.Revision, candidate)
			case "reset":
				_, err = m.ResetContext(ctx, before.Revision)
			case "import":
				_, _, err = m.ImportContext(ctx, &exported, before.Revision)
			}
			afterBytes, readErr := os.ReadFile(path)
			if !errors.Is(err, context.Canceled) || readErr != nil || !released || !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(before, m.Snapshot()) {
				t.Fatal("cancelled settings changed", err, readErr, released)
			}
		})
	}
}

func TestSiteSettingsFinalFileAuthority(t *testing.T) {
	for _, change := range []string{"denied", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "site.json")
			m, err := NewManager(path, DefaultSettings("Before", "Before"))
			if err != nil {
				t.Fatal(err)
			}
			before := m.Snapshot()
			candidate := before.Settings
			candidate.Identity.Title = "After"
			beforeBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied, reached := errors.New("revoked at replacement"), false
			ctx := settingswrite.WithAccess(parent, func(context.Context) error {
				files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".site-settings-*.tmp"))
				if err != nil {
					t.Fatal(err)
				}
				if len(files) > 0 {
					reached = true
					if change == "denied" {
						return denied
					}
					if change == "cancel" {
						cancel()
					}
				}
				return nil
			})
			_, _, err = m.SaveContext(ctx, before.Revision, candidate)
			afterBytes, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".site-settings-*.tmp"))
			if !reached || len(files) != 0 {
				t.Fatal("replacement boundary missing or temporary leaked")
			}
			if change == "allowed" {
				if err != nil || bytes.Equal(beforeBytes, afterBytes) || m.Snapshot().Settings.Identity.Title != "After" {
					t.Fatal(err)
				}
				return
			}
			want := denied
			if change == "cancel" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(before, m.Snapshot()) {
				t.Fatal("unauthorized replacement", err)
			}
		})
	}
}

func TestSiteSettingsCancelledLockWait(t *testing.T) {
	m, err := NewManager("", DefaultSettings("Before", "Before"))
	if err != nil {
		t.Fatal(err)
	}
	before := m.Snapshot()
	candidate := before.Settings
	candidate.Identity.Title = "After"
	m.mu.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, done := make(chan struct{}), make(chan error, 1)
	var once sync.Once
	ctx = settingswrite.WithAccess(ctx, func(context.Context) error { once.Do(func() { close(entered) }); return nil })
	go func() { _, _, err := m.SaveContext(ctx, before.Revision, candidate); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	case <-time.After(time.Second):
		m.mu.Unlock()
		<-done
		t.Fatal("cancelled save waited for holder")
	}
	m.mu.Unlock()
	if !reflect.DeepEqual(before, m.Snapshot()) {
		t.Fatal("cancelled lock waiter published")
	}
}

type settingsContextRepository struct {
	*memoryDocumentRepository
	before, after func(context.Context)
}

func (r *settingsContextRepository) CompareAndSwap(ctx context.Context, expected, revision string, payload []byte) (bool, error) {
	if r.before != nil {
		r.before(ctx)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	updated, err := r.memoryDocumentRepository.CompareAndSwap(ctx, expected, revision, payload)
	if r.after != nil {
		r.after(ctx)
	}
	return updated, err
}

func TestSiteSettingsRepositoryCancellation(t *testing.T) {
	for _, boundary := range []string{"before-commit", "after-commit"} {
		t.Run(boundary, func(t *testing.T) {
			r := &settingsContextRepository{memoryDocumentRepository: &memoryDocumentRepository{}}
			m, err := NewManagerWithRepository(t.Context(), r, "", DefaultSettings("Before", "Before"))
			if err != nil {
				t.Fatal(err)
			}
			before := m.Snapshot()
			candidate := before.Settings
			candidate.Identity.Title = "After"
			beforeBytes := bytes.Clone(r.payload)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			parentDeadline, _ := ctx.Deadline()
			reached := false
			stop := func(bound context.Context) {
				reached = true
				deadline, ok := bound.Deadline()
				if !ok || deadline.After(parentDeadline) {
					t.Error("persistence budget lost")
				}
				cancel()
			}
			if boundary == "before-commit" {
				r.before = stop
			} else {
				r.after = stop
			}
			_, _, err = m.SaveContext(ctx, before.Revision, candidate)
			if !reached {
				t.Fatal("repository not reached")
			}
			if boundary == "before-commit" {
				if !errors.Is(err, context.Canceled) || !bytes.Equal(beforeBytes, r.payload) || !reflect.DeepEqual(before, m.Snapshot()) {
					t.Fatal("request cancellation lost", err)
				}
			} else if err != nil || bytes.Equal(beforeBytes, r.payload) || m.Snapshot().Settings.Identity.Title != "After" {
				t.Fatal("committed state not published", err)
			}
		})
	}
}
