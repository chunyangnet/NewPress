package httpserver

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
	"newpress.local/newpress/internal/theme"
)

// Includes snapshotting, JSON encoding, buffering, and real memory-session
// checks. It excludes middleware, user database, persistence, and network I/O.
func BenchmarkSettingsExportResponse(b *testing.B) {
	const password = "Settings export benchmark password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		b.Fatal(err)
	}
	manager, err := auth.New(auth.Config{Username: "bench", PasswordHash: hash})
	if err != nil {
		b.Fatal(err)
	}
	token, actor, err := manager.AuthenticateContext(b.Context(), "export-bench", "bench", password)
	if err != nil {
		b.Fatal(err)
	}
	siteManager, err := site.NewManager("", site.DefaultSettings("Benchmark", "Benchmark"))
	if err != nil {
		b.Fatal(err)
	}
	themeManager := theme.NewManager(filepath.Join("..", "..", "themes"), "chunnel", theme.WithSettingsDir(b.TempDir()))
	if err := themeManager.LoadExplicit("chunnel"); err != nil {
		b.Fatal(err)
	}
	s := &Server{auth: manager, siteSettings: siteManager, themes: themeManager}
	for _, area := range []string{"settings", "appearance"} {
		r := httptest.NewRequest(http.MethodGet, "https://example.test"+settingsExportPath(area), nil)
		r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: token, ok: true}))
		capability, filename := auth.CapabilitySettingsManage, "newpress-site-settings.json"
		encode := func(w io.Writer) error {
			snapshot, err := s.siteSettings.SnapshotContext(r.Context())
			if err != nil {
				return err
			}
			return snapshot.Export(w)
		}
		if area == "appearance" {
			capability, filename = auth.CapabilityAppearanceManage, "chunnel-settings.json"
			encode = func(w io.Writer) error {
				snapshot, err := s.themes.SettingsSnapshotContext(r.Context())
				if err != nil {
					return err
				}
				return snapshot.Export(w)
			}
		}
		access := func() error { return s.adminReadAccess(r, capability) }
		for _, mode := range []string{"direct", "buffered-guarded"} {
			b.Run(area+"/"+mode, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					w := httptest.NewRecorder()
					if mode == "direct" {
						w.Header().Set("Content-Type", "application/json; charset=utf-8")
						w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
						w.Header().Set("Cache-Control", "no-store")
						if err := encode(w); err != nil {
							b.Fatal(err)
						}
					} else {
						var payload bytes.Buffer
						if err := encode(&payload); err != nil {
							b.Fatal(err)
						}
						s.writeSettingsExport(w, r, filename, payload.Bytes(), access)
					}
					if w.Code != 200 || w.Body.Len() == 0 {
						b.Fatal("empty export", w.Code)
					}
				}
			})
		}
	}
}
