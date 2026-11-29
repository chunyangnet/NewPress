package update

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/config"
)

func TestReplacedLauncherAdoptsSeedAndRetainsActiveThemes(t *testing.T) {
	t.Setenv("NEWPRESS_TEST_UPDATE_CHILD", "1")
	t.Setenv("NEWPRESS_UPDATE_OBSERVE_FOR", "2s")
	root := t.TempDir()
	t.Setenv("NEWPRESS_UPDATE_DIR", root)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	t.Setenv("NEWPRESS_ADDR", address)
	cfg := config.Config{Address: address, DataDir: t.TempDir(), ThemesDir: t.TempDir(), PluginsDir: t.TempDir()}
	m, err := New(root, "0.1.0-dev", cfg.ThemesDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	legacy := copyTestRelease(t, root, "0.1.0-dev", false)
	if err := writeJSON(filepath.Join(filepath.Dir(executable(root, legacy, "")), "fixture-generation.json"), "2"); err != nil {
		t.Fatal(err)
	}
	themes := releaseThemes(root, legacy, cfg.ThemesDir)
	if err := os.MkdirAll(filepath.Join(themes, "custom"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(themes, "custom", "local.css"), []byte("user theme"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, "active.json"), legacy); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("refresh did not stop")
		}
	})
	completed := waitPhase(t, m, "completed")
	var active Release
	if err := readJSON(filepath.Join(root, "active.json"), &active); err != nil || active.ID == legacy.ID || active.Version != legacy.Version {
		t.Fatalf("not refreshed: %+v %v", active, err)
	}
	if body, err := os.ReadFile(filepath.Join(releaseThemes(root, active, ""), "custom", "local.css")); err != nil || string(body) != "user theme" {
		t.Fatal("active theme lost", err)
	}
	if _, err := os.Stat(filepath.Join(root, "backup-"+completed.ID+".zip")); err != nil {
		t.Fatal("refresh backup missing", err)
	}
	var previous Release
	if err := readJSON(filepath.Join(root, "previous.json"), &previous); err != nil || previous != legacy {
		t.Fatal("legacy rollback lost", err)
	}
}
