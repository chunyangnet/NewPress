package theme

import (
	"path/filepath"
	"testing"
)

func TestRenewedStylePersistsWithoutChangingDefaults(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	manager := NewManager(filepath.Join("..", "..", "themes"), "chunnel", WithSettingsDir(directory))
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	if got := manager.SettingsSnapshot().Values["visual_style"]; got != "classic" {
		t.Fatalf("default = %v", got)
	}
	values := manager.SettingsSnapshot().Values
	values["visual_style"] = "renewed"
	if _, fields, err := manager.SaveSettings(values); err != nil || len(fields) != 0 {
		t.Fatalf("save: %v %v", fields, err)
	}
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	if got := manager.SettingsSnapshot().Values["visual_style"]; got != "renewed" {
		t.Fatalf("reloaded = %v", got)
	}
	values["visual_style"] = "unknown-renewed"
	if _, fields, err := manager.SaveSettings(values); err == nil && len(fields) == 0 {
		t.Fatal("invalid style accepted")
	}
}
