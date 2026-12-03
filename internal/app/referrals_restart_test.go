package app

import (
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/config"
)

func TestLocalAppReopensAfterReferralMutation(t *testing.T) {
	hash, err := auth.HashPassword("App referral restart password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			cfg := config.Config{
				Address: "127.0.0.1:0", DataDir: t.TempDir(), ThemesDir: isolatedThemes(t), PluginsDir: t.TempDir(), ActiveTheme: "chunnel",
				SiteTitle: "Referral restart", SiteTagline: "Referral restart", PublicURL: "http://127.0.0.1:8080",
				AdminUsername: "owner", AdminPassHash: hash, AdminEmail: "owner@example.test", AdminDisplayName: "Owner", AdminLocale: "zh-CN",
			}
			userPath := filepath.Join(cfg.DataDir, "users.json")
			users, err := auth.NewFileUserStore(userPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := users.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
				t.Fatal(err)
			}
			owner, err := users.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{
				Username: "owner", RoleSlugs: []string{"administrator"},
			}, hash)
			if err != nil {
				t.Fatal(err)
			}
			policy := auth.DefaultReferralPolicy()
			policy.Enabled = true
			var codeID string
			// Each toggle starts from an independently anchored legacy code.
			if operation != "generate" {
				d, err := users.GenerateReferral(t.Context(), owner.ID, policy, time.Now().UTC())
				if err != nil {
					t.Fatal(err)
				}
				codeID = d.Codes[0].ID
				if operation == "enable" {
					if err := users.SetReferralCode(t.Context(), owner.ID, codeID, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			first, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal("initial app boot", err)
			}
			first.Close()

			// Use the persisted stores between boots without running background
			// workers or needing an HTTP listener to test startup verification.
			ledger, err := audit.Open(filepath.Join(cfg.DataDir, "audit.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			users, err = auth.NewFileUserStore(userPath, ledger)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "generate" {
				_, err = users.GenerateReferral(t.Context(), owner.ID, policy, time.Now().UTC())
			} else {
				err = users.SetReferralCode(t.Context(), owner.ID, codeID, operation == "enable")
			}
			if err != nil {
				t.Fatal("referral mutation", err)
			}
			second, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal("successful referral mutation prevents application restart", err)
			}
			defer second.Close()
			if err := second.serverReadyForTest(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
