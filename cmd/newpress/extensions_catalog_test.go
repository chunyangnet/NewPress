package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"newpress.local/newpress/internal/extensionupdate"
	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/theme"
)

type commandProbeMarket struct {
	extensionupdate.Market
	checks atomic.Int32
}

func (m *commandProbeMarket) View() plugin.MarketView { return plugin.MarketView{} }
func (m *commandProbeMarket) Refresh(context.Context) error {
	m.checks.Add(1)
	return errors.New("offline test catalog")
}
func TestExtensionCommandRefreshesTheSelectedCatalog(t *testing.T) {
	plugins, themes := new(commandProbeMarket), new(commandProbeMarket)
	service, err := extensionupdate.New(filepath.Join(t.TempDir(), "state.json"), plugins, plugin.NewManager(t.TempDir()), theme.NewManager(t.TempDir(), "sample"), extensionupdate.WithThemeMarket(themes))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, tc := range []struct {
		kind, action            string
		wantPlugins, wantThemes int32
	}{
		{"theme", "install", 0, 1}, {"theme", "update", 0, 2}, {"plugin", "install", 1, 2}, {"theme", "rollback", 1, 2},
	} {
		if err := executeExtension(t.Context(), service, tc.kind, tc.action, "sample", "stable", ""); err == nil {
			t.Fatalf("%s %s unexpectedly succeeded", tc.kind, tc.action)
		}
		if plugins.checks.Load() != tc.wantPlugins || themes.checks.Load() != tc.wantThemes {
			t.Fatalf("%s %s: plugins=%d themes=%d", tc.kind, tc.action, plugins.checks.Load(), themes.checks.Load())
		}
	}
}
