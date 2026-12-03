package httpserver

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
)

// Count the full first document, including consent and the feedback bridge.
// Baseline ceilings prevent regressions; they are not the stricter DESIGN.md
// targets. Include every automatic dependency for anonymous, returning-local
// and authenticated readers; moving bytes out of script tags is not a saving.
func TestHomepageAggregateResourceBudget(t *testing.T) {
	server, handler, _, repository, _, owner := newPersistentAdminTestServer(t)
	// Include an actual article so local-preference costs represent a populated
	// homepage. An empty classic feed has no favorite buttons either.
	if _, err := repository.Create(t.Context(), content.PostInput{Type: content.TypePost, Status: content.StatusPublish,
		Title: "资源预算文章", Slug: "home-budget", AuthorID: owner.UserID, AuthorName: owner.DisplayName,
		ContentSource: "<p>用于首页资源预算验收。</p>", PublishedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	noscript := regexp.MustCompile(`(?s)<noscript>.*?</noscript>`)
	links := regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)"`)
	scripts := regexp.MustCompile(`<script src="([^"]+)"`)
	type asset struct {
		URL   string `json:"url"`
		Kind  string `json:"kind"`
		Bytes int    `json:"gzip_body_bytes"`
	}
	type report struct {
		Style                string  `json:"style"`
		Layout               string  `json:"layout"`
		Consent              bool    `json:"cookie_consent_enabled"`
		CSS                  int     `json:"all_initial_css"`
		NativeCSS            int     `json:"all_nojs_css"`
		JS                   int     `json:"document_js"`
		IdleJS               int     `json:"desktop_before_interaction_js"`
		MobileJS             int     `json:"mobile_before_interaction_js"`
		Scheduled            []asset `json:"automatically_loaded_assets"`
		ReturningDesktopJS   int     `json:"returning_desktop_before_interaction_js"`
		ReturningMobileJS    int     `json:"returning_mobile_before_interaction_js"`
		MemberDesktopJS      int     `json:"member_desktop_before_interaction_js"`
		MemberMobileJS       int     `json:"member_mobile_before_interaction_js"`
		MemberLocalDesktopJS int     `json:"member_local_desktop_before_interaction_js"`
		MemberLocalMobileJS  int     `json:"member_local_mobile_before_interaction_js"`
		Conditional          []asset `json:"identity_or_local_preferences_assets"`
		PreferenceControls   bool    `json:"preference_controls"`
		CSSTarget            int     `json:"design_css_target_exclusive"`
		JSTarget             int     `json:"design_js_target_exclusive"`
		CSSMet               bool    `json:"css_target_met"`
		JSMet                bool    `json:"js_target_met"`
		Assets               []asset `json:"assets"`
	}
	measure := func(target, kind string) asset {
		t.Helper()
		target = html.UnescapeString(target)
		response := serveCookieRequest(handler, http.MethodGet, "https://example.test"+target, nil, nil)
		if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), kind) {
			t.Fatalf("%s resource %s: HTTP %d", kind, target, response.Code)
		}
		data := response.Body.Bytes()
		size := len(data)
		if size >= 512 {
			var compressed bytes.Buffer
			writer, err := gzip.NewWriterLevel(&compressed, 5)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = writer.Write(data); err != nil {
				t.Fatal(err)
			}
			if err = writer.Close(); err != nil {
				t.Fatal(err)
			}
			size = compressed.Len()
		}
		return asset{target, kind, size}
	}
	var reports []report
	type baseline struct {
		style   string
		css, js int
	}
	measurePage := func(baseline baseline, reading, consent bool) {
		values := server.themes.SettingsSnapshot().Values
		values["visual_style"], values["cookie_consent_enabled"] = baseline.style, consent
		values["home_reading_guide_visibility"], values["home_updated_visibility"] = "hidden", "hidden"
		if reading {
			values["home_reading_guide_visibility"], values["home_updated_visibility"] = "both", "both"
			values["home_guide_1_title"], values["home_guide_1_url"] = "开始阅读", "/explore/"
		}
		if _, fields, err := server.themes.SaveSettings(values); err != nil || len(fields) != 0 {
			t.Fatalf("set style: %v %v", err, fields)
		}
		response := serveCookieRequest(handler, http.MethodGet, "https://example.test/", nil, nil)
		if response.Code != http.StatusOK {
			t.Fatal(response.Code)
		}
		body := response.Body.String()
		initial := noscript.ReplaceAllString(body, "")
		current := report{Style: baseline.style, Layout: "standard", Consent: consent, CSSTarget: 25 * 1024, JSTarget: 5 * 1024}
		if reading {
			current.Layout = "reading"
		}
		seen := make(map[string]bool)
		for _, group := range []struct {
			body, kind string
			pattern    *regexp.Regexp
		}{
			{initial, "css", links}, {initial, "javascript", scripts},
		} {
			for _, match := range group.pattern.FindAllStringSubmatch(group.body, -1) {
				resource := measure(match[1], group.kind)
				if seen[resource.URL] {
					t.Fatal("duplicate initial resource: " + resource.URL)
				}
				seen[resource.URL] = true
				current.Assets = append(current.Assets, resource)
				if group.kind == "css" {
					current.CSS += resource.Bytes
				} else {
					current.JS += resource.Bytes
				}
			}
		}
		current.NativeCSS = current.CSS
		current.IdleJS, current.MobileJS = current.JS, current.JS
		current.PreferenceControls = strings.Contains(initial, " data-favorite") || strings.Contains(initial, " data-follow=")
		if !current.PreferenceControls {
			t.Fatalf("%s: unexpected preference controls in the default homepage", baseline.style)
		}
		prefix := "chunnel-home"
		if baseline.style == "liquid-glass" {
			prefix += "-glass"
		}
		styleName := prefix
		if reading {
			styleName += "-reading"
		}
		if consent {
			prefix += "-consent"
			styleName += "-consent"
		}
		entryName := prefix + ".js"
		if !strings.Contains(initial, "/css/"+styleName+".css?") || strings.Contains(initial, "data-home-renewed-styles") != (baseline.style == "renewed") || strings.Contains(initial, "data-cookie-consent") != consent {
			t.Fatalf("%s/%s consent=%t: stylesheet or consent controls do not match settings", current.Style, current.Layout, consent)
		}
		for _, resource := range current.Assets {
			if !strings.Contains(resource.URL, "/js/"+entryName+"?") {
				continue
			}
			if baseline.style == "liquid-glass" {
				navigation := measure(strings.Replace(resource.URL, entryName, "chunnel-mobile-nav.js", 1), "javascript")
				current.Scheduled = append(current.Scheduled, navigation)
				current.MobileJS += navigation.Bytes
			}
			preferenceBytes := 0
			if current.PreferenceControls {
				preferences := measure(strings.Replace(resource.URL, entryName, "chunnel-home-preferences.js", 1), "javascript")
				current.Conditional = append(current.Conditional, preferences)
				preferenceBytes = preferences.Bytes
			}
			account := measure(strings.Replace(resource.URL, entryName, "chunnel-home-account.js", 1), "javascript")
			current.Conditional = append(current.Conditional, account)
			current.ReturningDesktopJS = current.IdleJS + preferenceBytes
			current.ReturningMobileJS = current.MobileJS + preferenceBytes
			current.MemberDesktopJS = current.IdleJS + account.Bytes
			current.MemberMobileJS = current.MobileJS + account.Bytes
			current.MemberLocalDesktopJS = current.MemberDesktopJS + preferenceBytes
			current.MemberLocalMobileJS = current.MemberMobileJS + preferenceBytes
		}
		wantConditional := 1
		if current.PreferenceControls {
			wantConditional++
		}
		if len(current.Conditional) != wantConditional {
			t.Fatal("missing conditional homepage resources")
		}
		for _, fallback := range noscript.FindAllString(body, -1) {
			for _, match := range links.FindAllStringSubmatch(fallback, -1) {
				resource := measure(match[1], "css")
				resource.Kind = "nojs-css"
				current.Assets = append(current.Assets, resource)
				current.NativeCSS += resource.Bytes
			}
		}
		current.CSSMet = current.CSS < current.CSSTarget && current.NativeCSS < current.CSSTarget
		current.JSMet = current.MemberLocalDesktopJS < current.JSTarget && current.MemberLocalMobileJS < current.JSTarget
		if !current.CSSMet {
			t.Errorf("%s/%s exceeds the strict homepage CSS target: %d/%d >= %d", current.Style, current.Layout, current.CSS, current.NativeCSS, current.CSSTarget)
		}
		if current.CSS == 0 || current.JS == 0 || current.NativeCSS <= current.CSS {
			t.Fatalf("incomplete measurements: %+v", current)
		}
		// At the saved baseline every reader automatically downloaded the 2191 B
		// session module. Glass navigation was already included in its document JS.
		// Compare complete anonymous startup, not the placement of script tags.
		baselineInitialJS := baseline.js + 2191
		if current.NativeCSS > baseline.css || current.IdleJS > baselineInitialJS || current.MobileJS > baselineInitialJS {
			t.Errorf("%s aggregate resources regressed: CSS %d > %d or anonymous JS %d/%d > %d", baseline.style, current.NativeCSS, baseline.css, current.IdleJS, current.MobileJS, baselineInitialJS)
		}
		t.Logf("%s/%s consent=%t all initial CSS=%d B; all no-JS CSS=%d B; document JS=%d B; before interaction JS (desktop/mobile)=%d/%d B; DESIGN targets met: CSS=%t, JS=%t", current.Style, current.Layout, consent, current.CSS, current.NativeCSS, current.JS, current.IdleJS, current.MobileJS, current.CSSMet, current.JSMet)
		t.Logf("%s before interaction with local preferences=%d/%d B; authenticated with membership=%d/%d B", current.Style, current.ReturningDesktopJS, current.ReturningMobileJS, current.MemberDesktopJS, current.MemberMobileJS)
		t.Logf("%s member with local preferences before interaction=%d/%d B", current.Style, current.MemberLocalDesktopJS, current.MemberLocalMobileJS)
		reports = append(reports, current)
	}
	for _, style := range []baseline{{"classic", 27647, 8553}, {"liquid-glass", 29397, 9933}, {"renewed", 25600, 8553}} {
		for _, reading := range []bool{false, true} {
			for _, consent := range []bool{true, false} {
				measurePage(style, reading, consent)
			}
		}
	}
	if filename := os.Getenv("NEWPRESS_HOME_AGGREGATE_RESOURCES_REPORT"); filename != "" {
		if !filepath.IsAbs(filename) {
			t.Fatal("report path must be absolute")
		}
		file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		encodeErr := json.NewEncoder(file).Encode(reports)
		closeErr := file.Close()
		if encodeErr != nil || closeErr != nil {
			t.Fatalf("aggregate report: %v / %v", encodeErr, closeErr)
		}
	}
}
