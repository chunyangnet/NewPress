package httpserver

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"newpress.local/newpress/internal/plugin"
)

func TestClientIPDiagnosticDistinguishesNonpublicSources(t *testing.T) {
	s := &Server{clientIPs: newClientIPResolver([]netip.Prefix{netip.MustParsePrefix("172.30.30.2/32")})}
	for _, test := range []struct {
		name, peer, xff, address, method string
		public                           bool
	}{
		{"public direct", "8.8.8.8:443", "", "8.8.8.8", "直接连接", true},
		{"public forwarded", "172.30.30.2:443", "8.8.8.8", "8.8.8.8", "可信代理转发", true},
		{"public IPv6 forwarded", "172.30.30.2:443", "[2606:4700:4700::1111]:443", "2606:4700:4700::1111", "可信代理转发", true},
		{"panel proxy without restored visitor", "172.30.30.2:443", "172.30.30.128", "172.30.30.128", "代理转发 · 非公网地址", false},
		{"private hop stops before public prefix", "172.30.30.2:443", "8.8.8.8, 172.30.30.128:443", "172.30.30.128", "代理转发 · 非公网地址", false},
		{"mapped private forwarded", "172.30.30.2:443", "[::ffff:172.30.30.128]:443", "172.30.30.128", "代理转发 · 非公网地址", false},
		{"private IPv6 forwarded", "172.30.30.2:443", "[fd00::128]:443", "fd00::128", "代理转发 · 非公网地址", false},
		{"shared address forwarded", "172.30.30.2:443", "100.64.1.1", "100.64.1.1", "代理转发 · 非公网地址", false},
		{"reserved address forwarded", "172.30.30.2:443", "192.0.2.1", "192.0.2.1", "代理转发 · 非公网地址", false},
		{"private direct ignores public header", "172.30.30.128:443", "8.8.8.8", "172.30.30.128", "直接连接 · 非公网地址", false},
		{"loopback direct", "127.0.0.1:443", "", "127.0.0.1", "直接连接 · 非公网地址", false},
		{"loopback forwarded", "172.30.30.2:443", "::1", "::1", "代理转发 · 非公网地址", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/plugins/comment-origin/", nil)
			r.RemoteAddr = test.peer
			if test.xff != "" {
				r.Header.Set("X-Forwarded-For", test.xff)
			}
			r.Header.Set("X-Real-IP", "1.1.1.1")
			r.Header.Set("CF-Connecting-IP", "1.1.1.1")
			for _, showAddress := range []bool{true, false} {
				got := s.clientIPDiagnostic(r, showAddress)
				if got.Method != test.method || got.Reliable != test.public {
					t.Fatalf("diagnostic = %+v", got)
				}
				if showAddress && got.Address != test.address {
					t.Fatalf("missing authorized diagnostic address: %+v", got)
				}
				if !showAddress && (got.Address != "" || strings.Contains(got.Detail+got.Method+got.Trust, test.address)) {
					t.Fatalf("private source disclosed without permission: %+v", got)
				}
				if !test.public && (!strings.Contains(got.Detail, "不查询归属地") || strings.Contains(got.Detail, "通过已配置的来源规则")) {
					t.Fatalf("nonpublic source reported as a successful visitor check: %+v", got)
				}
			}
			// A local address remains usable for rate limiting and local preview;
			// availability for geolocation must not change the proxy trust boundary.
			resolved := s.clientIPs.resolve(r)
			if !resolved.Reliable || resolved.Address.String() != test.address || resolved.Issue != "" {
				t.Fatalf("diagnostic changed source resolution: %+v", resolved)
			}
		})
	}
}

func TestCommentOriginAdminWarnsAboutPanelProxyAddress(t *testing.T) {
	s, handler, _, cookie, _ := newCommentHTTPTestServer(t)
	if err := s.plugins.InstallBuiltin(); err != nil {
		t.Fatal(err)
	}
	if err := s.plugins.SetEnabled(plugin.CommentOrigin, true); err != nil {
		t.Fatal(err)
	}
	s.config.TrustedProxyCIDRs = []netip.Prefix{netip.MustParsePrefix("172.30.30.2/32")}
	s.clientIPs = newClientIPResolver(s.config.TrustedProxyCIDRs)
	r := httptest.NewRequest(http.MethodGet, "https://example.test/admin/plugins/comment-origin/", nil)
	r.RemoteAddr = "172.30.30.2:443"
	r.Header.Set("X-Forwarded-For", "172.30.30.128")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("diagnostic page response: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{`class="plugin-source-check" data-reliable="false"`, "代理转发 · 非公网地址", "172.30.30.128", "不查询归属地", "本地代理 1 段"} {
		if !strings.Contains(body, want) {
			t.Errorf("diagnostic page missing %q", want)
		}
	}
	if strings.Contains(body, "当前请求通过已配置的来源规则") {
		t.Fatal("panel proxy address displayed as a verified visitor")
	}
}
