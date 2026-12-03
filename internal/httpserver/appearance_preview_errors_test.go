package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAppearancePreviewErrorAuthority(t *testing.T) {
	for _, kind := range []string{"malformed", "duplicate-csrf", "invalid-setting"} {
		for _, change := range []string{"logout", "cancel", "allowed"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, h, manager, _, _, cookie, owner := newProfileCommitServer(t)
				form := url.Values{"csrf_token": {owner.CSRFToken}}
				for k, v := range s.themes.SettingsSnapshot().Values {
					form.Set(k, fmt.Sprint(v))
				}
				want := 400
				if kind == "duplicate-csrf" {
					form.Add("csrf_token", owner.CSRFToken)
					want = 403
				}
				if kind == "invalid-setting" {
					form.Set("paper_color", "invalid")
					want = 422
				}
				body := form.Encode()
				if kind == "malformed" {
					body = "invalid=%zz"
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := httptest.NewRequest(http.MethodPost, "https://example.test/admin/appearance/preview/?page=home", strings.NewReader(body)).WithContext(ctx)
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("Origin", "https://example.test")
				r.AddCookie(cookie)
				reached := false
				r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
					reached = true
					if change == "cancel" {
						cancel()
					}
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					}
				}}
				w, aborted := serveWriteAuthorityRequest(t, h, r)
				if !reached {
					t.Fatal("body boundary missing")
				}
				if change == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("cancelled validation returned a response", w.Code, aborted)
					}
					return
				}
				if change == "logout" {
					want = 303
				}
				if aborted || w.Code != want || strings.Contains(w.Body.String(), `"html"`) {
					t.Fatal("unexpected preview validation result", w.Code, aborted)
				}
				if change == "logout" && strings.Contains(w.Body.String(), `"fields"`) {
					t.Fatal("validation fields returned to revoked reader")
				}
			})
		}
	}
}
