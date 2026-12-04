package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWAFLegacyInstallationRemainsAuthorized(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := m.InstallBundled(WAF); err != nil {
		t.Fatal(err)
	}
	legacy := wafLegacyManifest()
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(m.root, WAF, "plugin.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.SetEnabled(WAF, true); err != nil {
		t.Fatal(err)
	}
	if err = m.WithData(WAF, true, 0, func(string, uint64) error { return nil }); err != nil {
		t.Fatal("previous version lost protection after host upgrade", err)
	}
	if len(m.SettingsPages()) != 1 {
		t.Fatal("legacy menu disappeared")
	}
	legacy.Capabilities = append(legacy.Capabilities, "http.outbound")
	if isBuiltin(legacy) {
		t.Fatal("legacy compatibility authorized unreviewed capabilities")
	}
}

func TestWAFDistributionAndMenuLifecycle(t *testing.T) {
	if !isBuiltin(wafAtlasManifest()) {
		t.Fatal("1.1 descriptor no longer recognized")
	}
	tampered := wafAtlasManifest()
	tampered.OutboundHosts = []string{"unreviewed.test"}
	if isBuiltin(tampered) {
		t.Fatal("modified 1.1 descriptor authorized")
	}
	manifest, err := readManifest(filepath.Join("..", "..", "examples", "plugins", WAF, "plugin.json"))
	if err != nil || !reflect.DeepEqual(manifest, WAFManifest()) {
		t.Fatal("distribution differs", err)
	}
	m := NewManager(t.TempDir())
	if err = m.InstallBundled(WAF); err != nil {
		t.Fatal(err)
	}
	if len(m.SettingsPages()) != 0 {
		t.Fatal("disabled WAF should have no navigation")
	}
	if err = m.SetEnabled(WAF, true); err != nil {
		t.Fatal(err)
	}
	pages := m.SettingsPages()
	if len(pages) != 1 || pages[0].URL != "/admin/waf/" || pages[0].Adapter != WAF {
		t.Fatal(pages)
	}
	if err = m.SetEnabled(WAF, false); err != nil {
		t.Fatal(err)
	}
	if len(m.SettingsPages()) != 0 {
		t.Fatal("disabled WAF menu persists")
	}
}
