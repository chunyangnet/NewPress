package httpserver

import (
	"html"
	"net/http"
	"net/http/httptest"
	"newpress.local/newpress/internal/content"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestHomeReadingStylesFollowRenderedModules(t *testing.T) {
	s, handler, _, repository, _, owner := newPersistentAdminTestServer(t)
	_, err := repository.Create(t.Context(), content.PostInput{Title: "可阅读文章", Slug: "reading-resource", Status: content.StatusPublish, Type: content.TypePost, PublishedAt: time.Now().Add(-time.Hour), AuthorID: owner.UserID, AuthorName: owner.Label()})
	if err != nil {
		t.Fatal(err)
	}
	for _, style := range []string{"classic", "liquid-glass"} {
		for _, tc := range []struct {
			name, guide, updated, region string
			sidebar, link, want          bool
		}{
			{"hidden", "hidden", "hidden", "top", true, true, false},
			{"both", "both", "both", "top", true, true, true},
			{"guide-in-main", "mobile", "hidden", "main", true, true, true},
			{"updated-in-top", "hidden", "desktop", "top", true, true, true},
			{"aside-disabled", "both", "both", "aside", false, true, false},
			{"guide-without-links", "both", "hidden", "top", true, false, false},
		} {
			t.Run(style+"/"+tc.name, func(t *testing.T) {
				values := s.themes.SettingsSnapshot().Values
				values["visual_style"], values["sidebar_enabled"] = style, tc.sidebar
				for _, region := range []string{"top", "main", "aside"} {
					values["home_"+region+"_order"] = ""
				}
				values["home_"+tc.region+"_order"] = "reading_guide,updated"
				values["home_reading_guide_visibility"], values["home_updated_visibility"] = tc.guide, tc.updated
				for _, key := range []string{"home_guide_1_url", "home_guide_2_url", "home_guide_3_url"} {
					values[key] = ""
				}
				values["home_guide_1_title"] = "开始阅读"
				if tc.link {
					values["home_guide_1_url"] = "/explore/"
				}
				if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) != 0 {
					t.Fatalf("configure modules: %v %v", fields, err)
				}
				response := serveCookieRequest(handler, http.MethodGet, "https://example.test/", nil, nil)
				body := response.Body.String()
				links := regexp.MustCompile(`<link rel="stylesheet" href="([^"]*/css/chunnel-home(?:-glass)?-reading(?:-consent)?\.css[^"]*)"`).FindAllStringSubmatch(body, -1)
				if response.Code != http.StatusOK || (len(links) == 1) != tc.want || len(links) > 1 {
					t.Fatalf("HTTP %d, reading sheets=%d, want loaded=%t", response.Code, len(links), tc.want)
				}
				if rendered := strings.Contains(body, `data-home-module="reading_guide"`) || strings.Contains(body, `data-home-module="updated"`); rendered != tc.want {
					t.Fatalf("reading module rendered=%t, want %t", rendered, tc.want)
				}
				if tc.want {
					path := html.UnescapeString(links[0][1])
					if strings.Contains(path, "-glass-") != (style == "liquid-glass") {
						t.Fatal("wrong material stylesheet: " + path)
					}
					resource := serveCookieRequest(handler, http.MethodGet, "https://example.test"+path, nil, nil)
					if resource.Code != http.StatusOK || !strings.Contains(resource.Body.String(), ".home-guide") || !strings.Contains(resource.Body.String(), ".home-updated-list") {
						t.Fatal("reading styles are incomplete")
					}
				}
			})
		}
	}
}

func TestHomeSpotlightDevices(t *testing.T) {
	for _, tc := range []struct {
		visibility, visual string
		desktop, mobile    int
	}{
		{"both", "editorial", 2, 2}, {"hidden", "editorial", 4, 4},
		{"desktop", "editorial", 2, 4}, {"mobile", "editorial", 4, 2},
		{"both", "minimal", 4, 4},
	} {
		t.Run(tc.visibility+tc.visual, func(t *testing.T) {
			posts := make([]content.Post, 4)
			d, m := homeSpotlight(map[string]any{"home_hero_visibility": tc.visibility, "hero_visual": tc.visual}, posts)
			if len(d) != tc.desktop || len(m) != tc.mobile {
				t.Fatalf("got %d/%d", len(d), len(m))
			}
		})
	}
	for n := 0; n <= 2; n++ {
		d, m := homeSpotlight(nil, make([]content.Post, n))
		if len(d)+len(m) != 0 {
			t.Fatal("consumed picks left an empty module")
		}
	}
	d, m := homeSpotlight(map[string]any{"home_aside_order": "hero", "sidebar_enabled": false}, make([]content.Post, 2))
	if len(d) != 2 || len(m) != 2 {
		t.Fatal("disabled sidebar consumed picks")
	}
}

func TestHomeReadingModules(t *testing.T) {
	s, _, _, repository, _, owner := newPersistentAdminTestServer(t)
	now := time.Now().Add(-time.Hour)
	for _, status := range []string{content.StatusPublish, content.StatusDraft, content.StatusPrivate} {
		_, err := repository.Create(t.Context(), content.PostInput{Title: "reading-" + status, Slug: "reading-" + status, Status: status, Type: content.TypePost, PublishedAt: now, AuthorID: owner.UserID, AuthorName: owner.Label()})
		if err != nil {
			t.Fatal(err)
		}
	}
	values := s.themes.SettingsSnapshot().Values
	values["home_updated_visibility"] = "both"
	values["home_reading_guide_visibility"] = "both"
	values["home_guide_1_title"] = "阅读"
	values["home_guide_1_url"] = "/explore/"
	values["home_guide_2_url"] = "//example.test/"
	values["home_guide_3_url"] = "javascript:alert(1)"
	view, err := s.homePage(httptest.NewRequest("GET", "https://example.test/", nil), values)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Home.Updated) != 1 || view.Home.Updated[0].Slug != "reading-publish" {
		t.Fatalf("unexpected public updates: %#v", view.Home.Updated)
	}
	if len(view.Home.GuideLinks) != 1 || view.Home.GuideLinks[0].URL != "/explore/" {
		t.Fatalf("invalid guide links: %#v", view.Home.GuideLinks)
	}
	for _, raw := range []string{"https://example.test/", "/%2fexample.test/", "/\\example.test/", "", "relative"} {
		values["home_guide_1_url"] = raw
		if len(s.homeGuideLinks(t.Context(), values)) != 0 {
			t.Fatalf("accepted %q", raw)
		}
	}
}
