package httpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/commerce"
	"newpress.local/newpress/internal/theme"
)

// Exercise real writes only in a disposable local server and in-memory user/asset stores.
func TestRedemptionBrowser(t *testing.T) {
	if os.Getenv("NEWPRESS_REDEMPTION_BROWSER") == "" {
		t.Skip("opt in to a real Chromium redemption flow")
	}
	root := filepath.Join("..", "..", "themes")
	for _, skin := range []struct{ label, slug, style string }{
		{"chunnel-classic", "chunnel", "classic"}, {"chunnel-liquid-glass", "chunnel", "liquid-glass"},
		{"docshub", "docshub", ""}, {"nexora", "nexora", ""}, {"core-fallback", "starter", ""},
	} {
		t.Run(skin.label, func(t *testing.T) { runRedemptionBrowser(t, root, skin.label, skin.slug, skin.style) })
	}
	if sources := os.Getenv("NEWPRESS_REDEMPTION_THEME_SOURCES"); sources != "" {
		for _, slug := range []string{"docshub", "baumeet"} {
			t.Run("source-"+slug, func(t *testing.T) { runRedemptionBrowser(t, sources, "source-"+slug, slug, "") })
		}
	}
}

func runRedemptionBrowser(t *testing.T, root, label, slug, style string) {
	s, handler, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
	s.themes = theme.NewManager(root, slug, theme.WithSettingsDir(t.TempDir()))
	// The developer's saved active theme must never override the requested fixture.
	if err := s.themes.LoadExplicit(slug); err != nil {
		t.Fatal(err)
	}
	if style == "liquid-glass" {
		values := s.themes.SettingsSnapshot().Values
		values["visual_style"] = style
		if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) > 0 {
			t.Fatal(fields, err)
		}
	}
	_, _, coin := commerceHTTPStore(t, s)
	_, readerCookie, reader := createAndLoginTestUser(t, manager, owner, "voucher-browser", "voucher-browser@example.test", "礼遇读者", "subscriber")
	// A previous unavailable ledger leaves a reservation. The browser receives
	// only the reader's history, never this code, and must settle it from there.
	codes, err := s.commerce.IssueCodes(t.Context(), owner.UserID, commerce.IssueCodesInput{Title: "待确认读者礼", Kind: "currency", Key: "main", Amount: "0.25", Count: 1, Limit: 1, RequestID: commerce.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	catalog := s.commerce.Currencies
	s.commerce.Currencies = nil
	_, _, err = s.commerce.RedeemCode(t.Context(), reader.UserID, codes[0])
	s.commerce.Currencies = catalog
	if !errors.Is(err, commerce.ErrUnavailable) {
		t.Fatal("expected pending claim", err)
	}
	host := httptest.NewServer(handler)
	defer host.Close()
	s.config.PublicURL = host.URL
	config, err := json.Marshal(map[string]string{
		"url": host.URL, "skin": label, "theme": slug, "style": style,
		"cookie": ownerCookie.Name, "owner": ownerCookie.Value, "reader": readerCookie.Value,
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join("scripts", "verify_redemption_browser.mjs"))
	cmd.Dir = filepath.Join("..", "..")
	cmd.Stdin = bytes.NewReader(config)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser flow: %v\n%s", err, output)
	}
	bal, err := coin.Balance(t.Context(), reader.UserID)
	if err != nil || bal != 150 {
		t.Fatal(bal, err)
	}
}
