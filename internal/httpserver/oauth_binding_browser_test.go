package httpserver

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"newpress.local/newpress/internal/auth"
)

// This opt-in regression needs the repository's installed Playwright browser.
// Both sites and every credential are disposable; OAuth HTTP is intercepted.
func TestOAuthBindingCrossSiteBrowser(t *testing.T) {
	if os.Getenv("NEWPRESS_OAUTH_BROWSER") != "1" {
		t.Skip("set NEWPRESS_OAUTH_BROWSER=1 to run the real browser cookie regression")
	}
	s, handler, manager, _, _, owner := newPersistentAdminTestServer(t)
	user, cookie, principal := createAndLoginTestUser(t, manager, owner, "browser-binding", "browser-binding@example.test", "Browser", "subscriber")
	configureTestLoginProvider(t, s, "github", "browser-client", "browser-secret")
	s.registration.client = &http.Client{Transport: oauthTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case oauthEndpoints["github"].Token:
			return oauthTestResponse(`{"access_token":"fixture-only"}`), nil
		case oauthEndpoints["github"].User:
			return oauthTestResponse(`{"id":1234,"name":"Browser fixture"}`), nil
		default:
			return nil, fmt.Errorf("unexpected fixture OAuth endpoint")
		}
	})}
	var crossSiteCallbacks atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_fixture/login", func(w http.ResponseWriter, r *http.Request) {
		s.setAdminCookie(w, cookie.Value)
		if r.URL.Query().Get("legacy") == "1" {
			w.Header().Del("Set-Cookie")
			http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: cookie.Value, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 3600})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><title>Isolated account binding</title><meta name="csrf" content="%s"><button id="bind">Bind test provider</button><script src="/_fixture/start.js"></script>`, html.EscapeString(principal.CSRFToken))
	})
	mux.HandleFunc("GET /account/", func(w http.ResponseWriter, r *http.Request) {
		current, err := manager.GetUser(r.Context(), user.ID)
		if err != nil || current.OAuthBindings["github"] == "" {
			http.Error(w, "binding missing", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><title>Binding complete</title><p>Bound</p>")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/github/callback" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			crossSiteCallbacks.Add(1)
		}
		handler.ServeHTTP(w, r)
	})
	app := httptest.NewServer(mux)
	defer app.Close()
	s.config.PublicURL = app.URL
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		callback := app.URL + "/auth/github/callback?code=fixture&state=" + url.QueryEscape(r.URL.Query().Get("state"))
		fmt.Fprintf(w, `<!doctype html><title>Isolated OAuth provider</title><a id="approve" href="%s">Approve</a>`, html.EscapeString(callback))
	}))
	defer provider.Close()
	providerURL := strings.Replace(provider.URL, "127.0.0.1", "localhost", 1)
	providerJSON, _ := json.Marshal(providerURL)
	mux.HandleFunc("GET /_fixture/start.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		fmt.Fprintf(w, `document.querySelector('#bind').onclick = async () => {
const response = await fetch('/api/v1/social/oauth-bindings/github/start', {method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name=csrf]').content}, body:'{}'});
if (!response.ok) throw new Error('Binding start failed');
const result = await response.json();
location.assign(%s + '/approve?state=' + encodeURIComponent(new URL(result.url).searchParams.get('state')));
};`, providerJSON)
	})
	fixture, err := json.Marshal(map[string]string{"app": app.URL, "provider": providerURL, "cookie": auth.CookieName})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fixture.json")
	if err = os.WriteFile(path, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "node", "scripts/verify_oauth_binding_browser.mjs", path)
	command.Dir = filepath.Join("..", "..")
	output, err := command.CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatal("browser cookie regression", err)
	}
	if crossSiteCallbacks.Load() < 2 {
		t.Fatal("the browser did not exercise cross-site callbacks for both cookie policies")
	}
}
