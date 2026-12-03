package database

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

func TestPostgreSQLReferralAuditAtomicity(t *testing.T) {
	pool := isolatedSessionPool(t)
	repo := NewUserRepository(pool)
	if err := repo.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("PostgreSQL referral audit password 2026")
	if err != nil {
		t.Fatal(err)
	}
	policy := auth.DefaultReferralPolicy()
	policy.Enabled = true
	for _, failAudit := range []bool{false, true} {
		name := "commit"
		if failAudit {
			name = "audit-rejected"
			if _, err := pool.Exec(t.Context(), `CREATE FUNCTION reject_referral_audit() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'injected referral audit failure'; END $$;
				CREATE TRIGGER reject_referral_audit BEFORE INSERT ON np_audit_events FOR EACH ROW
				WHEN (NEW.action IN ('user.referral_generated','user.referral_toggled')) EXECUTE FUNCTION reject_referral_audit()`); err != nil {
				t.Fatal(err)
			}
		}
		for _, operation := range []string{"generate", "disable", "enable"} {
			t.Run(name+"/"+operation, func(t *testing.T) {
				owner, err := repo.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{
					Username: name + "-" + operation, RoleSlugs: []string{"subscriber"},
				}, hash)
				if err != nil {
					t.Fatal(err)
				}
				if operation != "generate" {
					d, err := auth.GenerateReferral(owner, policy, time.Now().UTC())
					if err != nil {
						t.Fatal(err)
					}
					d.Codes[0].Enabled = operation != "enable"
					payload, err := json.Marshal(d)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := pool.Exec(t.Context(), `UPDATE np_users SET referral=$2 WHERE id=$1`, owner.ID, payload); err != nil {
						t.Fatal(err)
					}
				}
				before, err := repo.GetUser(t.Context(), owner.ID)
				if err != nil {
					t.Fatal(err)
				}
				if operation == "generate" {
					_, err = repo.GenerateReferral(t.Context(), owner.ID, policy, time.Now().UTC())
				} else {
					err = repo.SetReferralCode(t.Context(), owner.ID, before.Referral.Codes[0].ID, operation == "enable")
				}
				if (err != nil) != failAudit {
					t.Errorf("referral error = %v; audit rejected = %v", err, failAudit)
				}
				durable, err := NewUserRepository(pool).GetUser(t.Context(), owner.ID)
				if err != nil {
					t.Fatal(err)
				}
				if failAudit {
					if !reflect.DeepEqual(before.Referral, durable.Referral) {
						t.Error("rejected audit left a committed referral mutation")
					}
				} else if len(durable.Referral.Codes) != 1 || durable.Referral.Codes[0].Enabled != (operation != "disable") {
					t.Error("successful referral mutation was not committed")
				}
				var count int
				if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM np_audit_events WHERE object_id=$1 AND action IN ('user.referral_generated','user.referral_toggled')`, strconv.FormatInt(owner.ID, 10)).Scan(&count); err != nil {
					t.Fatal(err)
				}
				want := 1
				if failAudit {
					want = 0
				}
				if count != want {
					t.Errorf("referral audit records = %d, want %d", count, want)
				}
				if count == 1 {
					var action, actor, objectType, objectID, metadata string
					if err := pool.QueryRow(t.Context(), `SELECT action,actor_label,object_type,object_id,metadata::text FROM np_audit_events WHERE object_id=$1 AND action IN ('user.referral_generated','user.referral_toggled')`, strconv.FormatInt(owner.ID, 10)).Scan(&action, &actor, &objectType, &objectID, &metadata); err != nil {
						t.Fatal(err)
					}
					wantAction := "user.referral_toggled"
					if operation == "generate" {
						wantAction = "user.referral_generated"
					}
					if action != wantAction || actor != owner.Username || objectType != "user" || objectID != strconv.FormatInt(owner.ID, 10) {
						t.Error("referral event has wrong action, actor or owner")
					}
					code := durable.Referral.Codes[0]
					for _, secret := range []string{code.ID, code.Code, auth.RegistrationCodeHash(code.Code), hash} {
						if strings.Contains(action+actor+objectType+objectID+metadata, secret) {
							t.Error("referral audit contains a secret")
						}
					}
				}
			})
		}
	}
}
