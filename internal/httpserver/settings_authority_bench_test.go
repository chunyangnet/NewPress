package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"newpress.local/newpress/internal/auth"
)

// Isolates settings result serialization and real in-memory session checks.
// Excludes middleware, users database, settings persistence and network I/O.
func BenchmarkSettingsMutationResponse(b *testing.B) {
	const password = "Settings response benchmark password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		b.Fatal(err)
	}
	manager, err := auth.New(auth.Config{Username: "bench", PasswordHash: hash})
	if err != nil {
		b.Fatal(err)
	}
	token, actor, err := manager.AuthenticateContext(b.Context(), "settings-bench", "bench", password)
	if err != nil {
		b.Fatal(err)
	}
	s := &Server{auth: manager}
	for _, kind := range []string{"redirect", "json"} {
		r := httptest.NewRequest(http.MethodPost, "https://example.test/admin/settings/", nil)
		if kind == "json" {
			r = httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/registration-codes/policy", nil)
			r.Header.Set("X-CSRF-Token", actor.CSRFToken)
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: token, ok: true}))
		r = r.WithContext(s.settingsWriteContext(r, auth.CapabilitySettingsManage, actor.CSRFToken))
		value := map[string]any{"revision": "settings-benchmark", "mode": "required", "code_url": "/get-code/"}
		for _, mode := range []string{"entry-only", "guarded"} {
			b.Run(kind+"/"+mode, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					w := httptest.NewRecorder()
					if kind == "redirect" {
						if mode == "entry-only" {
							http.Redirect(w, r, "/admin/settings/?notice=saved", http.StatusSeeOther)
						} else {
							s.redirectSettingsWrite(w, r, "/admin/settings/?notice=saved")
						}
					} else {
						if mode == "entry-only" {
							writeJSON(w, 200, value)
						} else {
							s.writeSettingsJSON(w, r, 200, value)
						}
					}
					if w.Code != 200 && w.Code != 303 {
						b.Fatal(w.Code)
					}
				}
			})
		}
	}
}
