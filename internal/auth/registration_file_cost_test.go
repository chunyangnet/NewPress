package auth

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

// The fixture is valid on reopen, with one external identity and a verified
// email per user. Password hashing, data generation and reset are never timed.
type registrationFileFixture struct {
	s                   *FileUserStore
	now                 time.Time
	hash                string
	policy              ReferralPolicy
	input               UserInput
	token               AccessToken
	owner, target       storedUser
	codes               []RegistrationCode
	userPath, auditPath string
}

func newRegistrationFileFixture(t testing.TB, hash string, size int, mode, operation string) *registrationFileFixture {
	t.Helper()
	f := &registrationFileFixture{hash: hash, now: time.Now().UTC().Truncate(time.Second)}
	var err error
	f.s, err = NewFileUserStore("")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.EnsureRoles(t.Context(), BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= int64(size); id++ {
		name := fmt.Sprintf("file-cost-%d", id)
		f.s.users[id] = storedUser{
			ID: id, Username: name, Email: name + "@example.test", DisplayName: name,
			Status: UserStatusActive, Locale: "zh-CN", Version: 1, RoleSlugs: []string{"subscriber"},
			PasswordHash: hash, CreatedAt: f.now.Add(-time.Hour), UpdatedAt: f.now, PasswordChangedAt: f.now,
			EmailVerifiedAt: cloneTime(&f.now), OAuthBindings: map[string]string{"github": RegistrationCodeHash(name)},
			RegistrationKey: RegistrationCodeHash("request-" + name), RegistrationDigest: RegistrationCodeHash("digest-" + name), RegistrationVersion: 1,
		}
	}
	f.s.nextUserID = int64(size) + 1
	f.policy = DefaultReferralPolicy()
	f.policy.Enabled = true
	d, err := f.s.GenerateReferral(t.Context(), 1, f.policy, f.now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.MutateRegistrationCodes(t.Context(), RegistrationCodeMutation{Action: "create", Codes: []string{"file-cost-admission"}, Rules: RegistrationCodeRules{Enabled: true}}, "fixture", f.now)
	if err != nil {
		t.Fatal(err)
	}
	f.input = UserInput{
		Username: "new-file-user", Email: "new-file-user@example.test", RoleSlugs: []string{"subscriber"},
		EmailVerified: true, Phone: "+8613800138000", PhoneVerified: true,
		OAuthProvider: "github", ExternalKey: RegistrationCodeHash("new-file-subject"),
		RegistrationKey: RegistrationCodeHash("new-file-request"), RegistrationDigest: RegistrationCodeHash("new-file-digest"),
	}
	if operation == "create-referral" || operation == "redeem" {
		f.input.ReferralHash, f.input.ReferralPolicy = RegistrationCodeHash(d.Codes[0].Code), f.policy
		f.input.RegistrationCodeHash = RegistrationCodeHash(f.s.registrationCodes[0].Code)
	}
	if operation == "bind" {
		f.input.Username, f.input.Email = f.s.users[2].Username, f.s.users[2].Email
		f.input.ExternalKey = f.s.users[2].OAuthBindings["github"]
		f.input.DisplayName = "Bound identity"
	}
	if operation == "redeem" || operation == "recover" {
		kind, email := AccessRegister, f.input.Email
		if operation == "recover" {
			kind, email = AccessRecover, f.s.users[2].Email
		}
		_, f.token, err = NewAccessToken(kind, email, f.now)
		if err != nil {
			t.Fatal(err)
		}
		if operation == "recover" {
			f.token.UserID, f.token.UserVersion = 2, 1
		}
		if err = f.s.IssueAccess(t.Context(), f.token, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	f.owner, f.target, f.codes = f.s.users[1], f.s.users[2], CloneRegistrationCodes(f.s.registrationCodes)
	if mode != "memory" {
		dir := t.TempDir()
		f.userPath, f.auditPath = filepath.Join(dir, "users.json"), filepath.Join(dir, "audit.jsonl")
		f.s.path = f.userPath
		if err = f.s.persistCandidate(t.Context(), f.s.users, f.s.roles, f.s.nextUserID, f.s.nextRoleID, f.now, nil); err != nil {
			t.Fatal(err)
		}
		if mode == "audited" {
			ledger, err := audit.Open(f.auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err = ledger.EnsureBaselinePath(audit.FactUsers, f.userPath); err != nil {
				t.Fatal(err)
			}
			f.s, err = NewFileUserStore(f.userPath, ledger)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			f.s, err = NewFileUserStore(f.userPath)
			if err != nil {
				t.Fatal(err)
			}
		}
		f.owner, f.target = f.s.users[1], f.s.users[2]
	}
	return f
}

func (f *registrationFileFixture) write(ctx context.Context, op string) (User, error) {
	switch op {
	case "create", "create-referral":
		return f.s.CreateUser(ctx, UserMutation{}, f.input, f.hash)
	case "redeem", "recover":
		return f.s.RedeemAccess(ctx, f.token.Hash, f.token.Kind, f.input, f.hash, f.now)
	case "bind":
		return f.s.BindRegistration(ctx, 2, 1, f.input, "")
	default:
		panic("unknown registration fixture operation")
	}
}

func (f *registrationFileFixture) reset(t testing.TB, size int) {
	t.Helper()
	delete(f.s.users, int64(size)+1)
	f.s.users[1], f.s.users[2] = f.owner, f.target
	f.s.nextUserID, f.s.updatedAt = int64(size)+1, f.now
	f.s.registrationCodes = CloneRegistrationCodes(f.codes)
	if f.token.Hash != "" {
		f.s.accessTokens[f.token.Hash] = f.token
	}
	if f.userPath != "" {
		event := audit.Event{Action: "test.registration_reset", ObjectType: "user", ObjectID: "fixture", Actor: "benchmark"}
		if err := f.s.persistCandidate(t.Context(), f.s.users, f.s.roles, f.s.nextUserID, f.s.nextRoleID, f.now, &event); err != nil {
			t.Fatal(err)
		}
	}
}

func BenchmarkRegistrationFileCost(b *testing.B) {
	hash, err := HashPassword("Registration file storage benchmark 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"memory", "file", "audited"} {
		for _, size := range []int{100, 1000, 5000} {
			for _, op := range []string{"create", "create-referral", "redeem", "recover", "bind"} {
				b.Run(fmt.Sprintf("%s/users=%d/%s", mode, size, op), func(b *testing.B) {
					f := newRegistrationFileFixture(b, hash, size, mode, op)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if _, err := f.write(b.Context(), op); err != nil {
							b.Fatal(err)
						}
						b.StopTimer()
						f.reset(b, size)
						b.StartTimer()
					}
				})
			}
		}
	}
}

func BenchmarkRegistrationReceiptLookup(b *testing.B) {
	hash, err := HashPassword("Registration receipt lookup benchmark 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{100, 1000, 5000} {
		for _, kind := range []string{"hit", "miss"} {
			b.Run(fmt.Sprintf("users=%d/%s", size, kind), func(b *testing.B) {
				f := newRegistrationFileFixture(b, hash, size, "memory", "create")
				key := f.s.users[int64(size)].RegistrationKey
				if kind == "miss" {
					key = RegistrationCodeHash("missing-receipt")
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					u, err := f.s.FindRegistration(b.Context(), "request", key)
					if kind == "miss" && err != ErrUserNotFound || kind == "hit" && (err != nil || u.ID != int64(size)) {
						b.Fatal(u.ID, err)
					}
				}
			})
		}
	}
}
