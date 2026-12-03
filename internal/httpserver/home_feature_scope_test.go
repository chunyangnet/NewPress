package httpserver

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Enabling every built-in module must not silently introduce forms owned by
// the public experience entry that the homepage no longer downloads.
func TestHomeFeatureRouteScope(t *testing.T) {
	s, handler, _, _, _ := newAuthenticatedContentServer(t)
	for _, style := range []string{"classic", "liquid-glass", "renewed"} {
		values := s.themes.SettingsSnapshot().Values
		values["visual_style"] = style
		values["sidebar_enabled"] = true
		values["home_custom_blocks"] = `[{"key":"custom_scope","title":"首页内容边界","html":"<p>首页自定义图文</p><form data-comment-form><input name='comment'></form><div data-comment-closed></div><form data-community-composer></form><div data-discovery class='discussion-list'></div>","visibility":"both","surface":true}]`
		values["home_top_order"] = "custom_scope,hero,notice,channels,categories,carousel,search_banner"
		for _, region := range homeEditor(values) {
			for _, module := range region.Modules {
				if module.Custom != nil {
					continue
				}
				values["home_"+module.Key+"_visibility"] = "both"
			}
		}
		if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) != 0 {
			t.Fatalf("%s settings: %v %v", style, fields, err)
		}
		response := serveCookieRequest(handler, http.MethodGet, "https://example.test/", nil, nil)
		if response.Code != http.StatusOK {
			t.Fatal(response.Code)
		}
		if !strings.Contains(response.Body.String(), "首页自定义图文") {
			t.Fatalf("%s missing the custom-block scope probe", style)
		}
		document, err := html.Parse(strings.NewReader(response.Body.String()))
		if err != nil {
			t.Fatal(err)
		}
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			for _, attribute := range node.Attr {
				switch attribute.Key {
				case "data-comment-form", "data-comment-closed", "data-community-composer", "data-discovery":
					t.Errorf("%s homepage now requires the %s controller", style, attribute.Key)
				case "class":
					for _, class := range strings.Fields(attribute.Val) {
						if class == "discussion-list" {
							t.Errorf("%s homepage now renders the community list controller", style)
						}
					}
				}
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(document)
		for _, expected := range []string{"data-saved-open", "data-account-login", "notification-drawer", "saved-drawer"} {
			if !strings.Contains(response.Body.String(), expected) {
				t.Errorf("%s lost the existing %s action", style, expected)
			}
		}
	}
}

func TestHomeFeatureDownloadBudget(t *testing.T) {
	_, handler, _, _, _ := newAuthenticatedContentServer(t)
	page := serveCookieRequest(handler, http.MethodGet, "https://example.test/", nil, nil)
	match := regexp.MustCompile(`<script src="([^"]+)/js/chunnel-home[^"/?]*\.js`).FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || len(match) != 2 {
		t.Fatal("missing versioned homepage entry")
	}
	asset := match[1] + "/js/chunnel-home-features.js"
	response := serveCookieRequest(handler, http.MethodGet, "https://example.test"+asset, nil, nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("homepage feature response: %d %s", response.Code, response.Header().Get("Content-Type"))
	}
	var body bytes.Buffer
	writer, err := gzip.NewWriterLevel(&body, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(response.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("homepage features: raw %d B, Go gzip level 5 %d B", response.Body.Len(), body.Len())
	if body.Len() >= 43*1024 {
		t.Fatalf("homepage interaction payload is %d B, must remain below 43 KiB; keep unrelated route controllers out of this download", body.Len())
	}
}
