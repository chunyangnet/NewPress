package httpserver

import (
	"bytes"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newpress.local/newpress/internal/coreui"
	"newpress.local/newpress/internal/theme"
)

func TestFeedbackAssetsSupportInstalledThemesAndCDN(t *testing.T) {
	input := []byte(`<html><HEAD data-theme="custom"><script src="/custom.js" defer></script></HEAD><body><form></form></body></html>`)
	output := withFeedbackAssets(input, "https://cdn.example.test")
	for _, file := range []string{"js/newpress-feedback-loader.js"} {
		asset := []byte("https://cdn.example.test" + coreui.AssetURL(file))
		if bytes.Count(output, asset) != 1 {
			t.Fatalf("missing or duplicate feedback asset %s", file)
		}
	}
	if bytes.Index(output, []byte("newpress-feedback-loader.js")) > bytes.Index(output, []byte("custom.js")) {
		t.Fatal("shared feedback must initialize before the theme controllers")
	}
	if !bytes.Equal(withFeedbackAssets(output), output) {
		t.Fatal("feedback injection is not idempotent")
	}
	fragment := []byte(`<p>no document head</p>`)
	if !bytes.Equal(withFeedbackAssets(fragment), fragment) {
		t.Fatal("a fragment must not receive page assets")
	}
}

func TestFeedbackAssetsReachAdminAndEveryBundledTheme(t *testing.T) {
	script := regexp.MustCompile(`<script[^>]+src="([^"]*newpress-feedback-loader\.js[^"]*)"`)
	for _, slug := range []string{"chunnel", "starter", "nexora", "docshub"} {
		t.Run(slug, func(t *testing.T) {
			s, _, _, _, cookie, _ := newPersistentAdminTestServer(t)
			s.themes = theme.NewManager(filepath.Join("..", "..", "themes"), slug, theme.WithSettingsDir(t.TempDir()))
			if err := s.themes.LoadExplicit(slug); err != nil {
				t.Fatal(err)
			}
			handler := s.routes()
			for _, path := range []string{"/", "/account/", "/account/access/", "/admin/settings/"} {
				response := serveCookieRequest(handler, http.MethodGet, "https://example.test"+path, cookie, nil)
				if response.Code != http.StatusOK {
					t.Fatalf("%s returned %d", path, response.Code)
				}
				body := response.Body.String()
				if slug == "chunnel" && path == "/" {
					if !strings.Contains(body, `data-newpress-feedback="`+coreui.AssetURL("js/newpress-feedback-loader.js")+`"`) || script.MatchString(body) {
						t.Fatal("homepage must receive the core bridge location without a duplicate script")
					}
					continue
				}
				if strings.Contains(body, "newpress-feedback.css") || len(script.FindAllString(body, -1)) != 1 {
					t.Fatalf("%s must load feedback exactly once", path)
				}
			}
			login := serveCookieRequest(handler, http.MethodGet, "https://example.test/admin/login/", nil, nil)
			if login.Code != http.StatusOK || !script.MatchString(login.Body.String()) {
				t.Fatal("login must also receive shared feedback")
			}
			for _, file := range []string{"css/newpress-feedback.css", "js/newpress-feedback.js", "js/newpress-feedback-loader.js"} {
				response := serveCookieRequest(handler, http.MethodGet, "https://example.test"+coreui.AssetURL(file), nil, nil)
				if response.Code != http.StatusOK || response.Body.Len() == 0 {
					t.Fatalf("feedback asset %s is unavailable: %d", file, response.Code)
				}
			}
		})
	}
}

func TestFeedbackBundledBridgeReceivesVersionedCDNLocation(t *testing.T) {
	input := []byte(`<html><head><script src="https://theme.example.test/home.js?v=1" data-home-entry data-newpress-feedback=""></script></head></html>`)
	output := withFeedbackAssets(input, "https://core.example.test")
	want := `data-newpress-feedback="https://core.example.test` + coreui.AssetURL("js/newpress-feedback-loader.js") + `"`
	if !bytes.Contains(output, []byte(want)) || bytes.Count(output, []byte("<script")) != 1 {
		t.Fatalf("bundled bridge configuration: %s", output)
	}
	if !bytes.Equal(withFeedbackAssets(output), output) {
		t.Fatal("bundled bridge configuration must be idempotent")
	}
	for _, markup := range []string{`<html><head></head><p data-newpress-feedback=""></p></html>`, `<html><head><script data-newpress-feedback=""></script></head></html>`} {
		if !feedbackScript.Match(withFeedbackAssets([]byte(markup))) {
			t.Fatal("only an external bundle may replace the feedback bridge")
		}
	}
}
