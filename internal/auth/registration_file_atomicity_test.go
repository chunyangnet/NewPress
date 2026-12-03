package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func registrationFileState(t testing.TB, s *FileUserStore) []byte {
	t.Helper()
	data, err := json.Marshal(struct {
		Users              map[int64]storedUser
		Tokens             map[string]AccessToken
		Codes              []RegistrationCode
		Owners             map[string]int64
		NextUser, NextRole int64
		Updated            time.Time
	}{s.users, s.accessTokens, s.registrationCodes, s.referralOwners, s.nextUserID, s.nextRoleID, s.updatedAt})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFileRegistrationCandidateCost(t *testing.T) {
	hash, err := HashPassword("File candidate allocation regression 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"create", "create-referral", "redeem", "recover", "bind"} {
		t.Run(op, func(t *testing.T) {
			allocs := make([]float64, 2)
			for i, size := range []int{10, 1000} {
				f := newRegistrationFileFixture(t, hash, size, "memory", op)
				allocs[i] = testing.AllocsPerRun(5, func() {
					if _, err := f.write(t.Context(), op); err != nil {
						t.Fatal(err)
					}
					f.reset(t, size)
				})
			}
			if allocs[1] > allocs[0]+48 {
				t.Fatalf("candidate allocates for unrelated users: 10 users=%.0f, 1000 users=%.0f", allocs[0], allocs[1])
			}
		})
	}
}

func TestFileRegistrationCandidateDurability(t *testing.T) {
	hash, err := HashPassword("File registration durable candidates 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"file", "audited"} {
		for _, op := range []string{"create", "create-referral", "redeem", "recover", "bind"} {
			t.Run(mode+"/"+op, func(t *testing.T) {
				f := newRegistrationFileFixture(t, hash, 12, mode, op)
				before := registrationFileState(t, f.s)
				unchanged := make(map[int64][]byte, len(f.s.users))
				for id, old := range f.s.users {
					unchanged[id], err = json.Marshal(old)
					if err != nil {
						t.Fatal(err)
					}
				}
				calls := 0
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				u, err := f.write(WithWriteAuthorization(ctx, func(bound context.Context) error {
					calls++
					if !bytes.Equal(before, registrationFileState(t, f.s)) {
						t.Error("candidate was published before persistence")
					}
					old, err := f.s.GetUser(bound, 2)
					if err != nil || !reflect.DeepEqual(old, f.s.userLocked(f.target)) {
						t.Error("authorization did not read original identity", err)
					}
					return err
				}), op)
				if err != nil || calls == 0 {
					t.Fatal("commit failed or omitted authorization", calls, err)
				}
				var reopened *FileUserStore
				if mode == "audited" {
					ledger, err := audit.Open(f.auditPath)
					if err != nil {
						t.Fatal(err)
					}
					if err = ledger.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
						t.Fatal(err)
					}
					reopened, err = NewFileUserStore(f.userPath, ledger)
					if err != nil {
						t.Fatal(err)
					}
				} else {
					reopened, err = NewFileUserStore(f.userPath)
					if err != nil {
						t.Fatal(err)
					}
				}
				if !bytes.Equal(registrationFileState(t, f.s), registrationFileState(t, reopened)) {
					t.Fatal("persisted users, counters, tokens or indexes differ from published state")
				}
				actual, err := reopened.GetUser(t.Context(), u.ID)
				if err != nil || !reflect.DeepEqual(u, actual) {
					t.Fatal("return value differs from durable account", err)
				}
				if op == "create" || op == "create-referral" || op == "redeem" {
					if len(f.s.users) != 13 || u.ID != 13 || f.s.nextUserID != 14 {
						t.Fatal("insert or next ID was lost")
					}
				} else if len(f.s.users) != 12 || u.ID != 2 || u.Version != 2 || f.s.nextUserID != 13 {
					t.Fatal("replacement inserted an extra user or lost its version")
				}
				if op == "create-referral" || op == "redeem" {
					if u.Referral.InviterID != 1 || f.s.users[1].Referral.Codes[0].Used != 1 || f.s.registrationCodes[0].Used != 1 {
						t.Fatal("attribution and admission did not commit together")
					}
					delete(unchanged, 1)
				}
				if op == "bind" || op == "recover" {
					delete(unchanged, 2)
				}
				for id, old := range unchanged {
					current, err := json.Marshal(f.s.users[id])
					if err != nil || !bytes.Equal(current, old) {
						t.Fatalf("unrelated account %d changed", id)
					}
				}
				if f.token.Hash != "" && f.s.accessTokens[f.token.Hash].ConsumedAt == nil {
					t.Fatal("successful redemption left its token usable")
				}
				if op != "recover" {
					found, err := reopened.FindRegistration(t.Context(), "request", f.input.RegistrationKey)
					if err != nil || found.ID != u.ID {
						t.Fatal("receipt was not durable", err)
					}
				}
				// Public results must not alias published identities or roles.
				u.OAuthBindings["github"] = "changed"
				u.Roles[0].Capabilities[0] = "changed"
				if u.EmailVerifiedAt != nil {
					*u.EmailVerifiedAt = time.Time{}
				}
				if u.PhoneVerifiedAt != nil {
					*u.PhoneVerifiedAt = time.Time{}
				}
				if len(u.Referral.Codes) > 0 {
					u.Referral.Codes[0].Used++
				}
				if !bytes.Equal(registrationFileState(t, f.s), registrationFileState(t, reopened)) {
					t.Fatal("returned result mutated internal state")
				}
				current, err := f.s.GetUser(t.Context(), actual.ID)
				if err != nil || !reflect.DeepEqual(current, actual) {
					t.Fatal("returned result aliases account or shared role data", err)
				}
			})
		}
	}
}

func TestFileRegistrationCandidateRejected(t *testing.T) {
	hash, err := HashPassword("File registration rejected candidates 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"create", "create-referral", "redeem", "recover", "bind"} {
		for _, failure := range []string{"denied", "canceled", "write", "audit"} {
			t.Run(op+"/"+failure, func(t *testing.T) {
				mode := "file"
				if failure == "audit" || failure == "denied" {
					mode = "audited"
				}
				f := newRegistrationFileFixture(t, hash, 12, mode, op)
				before := registrationFileState(t, f.s)
				disk := authReadBytes(t, f.userPath)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				denied := errors.New("registration admission revoked")
				calls := 0
				switch failure {
				case "denied", "canceled":
					ctx = WithWriteAuthorization(ctx, func(bound context.Context) error {
						calls++
						if !bytes.Equal(before, registrationFileState(t, f.s)) {
							t.Error("rejected candidate already modified users or counters")
						}
						if _, err := f.s.GetUser(bound, 2); err != nil {
							t.Error(err)
						}
						if failure == "canceled" {
							cancel()
							return nil
						}
						return denied
					})
				case "write":
					// A regular file cannot serve as the parent of the new path.
					f.s.path = filepath.Join(f.userPath, "blocked.json")
				case "audit":
					if err := os.Rename(f.auditPath, f.auditPath+".saved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(f.auditPath, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				u, err := f.write(ctx, op)
				if err == nil || u.ID != 0 {
					t.Fatal("rejected candidate returned success", err)
				}
				if failure == "denied" && (!errors.Is(err, denied) || calls == 0) {
					t.Fatal("wrong authorization error", calls, err)
				}
				if failure == "canceled" && (!errors.Is(err, context.Canceled) || calls == 0) {
					t.Fatal("cancellation after preparation ignored", calls, err)
				}
				if !bytes.Equal(before, registrationFileState(t, f.s)) || !bytes.Equal(disk, authReadBytes(t, f.userPath)) {
					t.Fatal("rejection changed live or durable state")
				}
				reopened, err := NewFileUserStore(f.userPath)
				if err != nil || !bytes.Equal(before, registrationFileState(t, reopened)) {
					t.Fatal("unchanged data did not survive reopen", err)
				}
			})
		}
	}
}
