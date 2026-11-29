package httpserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"newpress.local/newpress/internal/navigation"
	"newpress.local/newpress/internal/site"
)

func BenchmarkNavigationContentRevision(b *testing.B) {
	for _, size := range []int{1, navigation.MaxMenus} {
		snapshot := navigation.Snapshot{Locations: map[string]int64{navigation.LocationPrimary: 1}, MenuCount: size, ItemCount: size * navigation.MaxItemsPerMenu, UpdatedAt: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)}
		for i := 1; i <= size; i++ {
			menu := navigation.Menu{ID: int64(i), Version: 3, Name: fmt.Sprint("Menu ", i), Slug: fmt.Sprint("menu-", i), CreatedAt: snapshot.UpdatedAt, UpdatedAt: snapshot.UpdatedAt}
			if i == 1 {
				menu.Locations = []string{navigation.LocationPrimary}
			}
			for j := range navigation.MaxItemsPerMenu {
				menu.Items = append(menu.Items, navigation.Item{ID: int64(i*100 + j), MenuID: int64(i), Position: j, Type: navigation.TypeCustom, Label: "Entry", URL: "/explore/", Description: "A navigation entry", Target: navigation.TargetSelf, Icon: "compass", Accent: "#123456", Presentation: navigation.PresentationStandard, Badge: navigation.Badge{Text: "New", Style: "bubble", Color: "#FFFFFF"}, CreatedAt: snapshot.UpdatedAt, UpdatedAt: snapshot.UpdatedAt})
			}
			snapshot.Menus = append(snapshot.Menus, menu)
		}
		b.Run(fmt.Sprintf("registry-%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = navigation.SnapshotRevision(snapshot)
			}
		})
		b.Run(fmt.Sprintf("admin-response-%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = adminNavigationSnapshotResponse(snapshot)
			}
		})
		if size == 1 {
			b.Run("public-validator-80-items", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					_ = navigationLocationAPIETag(navigation.LocationPrimary, snapshot.Menus[0])
				}
			})
			settings, err := site.NewManager("", site.DefaultSettings("Benchmark", "Navigation"))
			if err != nil {
				b.Fatal(err)
			}
			s := &Server{siteSettings: settings, navigation: &navigationReadStore{snapshot: snapshot}}
			for _, status := range []int{http.StatusOK, http.StatusNotModified} {
				b.Run(fmt.Sprintf("public-http-%d-80-items", status), func(b *testing.B) {
					r := httptest.NewRequest(http.MethodGet, "/api/v1/navigation/primary", nil)
					r.SetPathValue("location", navigation.LocationPrimary)
					if status == http.StatusNotModified {
						r.Header.Set("If-None-Match", navigationLocationAPIETag(navigation.LocationPrimary, s.publicNavigationMenu(snapshot.Menus[0])))
					}
					b.ReportAllocs()
					for b.Loop() {
						w := httptest.NewRecorder()
						s.publicNavigationLocationAPI(w, r)
						if w.Code != status {
							b.Fatal(w.Code, w.Body.String())
						}
					}
				})
			}
		}
	}
}
