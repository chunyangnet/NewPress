package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

func TestLoginOriginReverseProxyBrowser(t *testing.T) {
	if os.Getenv("NEWPRESS_LOGIN_ORIGIN_BROWSER") != "1" {
		t.Skip("set NEWPRESS_LOGIN_ORIGIN_BROWSER=1 to run the real browser login regression")
	}
	for _, preserveHost := range []bool{true, false} {
		name := "canonical-origin-rewritten-host"
		if preserveHost {
			name = "site-alias-preserved-host"
		}
		t.Run(name, func(t *testing.T) {
			s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
			s.config.PublicURL = "https://canonical.example.test"
			var sameOrigin, crossSite atomic.Int64
			app := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && (r.URL.Path == "/admin/login/" || r.URL.Path == "/api/v1/social/login") {
					switch r.Header.Get("Sec-Fetch-Site") {
					case "same-origin":
						sameOrigin.Add(1)
					case "cross-site":
						crossSite.Add(1)
					}
				}
				// Keep actual browser headers intact; never inject Fetch Metadata.
				upstream := r.Clone(r.Context())
				if !preserveHost {
					upstream.Host = "app:8080"
				}
				upstream.TLS = nil
				handler.ServeHTTP(w, upstream)
			}))
			defer app.Close()
			if !preserveHost {
				s.config.PublicURL = app.URL
			}
			attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, "<!doctype html><title>Cross-site fixture</title><form method=post action='%s/admin/login/'><input name=username value=owner><input type=password name=password value='Persistent owner password 2026'><button>Cross-site login</button></form>", html.EscapeString(app.URL))
			}))
			defer attacker.Close()
			fixture, err := json.Marshal(map[string]string{
				"app": app.URL, "attacker": strings.Replace(attacker.URL, "127.0.0.1", "localhost", 1), "cookie": auth.CookieName,
			})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "fixture.json")
			if err := os.WriteFile(path, fixture, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
			defer cancel()
			command := exec.CommandContext(ctx, "node", "scripts/verify_login_origin_browser.mjs", path)
			command.Dir = filepath.Join("..", "..")
			output, err := command.CombinedOutput()
			t.Log(string(output))
			if err != nil {
				t.Fatal("browser login regression", err)
			}
			if sameOrigin.Load() < 2 || crossSite.Load() < 1 {
				t.Fatalf("browser did not exercise both origins: same-origin=%d cross-site=%d", sameOrigin.Load(), crossSite.Load())
			}
		})
	}
}
