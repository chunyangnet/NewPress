package httpserver

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

func TestReferralLinksOpenRegistrationPage(t *testing.T) {
	s, handler, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
	policy := site.DefaultRegistrationPolicy()
	referrals := auth.DefaultReferralPolicy()
	referrals.Enabled = true
	policy.Referral = &referrals
	setEnhancedRegistration(t, s, "invite", policy)
	generated, err := manager.GenerateReferral(t.Context(), owner.UserID, referrals)
	if err != nil {
		t.Fatal(err)
	}
	response := serveContentAPI(handler, ownerCookie, http.MethodGet, "https://example.test/api/v1/social/referrals", "", nil)
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	var data struct {
		Items []struct {
			Code string `json:"code"`
			URL  string `json:"url"`
		} `json:"items"`
	}
	decodeAPIResponse(t, response, &data)
	if len(data.Items) != 1 || data.Items[0].Code != generated.Codes[0].Code {
		t.Fatalf("generated invitation missing: %+v", data.Items)
	}
	link, err := url.Parse(data.Items[0].URL)
	if err != nil || link.Query().Get("invite") != data.Items[0].Code {
		t.Fatalf("invalid invitation URL: %q (%v)", data.Items[0].URL, err)
	}
	for _, test := range []struct {
		name   string
		target string
		status int
	}{
		{"generated invitation", link.String(), http.StatusOK},
		{"invitation with explicit flow", link.String() + "&flow=register", http.StatusOK},
		{"duplicate invitation", link.String() + "&invite=another-code", http.StatusBadRequest},
		{"duplicate flow", link.String() + "&flow=register&flow=login", http.StatusBadRequest},
		{"unknown parameter", link.String() + "&unexpected=value", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			page := serveContentAPI(handler, nil, http.MethodGet, test.target, "", nil)
			if page.Code != test.status {
				t.Fatalf("want %d, got %d: %s", test.status, page.Code, page.Body.String())
			}
			if test.status == http.StatusOK {
				if !strings.Contains(page.Body.String(), "data-access-register") || page.Header().Get("X-Robots-Tag") != "noindex, nofollow, noarchive" {
					t.Fatal("invitation did not open the private registration page")
				}
			} else if !strings.Contains(page.Body.String(), "request.invalid_query") {
				t.Fatal("unexpected query rejection", page.Body.String())
			}
		})
	}
}
