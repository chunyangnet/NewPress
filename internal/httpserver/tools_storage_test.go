package httpserver

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/cdn"
	"newpress.local/newpress/internal/content"
)

func TestToolsReportContentStorageThroughProductionWrappers(t *testing.T) {
	base, _, _, _, cookie, _ := newPersistentAdminTestServer(t)
	for _, tc := range []struct {
		name, storage, check string
		commands, volatile   bool
	}{
		{"site-file", "json_file", "pass", true, false},
		{"memory", "memory", "warning", false, true},
		{"separate-file", "json_file", "pass", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base.config
			cfg.DataDir = t.TempDir()
			// A leftover site snapshot alone does not establish which repository is running.
			siteFile, err := content.NewFileRepository(filepath.Join(cfg.DataDir, "content.json"), false)
			if err != nil {
				t.Fatal(err)
			}
			var repository content.Repository = siteFile
			switch tc.name {
			case "memory":
				repository = content.NewMemoryRepository(false)
			case "separate-file":
				repository, err = content.NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
				if err != nil {
					t.Fatal(err)
				}
			}
			// app.New adds CDN hooks before the server installs its media-usage and AI wrappers.
			delivery := cdn.New(base.plugins, cfg.PublicURL)
			repository = cdn.WrapRepository(repository, delivery)
			s := NewWithSiteSettingsMediaCommentsAndNavigation(cfg, repository, base.themes, base.plugins, base.siteSettings, base.media, cdn.WrapComments(base.comments, repository, delivery), base.navigation, base.auth)
			page := serveCookieRequest(s.http.Handler, http.MethodGet, "https://example.test/admin/tools/", cookie, nil)
			if page.Code != http.StatusOK {
				t.Fatalf("tools returned %d", page.Code)
			}
			html := page.Body.String()
			for _, command := range []string{"newpress backup create site-backup.zip", "newpress backup inspect site-backup.zip", "newpress backup restore site-backup.zip"} {
				if has := strings.Contains(html, command); has != tc.commands {
					t.Errorf("tools displays %q = %v, want %v", command, has, tc.commands)
				}
			}
			if has := strings.Contains(html, "当前使用临时内容仓库"); has != tc.volatile {
				t.Errorf("volatile content warning = %v, want %v", has, tc.volatile)
			}
			response := serveCookieRequest(s.http.Handler, http.MethodGet, "https://example.test/admin/tools/support-report.json", cookie, nil)
			if response.Code != http.StatusOK {
				t.Fatalf("support report returned %d", response.Code)
			}
			var report supportReport
			if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Storage.Mode != "local" || report.Storage.ContentTaxonomy != tc.storage {
				t.Errorf("support report storage = %s/%s, want local/%s", report.Storage.Mode, report.Storage.ContentTaxonomy, tc.storage)
			}
			for _, check := range report.Checks {
				if check.Key == "content_persistence" {
					if check.Status != tc.check {
						t.Errorf("persistence check = %s, want %s", check.Status, tc.check)
					}
					return
				}
			}
			t.Fatal("support report omits its persistence check")
		})
	}
}
