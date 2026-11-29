package httpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/extension"
	"newpress.local/newpress/internal/extensionupdate"
	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/theme"
	"newpress.local/newpress/internal/update"
)

func TestUpdateCenterExtensionSummaryUsesCompatibleStableVersionsAndCapabilities(t *testing.T) {
	s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
	core, err := update.New(t.TempDir(), "0.1.0", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	s.SetUpdates(core)
	next := s.themes.Active()
	next.Version, next.NewPress = "99.0.0", "*"
	tooNew := next
	tooNew.Version, tooNew.NewPress = "100.0.0", ">=999.0.0"
	preview := next
	preview.Version = "101.0.0-rc.1"
	release := func(manifest theme.Manifest, channel string) theme.Release {
		return theme.Release{Manifest: manifest, SHA256: strings.Repeat("a", 64), Size: 100,
			Release: &extension.Metadata{Channel: channel, PublishedAt: time.Now().UTC(), DataCompatible: true}}
	}
	market := &httpExtensionMarket{view: plugin.MarketView{Configured: true, Checked: time.Now().UTC(), Expires: time.Now().Add(time.Hour), Themes: []theme.Release{release(tooNew, "stable"), release(next, "stable"), release(preview, "preview")}}}
	service, err := extensionupdate.New(filepath.Join(t.TempDir(), "job.json"), market, s.plugins, s.themes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	s.SetExtensionUpdates(service)
	response := serveCookieRequest(handler, "GET", "https://example.test/api/v1/admin/updates", cookie, nil)
	var value updateCenterSnapshot
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &value) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	if len(value.Extensions) != 2 {
		t.Fatal("missing independent catalogs", value.Extensions)
	}
	summary := value.Extensions[1]
	if summary.Kind != "theme" || summary.Updates != 1 || len(summary.Items) != 1 || summary.Items[0].Target != "99.0.0" {
		t.Fatal("preview/incompatible latest release changed the online candidate", summary)
	}
	if summary.Installed < 1 || summary.Checked.IsZero() || !summary.Configured {
		t.Fatal(summary)
	}
	page := serveCookieRequest(handler, "GET", "https://example.test/admin/updates/", cookie, nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "插件与主题") || !strings.Contains(page.Body.String(), "99.0.0") || !strings.Contains(page.Body.String(), "核心、插件与主题共用检查间隔") {
		t.Fatal("initial HTML missing unified updates", page.Code)
	}
	for _, tc := range []struct {
		capabilities []string
		kind         string
	}{
		{[]string{auth.CapabilitySystemUpdate}, ""},
		{[]string{auth.CapabilitySystemUpdate, auth.CapabilityPluginsManage}, "plugin"},
		{[]string{auth.CapabilitySystemUpdate, auth.CapabilityAppearanceManage}, "theme"},
	} {
		got := s.updateExtensionSummaries(auth.Principal{Capabilities: tc.capabilities}, false)
		if tc.kind == "" && len(got) != 0 || tc.kind != "" && (len(got) != 1 || got[0].Kind != tc.kind) {
			t.Fatal("extension capability leak", got)
		}
	}
	market.view.Error = "官方目录暂时不可用"
	if got := s.updateExtensionSummaries(owner, false); got[1].Error != market.view.Error {
		t.Fatal("source failure hidden", got)
	}
	market.view.Error = ""
	market.view.Expires = time.Now().Add(-time.Second)
	if got := s.updateExtensionSummaries(owner, false); got[1].Updates != 0 || !strings.Contains(got[1].Error, "过期") {
		t.Fatal("expired catalog advertised an installable update", got)
	}
}

func TestScheduledExtensionChecksHonorCoreProtectionAndReserveCoreInstallation(t *testing.T) {
	t.Setenv("NEWPRESS_UPDATE_CHECK_INTERVAL", "1h")
	s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
	root := t.TempDir()
	core, err := update.New(root, "0.1.0", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	s.SetUpdates(core)
	started := make(chan struct{})
	market := &httpExtensionMarket{view: plugin.MarketView{Configured: true}, check: func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }}
	service, err := extensionupdate.New(filepath.Join(t.TempDir(), "job.json"), market, s.plugins, s.themes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	s.SetExtensionUpdates(service)
	for _, state := range []update.State{{Phase: "downloading"}, {Phase: "completed", ProtectedUntil: time.Now().Add(time.Hour)}} {
		if err := extension.WriteJSON(filepath.Join(root, "state.json"), state); err != nil {
			t.Fatal(err)
		}
		s.CheckExtensionUpdates(t.Context(), time.Hour)
		if service.Busy() {
			t.Fatal("discovery overlapped core installation or recovery protection")
		}
	}
	if err := extension.WriteJSON(filepath.Join(root, "state.json"), update.State{Phase: "idle"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEWPRESS_UPDATE_CHECK_INTERVAL", "0")
	s.CheckExtensionUpdates(t.Context(), time.Hour)
	if service.Busy() {
		t.Fatal("policy disabled after scheduling still started discovery")
	}
	t.Setenv("NEWPRESS_UPDATE_CHECK_INTERVAL", "1h")
	if err := extension.WriteJSON(filepath.Join(root, "source.json"), map[string]bool{"broken": true}); err != nil {
		t.Fatal(err)
	}
	s.CheckExtensionUpdates(t.Context(), time.Hour)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("discovery did not start")
	}
	body := `{"version":"0.2.0","backup_confirmed":true,"revision":"` + strings.Repeat("a", 64) + `"}`
	r := serveAdminCommentAPI(handler, cookie, owner.CSRFToken, "POST", "https://example.test/api/v1/admin/updates/start", body, "", "https://example.test")
	if r.Code != 409 {
		t.Fatal("core install did not respect reserved discovery slot", r.Code, r.Body.String())
	}
	service.Close()
}
