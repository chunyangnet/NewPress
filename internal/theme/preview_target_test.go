package theme

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestThemePreviewTargetLifecycle(t *testing.T) {
	for _, change := range []string{"unchanged", "save", "failed-load", "failed-activation", "inactive-install", "reload", "source", "activation", "roundtrip"} {
		t.Run(change, func(t *testing.T) {
			m, manifest := themeOTAFixture(t)
			before, target, err := m.CapturePreviewContext(t.Context())
			if err != nil || !reflect.DeepEqual(before, m.SettingsSnapshot()) {
				t.Fatal("capture differs from saved snapshot", err)
			}
			switch change {
			case "save":
				if _, fields, err := m.SaveSettings(map[string]any{"headline": "saved during preview"}); err != nil || len(fields) > 0 {
					t.Fatal(err, fields)
				}
				if before.Values["headline"] != "自定义外观" {
					t.Fatal("capture aliases saved values")
				}
			case "failed-load":
				if err := m.LoadExplicit("missing"); err == nil {
					t.Fatal("missing theme loaded")
				}
			case "failed-activation":
				if err := m.Activate(t.Context(), "missing", "", "", manifest.Slug, nil); err == nil {
					t.Fatal("missing theme activated")
				}
			case "inactive-install", "activation", "roundtrip":
				other := manifest
				other.Slug = "other-theme"
				_, archive := themeOTAArchive(t, other, otaSettings, `{{define "content"}}other{{end}}`)
				if _, err := m.InstallPackage(archive); err != nil {
					t.Fatal(err)
				}
				if change != "inactive-install" {
					if err := m.Activate(t.Context(), other.Slug, "", "", manifest.Slug, nil); err != nil {
						t.Fatal(err)
					}
				}
				if change == "roundtrip" {
					if err := m.Activate(t.Context(), manifest.Slug, "", "", other.Slug, nil); err != nil {
						t.Fatal(err)
					}
					if m.SettingsSnapshot().Revision != before.Revision {
						t.Fatal("ABA fixture did not restore same settings revision")
					}
				}
			case "reload":
				if err := m.LoadExplicit(manifest.Slug); err != nil {
					t.Fatal(err)
				}
			case "source":
				if err := m.LoadSource(filepath.Join(m.root, manifest.Slug)); err != nil {
					t.Fatal(err)
				}
			}
			wantChanged := change == "reload" || change == "source" || change == "activation" || change == "roundtrip"
			err = m.CheckPreviewContext(t.Context(), target)
			if wantChanged && !errors.Is(err, ErrPreviewChanged) || !wantChanged && err != nil {
				t.Fatal("wrong preview validity", change, err)
			}
			before.Values["headline"] = "local edit"
			if m.SettingsSnapshot().Values["headline"] == "local edit" {
				t.Fatal("captured values alias manager")
			}
			_, fresh, err := m.CapturePreviewContext(t.Context())
			if err != nil || m.CheckPreviewContext(t.Context(), fresh) != nil {
				t.Fatal("fresh preview unavailable", err)
			}
		})
	}
}

func TestThemePreviewTargetBindsManager(t *testing.T) {
	first, _ := themeOTAFixture(t)
	second, _ := themeOTAFixture(t)
	_, target, err := first.CapturePreviewContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []PreviewTarget{target, {}} {
		if !errors.Is(second.CheckPreviewContext(t.Context(), invalid), ErrPreviewChanged) {
			t.Fatal("foreign or zero target accepted")
		}
	}
}

func TestThemePreviewTargetInvalidatesOnOTA(t *testing.T) {
	for _, kind := range []string{"active", "parent"} {
		t.Run(kind, func(t *testing.T) {
			m, manifest := themeOTAFixture(t)
			if kind == "parent" {
				child := childFixture(t, m, manifest)
				if err := m.LoadExplicit(child.Slug); err != nil {
					t.Fatal(err)
				}
			}
			before, token, err := m.CapturePreviewContext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			update, err := m.CaptureUpdate(manifest.Slug, "", "")
			if err != nil {
				t.Fatal(err)
			}
			manifest.Version = "1.1.0"
			release, archive := themeOTAArchive(t, manifest, otaSettings, `{{define "content"}}updated{{end}}`)
			if err := m.UpdatePackage(t.Context(), archive, release, update, nil); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(m.CheckPreviewContext(t.Context(), token), ErrPreviewChanged) {
				t.Fatal("OTA did not invalidate preview")
			}
			_, updatedToken, err := m.CapturePreviewContext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			state, err := m.VersionState(manifest.Slug)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Rollback(t.Context(), manifest.Slug, manifest.Version, state.Revision, "1.0.0", nil); err != nil {
				t.Fatal(err)
			}
			for _, stale := range []PreviewTarget{token, updatedToken} {
				if !errors.Is(m.CheckPreviewContext(t.Context(), stale), ErrPreviewChanged) {
					t.Fatal("rollback revived obsolete preview")
				}
			}
			if m.SettingsSnapshot().Theme != before.Theme {
				t.Fatal("update switched active theme")
			}
		})
	}
}

func TestThemePreviewTargetLockWaitCancels(t *testing.T) {
	for _, operation := range []string{"capture", "check"} {
		t.Run(operation, func(t *testing.T) {
			m, _ := themeOTAFixture(t)
			_, target, err := m.CapturePreviewContext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if operation == "capture" {
					_, _, err := m.CapturePreviewContext(ctx)
					done <- err
				} else {
					done <- m.CheckPreviewContext(ctx, target)
				}
			}()
			select {
			case <-done:
				t.Fatal("reader passed held writer lock")
			case <-time.After(25 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled preview waited for writer")
			}
		})
	}
}

func BenchmarkThemePreviewGeneration(b *testing.B) {
	m := NewManager(filepath.Join("..", "..", "themes"), "chunnel", WithSettingsDir(b.TempDir()))
	if err := m.LoadExplicit("chunnel"); err != nil {
		b.Fatal(err)
	}
	_, target, err := m.CapturePreviewContext(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	for _, operation := range []string{"snapshot", "capture", "check"} {
		b.Run(operation, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				switch operation {
				case "snapshot":
					_, err = m.SettingsSnapshotContext(b.Context())
				case "capture":
					_, _, err = m.CapturePreviewContext(b.Context())
				case "check":
					err = m.CheckPreviewContext(b.Context(), target)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
