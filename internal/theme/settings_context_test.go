package theme

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"newpress.local/newpress/internal/settingswrite"
)

func TestThemeSettingsContextAtResourceGuard(t *testing.T) {
	for _, action := range []string{"save", "reset", "import", "noop"} {
		t.Run(action, func(t *testing.T) {
			m, manifest := themeOTAFixture(t)
			before := m.SettingsSnapshot()
			path := settingsFilePath(m.settingsDir, manifest.Slug)
			beforeBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var exported bytes.Buffer
			if err := m.ExportSettings(&exported); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			released := false
			m.SetSaveGuardContext(func(bound context.Context, _ map[string]any) (func(), map[string]string, error) {
				if bound != ctx {
					t.Error("request context lost")
				}
				cancel()
				return func() { released = true }, nil, nil
			})
			switch action {
			case "save", "noop":
				candidate := cloneSettings(before.Values)
				if action == "save" {
					candidate["headline"] = "After"
				}
				_, _, err = m.SaveSettingsRevisionContext(ctx, before.Revision, candidate)
			case "reset":
				_, err = m.ResetSettingsRevisionContext(ctx, before.Revision)
			case "import":
				_, _, err = m.ImportSettingsRevisionContext(ctx, &exported, before.Revision)
			}
			afterBytes, readErr := os.ReadFile(path)
			if !errors.Is(err, context.Canceled) || readErr != nil || !released || !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(before, m.SettingsSnapshot()) {
				t.Fatal("cancelled settings changed", err, readErr, released)
			}
		})
	}
}

func TestThemeSettingsFinalFileAuthority(t *testing.T) {
	for _, change := range []string{"denied", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			m, manifest := themeOTAFixture(t)
			before := m.SettingsSnapshot()
			candidate := cloneSettings(before.Values)
			candidate["headline"] = "After"
			path := settingsFilePath(m.settingsDir, manifest.Slug)
			beforeBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied, reached := errors.New("revoked at replacement"), false
			ctx := settingswrite.WithAccess(parent, func(context.Context) error {
				files, err := filepath.Glob(filepath.Join(m.settingsDir, ".settings-*.tmp"))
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
			_, _, err = m.SaveSettingsRevisionContext(ctx, before.Revision, candidate)
			afterBytes, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			files, _ := filepath.Glob(filepath.Join(m.settingsDir, ".settings-*.tmp"))
			if !reached || len(files) != 0 {
				t.Fatal("replacement boundary missing or temporary leaked")
			}
			if change == "allowed" {
				if err != nil || bytes.Equal(beforeBytes, afterBytes) || m.SettingsSnapshot().Values["headline"] != "After" {
					t.Fatal(err)
				}
				return
			}
			want := denied
			if change == "cancel" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || !bytes.Equal(beforeBytes, afterBytes) || !reflect.DeepEqual(before, m.SettingsSnapshot()) {
				t.Fatal("unauthorized replacement", err)
			}
		})
	}
}

func TestThemeSettingsCancelledOperationWait(t *testing.T) {
	m, _ := themeOTAFixture(t)
	before := m.SettingsSnapshot()
	candidate := cloneSettings(before.Values)
	candidate["headline"] = "After"
	m.opMu.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, done := make(chan struct{}), make(chan error, 1)
	ctx = settingswrite.WithAccess(ctx, func(context.Context) error { close(entered); return nil })
	go func() { _, _, err := m.SaveSettingsRevisionContext(ctx, before.Revision, candidate); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	case <-time.After(time.Second):
		m.opMu.Unlock()
		<-done
		t.Fatal("cancelled save waited for reload/save holder")
	}
	m.opMu.Unlock()
	if !reflect.DeepEqual(before, m.SettingsSnapshot()) {
		t.Fatal("cancelled lock waiter published")
	}
}

type settingsContextRepository struct {
	*memoryThemeSettingsRepository
	before, after func(context.Context)
}

func (r *settingsContextRepository) CompareAndSwap(ctx context.Context, slug string, expected int64, payload []byte) (bool, error) {
	if r.before != nil {
		r.before(ctx)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	updated, err := r.memoryThemeSettingsRepository.CompareAndSwap(ctx, slug, expected, payload)
	if r.after != nil {
		r.after(ctx)
	}
	return updated, err
}

func TestThemeSettingsRepositoryCancellation(t *testing.T) {
	for _, boundary := range []string{"before-commit", "after-commit"} {
		t.Run(boundary, func(t *testing.T) {
			m, store, manifest := persistentThemeFixture(t)
			r := &settingsContextRepository{memoryThemeSettingsRepository: store}
			m.settingsRepository = r
			before := m.SettingsSnapshot()
			candidate := cloneSettings(before.Values)
			candidate["headline"] = "After"
			beforeRecord := store.records[manifest.Slug]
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
			_, _, err := m.SaveSettingsRevisionContext(ctx, before.Revision, candidate)
			if !reached {
				t.Fatal("repository not reached")
			}
			if boundary == "before-commit" {
				if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(beforeRecord, store.records[manifest.Slug]) || !reflect.DeepEqual(before, m.SettingsSnapshot()) {
					t.Fatal("request cancellation lost", err)
				}
			} else if err != nil || reflect.DeepEqual(beforeRecord, store.records[manifest.Slug]) || m.SettingsSnapshot().Values["headline"] != "After" {
				t.Fatal("committed state not published", err)
			}
		})
	}
}
