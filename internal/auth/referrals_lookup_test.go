package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Persist unique synthetic codes and reopen, exercising the same legacy-file
// initialization path as production. Fixture construction is outside timing.
func referralLookupStore(t testing.TB, hash string, size int, duplicate bool) (*FileUserStore, ReferralPolicy) {
	t.Helper()
	f := newReferralAuditFixture(t, hash, "disable")
	f.store.audit = nil
	for id := int64(1); id <= int64(size); id++ {
		u := f.store.users[f.user.ID]
		u.ID, u.Username, u.Email = id, fmt.Sprintf("lookup-owner-%d", id), ""
		u.Referral = CloneReferral(u.Referral)
		u.Referral.Codes[0].ID = fmt.Sprintf("%043d", id)
		u.Referral.Codes[0].Code = "I-" + u.Referral.Codes[0].ID
		if duplicate && id == int64(size) {
			u.Referral.Codes[0] = f.store.users[1].Referral.Codes[0]
		}
		f.store.users[id] = u
	}
	f.store.nextUserID = int64(size) + 1
	if err := f.store.persistCandidate(t.Context(), f.store.users, f.store.roles, f.store.nextUserID, f.store.nextRoleID, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	s, err := NewFileUserStore(f.userPath)
	if err != nil {
		t.Fatal(err)
	}
	return s, f.policy
}

func TestFileReferralLookupDoesNotHashEveryOwner(t *testing.T) {
	hash, err := HashPassword("Referral indexed lookup password 2026")
	if err != nil {
		t.Fatal(err)
	}
	allocs := make([]float64, 2)
	for i, size := range []int{1, 1000} {
		s, policy := referralLookupStore(t, hash, size, false)
		input := UserInput{ReferralHash: RegistrationCodeHash("I-no-such-code"), ReferralPolicy: policy}
		allocs[i] = testing.AllocsPerRun(5, func() {
			if err := s.applyReferral(s.users, s.nextUserID, input, time.Now().UTC()); err == nil {
				t.Fatal("unknown referral accepted")
			}
		})
	}
	if allocs[1] > allocs[0]+16 {
		t.Fatalf("referral lookup hashes unrelated accounts: 1 owner=%.0f allocations, 1000 owners=%.0f", allocs[0], allocs[1])
	}
}

func TestFileReferralAmbiguousLegacyCodeRejected(t *testing.T) {
	hash, err := HashPassword("Ambiguous legacy referral password 2026")
	if err != nil {
		t.Fatal(err)
	}
	s, policy := referralLookupStore(t, hash, 2, true)
	before, err := json.Marshal(s.users)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateUser(t.Context(), UserMutation{}, UserInput{
		Username: "ambiguous-invitee", RoleSlugs: []string{"subscriber"},
		ReferralHash: RegistrationCodeHash(s.users[1].Referral.Codes[0].Code), ReferralPolicy: policy,
	}, hash)
	var validation *UserValidationError
	if !errors.As(err, &validation) || validation.Fields["invitation_code"] == "" {
		t.Fatal("ambiguous code silently picked an owner", err)
	}
	after, _ := json.Marshal(s.users)
	if !bytes.Equal(before, after) {
		t.Fatal("ambiguous code changed users or usage")
	}
}

func TestReferralAttributionRejectsDuplicateCodeWithinOwner(t *testing.T) {
	now := time.Now().UTC()
	policy := DefaultReferralPolicy()
	policy.Enabled = true
	u := User{ID: 1, Status: UserStatusActive, CreatedAt: now.Add(-time.Hour)}
	d, err := GenerateReferral(u, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	u.Referral = d
	u.Referral.Codes = append(u.Referral.Codes, d.Codes[0])
	if _, _, err := ReferralAttribution(u, RegistrationCodeHash(d.Codes[0].Code), policy, now); err == nil {
		t.Fatal("duplicate code silently selected its first usage counter")
	}
}

func TestFileReferralLookupLifecycle(t *testing.T) {
	hash, err := HashPassword("Referral lookup lifecycle password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f := newReferralAuditFixture(t, hash, "generate")
	// An audit rejection must not publish the generated code into a lookup.
	ctx := WithWriteAuthorization(t.Context(), func(context.Context) error { return ErrSessionForbidden })
	if _, err := f.store.GenerateReferral(ctx, f.user.ID, f.policy, time.Now().UTC()); !errors.Is(err, ErrSessionForbidden) {
		t.Fatal(err)
	}
	d, err := f.store.GenerateReferral(t.Context(), f.user.ID, f.policy, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	input := UserInput{Username: "lookup-child", RoleSlugs: []string{"subscriber"}, ReferralHash: RegistrationCodeHash(d.Codes[0].Code), ReferralPolicy: f.policy}
	if err := f.store.SetReferralCode(t.Context(), f.user.ID, d.Codes[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateUser(t.Context(), UserMutation{}, input, hash); err == nil {
		t.Fatal("lookup bypassed current disabled code")
	}
	if err := f.store.SetReferralCode(t.Context(), f.user.ID, d.Codes[0].ID, true); err != nil {
		t.Fatal(err)
	}
	child, err := f.store.CreateUser(t.Context(), UserMutation{}, input, hash)
	if err != nil || child.Referral.InviterID != f.user.ID {
		t.Fatal("newly committed code cannot be consumed", err)
	}
	reopened, err := NewFileUserStore(f.userPath, f.store.audit)
	if err != nil {
		t.Fatal(err)
	}
	input.Username = "reopened-child"
	if child, err := reopened.CreateUser(t.Context(), UserMutation{}, input, hash); err != nil || child.Referral.InviterID != f.user.ID {
		t.Fatal("reopened lookup lost the owner", err)
	}
	owner, err := reopened.GetUser(t.Context(), f.user.ID)
	if err != nil || owner.Referral.Codes[0].Used != 2 {
		t.Fatal("usage lost through lookup", err)
	}
}

func TestFileReferralLookupRejectedCandidateKeepsDerivedState(t *testing.T) {
	hash, err := HashPassword("Referral lookup rejection password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f := newReferralAuditFixture(t, hash, "generate")
	// Optional reflection lets the same test source compile with the baseline
	// overlay, which has no derived map. Inspecting this state proves a rejected
	// generated bearer code does not become a discoverable ghost entry.
	snapshot := func() map[string]int64 {
		entries := map[string]int64{}
		value := reflect.ValueOf(f.store).Elem().FieldByName("referralOwners")
		if value.IsValid() {
			iter := value.MapRange()
			for iter.Next() {
				entries[iter.Key().String()] = iter.Value().Int()
			}
		}
		return entries
	}
	before := snapshot()
	checks := 0
	ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
		checks++
		if checks > 1 {
			return ErrSessionForbidden
		}
		return nil
	})
	if _, err := f.store.GenerateReferral(ctx, f.user.ID, f.policy, time.Now().UTC()); !errors.Is(err, ErrSessionForbidden) {
		t.Fatal("prepared candidate not rejected", err)
	}
	if checks < 2 || !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("rejected generated code changed the derived lookup")
	}
	if _, err := f.store.GenerateReferral(t.Context(), f.user.ID, f.policy, time.Now().UTC()); err != nil {
		t.Fatal("rejection prevented a valid retry", err)
	}
	if value := reflect.ValueOf(f.store).Elem().FieldByName("referralOwners"); value.IsValid() && value.Len() != 1 {
		t.Fatal("retry retained a rejected code in the lookup")
	}
}

func BenchmarkFileReferralAttributionLookup(b *testing.B) {
	hash, err := HashPassword("Referral lookup benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{1, 1000, 10000} {
		b.Run(fmt.Sprintf("owners=%d", size), func(b *testing.B) {
			s, policy := referralLookupStore(b, hash, size, false)
			input := UserInput{ReferralHash: RegistrationCodeHash("I-unknown-benchmark"), ReferralPolicy: policy}
			now := time.Now().UTC()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := s.applyReferral(s.users, s.nextUserID, input, now); err == nil {
					b.Fatal("unknown code accepted")
				}
			}
		})
	}
}
