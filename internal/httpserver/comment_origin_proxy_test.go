package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestCommentOriginProxySubmission(t *testing.T) {
	for _, mode := range []string{"form", "json"} {
		t.Run(mode, func(t *testing.T) {
			s, handler, comments, _, _ := newCommentHTTPTestServer(t)
			if err := s.plugins.InstallBuiltin(); err != nil {
				t.Fatal(err)
			}
			if err := s.plugins.SetEnabled(plugin.CommentOrigin, true); err != nil {
				t.Fatal(err)
			}
			s.clientIPs = cdnTestResolver()
			snapshot := s.siteSettings.Snapshot()
			snapshot.Settings.Discussion.RequireLogin = false
			snapshot.Settings.Discussion.RequireModeration = false
			snapshot.Settings.Discussion.RateLimitPerTenMinutes = 20
			if _, fields, err := s.siteSettings.Save(snapshot.Revision, snapshot.Settings); err != nil || len(fields) != 0 {
				t.Fatal(fields, err)
			}
			post, err := s.repository.GetPublishedBySlug(t.Context(), "welcome-to-newpress")
			if err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct {
				name, peer, ip, source, issue, fallback string
				status                                  string
				headers                                 map[string]string
			}{
				{
					name: "direct forged headers", peer: "9.9.9.9:443", ip: "9.9.9.9", source: "tcp",
					headers: map[string]string{"X-Forwarded-For": "173.245.48.1", "CF-Connecting-IP": "8.8.8.8", "X-Real-IP": "1.1.1.1"},
				},
				{
					name: "proxy with arbitrary prefix and port", peer: "172.30.0.2:443", ip: "8.8.8.8", source: "xff",
					headers: map[string]string{"X-Forwarded-For": "unknown, 8.8.8.8:54321", "X-Real-IP": "1.1.1.1"},
				},
				{
					name: "mapped IPv4 with port", peer: "172.30.0.2:443", ip: "8.8.8.8", source: "xff",
					headers: map[string]string{"X-Forwarded-For": "[::ffff:8.8.8.8]:54321"},
				},
				{
					name: "IPv6 with port", peer: "172.30.0.2:443", ip: "2606:4700:4700::1111", source: "xff",
					headers: map[string]string{"X-Forwarded-For": "[2606:4700:4700::1111]:54321"},
				},
				{
					name: "direct Cloudflare", peer: "173.245.48.1:443", ip: "8.8.8.8", source: "cloudflare",
					headers: map[string]string{"X-Forwarded-For": "unknown", "CF-Connecting-IP": "8.8.8.8"},
				},
				{
					name: "Cloudflare through proxy", peer: "172.30.0.2:443", ip: "8.8.8.8", source: "cloudflare",
					headers: map[string]string{"X-Forwarded-For": "unknown, 173.245.48.1:443", "CF-Connecting-IP": "8.8.8.8"},
				},
				{
					name: "ESA through proxy", peer: "172.30.0.2:443", ip: "8.8.8.8", source: "esa",
					headers: map[string]string{"X-Forwarded-For": "unknown, 47.246.1.1:443", "Ali-Real-Client-IP": "8.8.8.8"},
				},
				{
					name: "EdgeOne through multiple proxies", peer: "127.0.0.1:443", ip: "8.8.8.8", source: "edgeone",
					headers: map[string]string{"X-Forwarded-For": ", 43.174.1.1:443, 172.30.0.2:8443", "EO-Connecting-IP": "8.8.8.8"},
				},
				{
					name: "Cloudflare pseudo IPv4", peer: "172.30.0.2:443", ip: "2606:4700:4700::1111", source: "cloudflare-ipv6",
					headers: map[string]string{"X-Forwarded-For": "unknown, 173.245.48.1", "CF-Connecting-IP": "240.12.34.56", "CF-Connecting-IPv6": "2606:4700:4700::1111"},
				},
				{
					name: "invalid nearest hop", peer: "172.30.0.2:443", source: "proxy", issue: "invalid_forwarded_chain", fallback: "172.30.0.2",
					headers: map[string]string{"X-Forwarded-For": "173.245.48.1, unknown", "CF-Connecting-IP": "8.8.8.8"},
				},
				{
					name: "untrusted hop before CDN", peer: "172.30.0.2:443", ip: "9.9.9.9", source: "xff",
					headers: map[string]string{"X-Forwarded-For": "173.245.48.1, 9.9.9.9:443", "CF-Connecting-IP": "8.8.8.8"},
				},
				{
					name: "panel proxy did not restore visitor", peer: "172.30.0.2:443", ip: "172.30.30.128", source: "xff", status: "local",
					headers: map[string]string{"X-Forwarded-For": "172.30.30.128", "X-Real-IP": "8.8.8.8"},
				},
				{
					name: "private hop cannot be skipped for public prefix", peer: "172.30.0.2:443", ip: "172.30.30.128", source: "xff", status: "local",
					headers: map[string]string{"X-Forwarded-For": "8.8.8.8, 172.30.30.128:443", "CF-Connecting-IP": "1.1.1.1"},
				},
				{
					name: "panel proxy restores visitor", peer: "172.30.0.2:443", ip: "8.8.8.8", source: "xff",
					headers: map[string]string{"X-Forwarded-For": "8.8.8.8"},
				},
				{
					name: "CDN header with port rejected", peer: "172.30.0.2:443", source: "cloudflare", issue: "invalid_cdn_header", fallback: "173.245.48.1",
					headers: map[string]string{"X-Forwarded-For": "unknown, 173.245.48.1:443", "CF-Connecting-IP": "8.8.8.8:443", "X-Real-IP": "1.1.1.1"},
				},
				{
					name: "missing CDN header", peer: "172.30.0.2:443", source: "edgeone", issue: "missing_cdn_header", fallback: "43.174.1.1",
					headers: map[string]string{"X-Forwarded-For": "8.8.8.8, 43.174.1.1:443"},
				},
			} {
				t.Run(test.name, func(t *testing.T) {
					token := s.commentGuard.formToken(post.ID, time.Now())
					content := "评论来源回归：" + test.name
					var request *http.Request
					if mode == "json" {
						body, err := json.Marshal(publicCommentCreateAPIRequest{FormToken: token, AuthorName: "来源测试", Email: "proxy@example.test", Content: content})
						if err != nil {
							t.Fatal(err)
						}
						request = httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/posts/welcome-to-newpress/comments", strings.NewReader(string(body)))
						request.Header.Set("Content-Type", "application/json")
					} else {
						body := url.Values{"form_token": {token}, "parent_id": {"0"}, "author_name": {"来源测试"}, "email": {"proxy@example.test"}, "content": {content}, "website": {""}}
						request = httptest.NewRequest(http.MethodPost, "https://example.test/posts/welcome-to-newpress/comments", strings.NewReader(body.Encode()))
						request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					}
					request.RemoteAddr = test.peer
					request.Header.Set("Origin", "https://example.test")
					request.Header.Set("User-Agent", "Windows NT 10.0 Chrome/131")
					for name, value := range test.headers {
						request.Header.Set(name, value)
					}
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					var id int64
					if mode == "json" {
						var created publicCommentCreateAPIResponse
						if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || response.Code != http.StatusCreated || created.Comment == nil {
							t.Fatalf("JSON submission: %d %s (%v)", response.Code, response.Body.String(), err)
						}
						id = created.Comment.ID
					} else {
						location, err := url.Parse(response.Header().Get("Location"))
						if err != nil || response.Code != http.StatusSeeOther {
							t.Fatalf("form submission: %d %.1500s (%v)", response.Code, response.Body.String(), err)
						}
						id, err = strconv.ParseInt(strings.TrimPrefix(location.Fragment, "comment-"), 10, 64)
						if err != nil {
							t.Fatal(err)
						}
					}
					record, err := s.commentOrigin.PrivateRecord(id)
					if err != nil || record.IP != test.ip || record.Source != test.source || record.SourceIssue != test.issue {
						t.Fatalf("captured source = %+v (%v)", record, err)
					}
					wantStatus := "pending"
					if test.issue != "" {
						wantStatus = "unavailable"
					}
					if test.status != "" {
						wantStatus = test.status
					}
					if record.Status != wantStatus {
						t.Fatalf("source status = %s, want %s", record.Status, wantStatus)
					}
					item, err := comments.Get(t.Context(), id)
					if err != nil {
						t.Fatal(err)
					}
					hashIP := test.ip
					if hashIP == "" {
						hashIP = test.fallback
					}
					if item.AuthorIPHash != s.commentGuard.sourceDigest(hashIP) {
						t.Fatal("comment source digest does not match the resolved visitor or rate-limit fallback")
					}
					public := s.publicCommentWithOrigin(request, item)
					if public.Origin.Device == "" || public.Origin.Location != "" {
						t.Fatalf("unexpected public badges: %+v", public.Origin)
					}
					projection, err := json.Marshal(public)
					if err != nil {
						t.Fatal(err)
					}
					for _, private := range []string{test.ip, test.fallback, test.issue, record.UA} {
						if private != "" && (strings.Contains(string(projection), private) || strings.Contains(response.Body.String(), private)) {
							t.Fatal("raw comment source leaked in a public response")
						}
					}
				})
			}
		})
	}
}
