package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

type authLockAction struct {
	name  string
	write bool
	run   func(context.Context) (any, error)
}

type authLockFixture struct {
	store               *FileUserStore
	user                User
	invite, recover     AccessToken
	code                RegistrationCode
	referral            ReferralData
	policy              ReferralPolicy
	now                 time.Time
	hash                string
	userPath, auditPath string
}

func newAuthLockFixture(t testing.TB, disk bool, hash string) authLockFixture {
	t.Helper()
	f := authLockFixture{now: time.Now().UTC().Truncate(time.Second), hash: hash, policy: DefaultReferralPolicy()}
	f.policy.Enabled, f.policy.DailyCodes = true, 5
	var ledger *audit.Ledger
	var err error
	if disk {
		dir := t.TempDir()
		f.userPath, f.auditPath = filepath.Join(dir, "users.json"), filepath.Join(dir, "audit.jsonl")
		ledger, err = audit.Open(f.auditPath)
		if err != nil {
			t.Fatal(err)
		}
	}
	f.store, err = NewFileUserStore(f.userPath, ledger)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := f.store.EnsureRoles(ctx, BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	f.user, err = f.store.CreateUser(ctx, UserMutation{Actor: "test"}, UserInput{
		Username: "lock-reader", Email: "reader@example.test", DisplayName: "Reader", RoleSlugs: []string{"subscriber"},
		ExternalKey: strings.Repeat("a", 64), OAuthProvider: "github",
		RegistrationKey: strings.Repeat("b", 64), RegistrationDigest: strings.Repeat("c", 64),
	}, hash)
	if err != nil {
		t.Fatal(err)
	}
	// Use the committed creation time: setup can cross a wall-clock second.
	f.now = f.user.CreatedAt
	_, f.invite, err = NewAccessToken(AccessInvite, "invited@example.test", f.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.IssueAccess(ctx, f.invite, "test"); err != nil {
		t.Fatal(err)
	}
	_, f.recover, err = NewAccessToken(AccessRecover, f.user.Email, f.now)
	if err != nil {
		t.Fatal(err)
	}
	f.recover.UserID, f.recover.UserVersion = f.user.ID, f.user.Version
	if err := f.store.IssueAccess(ctx, f.recover, "test"); err != nil {
		t.Fatal(err)
	}
	codes, err := f.store.MutateRegistrationCodes(ctx, RegistrationCodeMutation{
		Action: "create", Codes: []string{"LOCK-REGISTER"}, Rules: RegistrationCodeRules{Enabled: true, MaxUses: 3},
	}, "test", f.now)
	if err != nil {
		t.Fatal(err)
	}
	f.code = codes[0]
	f.referral, err = f.store.GenerateReferral(ctx, f.user.ID, f.policy, f.now)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func authUserLockActions(f authLockFixture) []authLockAction {
	s, u := f.store, f.user
	input := UserInput{Username: "new-lock-user", Email: "new@example.test", DisplayName: "New", RoleSlugs: []string{"subscriber"}}
	updated := UserInput{Username: u.Username, Email: u.Email, DisplayName: "Updated", RoleSlugs: []string{"subscriber"}}
	bound := updated
	bound.ExternalKey, bound.OAuthProvider = strings.Repeat("a", 64), "github"
	bound.RegistrationKey, bound.RegistrationDigest = strings.Repeat("d", 64), strings.Repeat("e", 64)
	return []authLockAction{
		{"ready", false, func(ctx context.Context) (any, error) { return nil, s.Ready(ctx) }},
		{"count", false, func(ctx context.Context) (any, error) { return s.CountManagedUsers(ctx) }},
		{"find-user", false, func(ctx context.Context) (any, error) { return s.FindUserByLogin(ctx, u.Email) }},
		{"get-user", false, func(ctx context.Context) (any, error) { return s.GetUser(ctx, u.ID) }},
		{"list-users", false, func(ctx context.Context) (any, error) { return s.ListUsers(ctx, UserQuery{}) }},
		{"list-roles", false, func(ctx context.Context) (any, error) { return s.ListRoles(ctx) }},
		{"ensure-roles", true, func(ctx context.Context) (any, error) {
			return nil, s.EnsureRoles(ctx, []Role{{Slug: "extra", Name: "Extra", Capabilities: []string{CapabilityProfileWriteOwn}}})
		}},
		{"create-user", true, func(ctx context.Context) (any, error) { return s.CreateUser(ctx, UserMutation{}, input, f.hash) }},
		{"update-user", true, func(ctx context.Context) (any, error) {
			return s.UpdateUser(ctx, u.ID, UserMutation{ExpectedVersion: u.Version}, updated)
		}},
		{"password", true, func(ctx context.Context) (any, error) {
			return s.UpdateUserPassword(ctx, u.ID, UserMutation{ExpectedVersion: u.Version}, f.hash)
		}},
		{"login-record", true, func(ctx context.Context) (any, error) {
			return nil, s.RecordUserLogin(ctx, u.ID, f.now.Add(time.Second))
		}},
		{"issue-access", true, func(ctx context.Context) (any, error) {
			_, token, err := NewAccessToken(AccessRegister, "other@example.test", f.now)
			if err != nil {
				return nil, err
			}
			return nil, s.IssueAccess(ctx, token, "test")
		}},
		{"lookup-access", false, func(ctx context.Context) (any, error) {
			return s.LookupAccess(ctx, f.recover.Hash, AccessRecover, f.now)
		}},
		{"recover", true, func(ctx context.Context) (any, error) {
			return s.RedeemAccess(ctx, f.recover.Hash, AccessRecover, UserInput{}, f.hash, f.now)
		}},
		{"register-invite", true, func(ctx context.Context) (any, error) {
			i := input
			i.RegistrationCodeHash = RegistrationCodeHash(f.code.Code)
			i.ReferralHash, i.ReferralPolicy = RegistrationCodeHash(f.referral.Codes[0].Code), f.policy
			return s.RedeemAccess(ctx, f.invite.Hash, AccessInvite, i, f.hash, f.now)
		}},
		{"list-invitations", false, func(ctx context.Context) (any, error) { return s.ListInvitations(ctx, f.now) }},
		{"revoke-invitation", true, func(ctx context.Context) (any, error) {
			return nil, s.RevokeInvitation(ctx, f.invite.Hash, "test", f.now)
		}},
		{"profile", true, func(ctx context.Context) (any, error) {
			return s.UpdateProfile(ctx, u.ID, UserMutation{ExpectedVersion: u.Version}, ProfileInput{DisplayName: "New profile", Locale: "en-US"})
		}},
		{"oauth", true, func(ctx context.Context) (any, error) {
			return s.UpdateOAuthBinding(ctx, u.ID, u.Version, "google", strings.Repeat("f", 64))
		}},
		{"find-registration", false, func(ctx context.Context) (any, error) {
			return s.FindRegistration(ctx, "external", strings.Repeat("a", 64))
		}},
		{"bind-registration", true, func(ctx context.Context) (any, error) { return s.BindRegistration(ctx, u.ID, u.Version, bound, "") }},
		{"referral-generate", true, func(ctx context.Context) (any, error) { return s.GenerateReferral(ctx, u.ID, f.policy, f.now) }},
		{"referral-disable", true, func(ctx context.Context) (any, error) {
			return nil, s.SetReferralCode(ctx, u.ID, f.referral.Codes[0].ID, false)
		}},
		{"referral-users", false, func(ctx context.Context) (any, error) { return s.ReferralUsers(ctx, u.ID) }},
		{"registration-codes", false, func(ctx context.Context) (any, error) { return s.ListRegistrationCodes(ctx) }},
		{"registration-mutate", true, func(ctx context.Context) (any, error) {
			return s.MutateRegistrationCodes(ctx, RegistrationCodeMutation{Action: "delete", Targets: []RegistrationCodeTarget{{ID: f.code.ID, Version: f.code.Version}}}, "test", f.now)
		}},
	}
}

// Wait for this exact goroutine to block in the store lock. An entry signal or
// a sleep cannot prove it passed the old pre-lock context check before cancel.
// The alternatives let the same regression run against sync and context locks.
func waitAuthStoreLock(t *testing.T, goroutineID string) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, 2*len(buf))
			continue
		}
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			if !strings.HasPrefix(stack, "goroutine "+goroutineID+" ") {
				continue
			}
			if strings.Contains(stack, "sync.runtime_Semacquire") || strings.Contains(stack, "semaphore.(*Weighted).Acquire") && strings.Contains(stack, "[select]") {
				return
			}
		}
		select {
		case <-deadline.C:
			t.Fatal("operation did not reach the store lock")
		default:
			runtime.Gosched()
		}
	}
}

func authUserState(t testing.TB, s *FileUserStore) []byte {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := json.Marshal(struct {
		Users              map[int64]storedUser
		Roles              map[string]Role
		Access             map[string]AccessToken
		Codes              []RegistrationCode
		NextUser, NextRole int64
	}{s.users, s.roles, s.accessTokens, s.registrationCodes, s.nextUserID, s.nextRoleID})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func authReadBytes(t testing.TB, path string) []byte {
	t.Helper()
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The holder stays locked until the request has had a chance to return. A
// post-lock context check alone cannot satisfy the responsiveness assertion.
func runAuthCancellation(t *testing.T, phase string, action authLockAction, lock, unlock func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if phase == "already-cancelled" {
		cancel()
	}
	lock()
	held := true
	defer func() {
		if held {
			unlock()
		}
	}()
	type result struct {
		value any
		err   error
	}
	started, done := make(chan string, 1), make(chan result, 1)
	go func() {
		buf := make([]byte, 80)
		n := runtime.Stack(buf, false)
		started <- strings.Fields(string(buf[:n]))[1]
		value, err := action.run(ctx)
		done <- result{value, err}
	}()
	id := <-started
	if phase != "already-cancelled" {
		waitAuthStoreLock(t, id)
		cancel()
	}
	var got result
	select {
	case got = <-done:
	case <-time.After(150 * time.Millisecond):
		t.Error("cancelled request remained blocked behind the store lock")
		unlock()
		held = false
		select {
		case got = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("request stuck after holder release")
		}
	}
	if !errors.Is(got.err, ctx.Err()) || got.err == nil || got.value != nil && !reflect.ValueOf(got.value).IsZero() {
		t.Errorf("cancelled request returned data=%v err=%v; want empty result and %v", got.value != nil && !reflect.ValueOf(got.value).IsZero(), got.err, ctx.Err())
	}
}

func TestAuthUserStoreLockCancellation(t *testing.T) {
	hash, err := HashPassword("Auth lock cancellation test password")
	if err != nil {
		t.Fatal(err)
	}
	for _, disk := range []bool{false, true} {
		for i, prototype := range authUserLockActions(authLockFixture{}) {
			for _, holder := range []string{"writer", "reader"} {
				if holder == "reader" && !prototype.write {
					continue
				}
				for _, phase := range []string{"already-cancelled", "waiting"} {
					t.Run(fmt.Sprintf("file=%v/%s/%s/%s", disk, prototype.name, holder, phase), func(t *testing.T) {
						f := newAuthLockFixture(t, disk, hash)
						action := authUserLockActions(f)[i]
						before, document, journal := authUserState(t, f.store), authReadBytes(t, f.userPath), authReadBytes(t, f.auditPath)
						lock, unlock := f.store.mu.Lock, f.store.mu.Unlock
						if holder == "reader" {
							lock, unlock = f.store.mu.RLock, f.store.mu.RUnlock
						}
						runAuthCancellation(t, phase, action, lock, unlock)
						if !bytes.Equal(before, authUserState(t, f.store)) {
							t.Error("cancelled request changed account, token or admission state")
						}
						if !bytes.Equal(document, authReadBytes(t, f.userPath)) || !bytes.Equal(journal, authReadBytes(t, f.auditPath)) {
							t.Error("cancelled request changed durable account or audit bytes")
						}
						if t.Failed() {
							return
						}
						if _, err := action.run(t.Context()); err != nil {
							t.Fatal("live retry failed", err)
						}
						if disk {
							reopened, err := NewFileUserStore(f.userPath)
							if err != nil || !bytes.Equal(authUserState(t, f.store), authUserState(t, reopened)) {
								t.Fatal("live retry did not persist consistently", err)
							}
							if err := f.store.Ready(t.Context()); err != nil {
								t.Fatal("audit not ready after retry", err)
							}
						}
					})
				}
			}
		}
	}
}

func authSessionLockActions(s *FileSessionStore, r SessionRecord, now time.Time) []authLockAction {
	p := SessionPolicy{Now: now, IdleTTL: time.Hour, MaxActive: maxActiveSessions, MaxPerIdentity: maxSessionsPerIdentity}
	return []authLockAction{
		{"ready", false, func(ctx context.Context) (any, error) { return nil, s.Ready(ctx) }},
		{"flush", true, func(ctx context.Context) (any, error) { return nil, s.Flush(ctx) }},
		{"get", false, func(ctx context.Context) (any, error) { return s.Get(ctx, r.ID) }},
		{"create", true, func(ctx context.Context) (any, error) {
			return nil, s.Create(ctx, sessionFixture("new", "reader", now), p)
		}},
		{"touch", true, func(ctx context.Context) (any, error) {
			return nil, s.Touch(ctx, r.ID, now.Add(time.Minute), p.IdleTTL)
		}},
		{"list", false, func(ctx context.Context) (any, error) { return s.List(ctx, now, p.IdleTTL) }},
		{"delete", true, func(ctx context.Context) (any, error) { return nil, s.Delete(ctx, r.ID) }},
		{"delete-user", true, func(ctx context.Context) (any, error) {
			return s.DeleteUser(ctx, r.UserID, r.Username, "", now, p.IdleTTL)
		}},
	}
}

func TestAuthSessionStoreLockCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for i, prototype := range authSessionLockActions(nil, SessionRecord{}, time.Time{}) {
			for _, phase := range []string{"already-cancelled", "waiting"} {
				t.Run(fmt.Sprintf("file=%v/%s/%s", disk, prototype.name, phase), func(t *testing.T) {
					s, path := NewMemorySessionStore(), ""
					if disk {
						path = filepath.Join(t.TempDir(), "sessions.json")
						var err error
						s, err = NewFileSessionStore(path)
						if err != nil {
							t.Fatal(err)
						}
					}
					now := time.Now().UTC().Truncate(time.Second)
					r := sessionFixture("existing", "reader", now)
					if err := s.Create(t.Context(), r, SessionPolicy{Now: now, IdleTTL: time.Hour, MaxActive: maxActiveSessions, MaxPerIdentity: maxSessionsPerIdentity}); err != nil {
						t.Fatal(err)
					}
					// Leave coalesced activity for Flush to persist on a live retry.
					if err := s.Touch(t.Context(), r.ID, now.Add(time.Second), time.Hour); err != nil {
						t.Fatal(err)
					}
					before, err := json.Marshal(s.records)
					if err != nil {
						t.Fatal(err)
					}
					durable, err := json.Marshal(s.durable)
					if err != nil {
						t.Fatal(err)
					}
					document := authReadBytes(t, path)
					action := authSessionLockActions(s, r, now)[i]
					runAuthCancellation(t, phase, action, s.mu.Lock, s.mu.Unlock)
					after, _ := json.Marshal(s.records)
					afterDurable, _ := json.Marshal(s.durable)
					if !bytes.Equal(before, after) || !bytes.Equal(durable, afterDurable) || !bytes.Equal(document, authReadBytes(t, path)) {
						t.Error("cancelled request changed session state")
					}
					if t.Failed() {
						return
					}
					if _, err := action.run(t.Context()); err != nil {
						t.Fatal("live retry failed", err)
					}
					if err := s.Flush(t.Context()); err != nil {
						t.Fatal(err)
					}
					if disk {
						reopened, err := NewFileSessionStore(path)
						if err != nil {
							t.Fatal(err)
						}
						committed, _ := json.Marshal(s.records)
						loaded, _ := json.Marshal(reopened.records)
						if !bytes.Equal(committed, loaded) {
							t.Fatal("live retry did not persist")
						}
					}
				})
			}
		}
	}
}

func TestAuthUserStoreParallelReaders(t *testing.T) {
	hash, err := HashPassword("Parallel auth readers password")
	if err != nil {
		t.Fatal(err)
	}
	f := newAuthLockFixture(t, false, hash)
	for _, action := range authUserLockActions(f) {
		if action.write {
			continue
		}
		t.Run(action.name, func(t *testing.T) {
			f.store.mu.RLock()
			defer f.store.mu.RUnlock()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err := action.run(ctx); err != nil {
				t.Fatal("parallel reader was blocked", err)
			}
		})
	}
}

func TestAuthResolveSessionDeadlineWhileStoreLocked(t *testing.T) {
	hash, err := HashPassword("Auth resolver deadline fixture")
	if err != nil {
		t.Fatal(err)
	}
	for _, holder := range []string{"users", "sessions"} {
		t.Run(holder, func(t *testing.T) {
			f := newAuthLockFixture(t, true, hash)
			sessions, err := NewFileSessionStore(filepath.Join(t.TempDir(), "sessions.json"))
			if err != nil {
				t.Fatal(err)
			}
			manager, err := New(Config{Users: f.store, Sessions: sessions})
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := manager.createSessionContext(t.Context(), f.now, principalFromUser(f.user), SessionMetadata{}, hash)
			if err != nil {
				t.Fatal(err)
			}
			lock, unlock := f.store.mu.Lock, f.store.mu.Unlock
			if holder == "sessions" {
				lock, unlock = sessions.mu.Lock, sessions.mu.Unlock
			}
			lock()
			held := true
			defer func() {
				if held {
					unlock()
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			started, done := make(chan string, 1), make(chan error, 1)
			go func() {
				buf := make([]byte, 80)
				n := runtime.Stack(buf, false)
				started <- strings.Fields(string(buf[:n]))[1]
				p, err := manager.ResolveSession(ctx, token)
				if !reflect.ValueOf(p).IsZero() {
					err = fmt.Errorf("expired request returned a principal: %w", err)
				}
				done <- err
			}()
			waitAuthStoreLock(t, <-started)
			<-ctx.Done()
			var resolveErr error
			select {
			case resolveErr = <-done:
			case <-time.After(150 * time.Millisecond):
				t.Error("session resolver outlived its deadline while waiting for storage")
				unlock()
				held = false
				select {
				case resolveErr = <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("resolver remained stuck")
				}
			}
			if !errors.Is(resolveErr, context.DeadlineExceeded) || !errors.Is(resolveErr, ErrSessionUnavailable) {
				t.Fatal("deadline error lost", resolveErr)
			}
			if held {
				unlock()
				held = false
			}
			if p, err := manager.ResolveSession(t.Context(), token); err != nil || p.UserID != f.user.ID {
				t.Fatal("cancelled resolution damaged the session", err)
			}
		})
	}
}
