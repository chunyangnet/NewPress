package plugin

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/extension"
)

// The lifecycle lock stays held until the operation returns. For staged
// operations wait for the signed receipt to land before cancelling the waiter.
func cancelLifecycleWait(t *testing.T, m *Manager, prepared string, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	m.mu.Lock()
	locked := true
	defer func() {
		if locked {
			m.mu.Unlock()
		}
	}()
	go func() { done <- run(ctx) }()
	if prepared != "" {
		end := time.Now().Add(5 * time.Second)
		for {
			found, err := filepath.Glob(prepared)
			if err != nil {
				t.Fatal(err)
			}
			if len(found) == 1 {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("operation stopped before preparation: %v", err)
			case <-time.After(5 * time.Millisecond):
			}
			if time.Now().After(end) {
				t.Fatal("preparation did not write its receipt")
			}
		}
	}
	select {
	case err := <-done:
		t.Fatalf("operation escaped the held lifecycle lock: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled lifecycle operation returned %v", err)
		}
	case <-time.After(time.Second):
		m.mu.Unlock()
		locked = false
		<-done
		t.Fatal("cancelled operation waited for the lifecycle owner")
	}
}

func TestMarketOperationsCancelLifecycleWait(t *testing.T) {
	market, catalog, key, archive := mirrorFixture(t)
	signed := signCatalog(t, catalog, key)
	market.client = &http.Client{Transport: marketTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			return catalogResponse(archive), nil
		}
		return catalogResponse(signed), nil
	})}
	if err := market.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	release := catalog.Plugins[0]
	slug := release.Manifest.Slug
	m := market.manager
	t.Run("install-switch", func(t *testing.T) {
		prepared := filepath.Join(m.root, ".install-official-*", slug, ".official.json")
		var switching bool
		cancelLifecycleWait(t, m, prepared, func(ctx context.Context) error {
			return market.InstallWithProgress(ctx, slug, release.SHA256, func(phase string, _, _ int64) {
				if phase == "switching" {
					switching = true
				}
			})
		})
		if switching {
			t.Fatal("cancelled install announced a switch")
		}
		if _, err := os.Stat(filepath.Join(m.root, slug)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled install left a live directory", err)
		}
	})
	t.Run("update-capture", func(t *testing.T) {
		cancelLifecycleWait(t, m, "", func(ctx context.Context) error {
			return market.Update(ctx, slug, release.SHA256, "1.0.0", "prior", nil)
		})
	})
}

func TestPluginUpdateAndRollbackCancelLifecycleWait(t *testing.T) {
	m, manifest, code := businessFixture(t)
	slug := manifest.Slug
	target := captureForTest(t, m, slug)
	release, archive := upgradeRelease(t, manifest, code, "1.1.0")
	t.Run("update-switch", func(t *testing.T) {
		prepared := filepath.Join(m.root, ".ota-"+slug, "new", ".official.json")
		cancelLifecycleWait(t, m, prepared, func(ctx context.Context) error { return m.updatePackage(ctx, archive, release, target, nil) })
	})
	if state, err := m.VersionState(slug); err != nil || state.Revision != target.state.Revision {
		t.Fatal("cancelled update changed history", err)
	}
	if err := m.updatePackage(t.Context(), archive, release, target, nil); err != nil {
		t.Fatal(err)
	}
	state, err := m.VersionState(slug)
	if err != nil {
		t.Fatal(err)
	}
	rollback := func(ctx context.Context, progress extension.Progress) error {
		return m.Rollback(ctx, slug, release.Manifest.Version, state.Revision, manifest.Version, progress)
	}
	t.Run("rollback-capture", func(t *testing.T) {
		cancelLifecycleWait(t, m, "", func(ctx context.Context) error { return rollback(ctx, nil) })
	})
	t.Run("rollback-snapshot", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- rollback(ctx, func(phase string, _, _ int64) {
				if phase == "validating" {
					m.mu.Lock()
					close(entered)
				}
			})
		}()
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("rollback stopped before validating: %v", err)
		}
		cancel()
		select {
		case err := <-done:
			m.mu.Unlock()
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			m.mu.Unlock()
			<-done
			t.Fatal("cancelled rollback waited for the snapshot lock")
		}
	})
	if after, err := m.VersionState(slug); err != nil || after.Revision != state.Revision {
		t.Fatal("cancelled rollback changed history", err)
	}
	if pending, err := filepath.Glob(filepath.Join(m.root, ".ota-*")); err != nil || len(pending) != 0 {
		t.Fatal("cancelled work retained its transaction", pending, err)
	}
}
