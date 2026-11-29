package httpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/navigation"
)

// Both branches start from the same persisted backup and use ordinary store
// mutations. No IDs, versions or timestamps are forged by the fixture.
func restoredNavigationBranches(t *testing.T, metadata bool) [2]*navigation.FileStore {
	t.Helper()
	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.json")
	base, err := navigation.NewFileStore(basePath, false)
	if err != nil {
		t.Fatal(err)
	}
	menu, err := base.Create(t.Context(), navigation.MenuInput{Name: "Restore", Slug: "restore", Locations: []string{navigation.LocationPrimary}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	input := navigation.ItemInput{ID: -1, Label: "Explore", URL: "/explore/", Icon: "compass", Badge: navigation.Badge{Text: "New", Background: "#112233"}}
	menu, err = base.ReplaceItems(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, []navigation.ItemInput{input})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	var stores [2]*navigation.FileStore
	for i := range stores {
		path := filepath.Join(dir, fmt.Sprintf("branch-%d.json", i))
		if err := os.WriteFile(path, backup, 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := navigation.NewFileStore(path, false)
		if err != nil {
			t.Fatal(err)
		}
		if metadata {
			_, err = store.Update(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, navigation.MenuInput{
				Name: fmt.Sprintf("Restored branch %d", i), Slug: menu.Slug, Description: fmt.Sprintf("Description %d", i), Locations: menu.Locations,
			})
		} else {
			input.ID = menu.Items[0].ID
			input.Badge.Background = []string{"#123456", "#ABCDEF"}[i]
			_, err = store.ReplaceItems(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, []navigation.ItemInput{input})
		}
		if err != nil {
			t.Fatal(err)
		}
		// Reopen each saved branch, just as startup opens restored data.
		stores[i], err = navigation.NewFileStore(path, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := stores[0].Get(t.Context(), menu.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := stores[1].Get(t.Context(), menu.ID)
	if err != nil || a.ID != b.ID || a.Version != b.Version || a.Items[0].ID != b.Items[0].ID {
		t.Fatalf("branches must have the same durable identities and versions: %+v %+v %v", a, b, err)
	}
	return stores
}

func TestNavigationRestoredBranchRevalidatesHTTP(t *testing.T) {
	s, handler, _, cookie, _ := newNavigationHTTPTestServer(t)
	for _, metadata := range []bool{false, true} {
		name := "badge"
		if metadata {
			name = "metadata"
		}
		t.Run(name, func(t *testing.T) {
			stores := restoredNavigationBranches(t, metadata)
			for _, route := range []string{"/api/v1/navigation/primary", "/navigation.css", "/api/v1/admin/navigation/menus", "/api/v1/admin/navigation/menus/1"} {
				t.Run(route, func(t *testing.T) {
					s.navigation = stores[0]
					a := serveContentAPI(handler, cookie, http.MethodGet, "https://example.test"+route, "", nil)
					s.navigation = stores[1]
					b := serveContentAPI(handler, cookie, http.MethodGet, "https://example.test"+route, "", nil)
					if a.Code != http.StatusOK || b.Code != http.StatusOK || a.Header().Get("ETag") == "" {
						t.Fatalf("initial responses: A=%d B=%d", a.Code, b.Code)
					}
					if !(metadata && route == "/navigation.css") && bytes.Equal(a.Body.Bytes(), b.Body.Bytes()) {
						t.Fatal("fixture must change the actual response")
					}
					conditional := serveContentAPI(handler, cookie, http.MethodGet, "https://example.test"+route, "", map[string]string{"If-None-Match": a.Header().Get("ETag")})
					if conditional.Code != http.StatusOK || !bytes.Equal(conditional.Body.Bytes(), b.Body.Bytes()) {
						t.Errorf("restored branch reused stale representation: status=%d A=%s B=%s", conditional.Code, a.Header().Get("ETag"), b.Header().Get("ETag"))
					}
					same := serveContentAPI(handler, cookie, http.MethodGet, "https://example.test"+route, "", map[string]string{"If-None-Match": b.Header().Get("ETag")})
					if same.Code != http.StatusNotModified || same.Body.Len() != 0 {
						t.Errorf("unchanged representation no longer revalidates: %d", same.Code)
					}
				})
			}
			s.navigation = stores[0]
			aURL := s.publicNavigation("/").CSSURL
			s.navigation = stores[1]
			bURL := s.publicNavigation("/").CSSURL
			if aURL == bURL {
				t.Error("restored navigation retained the old immutable stylesheet URL")
			}
			old := serveContentAPI(handler, nil, http.MethodGet, "https://example.test"+aURL, "", nil)
			current := serveContentAPI(handler, nil, http.MethodGet, "https://example.test"+bURL, "", nil)
			if old.Code != http.StatusOK || current.Code != http.StatusOK || strings.Contains(old.Header().Get("Cache-Control"), "immutable") || !strings.Contains(current.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("immutable cache applied to the wrong revision: old=%s current=%s", old.Header().Get("Cache-Control"), current.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestNavigationRestoredBranchRejectsStaleAPIWrite(t *testing.T) {
	s, handler, _, cookie, principal := newNavigationHTTPTestServer(t)
	for _, method := range []string{http.MethodPatch, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			stores := restoredNavigationBranches(t, false)
			s.navigation = stores[0]
			url := "https://example.test/api/v1/admin/navigation/menus/1"
			old := serveContentAPI(handler, cookie, http.MethodGet, url, "", nil)
			s.navigation = stores[1]
			before, err := stores[1].Snapshot(t.Context())
			if err != nil || old.Code != http.StatusOK {
				t.Fatal(err, old.Code)
			}
			body := `{"name":"Stale overwrite"}`
			if method == http.MethodPut {
				url += "/items"
				body = `{"items":[]}`
			}
			if method == http.MethodDelete {
				body = ""
			}
			headers := authenticatedAPIHeaders(principal)
			headers["If-Match"] = old.Header().Get("ETag")
			response := serveContentAPI(handler, cookie, method, url, body, headers)
			if response.Code != http.StatusPreconditionFailed {
				t.Errorf("stale %s accepted after restoration: %d %s", method, response.Code, response.Body.String())
			}
			after, err := stores[1].Snapshot(t.Context())
			left, _ := json.Marshal(before)
			right, _ := json.Marshal(after)
			if err != nil || !bytes.Equal(left, right) {
				t.Fatal("rejected stale write changed restored navigation", err)
			}
		})
	}
}

func TestNavigationLocationRevisionTracksPublicMetadata(t *testing.T) {
	base := navigation.Menu{ID: 1, Version: 3, Name: "Menu", Slug: "menu", Description: "Menu description", UpdatedAt: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC), Items: []navigation.Item{{
		ID: 1, MenuID: 1, Type: navigation.TypeCategory, ObjectID: 1, Label: "Entry", URL: "/explore/", Target: navigation.TargetSelf, Presentation: navigation.PresentationStandard,
		Badge: navigation.Badge{Text: "New", Style: "pill", Color: "#FFFFFF"},
	}}}
	changes := map[string]func(*navigation.Menu){
		"name":             func(m *navigation.Menu) { m.Name += " changed" },
		"description":      func(m *navigation.Menu) { m.Description += " changed" },
		"updated":          func(m *navigation.Menu) { m.UpdatedAt = m.UpdatedAt.Add(time.Second) },
		"object":           func(m *navigation.Menu) { m.Items[0].ObjectID++ },
		"item-description": func(m *navigation.Menu) { m.Items[0].Description = "Description" },
		"icon":             func(m *navigation.Menu) { m.Items[0].Icon = "compass" },
		"accent":           func(m *navigation.Menu) { m.Items[0].Accent = "#123456" },
		"badge-text":       func(m *navigation.Menu) { m.Items[0].Badge.Text = "Changed" },
		"badge-style":      func(m *navigation.Menu) { m.Items[0].Badge.Style = "bubble" },
		"badge-color":      func(m *navigation.Menu) { m.Items[0].Badge.Color = "#ABCDEF" },
		"badge-offset":     func(m *navigation.Menu) { m.Items[0].Badge.OffsetX = 2 },
		"badge-visibility": func(m *navigation.Menu) { m.Items[0].Badge.HideOnMobile = true },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			after := base
			after.Items = append([]navigation.Item(nil), base.Items...)
			change(&after)
			if navigationLocationAPIETag(navigation.LocationPrimary, after) == navigationLocationAPIETag(navigation.LocationPrimary, base) {
				t.Fatal("public output changed but its validator did not")
			}
			if navigationMenuAPIETag(after) == navigationMenuAPIETag(base) {
				t.Fatal("admin output changed but its validator did not")
			}
		})
	}
}

func TestNavigationRevisionSeparatesValidFieldBoundaries(t *testing.T) {
	for _, test := range []struct{ name, aLabel, aURL, bLabel, bURL string }{
		{"public-label-url", "Entry:/a", "/b", "Entry", "/a:/b"},
		{"registry-url-label", "/b:Entry", "/a", "Entry", "/a:/b"},
	} {
		t.Run(test.name, func(t *testing.T) {
			menus := [2]navigation.Menu{}
			for i, input := range []navigation.ItemInput{{ID: 1, Label: test.aLabel, URL: test.aURL}, {ID: 1, Label: test.bLabel, URL: test.bURL}} {
				normalized, fields := navigation.NormalizeItemInputs([]navigation.ItemInput{input})
				if len(fields) != 0 {
					t.Fatal("collision fixture must be accepted input", fields)
				}
				item := normalized[0]
				menus[i] = navigation.Menu{ID: 1, Version: 3, Name: "Menu", Slug: "menu", Items: []navigation.Item{{ID: 1, MenuID: 1, Type: item.Type, Label: item.Label, URL: item.URL, Target: item.Target, Rel: item.Rel, Presentation: item.Presentation}}}
			}
			if navigationLocationRevision(navigation.LocationPrimary, menus[0]) == navigationLocationRevision(navigation.LocationPrimary, menus[1]) {
				t.Error("public validator conflates valid label/URL field boundaries")
			}
			if navigation.SnapshotRevision(navigation.Snapshot{Menus: []navigation.Menu{menus[0]}}) == navigation.SnapshotRevision(navigation.Snapshot{Menus: []navigation.Menu{menus[1]}}) {
				t.Error("registry validator conflates valid URL/label field boundaries")
			}
		})
	}
}

func TestNavigationLocationRevisionUsesRenderedTree(t *testing.T) {
	menu := navigation.Menu{ID: 1, Version: 1, Name: "Menu", Slug: "menu", Items: []navigation.Item{{ID: 2, Position: 1, Label: "Second", URL: "/second/"}, {ID: 1, Position: 0, Label: "First", URL: "/first/"}}}
	want := navigationLocationAPIETag(navigation.LocationPrimary, menu)
	menu.CreatedAt = time.Now().UTC()
	menu.Items[0].UpdatedAt = menu.CreatedAt
	menu.Items[0], menu.Items[1] = menu.Items[1], menu.Items[0]
	if got := navigationLocationAPIETag(navigation.LocationPrimary, menu); got != want {
		t.Fatal("unexposed storage metadata/order invalidated identical public JSON", want, got)
	}
	if got := navigationLocationAPIETag(navigation.LocationFooter, menu); got == want {
		t.Fatal("different public location reused the same ETag")
	}
}
