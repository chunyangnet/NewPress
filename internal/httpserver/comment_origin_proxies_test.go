package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/commentorigin"
	"newpress.local/newpress/internal/plugin"
)

func TestCommentOriginProxyDetectionOnlySuggestsNearestPrivateHost(t *testing.T) {
	s := &Server{clientIPs: cdnTestResolver()}
	for _, test := range []struct {
		name, peer, xff, configured, suggested, address string
		reliable                                        bool
	}{
		{"panel proxy", "172.30.0.2:80", "8.8.8.8, 172.30.30.128", "", "172.30.30.128", "8.8.8.8", true},
		{"saved panel", "172.30.0.2:80", "8.8.8.8, 172.30.30.128", "172.30.30.128", "", "8.8.8.8", true},
		{"public prefix remains untrusted", "172.30.0.2:80", "1.1.1.1, 9.9.9.9, 172.30.30.128", "", "172.30.30.128", "9.9.9.9", true},
		{"arbitrary prefix", "172.30.0.2:80", "unknown, 8.8.8.8, 172.30.30.128", "", "172.30.30.128", "8.8.8.8", true},
		{"untrusted public peer", "9.9.9.9:80", "8.8.8.8, 172.30.30.128", "", "", "9.9.9.9", true},
		{"two missing proxies", "172.30.0.2:80", "8.8.8.8, 10.0.0.9, 172.30.30.128", "", "172.30.30.128", "10.0.0.9", false},
		{"direct panel", "172.30.30.128:80", "8.8.8.8", "", "172.30.30.128", "8.8.8.8", true},
		{"IPv6 panel", "172.30.0.2:80", "[2606:4700:4700::1111]:80, [fd00::128]:80", "", "fd00::128", "2606:4700:4700::1111", true},
		{"overwritten visitor", "172.30.0.2:80", "172.30.30.128", "", "172.30.30.128", "", false},
		{"malformed chain", "172.30.0.2:80", "8.8.8.8, unknown", "", "", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "https://example.test/", nil)
			r.RemoteAddr = test.peer
			r.Header.Set("X-Forwarded-For", test.xff)
			r.Header.Set("X-Real-IP", "1.1.1.1")
			view, err := s.checkCommentOriginProxy(r, test.configured)
			if err != nil || view.InputProxies != test.configured || view.SuggestedProxy != test.suggested || view.Diagnostic.Address != test.address || view.Diagnostic.Reliable != test.reliable {
				t.Fatalf("proxy check = %+v (%v)", view, err)
			}
			if test.name == "overwritten visitor" && !strings.Contains(view.Diagnostic.Detail, "没有访客地址") {
				t.Fatal("lost forwarded chain was reported as recoverable")
			}
		})
	}
	if _, err := s.commentOriginResolverFor("173.245.48.1"); err == nil {
		t.Fatal("configured CDN was accepted as a generic proxy")
	}
}

func TestCommentOriginProxySettingAppliesLiveAndSurvivesRestart(t *testing.T) {
	s, handler, comments, cookie, principal := newCommentHTTPTestServer(t)
	if err := s.plugins.InstallBuiltin(); err != nil {
		t.Fatal(err)
	}
	if err := s.plugins.SetEnabled(plugin.CommentOrigin, true); err != nil {
		t.Fatal(err)
	}
	s.clientIPs = newClientIPResolver([]netip.Prefix{netip.MustParsePrefix("172.30.30.2/32")})
	request := func(method, path, body string, authenticated bool) *http.Request {
		r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body))
		r.RemoteAddr = "172.30.30.2:80"
		r.Header.Set("X-Forwarded-For", "8.8.8.8, 172.30.30.128")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://example.test")
		if authenticated {
			r.AddCookie(cookie)
			r.Header.Set("X-CSRF-Token", principal.CSRFToken)
		}
		return r
	}
	checkBody, _ := json.Marshal(map[string]any{"trusted_proxies": "", "expected_user_id": principal.UserID})
	const checkPath = "/api/v1/admin/plugins/comment-origin/proxy-check"
	for _, authenticated := range []bool{false, true} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request(http.MethodPost, checkPath, string(checkBody), authenticated))
		if !authenticated {
			if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "8.8.8.8") || strings.Contains(w.Body.String(), "172.30.30.128") {
				t.Fatal("unauthenticated source detection disclosed addresses")
			}
			continue
		}
		var result originProxyCheck
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || result.SuggestedProxy != "172.30.30.128" || result.Diagnostic.Address != "8.8.8.8" {
			t.Fatalf("proxy detection: %d %s (%v)", w.Code, w.Body.String(), err)
		}
	}
	settings, err := s.commentOrigin.Settings()
	if err != nil || settings.TrustedProxies != "" || settings.Version != 1 {
		t.Fatal("read-only detection persisted proxy trust")
	}
	settings.TrustedProxies = "172.30.30.128"
	body, _ := json.Marshal(map[string]any{"settings": settings, "expected_user_id": principal.UserID})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request(http.MethodPut, "/api/v1/admin/plugins/comment-origin/settings", string(body), true))
	var receipt struct {
		Settings commentorigin.Settings `json:"settings"`
		Source   clientIPDiagnostic     `json:"client_source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || w.Code != http.StatusOK || receipt.Settings.TrustedProxies != settings.TrustedProxies || !receipt.Source.Reliable || receipt.Source.Address != "8.8.8.8" {
		t.Fatalf("proxy save: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	for _, restarted := range []bool{false, true} {
		if restarted {
			s.commentOrigin = commentorigin.New(s.plugins)
		}
		r := request(http.MethodGet, "/admin/plugins/comment-origin/", "", true)
		if got := s.clientIPDiagnostic(r, true); !got.Reliable || got.Address != "8.8.8.8" {
			t.Fatalf("saved proxy not applied: %+v", got)
		}
		item, err := comments.Create(t.Context(), comment.CreateInput{PostID: 1, AuthorName: "Panel visitor", AuthorEmail: "panel@example.test", ContentSource: "代理设置生效验证", Status: comment.StatusApproved})
		if err != nil {
			t.Fatal(err)
		}
		s.captureCommentOrigin(r, item.ID)
		record, err := s.commentOrigin.PrivateRecord(item.ID)
		if err != nil || record.IP != "8.8.8.8" || record.Source != "xff" || record.Status != "pending" {
			t.Fatalf("comment captured proxy rather than visitor: %+v (%v)", record, err)
		}
		if got := s.clientIPs.string(r); got != "172.30.30.128" {
			t.Fatal("plugin proxy setting changed global authentication trust")
		}
	}
	preview := request(http.MethodGet, "/admin/", "", false)
	preview.Host = "localhost"
	preview.Header.Set("X-Forwarded-For", "127.0.0.1, 172.30.30.128")
	if s.isLoopbackRequest(preview) {
		t.Fatal("comment proxy configuration granted unauthenticated admin preview")
	}
	settings, _ = s.commentOrigin.Settings()
	settings.TrustedProxies = ""
	if _, err := s.commentOrigin.Save(settings, false); err != nil {
		t.Fatal(err)
	}
	if got := s.clientIPDiagnostic(request(http.MethodGet, "/", "", true), true); got.Reliable || got.Address != "172.30.30.128" {
		t.Fatalf("cleared proxy trust remained effective: %+v", got)
	}
}

func TestCommentOriginProxyCheckAuthorization(t *testing.T) {
	s, handler, _, cookie, principal := newCommentHTTPTestServer(t)
	if err := s.plugins.InstallBuiltin(); err != nil {
		t.Fatal(err)
	}
	s.clientIPs = newClientIPResolver([]netip.Prefix{netip.MustParsePrefix("172.30.30.2/32")})
	for _, test := range []struct {
		name, csrf, origin string
		userID             int64
		status             int
	}{
		{"missing CSRF", "", "https://example.test", principal.UserID, http.StatusForbidden},
		{"foreign origin", principal.CSRFToken, "https://attacker.test", principal.UserID, http.StatusForbidden},
		{"changed identity", principal.CSRFToken, "https://example.test", principal.UserID + 1, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"trusted_proxies": "", "expected_user_id": test.userID})
			w := serveAdminCommentAPI(handler, cookie, test.csrf, http.MethodPost, "https://example.test/api/v1/admin/plugins/comment-origin/proxy-check", string(body), "", test.origin)
			if w.Code != test.status || strings.Contains(w.Body.String(), "suggested_proxy") {
				t.Fatalf("unauthorized diagnostic: %d %s", w.Code, w.Body.String())
			}
		})
	}
	_, _, _, restrictedCookie, restricted := dashboardAuthorityIdentity(t, s, []string{auth.CapabilityAdminAccess, auth.CapabilityPluginsManage})
	body, _ := json.Marshal(map[string]any{"trusted_proxies": "", "expected_user_id": restricted.UserID})
	w := serveAdminCommentAPI(handler, restrictedCookie, restricted.CSRFToken, http.MethodPost, "https://example.test/api/v1/admin/plugins/comment-origin/proxy-check", string(body), "", "https://example.test")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "评论审核权限") {
		t.Fatalf("plugin-only user can inspect private source: %d %s", w.Code, w.Body.String())
	}
	page := serveCommentRequest(handler, restrictedCookie, http.MethodGet, "https://example.test/admin/plugins/comment-origin/", "", "", "8.8.8.8:80")
	if page.Code != http.StatusOK || strings.Contains(page.Body.String(), "data-origin-proxy-detect") || strings.Contains(page.Body.String(), "8.8.8.8") {
		t.Fatal("proxy detection control or private address leaked without moderation permission")
	}
}
