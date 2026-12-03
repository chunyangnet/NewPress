package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/theme"
)

// Both installed themes share one manager so activation publishes through the
// real lifecycle locks and generation counters.
func appearancePreviewThemes(t *testing.T, body string) (*theme.Manager, string) {
	t.Helper()
	root := t.TempDir()
	for _, slug := range []string{"first", "second"} {
		files := map[string]string{
			"theme.json":            fmt.Sprintf(`{"schema":1,"slug":%q,"name":%q,"version":"1.0.0","engine":"go-template/v1","view":"public/v1","settings_schema":"settings.json","templates":{"home":"home.html","single":"single.html"}}`, slug, slug),
			"settings.json":         fmt.Sprintf(`{"type":"object","properties":{"accent":{"type":"string","default":"#123456","x-newpress":{"control":"color","css_variable":"--%s"}}}}`, slug),
			"templates/base.html":   `{{define "base"}}` + body + `{{end}}`,
			"templates/home.html":   `{{define "content"}}PREVIEW_` + slug + `{{end}}`,
			"templates/single.html": `{{define "content"}}PREVIEW_` + slug + `{{end}}`,
			"assets/main.css":       "body{color:blue}",
		}
		for name, value := range files {
			file := filepath.Join(root, slug, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(file), 0750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(value), 0640); err != nil {
				t.Fatal(err)
			}
		}
	}
	m := theme.NewManager(root, "first", theme.WithSettingsDir(t.TempDir()))
	if err := m.LoadExplicit("first"); err != nil {
		t.Fatal(err)
	}
	return m, root
}

func TestAppearancePreviewRejectsThemeChange(t *testing.T) {
	for _, page := range []string{"home", "article"} {
		for _, boundary := range []string{"body", "content", "get-content", "headers", "get-headers", "navigation"} {
			for _, change := range []string{"activate", "roundtrip", "reload", "schema", "allowed"} {
				t.Run(page+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, _, _, _, cookie, owner := newProfileCommitServer(t)
					m, root := appearancePreviewThemes(t, `<html><head></head><body>{{template "content" .}}</body></html>`)
					s.themes = m
					if _, err := s.repository.Create(t.Context(), content.PostInput{Title: "Preview article", Slug: "generation", Status: content.StatusPublish}); err != nil {
						t.Fatal(err)
					}
					before := m.SettingsSnapshot()
					form := url.Values{"csrf_token": {owner.CSRFToken}, "accent": {"#19ab57"}, "revision": {before.Revision}}
					r := httptest.NewRequest(http.MethodPost, "https://example.test/admin/appearance/preview/?page="+page, strings.NewReader(form.Encode()))
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					r.Header.Set("Origin", "https://example.test")
					if strings.HasPrefix(boundary, "get-") {
						r.Method, r.Body, r.ContentLength = http.MethodGet, http.NoBody, 0
					}
					r.AddCookie(cookie)
					reached := false
					after := func() {
						reached = true
						activate := func(slug string) {
							if err := m.Activate(t.Context(), slug, "", "", m.Active().Slug, nil); err != nil {
								t.Fatal(err)
							}
						}
						switch change {
						case "activate":
							activate("second")
						case "roundtrip":
							activate("second")
							activate("first")
						case "reload":
							if err := m.LoadExplicit("first"); err != nil {
								t.Fatal(err)
							}
						case "schema":
							file := filepath.Join(root, "first", "settings.json")
							if err := os.WriteFile(file, []byte(`{"type":"object","properties":{"accent":{"type":"string","enum":["#445566"],"default":"#445566","x-newpress":{"control":"color","css_variable":"--new-schema"}}}}`), 0640); err != nil {
								t.Fatal(err)
							}
							if err := m.LoadExplicit("first"); err != nil {
								t.Fatal(err)
							}
						}
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					}
					if boundary == "content" || boundary == "get-content" {
						s.repository = &appearancePreviewRepository{Repository: s.repository, after: after}
					}
					if boundary == "navigation" {
						store := &navigationReadStore{Store: s.navigation}
						store.after = func(context.Context) { store.after = nil; after() }
						s.navigation = store
					}
					w := httptest.NewRecorder()
					var writer http.ResponseWriter = w
					if strings.HasSuffix(boundary, "headers") {
						writer = &settingsExportBoundaryWriter{ResponseWriter: w, after: after}
					}
					aborted := false
					func() {
						defer func() {
							if v := recover(); v != nil {
								if v != http.ErrAbortHandler {
									panic(v)
								}
								aborted = true
							}
						}()
						handler.ServeHTTP(writer, r)
					}()
					if !reached {
						t.Fatal("theme change boundary not reached", w.Code)
					}
					if m.SettingsSnapshot().Values["accent"] == "#19ab57" {
						t.Fatal("preview saved candidate")
					}
					if change == "allowed" {
						var doc map[string]string
						if aborted || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || !strings.Contains(doc["html"], "PREVIEW_first") || !strings.Contains(doc["css"], "--first:") {
							t.Fatal("valid preview failed", w.Code, aborted)
						}
						return
					}
					if strings.HasSuffix(boundary, "headers") {
						if !aborted || w.Body.Len() != 0 {
							t.Fatalf("changed theme sent preview body: status=%d aborted=%v bytes=%d", w.Code, aborted, w.Body.Len())
						}
						return
					}
					var doc map[string]string
					if aborted || w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc["error"] != "preview_theme_changed" || doc["html"] != "" || doc["css"] != "" || w.Header().Get("Cache-Control") != "no-store" {
						t.Fatalf("theme change did not return conflict: status=%d aborted=%v bytes=%d", w.Code, aborted, w.Body.Len())
					}
				})
			}
		}
	}
}

func TestAppearancePreviewRejectsStaleFormRevision(t *testing.T) {
	for _, revision := range []string{"stale", "duplicate", "current", "omitted"} {
		t.Run(revision, func(t *testing.T) {
			s, h, _, _, _, cookie, owner := newProfileCommitServer(t)
			m, _ := appearancePreviewThemes(t, `<html><head></head><body>valid preview</body></html>`)
			s.themes = m
			form := url.Values{"csrf_token": {owner.CSRFToken}, "accent": {"#19ab57"}}
			current := m.SettingsSnapshot().Revision
			switch revision {
			case "stale":
				form.Set("revision", current)
				if err := m.Activate(t.Context(), "second", "", "", "first", nil); err != nil {
					t.Fatal(err)
				}
			case "duplicate":
				form["revision"] = []string{current, current}
			case "current":
				form.Set("revision", current)
			}
			w := serveContentForm(h, cookie, "https://example.test/admin/appearance/preview/?page=home", "https://example.test", form)
			want := 200
			if revision == "stale" || revision == "duplicate" {
				want = 409
			}
			if w.Code != want {
				t.Fatal("unexpected form revision response", w.Code, want)
			}
			if want == 409 && (!strings.Contains(w.Body.String(), "preview_theme_changed") || strings.Contains(w.Body.String(), `"html"`)) {
				t.Fatal("stale form returned preview")
			}
		})
	}
}

func TestAppearancePreviewThemeConflictKeepsAuthorityFirst(t *testing.T) {
	for _, boundary := range []string{"body", "content", "conflict-headers"} {
		for _, change := range []string{"logout", "outage", "cancel", "allowed"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, authn, _, sessions, cookie, owner := newProfileCommitServer(t)
				m, _ := appearancePreviewThemes(t, `<html><head></head><body>private preview</body></html>`)
				s.themes = m
				form := url.Values{"csrf_token": {owner.CSRFToken}, "accent": {"#19ab57"}}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := httptest.NewRequest(http.MethodPost, "https://example.test/admin/appearance/preview/?page=home", strings.NewReader(form.Encode())).WithContext(ctx)
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("Origin", "https://example.test")
				r.AddCookie(cookie)
				reached := false
				revoke := func() {
					reached = true
					switch change {
					case "logout":
						if err := authn.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					case "outage":
						sessions.getErr = errors.New("PRIVATE-SESSION-OUTAGE")
					case "cancel":
						cancel()
					}
				}
				activate := func() {
					if err := m.Activate(t.Context(), "second", "", "", "first", nil); err != nil {
						t.Fatal(err)
					}
					if boundary != "conflict-headers" {
						revoke()
					}
				}
				if boundary == "body" {
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: activate}
				} else {
					s.repository = &appearancePreviewRepository{Repository: s.repository, after: activate}
				}
				w := httptest.NewRecorder()
				var writer http.ResponseWriter = w
				if boundary == "conflict-headers" {
					writer = &mediaErrorHeaderWriter{ResponseWriter: w, after: revoke}
				}
				aborted := false
				func() {
					defer func() {
						if v := recover(); v != nil {
							if v != http.ErrAbortHandler {
								panic(v)
							}
							aborted = true
						}
					}()
					handler.ServeHTTP(writer, r)
				}()
				if !reached {
					t.Fatal("authority boundary not reached")
				}
				if change != "allowed" && (boundary == "conflict-headers" || change == "cancel") {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("revoked conflict was not aborted", w.Code, aborted, w.Body.Len())
					}
					return
				}
				want := 409
				if change == "logout" {
					want = 303
				}
				if change == "outage" {
					want = 503
				}
				if aborted || w.Code != want || strings.Contains(w.Body.String(), `"html"`) || strings.Contains(w.Body.String(), "PRIVATE-SESSION") {
					t.Fatal("conflict superseded authority", w.Code, aborted)
				}
			})
		}
	}
}

type previewChunkWriter struct {
	http.ResponseWriter
	after func()
}

func (w *previewChunkWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	runAutosaveBoundary(&w.after)
	return n, err
}

func TestAppearancePreviewStopsOutputAfterThemeChange(t *testing.T) {
	s, h, _, _, _, cookie, _ := newProfileCommitServer(t)
	m, _ := appearancePreviewThemes(t, `<html><head></head><body>`+strings.Repeat("x", 2<<20)+`</body></html>`)
	s.themes = m
	w := httptest.NewRecorder()
	reached := false
	writer := &previewChunkWriter{ResponseWriter: w, after: func() {
		reached = true
		if err := m.Activate(t.Context(), "second", "", "", "first", nil); err != nil {
			t.Fatal(err)
		}
	}}
	r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/appearance/preview/?page=home", nil)
	r.AddCookie(cookie)
	aborted := false
	func() {
		defer func() {
			if v := recover(); v != nil {
				if v != http.ErrAbortHandler {
					panic(v)
				}
				aborted = true
			}
		}()
		h.ServeHTTP(writer, r)
	}()
	if !reached || !aborted || w.Body.Len() != privateResponseCheckBytes || json.Valid(w.Body.Bytes()) {
		t.Fatal("large preview completed after theme activation", reached, aborted, w.Body.Len())
	}
}
