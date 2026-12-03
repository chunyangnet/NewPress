package httpserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

func TestReferralHTTPAuditedPersistence(t *testing.T) {
	const password = "Audited referral HTTP password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			s, handler, _, _, _, _ := newPersistentAdminTestServer(t)
			dir := t.TempDir()
			userPath, auditPath := filepath.Join(dir, "users.json"), filepath.Join(dir, "audit.jsonl")
			store, err := auth.NewFileUserStore(userPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
				t.Fatal(err)
			}
			owner, err := store.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "referral-http", RoleSlugs: []string{"subscriber"}}, hash)
			if err != nil {
				t.Fatal(err)
			}
			policy := auth.DefaultReferralPolicy()
			policy.Enabled = true
			var codeID string
			if operation != "generate" {
				d, err := store.GenerateReferral(t.Context(), owner.ID, policy, time.Now().UTC())
				if err != nil {
					t.Fatal(err)
				}
				codeID = d.Codes[0].ID
				if operation == "enable" {
					if err := store.SetReferralCode(t.Context(), owner.ID, codeID, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			ledger, err := audit.Open(auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := ledger.EnsureBaselinePath(audit.FactUsers, userPath); err != nil {
				t.Fatal(err)
			}
			store, err = auth.NewFileUserStore(userPath, ledger)
			if err != nil {
				t.Fatal(err)
			}
			s.auth, err = auth.NewWithContext(t.Context(), auth.Config{Users: store, AbsoluteTTL: time.Hour, IdleTTL: 15 * time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			token, principal, err := s.auth.AuthenticateContext(t.Context(), "referral-http-test", owner.Username, password)
			if err != nil {
				t.Fatal(err)
			}
			cookie := &http.Cookie{Name: auth.CookieName, Value: token}
			settings := site.DefaultRegistrationPolicy()
			settings.Referral = &policy
			setEnhancedRegistration(t, s, "open", settings)
			body := map[string]any{"action": "generate"}
			if operation != "generate" {
				body = map[string]any{"action": "toggle", "id": codeID, "enabled": operation == "enable"}
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			response := serveContentAPI(handler, cookie, "POST", "https://example.test/api/v1/social/referrals", string(encoded), authenticatedAPIHeaders(principal))
			if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("referral HTTP mutation returned %d", response.Code)
			}
			var result struct {
				OK    bool `json:"ok"`
				Items []struct {
					ID      string `json:"id"`
					Enabled bool   `json:"enabled"`
				} `json:"items"`
			}
			decodeAPIResponse(t, response, &result)
			if !result.OK || len(result.Items) != 1 || result.Items[0].Enabled != (operation != "disable") {
				t.Fatal("HTTP response did not publish the referral mutation")
			}
			reopened, err := audit.Open(auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.ResolvePaths(map[string]string{audit.FactUsers: userPath}); err != nil {
				t.Error("successful HTTP response left users that fail startup verification", err)
			}

			// A subsequent write must surface audit unavailability and leave
			// the previously acknowledged user document intact.
			before, err := os.ReadFile(userPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(auditPath, auditPath+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(auditPath, 0o700); err != nil {
				t.Fatal(err)
			}
			encoded, err = json.Marshal(map[string]any{"action": "toggle", "id": result.Items[0].ID, "enabled": operation == "disable"})
			if err != nil {
				t.Fatal(err)
			}
			response = serveContentAPI(handler, cookie, "POST", "https://example.test/api/v1/social/referrals", string(encoded), authenticatedAPIHeaders(principal))
			if response.Code < 500 {
				t.Errorf("audit-unavailable referral write returned HTTP %d", response.Code)
			}
			after, err := os.ReadFile(userPath)
			if err != nil || !bytes.Equal(before, after) {
				t.Error("audit-unavailable HTTP write changed the durable user state", err)
			}
		})
	}
}
