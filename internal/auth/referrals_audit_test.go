package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

type referralAuditFixture struct {
	store               *FileUserStore
	user                User
	policy              ReferralPolicy
	userPath, auditPath string
}

// Seed legacy data before its first audit baseline so toggle tests exercise
// their own write independently of whether generation is correctly audited.
func newReferralAuditFixture(t testing.TB, hash, operation string) referralAuditFixture {
	t.Helper()
	dir := t.TempDir()
	f := referralAuditFixture{
		userPath: filepath.Join(dir, "users.json"), auditPath: filepath.Join(dir, "audit.jsonl"),
		policy: DefaultReferralPolicy(),
	}
	f.policy.Enabled = true
	var err error
	f.store, err = NewFileUserStore(f.userPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.EnsureRoles(t.Context(), BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	f.user, err = f.store.CreateUser(t.Context(), UserMutation{}, UserInput{
		Username: "referral-owner", Email: "private-owner@example.test", RoleSlugs: []string{"subscriber"},
	}, hash)
	if err != nil {
		t.Fatal(err)
	}
	if operation != "generate" {
		d, err := f.store.GenerateReferral(t.Context(), f.user.ID, f.policy, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if operation == "enable" {
			if err := f.store.SetReferralCode(t.Context(), f.user.ID, d.Codes[0].ID, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	ledger, err := audit.Open(f.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.EnsureBaselinePath(audit.FactUsers, f.userPath); err != nil {
		t.Fatal(err)
	}
	f.store, err = NewFileUserStore(f.userPath, ledger)
	if err != nil {
		t.Fatal(err)
	}
	f.user, err = f.store.GetUser(t.Context(), f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f referralAuditFixture) mutate(ctx context.Context, operation string) error {
	if operation == "generate" {
		_, err := f.store.GenerateReferral(ctx, f.user.ID, f.policy, time.Now().UTC())
		return err
	}
	return f.store.SetReferralCode(ctx, f.user.ID, f.user.Referral.Codes[0].ID, operation == "enable")
}

func TestFileReferralAuditDurability(t *testing.T) {
	hash, err := HashPassword("Referral audit fixture password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			f := newReferralAuditFixture(t, hash, operation)
			if err := f.mutate(t.Context(), operation); err != nil {
				t.Fatal(err)
			}
			changed, err := f.store.GetUser(t.Context(), f.user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(changed.Referral.Codes) != 1 || changed.Referral.Codes[0].Enabled != (operation != "disable") {
				t.Fatal("referral mutation was not published")
			}
			ledger, err := audit.Open(f.auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := ledger.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
				t.Errorf("successful referral change prevents audited startup: %v", err)
			}
			if err := ledger.EnsureBaselinePath(audit.FactUsers, f.userPath); err != nil {
				t.Errorf("referral fact no longer matches its audit baseline: %v", err)
			}
			reopened, err := NewFileUserStore(f.userPath, ledger)
			if err != nil {
				t.Fatal(err)
			}
			durable, err := reopened.GetUser(t.Context(), f.user.ID)
			if err != nil || !reflect.DeepEqual(changed, durable) {
				t.Fatal("referral state changed on reopening", err)
			}
			if !f.store.updatedAt.Equal(reopened.updatedAt) {
				t.Error("in-memory document timestamp differs from durable state")
			}
			action := "user.referral_toggled"
			if operation == "generate" {
				action = "user.referral_generated"
			}
			count := 0
			for _, record := range ledger.Records() {
				if record.Action == action && record.Phase == "commit" {
					count++
					if record.ObjectType != "user" || record.ObjectID != strconv.FormatInt(f.user.ID, 10) || record.Actor != f.user.Username {
						t.Error("referral audit has wrong owner or actor")
					}
					if record.FactHash != audit.Digest(authReadBytes(t, f.userPath)) {
						t.Error("referral audit does not describe the durable user state")
					}
				}
			}
			if count != 1 {
				t.Errorf("committed referral audit records = %d, want 1", count)
			}
			journal := authReadBytes(t, f.auditPath)
			code := changed.Referral.Codes[0]
			// ID is the bearer-code suffix, so it is sensitive too.
			for _, secret := range []string{code.ID, code.Code, RegistrationCodeHash(code.Code), hash, f.user.Email} {
				if bytes.Contains(journal, []byte(secret)) {
					t.Error("referral or account secret leaked into audit")
				}
			}
		})
	}
}

func TestFileReferralAuditUnavailableDoesNotMutate(t *testing.T) {
	hash, err := HashPassword("Referral unavailable fixture password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			f := newReferralAuditFixture(t, hash, operation)
			beforeFile := authReadBytes(t, f.userPath)
			beforeTime := f.store.updatedAt
			if err := os.Rename(f.auditPath, f.auditPath+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(f.auditPath, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := f.mutate(t.Context(), operation); err == nil {
				t.Error("referral write succeeded while its audit was unavailable")
			}
			if !bytes.Equal(beforeFile, authReadBytes(t, f.userPath)) {
				t.Error("failed audit changed the durable user document")
			}
			current, err := f.store.GetUser(t.Context(), f.user.ID)
			if err != nil || !reflect.DeepEqual(f.user, current) || !beforeTime.Equal(f.store.updatedAt) {
				t.Error("failed audit published uncommitted referral state", err)
			}
			if err := os.Remove(f.auditPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(f.auditPath+".saved", f.auditPath); err != nil {
				t.Fatal(err)
			}
			ledger, err := audit.Open(f.auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := ledger.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
				t.Error("audit recovery cannot verify the unchanged users", err)
			}
		})
	}
}

func TestFileReferralRejectedMutationLeavesAuditUnchanged(t *testing.T) {
	hash, err := HashPassword("Referral rejected fixture password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f := newReferralAuditFixture(t, hash, "disable")
	beforeFile, beforeAudit := authReadBytes(t, f.userPath), authReadBytes(t, f.auditPath)
	for _, operation := range []string{"generate", "disable", "enable"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := f.mutate(ctx, operation); !errors.Is(err, context.Canceled) {
			t.Error("canceled referral mutation returned", err)
		}
	}
	if _, err := f.store.GenerateReferral(t.Context(), f.user.ID, f.policy, time.Now().UTC()); err == nil {
		t.Error("daily generation limit was ignored")
	}
	if err := f.store.SetReferralCode(t.Context(), f.user.ID, "missing-code", true); !errors.Is(err, ErrUserNotFound) {
		t.Error("unknown code was accepted", err)
	}
	if !bytes.Equal(beforeFile, authReadBytes(t, f.userPath)) || !bytes.Equal(beforeAudit, authReadBytes(t, f.auditPath)) {
		t.Error("rejected referral mutation changed fact or audit")
	}
}

func TestFileUserStoreAuditedWriteRequiresEvent(t *testing.T) {
	hash, err := HashPassword("Missing audit event fixture password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f := newReferralAuditFixture(t, hash, "generate")
	beforeFile, beforeAudit := authReadBytes(t, f.userPath), authReadBytes(t, f.auditPath)
	candidate := cloneStoredUsers(f.store.users)
	u := candidate[f.user.ID]
	u.DisplayName = "Unaudited change"
	candidate[f.user.ID] = u
	if err := f.store.persistCandidate(t.Context(), candidate, f.store.roles, f.store.nextUserID, f.store.nextRoleID, time.Now().UTC(), nil); err == nil {
		t.Error("audited user store allowed persistence without an event")
	}
	if !bytes.Equal(beforeFile, authReadBytes(t, f.userPath)) || !bytes.Equal(beforeAudit, authReadBytes(t, f.auditPath)) {
		t.Error("missing event changed durable user or audit state")
	}
	if err := f.store.Ready(t.Context()); err != nil {
		t.Error("rejected unaudited write faulted the store", err)
	}
}
