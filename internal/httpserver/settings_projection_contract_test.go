package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/theme"
	"newpress.local/newpress/internal/virtualcurrency"
)

func TestHomepageLinkProjectionCancelsAndKeepsModuleFiltering(t *testing.T) {
	for _, kind := range []string{"entry", "slide", "guide"} {
		for _, reason := range []string{"cancel", "deadline"} {
			t.Run(kind+"/"+reason, func(t *testing.T) {
				s, _, _, _, _, _, _ := newProfileCommitServer(t)
				project := func(ctx context.Context) []string {
					var links []string
					values := map[string]any{}
					for i, target := range []string{"/series/", "/explore/"} {
						prefix := fmt.Sprintf("home_%s_%d_", kind, i+1)
						values[prefix+"title"], values[prefix+"url"] = "entry", target
						values[prefix+"image"] = "/cover.webp"
					}
					switch kind {
					case "entry":
						for _, item := range s.homeEntryCards(ctx, values) {
							links = append(links, item.URL)
						}
					case "slide":
						items, _ := s.homeCreativeContent(ctx, values)
						for _, item := range items {
							links = append(links, item.URL)
						}
					case "guide":
						for _, item := range s.homeGuideLinks(ctx, values) {
							links = append(links, item.URL)
						}
					}
					return links
				}
				accountAuthorityModule(t, s, "series", false)
				want := "/explore/"
				if kind == "slide" {
					want = "|/explore/" // Keep the image, removing only its disabled destination.
				}
				if got := strings.Join(project(t.Context()), "|"); got != want {
					t.Fatal("disabled module destination survived", got)
				}
				accountAuthorityModule(t, s, "series", true)
				start, release, _ := holdExportSiteSettings(t, s)
				start()
				ctx, cancel := context.WithCancel(t.Context())
				if reason == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 150*time.Millisecond)
				}
				defer cancel()
				done := make(chan bool, 1)
				go func() {
					h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						_ = project(r.Context())
						_, _ = w.Write([]byte("completed"))
					})
					w, aborted := serveWriteAuthorityRequest(t, h, httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
					done <- aborted && w.Body.Len() == 0
				}()
				select {
				case <-done:
					t.Fatal("link projection passed held settings writer")
				case <-time.After(25 * time.Millisecond):
				}
				if reason == "cancel" {
					cancel()
				}
				select {
				case aborted := <-done:
					if !aborted {
						t.Error("cancelled link projection emitted a response")
					}
				case <-time.After(500 * time.Millisecond):
					t.Error("link projection ignored context while writer remained held")
					release()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Fatal("link projection did not recover")
					}
				}
				release()
				if got := strings.Join(project(t.Context()), "|"); got != "/series/|/explore/" {
					t.Fatal("enabled links failed after cancellation", got)
				}
			})
		}
	}
}

func BenchmarkFeatureStatusLayoutProjection(b *testing.B) {
	m := theme.NewManager(filepath.Join("..", "..", "themes"), "chunnel", theme.WithSettingsDir(b.TempDir()))
	if err := m.LoadExplicit("chunnel"); err != nil {
		b.Fatal(err)
	}
	s := &Server{themes: m}
	b.ReportAllocs()
	for b.Loop() {
		if items := s.presentationFeatureStatus(b.Context(), "layout"); len(items) != 2 {
			b.Fatal("layout projection failed", items)
		}
	}
}

type projectionCurrencyBoundary struct {
	virtualcurrency.Store
	after func()
}

func (s *projectionCurrencyBoundary) Settings(ctx context.Context) (virtualcurrency.Settings, error) {
	settings, err := s.Store.Settings(ctx)
	runAutosaveBoundary(&s.after)
	return settings, err
}

func TestFeatureStatusKeepsCapturedLayoutDuringRewardRead(t *testing.T) {
	for _, kind := range []string{"layout", "checkin"} {
		for _, initial := range []bool{false, true} {
			t.Run(kind+"/"+map[bool]string{false: "hidden", true: "visible"}[initial], func(t *testing.T) {
				s, _, _, _, _, _ := newPersistentAdminTestServer(t)
				s.progression = nil
				coin, _ := currencyHTTPStore(t, s, false)
				settings, err := coin.Settings(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				settings.Enabled, settings.CheckInEnabled = true, true
				if _, err := coin.UpdateSettings(t.Context(), settings.Version, settings); err != nil {
					t.Fatal(err)
				}
				values := s.themes.SettingsSnapshot().Values
				values["home_top_order"], values["home_main_order"], values["home_aside_order"] = "", "feed", "checkin"
				values["home_checkin_visibility"], values["sidebar_enabled"] = "both", initial
				if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) > 0 {
					t.Fatal(err, fields)
				}
				changed := false
				s.currency = &projectionCurrencyBoundary{Store: coin, after: func() {
					values["sidebar_enabled"] = !initial
					if _, fields, err := s.themes.SaveSettings(values); err != nil || len(fields) > 0 {
						t.Fatal(err, fields)
					}
					changed = true
				}}
				items := []featureStatusItem{}
				if kind == "layout" {
					items = s.presentationFeatureStatus(t.Context(), kind)
					check := featureStatusCheckByID(t, items[0], "sidebar")
					if strings.Contains(check.Reason, "已开启") != initial {
						t.Fatal("sidebar projection used a later settings revision", check)
					}
				} else {
					items = append(items, s.homeCheckInFeatureStatus(t.Context()))
				}
				item := items[len(items)-1]
				entry := featureStatusCheckByID(t, item, "entry")
				if !changed || item.Mode != "主钱包签到" || strings.Contains(entry.Reason, "包含签到入口") != initial {
					t.Fatal("check-in entry mixed captured and later layout settings", changed, item.Mode, entry)
				}
				if homeRequested(s.themes.SettingsSnapshot().Values, "checkin") == initial {
					t.Fatal("fixture failed to publish opposite visibility")
				}
			})
		}
	}
}
