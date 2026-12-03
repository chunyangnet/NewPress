package httpserver

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/waf"
)

func TestWAFChartFilteredCSVUsesGeographyAndExactTargets(t *testing.T) {
	s, h, cookie, _ := newWAFHTTP(t)
	if err := s.plugins.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	settings := waf.Defaults()
	settings.GeoNetworks = []waf.GeoNetwork{{Network: "8.8.8.8", Country: "US"}, {Network: "1.1.1.1", Country: "AU"}}
	if _, err := s.waf.Save(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ ip, path, method string }{{"8.8.8.8", "/.env", "POST"}, {"8.8.8.8", "/.env.backup", "GET"}, {"1.1.1.1", "/.env", "POST"}, {"203.0.113.1", "/.env", "GET"}} {
		s.waf.Inspect(httptest.NewRequest(input.method, "https://example.test"+input.path, nil), input.ip)
	}
	query := url.Values{"country": {"US"}, "path": {"/.env"}, "method": {"POST"}, "severity": {"high"}, "rule": {"sensitive"}, "action": {"block"}}
	response := serveCookieRequest(h, "GET", "https://example.test/api/v1/admin/plugins/waf/export?"+query.Encode(), cookie, nil)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(response.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || len(rows) != 2 || rows[1][2] != "8.8.8.8" || rows[1][8] != "US" {
		t.Fatal(rows, err)
	}
	response = serveCookieRequest(h, "GET", "https://example.test/api/v1/admin/plugins/waf/export?country=unknown", cookie, nil)
	rows, err = csv.NewReader(strings.NewReader(strings.TrimPrefix(response.Body.String(), "\ufeff"))).ReadAll()
	if response.Code != 200 || err != nil || len(rows) != 2 || rows[1][2] != "203.0.113.1" {
		t.Fatal(rows, err)
	}
	response = serveCookieRequest(h, "GET", "https://example.test/api/v1/admin/plugins/waf/export?country=ZZ", cookie, nil)
	if response.Code != 400 {
		t.Fatal("invalid location filter accepted", response.Code)
	}
}

func newWAFHTTP(t *testing.T) (*Server, http.Handler, *http.Cookie, auth.Principal) {
	t.Helper()
	s, h, _, cookie, p := newCommentHTTPTestServer(t)
	t.Cleanup(s.waf.Close)
	if err := s.plugins.InstallBundled(plugin.WAF); err != nil {
		t.Fatal(err)
	}
	return s, h, cookie, p
}

func TestWAFPageReportsConfigurationFailure(t *testing.T) {
	s, h, cookie, _ := newWAFHTTP(t)
	if err := s.plugins.WithData(plugin.WAF, false, 0, func(dir string, _ uint64) error {
		return os.WriteFile(filepath.Join(dir, "settings.json"), []byte("invalid json"), 0600)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.plugins.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		page := serveCookieRequest(h, "GET", "https://example.test/admin/waf/", cookie, nil)
		if page.Code != http.StatusServiceUnavailable || !strings.Contains(page.Body.String(), "WAF 配置读取失败") {
			t.Fatal(page.Code, page.Body.String())
		}
	}
	if err := s.plugins.WithData(plugin.WAF, false, 0, func(dir string, _ uint64) error {
		return plugin.WritePrivate(filepath.Join(dir, "settings.json"), waf.Defaults())
	}); err != nil {
		t.Fatal(err)
	}
	page := serveCookieRequest(h, "GET", "https://example.test/admin/waf/", cookie, nil)
	if page.Code != http.StatusOK {
		t.Fatal(page.Code, page.Body.String())
	}
}

func TestWAFEnabledNavigationInterceptionAndDisable(t *testing.T) {
	s, h, cookie, p := newWAFHTTP(t)
	menu := func() bool {
		for _, g := range s.adminView("waf", p, false).Navigation() {
			for _, i := range g.Items {
				if i.ID == "waf" {
					return true
				}
			}
		}
		return false
	}
	if menu() {
		t.Fatal("disabled plugin has a menu")
	}
	if err := s.plugins.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	if !menu() {
		t.Fatal("enabled plugin missing menu")
	}
	page := serveCookieRequest(h, "GET", "https://example.test/admin/waf/", cookie, nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "data-waf-mount") || !strings.Contains(page.Body.String(), "newpress-waf.js") {
		t.Fatal(page.Code, page.Body.String()[:min(400, page.Body.Len())])
	}
	r := httptest.NewRequest("GET", "https://example.test/.env?token=private-sentinel", nil)
	r.RemoteAddr = "203.0.113.88:54321"
	r.Header.Set("X-Forwarded-For", "198.51.100.99")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	state, err := s.waf.Status(t.Context())
	if err != nil || len(state.Events) != 1 || state.Events[0].IP != "203.0.113.88" {
		t.Fatal(state, err)
	}
	if strings.Contains(state.Events[0].Path, "sentinel") {
		t.Fatal("query secret logged")
	}
	export := serveCookieRequest(h, "GET", "https://example.test/api/v1/admin/plugins/waf/export", cookie, nil)
	if export.Code != 200 || strings.Contains(export.Body.String(), "sentinel") || !strings.Contains(export.Body.String(), "203.0.113.88") {
		t.Fatal(export.Code, export.Body.String())
	}
	if err = s.plugins.SetEnabled(plugin.WAF, false); err != nil {
		t.Fatal(err)
	}
	if menu() {
		t.Fatal("disabled plugin kept menu")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "请求被安全策略拦截") {
		t.Fatal("disable did not remove protection")
	}
}

func TestWAFAPIAuthenticationCSRFConflictAndSimulation(t *testing.T) {
	s, h, cookie, p := newWAFHTTP(t)
	if err := s.plugins.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	config := waf.Defaults()
	config.Mode = "observe"
	payload, _ := json.Marshal(map[string]any{"settings": config, "expected_user_id": p.UserID})
	for _, tc := range []struct {
		name         string
		cookie       *http.Cookie
		csrf, origin string
		want         int
	}{{"login", &http.Cookie{Name: auth.CookieName, Value: "invalid"}, p.CSRFToken, "https://example.test", 401}, {"csrf", cookie, "", "https://example.test", 403}, {"origin", cookie, p.CSRFToken, "https://elsewhere.test", 403}} {
		t.Run(tc.name, func(t *testing.T) {
			w := serveAdminCommentAPI(h, tc.cookie, tc.csrf, "PUT", "https://example.test/api/v1/admin/plugins/waf/settings", string(payload), "", tc.origin)
			if w.Code != tc.want {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
	write := func() *httptest.ResponseRecorder {
		return serveAdminCommentAPI(h, cookie, p.CSRFToken, "PUT", "https://example.test/api/v1/admin/plugins/waf/settings", string(payload), "", "https://example.test")
	}
	if w := write(); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := write(); w.Code != 409 {
		t.Fatal("stale version accepted", w.Code)
	}
	before, _ := s.waf.Status(t.Context())
	simulation, _ := json.Marshal(map[string]any{"settings": config, "expected_user_id": p.UserID, "input": waf.Input{IP: "203.0.113.1", Method: "GET", Path: "/.env"}})
	w := serveAdminCommentAPI(h, cookie, p.CSRFToken, "POST", "https://example.test/api/v1/admin/plugins/waf/simulate", string(simulation), "", "https://example.test")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"action":"log"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := s.waf.Status(t.Context())
	if len(before.Events) != len(after.Events) {
		t.Fatal("simulation changed events")
	}
	invalidSimulation, _ := json.Marshal(map[string]any{"settings": config, "expected_user_id": p.UserID, "input": waf.Input{IP: "not-an-ip", Method: "GET", Path: "/"}})
	w = serveAdminCommentAPI(h, cookie, p.CSRFToken, "POST", "https://example.test/api/v1/admin/plugins/waf/simulate", string(invalidSimulation), "", "https://example.test")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "waf.input") {
		t.Fatal("invalid simulated source IP accepted", w.Code, w.Body.String())
	}
	r := httptest.NewRequest("GET", "https://example.test/.env", nil)
	r.RemoteAddr = "203.0.113.1:1234"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, r)
	after, _ = s.waf.Status(t.Context())
	if len(after.Events) != 1 || after.Events[0].Action != "log" {
		t.Fatal(after.Events)
	}
	for _, path := range []string{"/api/v1/admin/plugins/waf/status", "/api/v1/admin/plugins/waf/export"} {
		w := serveCookieRequest(h, "GET", "https://example.test"+path, nil, nil)
		if w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
}

// A real server with temporary data. Replay requests create actual WAF events;
// browser tests may mutate only this fixture's plugin configuration.
func TestWAFBrowserFixture(t *testing.T) {
	dir := os.Getenv("NEWPRESS_WAF_BROWSER_FIXTURE")
	if dir == "" {
		t.Skip("isolated browser fixture")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, h, cookie, p := newWAFHTTP(t)
	if err := s.plugins.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/search?q=hello", "/.env", "/search?q=1+union+select+password+from+users", "/search?q=%3Cscript%3Ealert(1)%3C/script%3E", "/download?file=../../etc/passwd", "/"}
	for i := 0; i < 180; i++ {
		r := httptest.NewRequest("GET", "https://example.test"+paths[i%len(paths)], nil)
		r.RemoteAddr = "203.0.113." + strconv.Itoa(10+i%8) + ":1234"
		r.Header.Set("X-Request-ID", "fixture-"+strconv.Itoa(i))
		s.waf.Inspect(r, s.clientIPs.string(r))
	}
	if os.Getenv("NEWPRESS_WAF_ATLAS_FIXTURE") == "1" {
		// Synthetic sources and operator mappings for map interactions only.
		// These addresses are never contacted and imply no real attack attribution.
		state, err := s.waf.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		state.Settings.GeoNetworks = []waf.GeoNetwork{{Network: "8.8.8.8", Country: "US"}, {Network: "223.5.5.5", Country: "CN"}, {Network: "133.242.0.1", Country: "JP"}, {Network: "5.9.0.1", Country: "DE"}, {Network: "1.1.1.1", Country: "AU"}, {Network: "51.38.0.1", Country: "FR"}, {Network: "200.160.2.3", Country: "BR"}, {Network: "103.1.0.1", Country: "SG"}}
		if _, err = s.waf.Save(t.Context(), state.Settings); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 420; i++ {
			methods := []string{"GET", "POST", "GET", "PUT", "GET", "DELETE"}
			r := httptest.NewRequest(methods[i%len(methods)], "https://example.test"+paths[i%len(paths)], nil)
			ip := state.Settings.GeoNetworks[i%len(state.Settings.GeoNetworks)].Network
			r.Header.Set("X-Request-ID", "atlas-fixture-"+strconv.Itoa(i))
			if i%11 == 0 {
				r.Header.Set("User-Agent", "sqlmap/1")
			}
			s.waf.Inspect(r, ip)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fixture/login", func(w http.ResponseWriter, r *http.Request) {
		loginCookie := *cookie
		loginCookie.Secure = false
		http.SetCookie(w, &loginCookie)
		http.Redirect(w, r, "/admin/waf/", 303)
	})
	mux.Handle("/", h)
	server := httptest.NewServer(mux)
	defer server.Close()
	s.config.PublicURL = server.URL
	data, _ := json.Marshal(map[string]any{"base": server.URL, "login": "/fixture/login", "csrf": p.CSRFToken, "owner_id": p.UserID})
	if err := os.WriteFile(filepath.Join(dir, "fixture.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Log("WAF fixture ready", server.URL)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(30 * time.Minute)
	defer deadline.Stop()
	for {
		select {
		case <-t.Context().Done():
			return
		case <-deadline.C:
			t.Fatal("fixture timeout")
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return
			}
		}
	}
}
