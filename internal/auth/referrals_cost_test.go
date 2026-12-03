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

type referralCounterForTest interface {
	CountReferralUsers(context.Context, int64) (int, error)
}

// The compatibility path lets the identical workload measure the old store.
func referralCountForTest(ctx context.Context, s *FileUserStore, id int64) (int, error) {
	if counter, ok := any(s).(referralCounterForTest); ok {
		return counter.CountReferralUsers(ctx, id)
	}
	users, err := s.ReferralUsers(ctx, id)
	return len(users), err
}

func referralCostStore(t testing.TB, hash string, size int, invited bool) (*FileUserStore, User) {
	t.Helper()
	f := newReferralAuditFixture(t, hash, "disable")
	f.store.path = ""
	for id := int64(2); id <= int64(size); id++ {
		u := f.store.users[f.user.ID]
		u.ID, u.Username, u.Email = id, fmt.Sprintf("cost-user-%d", id), ""
		u.RoleSlugs = []string{"subscriber"}
		u.OAuthBindings = map[string]string{"github": fmt.Sprintf("%064d", id)}
		u.Referral = CloneReferral(u.Referral)
		if invited {
			u.Referral.InviterID = f.user.ID
		}
		f.store.users[id] = u
	}
	f.store.nextUserID = int64(size) + 1
	return f.store, f.user
}

func TestFileReferralInvalidIDCostDoesNotScaleWithOtherAccounts(t *testing.T) {
	hash, err := HashPassword("Referral resource regression password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, missing := range []string{"user", "code"} {
		t.Run(missing, func(t *testing.T) {
			allocs := make([]float64, 2)
			for i, size := range []int{1, 1000} {
				s, u := referralCostStore(t, hash, size, false)
				id, code := u.ID, "missing-referral-code"
				if missing == "user" {
					id, code = int64(size+1), u.Referral.Codes[0].ID
				}
				before := cloneStoredUsers(s.users)
				allocs[i] = testing.AllocsPerRun(5, func() {
					if err := s.SetReferralCode(t.Context(), id, code, false); !errors.Is(err, ErrUserNotFound) {
						t.Fatal("invalid referral mutation changed its error", err)
					}
				})
				if !reflect.DeepEqual(before, s.users) {
					t.Fatal("invalid ID changed account data")
				}
			}
			if allocs[1] > allocs[0]+32 {
				t.Errorf("invalid ID allocations grow with unrelated accounts: 1 user=%.0f, 1000 users=%.0f", allocs[0], allocs[1])
			}
		})
	}
}

func TestFileReferralCountProjectionAndCancellation(t *testing.T) {
	hash, err := HashPassword("Referral count regression password 2026")
	if err != nil {
		t.Fatal(err)
	}
	s, owner := referralCostStore(t, hash, 100, true)
	// Count all registered invitees, including suspended/unverified accounts,
	// as the former len(ReferralUsers) response did; reward eligibility differs.
	u := s.users[2]
	u.Status = UserStatusSuspended
	s.users[2] = u
	u = s.users[3]
	u.Referral.InviterID = 42
	s.users[3] = u
	for _, item := range []struct {
		id   int64
		want int
	}{{owner.ID, 98}, {42, 1}, {999, 0}} {
		count, err := referralCountForTest(t.Context(), s, item.id)
		if err != nil || count != item.want {
			t.Fatalf("count=%d want=%d: %v", count, item.want, err)
		}
	}
	s.mu.Lock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err = referralCountForTest(ctx, s, owner.ID)
	s.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("count did not cancel while the writer lock remained held", err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if count, err := referralCountForTest(t.Context(), s, owner.ID); err != nil || count != 98 {
			t.Fatal(count, err)
		}
	})
	if allocs > 16 {
		t.Errorf("count copies invitee records: %.0f allocations for 98 invitees", allocs)
	}
}

func TestFileReferralReplacementKeepsOriginalCandidateIsolated(t *testing.T) {
	hash, err := HashPassword("Referral replacement regression password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			f := newReferralAuditFixture(t, hash, operation)
			snapshot := func() []byte {
				body, err := json.Marshal(f.store.users)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			original := snapshot()
			checks := 0
			ctx := WithWriteAuthorization(t.Context(), func(ctx context.Context) error {
				checks++
				if !bytes.Equal(original, snapshot()) {
					t.Error("pending referral candidate changed published users before commit")
				}
				if checks > 1 {
					return ErrSessionForbidden
				}
				return nil
			})
			if err := f.mutate(ctx, operation); !errors.Is(err, ErrSessionForbidden) {
				t.Fatal("candidate rejection was lost", err)
			}
			if !bytes.Equal(original, snapshot()) {
				t.Fatal("rejected referral candidate leaked changes")
			}
		})
	}
}

func TestFileReferralReplacementPersistsOnlySelectedUser(t *testing.T) {
	hash, err := HashPassword("Referral single replacement password 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"generate", "disable", "enable"} {
		t.Run(operation, func(t *testing.T) {
			f := newReferralAuditFixture(t, hash, operation)
			other, err := f.store.CreateUser(t.Context(), UserMutation{}, UserInput{
				Username: "unrelated-owner", Email: "unrelated@example.test", RoleSlugs: []string{"subscriber"}, EmailVerified: true,
			}, hash)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.GenerateReferral(t.Context(), other.ID, f.policy, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			before, err := f.store.GetUser(t.Context(), other.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.mutate(t.Context(), operation); err != nil {
				t.Fatal(err)
			}
			current, err := f.store.GetUser(t.Context(), f.user.ID)
			if err != nil {
				t.Fatal(err)
			}
			after, err := f.store.GetUser(t.Context(), other.ID)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("unrelated account changed", err)
			}
			reopened, err := NewFileUserStore(f.userPath, f.store.audit)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []User{current, before} {
				got, err := reopened.GetUser(t.Context(), want.ID)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatal("reopened account differs from published state", want.ID, err)
				}
			}
			// Returned values must still be detached from the stored candidate.
			current.Referral.Codes[0].Enabled = !current.Referral.Codes[0].Enabled
			if current.Referral.Codes[0].ExpiresAt != nil {
				*current.Referral.Codes[0].ExpiresAt = time.Time{}
			}
			got, err := f.store.GetUser(t.Context(), f.user.ID)
			if err != nil || got.Referral.Codes[0].Enabled == current.Referral.Codes[0].Enabled || got.Referral.Codes[0].ExpiresAt != nil && got.Referral.Codes[0].ExpiresAt.IsZero() {
				t.Fatal("caller modified the committed referral through an alias", err)
			}
		})
	}
}

type legacyReferralCountAdapter struct {
	UserStore
	ReferralStore
}

func TestReferralManagerCountLegacyAdapter(t *testing.T) {
	hash, err := HashPassword("Referral legacy count password 2026")
	if err != nil {
		t.Fatal(err)
	}
	s, owner := referralCostStore(t, hash, 4, true)
	adapter := legacyReferralCountAdapter{UserStore: s, ReferralStore: s}
	if _, ok := any(adapter).(referralCounterForTest); ok {
		t.Fatal("fixture unexpectedly provides the optimized counter")
	}
	m, err := NewWithContext(t.Context(), Config{Users: adapter, Sessions: NewMemorySessionStore()})
	if err != nil {
		t.Fatal(err)
	}
	counter, ok := any(m).(referralCounterForTest)
	if !ok {
		t.Fatal("manager count API is unavailable")
	}
	if count, err := counter.CountReferralUsers(t.Context(), owner.ID); err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

func BenchmarkFileReferralResourceCost(b *testing.B) {
	hash, err := HashPassword("Referral cost benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{1, 1000, 10000} {
		for _, op := range []string{"missing-user", "missing-code", "count", "toggle-memory"} {
			b.Run(fmt.Sprintf("users=%d/%s", size, op), func(b *testing.B) {
				s, owner := referralCostStore(b, hash, size, true)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var err error
					switch op {
					case "missing-user":
						err = s.SetReferralCode(b.Context(), int64(size+1), owner.Referral.Codes[0].ID, true)
					case "missing-code":
						err = s.SetReferralCode(b.Context(), owner.ID, "missing-referral-code", true)
					case "count":
						var count int
						count, err = referralCountForTest(b.Context(), s, owner.ID)
						if count != size-1 {
							b.Fatal("count drifted", count)
						}
					case "toggle-memory":
						err = s.SetReferralCode(b.Context(), owner.ID, owner.Referral.Codes[0].ID, i%2 == 0)
					}
					if op == "missing-user" || op == "missing-code" {
						if !errors.Is(err, ErrUserNotFound) {
							b.Fatal(err)
						}
					} else if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
