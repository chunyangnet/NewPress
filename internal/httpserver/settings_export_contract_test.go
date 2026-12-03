package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSettingsExportsHEADMatchesGETOverHTTP(t *testing.T) {
	for _, area := range []string{"settings", "appearance", "modules"} {
		t.Run(area, func(t *testing.T) {
			t.Parallel()
			_, handler, _, _, _, cookie, _ := newProfileCommitServer(t)
			server := httptest.NewTLSServer(handler)
			defer server.Close()
			client := server.Client()
			client.Timeout = 5 * time.Second
			var get http.Header
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				r, err := http.NewRequestWithContext(t.Context(), method, server.URL+settingsExportPath(area), nil)
				if err != nil {
					t.Fatal(err)
				}
				r.AddCookie(cookie)
				response, err := client.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || response.StatusCode != 200 || response.Header.Get("Cache-Control") != "no-store" {
					t.Fatal("download failed", response.StatusCode, err)
				}
				if method == http.MethodGet {
					get = response.Header.Clone()
					if !json.Valid(body) || response.ContentLength != int64(len(body)) {
						t.Fatal("invalid JSON or representation length")
					}
				} else {
					if len(body) != 0 {
						t.Fatal("HEAD sent body bytes")
					}
					for _, name := range []string{"Content-Type", "Content-Disposition", "Content-Length"} {
						if response.Header.Get(name) != get.Get(name) {
							t.Errorf("HEAD changed %s", name)
						}
					}
				}
			}
		})
	}
}

type settingsExportPreparingWriter struct {
	http.ResponseWriter
	after func()
}

func (w *settingsExportPreparingWriter) Header() http.Header {
	header := w.ResponseWriter.Header()
	if header.Get("Content-Disposition") != "" {
		runAutosaveBoundary(&w.after)
	}
	return header
}

func TestThemeExportMetadataSurvivesActivation(t *testing.T) {
	s, handler, _, _, _, cookie, _ := newProfileCommitServer(t)
	before := s.themes.SettingsSnapshot()
	var expected bytes.Buffer
	if err := before.Export(&expected); err != nil {
		t.Fatal(err)
	}
	next := "starter"
	if before.Theme == next {
		next = "chunnel"
	}
	reached := false
	response := httptest.NewRecorder()
	writer := &settingsExportPreparingWriter{ResponseWriter: response, after: func() {
		reached = true
		if err := s.themes.LoadExplicit(next); err != nil {
			t.Fatal(err)
		}
	}}
	r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/appearance/export/", nil)
	r.AddCookie(cookie)
	handler.ServeHTTP(writer, r)
	if !reached || s.themes.Active().Slug != next {
		t.Fatal("theme activation boundary not reached")
	}
	if response.Code != 200 || response.Header().Get("Content-Disposition") != `attachment; filename="`+before.Theme+`-settings.json"` || !bytes.Equal(response.Body.Bytes(), expected.Bytes()) {
		t.Fatal("download metadata and document came from different theme snapshots")
	}
}

func TestAnalyticsModuleReadCancelsDuringSettingsPersistence(t *testing.T) {
	s, _, _, _, _, _, _ := newProfileCommitServer(t)
	s.config.AnalyticsEnabled = true
	start, release, _ := holdExportSiteSettings(t, s)
	start()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := httptest.NewRequest(http.MethodGet, "https://example.test/posts/analytics-wait", nil).WithContext(ctx)
	r.Header.Set("User-Agent", "Mozilla/5.0")
	handler := s.observeAnalytics(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	done := make(chan bool, 1)
	go func() { _, aborted := serveWriteAuthorityRequest(t, handler, r); done <- aborted }()
	select {
	case <-done:
		t.Fatal("analytics passed a held settings lock")
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case aborted := <-done:
		if !aborted {
			t.Error("cancelled analytics read reached handler")
		}
	case <-time.After(time.Second):
		t.Error("analytics module read retained cancelled request")
		release()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("analytics did not recover")
		}
	}
}
