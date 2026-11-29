package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"newpress.local/newpress/internal/config"
)

func TestRequestOriginDefaultPorts(t *testing.T) {
	for _, tc := range []struct {
		name, publicURL, origin string
		allowed                 bool
	}{
		{"configured HTTPS default", "https://example.test:443", "https://example.test", true},
		{"explicit HTTPS source", "https://example.test", "https://example.test:443", true},
		{"configured HTTP default", "http://localhost:80", "http://localhost", true},
		{"explicit HTTP source", "http://localhost", "http://localhost:80", true},
		{"IPv6 default port", "https://[::1]:443", "https://[::1]", true},
		{"custom port", "https://example.test:8443", "https://example.test:8443", true},
		{"different port", "https://example.test:8443", "https://example.test", false},
		{"wrong source port", "https://example.test", "https://example.test:8443", false},
		{"different scheme", "https://example.test:443", "http://example.test:443", false},
		{"different host", "https://example.test:443", "https://attacker.test", false},
		{"empty explicit port", "https://example.test", "https://example.test:", false},
	} {
		for _, header := range []string{"Origin", "Referer"} {
			t.Run(tc.name+"/"+header, func(t *testing.T) {
				s := &Server{config: config.Config{PublicURL: tc.publicURL}}
				r := httptest.NewRequest(http.MethodPost, tc.publicURL+"/api/v1/social/access/register", nil)
				value := tc.origin
				if header == "Referer" {
					value += "/posts/example"
				}
				r.Header.Set(header, value)
				if got := s.sameOriginPublicWrite(r); got != tc.allowed {
					t.Fatalf("public source allowed = %t, want %t", got, tc.allowed)
				}
				// The same rules apply when the request URL supplies the origin.
				s.config.PublicURL = ""
				if got := s.sameOriginPublicWrite(r); got != tc.allowed {
					t.Fatalf("request source allowed = %t, want %t", got, tc.allowed)
				}
			})
		}
	}
}
