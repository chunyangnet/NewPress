package httpserver

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
	"newpress.local/newpress/internal/virtualcurrency"
)

type referralAuthorityUsers struct {
	*auth.FileUserStore
	beforeWrite, afterList func()
}

func (s *referralAuthorityUsers) waitWrite() {
	if s.beforeWrite != nil {
		fn := s.beforeWrite
		s.beforeWrite = nil
		fn()
	}
}
func (s *referralAuthorityUsers) GenerateReferral(ctx context.Context, id int64, p auth.ReferralPolicy, now time.Time) (auth.ReferralData, error) {
	s.waitWrite()
	return s.FileUserStore.GenerateReferral(ctx, id, p, now)
}
func (s *referralAuthorityUsers) SetReferralCode(ctx context.Context, id int64, code string, enabled bool) error {
	s.waitWrite()
	return s.FileUserStore.SetReferralCode(ctx, id, code, enabled)
}
func (s *referralAuthorityUsers) ReferralUsers(ctx context.Context, id int64) ([]auth.User, error) {
	users, err := s.FileUserStore.ReferralUsers(ctx, id)
	if s.afterList != nil {
		fn := s.afterList
		s.afterList = nil
		fn()
	}
	return users, err
}

func (s *referralAuthorityUsers) CountReferralUsers(ctx context.Context, id int64) (int, error) {
	// Keep the same controlled private-read boundary for both implementations.
	var count int
	var err error
	if counter, ok := any(s.FileUserStore).(interface {
		CountReferralUsers(context.Context, int64) (int, error)
	}); ok {
		count, err = counter.CountReferralUsers(ctx, id)
	} else {
		users, readErr := s.FileUserStore.ReferralUsers(ctx, id)
		count, err = len(users), readErr
	}
	if s.afterList != nil {
		fn := s.afterList
		s.afterList = nil
		fn()
	}
	return count, err
}

type referralAuthorityFixture struct {
	s                 *Server
	h                 http.Handler
	m                 *auth.Manager
	users             *referralAuthorityUsers
	sessions          *observedSessionStore
	owner, actor      auth.Principal
	cookie, fallback  *http.Cookie
	user, invitee     auth.User
	policy            auth.ReferralPolicy
	currency          *virtualcurrency.FileStore
	userPath, journal string
}

func newReferralAuthorityFixture(t *testing.T, operation string, requireEmail ...bool) referralAuthorityFixture {
	t.Helper()
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	dir := t.TempDir()
	f := referralAuthorityFixture{s: s, policy: auth.DefaultReferralPolicy(), userPath: filepath.Join(dir, "users.json"), journal: filepath.Join(dir, "audit.jsonl")}
	f.policy.Enabled, f.policy.DailyCodes = true, 5
	f.policy.RewardEnabled, f.policy.RewardVerifiedEmail = true, false
	if len(requireEmail) > 0 {
		f.policy.RewardVerifiedEmail = requireEmail[0]
	}
	f.policy.InviterReward, f.policy.InviteeReward = 100, 20
	ledger, err := audit.Open(f.journal)
	if err != nil {
		t.Fatal(err)
	}
	users, err := auth.NewFileUserStore(f.userPath, ledger)
	if err != nil {
		t.Fatal(err)
	}
	f.users = &referralAuthorityUsers{FileUserStore: users}
	f.sessions = &observedSessionStore{SessionStore: auth.NewMemorySessionStore()}
	hash, err := auth.HashPassword("Referral authority owner password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f.m, err = auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: f.users, Sessions: f.sessions})
	if err != nil {
		t.Fatal(err)
	}
	token, owner, err := f.m.AuthenticateContext(t.Context(), "referral-owner", "owner", "Referral authority owner password 2026")
	if err != nil {
		t.Fatal(err)
	}
	f.owner, f.fallback = owner, &http.Cookie{Name: auth.CookieName, Value: token}
	f.user, f.cookie, f.actor = createAndLoginTestUser(t, f.m, f.owner, "referral-reader", "reader@example.test", "Referral reader", "subscriber")
	f.user, err = f.m.GetUser(t.Context(), f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if operation != "generate" {
		d, err := f.m.GenerateReferral(t.Context(), f.user.ID, f.policy)
		if err != nil {
			t.Fatal(err)
		}
		if operation == "enable" {
			if err := f.m.SetReferralCode(t.Context(), f.user.ID, d.Codes[0].ID, false); err != nil {
				t.Fatal(err)
			}
		}
		if operation == "claim" {
			f.invitee, err = f.users.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "referral-invitee", Email: "invitee@example.test", EmailVerified: f.policy.RewardVerifiedEmail, RoleSlugs: []string{"subscriber"}, ReferralHash: auth.RegistrationCodeHash(d.Codes[0].Code), ReferralPolicy: f.policy}, hash)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	f.user, err = f.m.GetUser(t.Context(), f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.s.auth = f.m
	f.currency, _ = currencyHTTPStore(t, s, false)
	policy := site.DefaultRegistrationPolicy()
	policy.Referral = &f.policy
	setEnhancedRegistration(t, s, "open", policy)
	f.h = s.routes()
	return f
}

func (f referralAuthorityFixture) request(t *testing.T, operation string) *http.Request {
	t.Helper()
	method, body := http.MethodPost, map[string]any{"action": operation}
	if operation == "enable" || operation == "disable" {
		body = map[string]any{"action": "toggle", "id": f.user.Referral.Codes[0].ID, "enabled": operation == "enable"}
	}
	if operation == "read" {
		method = http.MethodGet
	}
	r := httptest.NewRequest(method, "https://example.test/api/v1/social/referrals", strings.NewReader(currencyJSON(t, body)))
	for name, value := range authenticatedAPIHeaders(f.actor) {
		r.Header.Set(name, value)
	}
	r.AddCookie(f.cookie)
	return r
}

func (f *referralAuthorityFixture) change(t *testing.T, kind string, cancel context.CancelFunc) {
	t.Helper()
	var err error
	switch kind {
	case "logout", "logout-fallback", "logout-same-user-fallback":
		err = f.m.RevokeSessionContext(t.Context(), f.cookie.Value)
	case "suspension":
		f.user, err = f.m.UpdateUser(t.Context(), f.owner, f.user.ID, f.user.Version, auth.UserInput{Username: f.user.Username, Email: f.user.Email, DisplayName: f.user.DisplayName, Locale: f.user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
	case "outage":
		f.sessions.getErr = errors.New("private referral session storage failure")
	case "cancel":
		cancel()
	case "policy":
		f.policy.Enabled = false
		policy := site.DefaultRegistrationPolicy()
		policy.Referral = &f.policy
		setEnhancedRegistration(t, f.s, "open", policy)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestReferralAuthorityAtBodyAndStoreBoundaries(t *testing.T) {
	for _, boundary := range []string{"body", "store"} {
		for _, operation := range []string{"generate", "disable", "enable", "claim"} {
			if boundary == "store" && operation == "claim" {
				continue // Credits have a separate storage-boundary fixture below.
			}
			for _, change := range []string{"logout", "logout-fallback", "logout-same-user-fallback", "suspension", "outage", "cancel", "allowed", "policy"} {
				if change == "policy" && operation != "generate" {
					continue
				}
				t.Run(boundary+"/"+operation+"/"+change, func(t *testing.T) {
					f := newReferralAuthorityFixture(t, operation)
					r := f.request(t, operation)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r = r.WithContext(ctx)
					if change == "logout-fallback" {
						r.AddCookie(f.fallback)
					}
					if change == "logout-same-user-fallback" {
						token, _, err := f.m.AuthenticateContext(t.Context(), "same-user", f.user.Username, "Account password for referral-reader 2026")
						if err != nil {
							t.Fatal(err)
						}
						r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
					}
					var beforeFile, beforeAudit []byte
					reached := false
					changeNow := func() {
						reached = true
						f.change(t, change, cancel)
						beforeFile, _ = os.ReadFile(f.userPath)
						beforeAudit, _ = os.ReadFile(f.journal)
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: changeNow}
					} else {
						f.users.beforeWrite = changeNow
					}
					response, aborted := serveWriteAuthorityRequest(t, f.h, r)
					if !reached {
						t.Fatal("request did not reach the controlled boundary")
					}
					ownerBalance, err := f.currency.Balance(t.Context(), f.user.ID)
					if err != nil {
						t.Fatal(err)
					}
					if change == "allowed" {
						if aborted || response.Code != 200 {
							t.Fatalf("allowed write failed: status=%d aborted=%v", response.Code, aborted)
						}
						if operation == "claim" && ownerBalance != 100 {
							t.Fatal("authorized rewards were not credited")
						}
						return
					}
					afterFile, _ := os.ReadFile(f.userPath)
					afterAudit, _ := os.ReadFile(f.journal)
					if !bytes.Equal(beforeFile, afterFile) || !bytes.Equal(beforeAudit, afterAudit) || ownerBalance != 0 {
						t.Error("revoked request changed account, audit or currency state")
					}
					if change == "cancel" {
						if !aborted || response.Body.Len() != 0 {
							t.Error("canceled referral request did not abort without a body")
						}
						return
					}
					want := 401
					if change == "outage" {
						want = 503
					}
					if change == "policy" {
						if response.Code != 409 && response.Code != 422 {
							t.Errorf("changed generation policy returned %d", response.Code)
						}
					} else if aborted || response.Code != want {
						t.Errorf("revoked write status=%d want=%d aborted=%v", response.Code, want, aborted)
					}
					if strings.Contains(response.Body.String(), "private referral") || response.Header().Get("Set-Cookie") != "" {
						t.Error("authority failure leaked private details or changed a cookie")
					}
				})
			}
		}
	}
}

func TestReferralReadRechecksAfterPrivateLookup(t *testing.T) {
	for _, change := range []string{"logout", "logout-fallback", "suspension", "outage", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			f := newReferralAuthorityFixture(t, "read")
			r := f.request(t, "read")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r = r.WithContext(ctx)
			if change == "logout-fallback" {
				r.AddCookie(f.fallback)
			}
			reached := false
			f.users.afterList = func() { reached = true; f.change(t, change, cancel) }
			response, aborted := serveWriteAuthorityRequest(t, f.h, r)
			if !reached {
				t.Fatal("request did not reach private lookup")
			}
			if change == "allowed" {
				if aborted || response.Code != 200 || !strings.Contains(response.Body.String(), f.user.Referral.Codes[0].Code) {
					t.Fatal("authorized user could not read their referral code")
				}
				return
			}
			if strings.Contains(response.Body.String(), f.user.Referral.Codes[0].ID) {
				t.Error("revoked request disclosed the private referral code")
			}
			if change == "cancel" {
				if !aborted || response.Body.Len() != 0 {
					t.Error("canceled private lookup did not abort")
				}
			} else {
				want := 401
				if change == "outage" {
					want = 503
				}
				if aborted || response.Code != want {
					t.Errorf("read status=%d want=%d", response.Code, want)
				}
			}
		})
	}
}

type referralAuthorityCreditStore struct {
	virtualcurrency.Store
	beforeCredit, afterCredit func()
}

func (s *referralAuthorityCreditStore) Credit(ctx context.Context, in virtualcurrency.CreditInput) (virtualcurrency.Entry, error) {
	if s.beforeCredit != nil {
		fn := s.beforeCredit
		s.beforeCredit = nil
		fn()
	}
	e, err := s.Store.Credit(ctx, in)
	if err == nil && s.afterCredit != nil {
		fn := s.afterCredit
		s.afterCredit = nil
		fn()
	}
	return e, err
}

func (f *referralAuthorityFixture) verifyInviteeEmail(t *testing.T, verified bool) {
	t.Helper()
	u := f.invitee
	var err error
	f.invitee, err = f.m.UpdateUser(t.Context(), f.owner, u.ID, u.Version, auth.UserInput{
		Username: u.Username, Email: u.Email, DisplayName: u.DisplayName, Locale: u.Locale,
		Status: auth.UserStatusActive, RoleSlugs: []string{"subscriber"}, Account: &auth.UserAccountInput{EmailVerified: verified},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f referralAuthorityFixture) balances(t *testing.T, wantOwner, wantInvitee int64) {
	t.Helper()
	for i, id := range []int64{f.user.ID, f.invitee.ID} {
		value, err := f.currency.Balance(t.Context(), id)
		want := []int64{wantOwner, wantInvitee}[i]
		if err != nil || value != want {
			t.Fatalf("reward recipient %d balance=%d want=%d: %v", i, value, want, err)
		}
	}
}

func TestReferralRewardsRetryAfterAuthorityChangeBetweenCredits(t *testing.T) {
	for _, change := range []string{"logout", "outage", "invitee-email"} {
		t.Run(change, func(t *testing.T) {
			f := newReferralAuthorityFixture(t, "claim", true)
			store := &referralAuthorityCreditStore{Store: f.currency}
			reached := false
			store.afterCredit = func() {
				reached = true
				if change == "invitee-email" {
					f.verifyInviteeEmail(t, false)
				} else {
					f.change(t, change, nil)
				}
			}
			f.s.SetCurrencyStore(store)
			response, aborted := serveWriteAuthorityRequest(t, f.h, f.request(t, "claim"))
			want := map[string]int{"logout": 401, "outage": 503, "invitee-email": 409}[change]
			if !reached || aborted || response.Code != want {
				t.Fatalf("second credit status=%d want=%d reached=%v aborted=%v", response.Code, want, reached, aborted)
			}
			f.balances(t, 100, 0)
			f.sessions.getErr = nil
			if change == "invitee-email" {
				f.verifyInviteeEmail(t, true)
			}
			token, p, err := f.m.AuthenticateContext(t.Context(), "retry", f.user.Username, "Account password for referral-reader 2026")
			if err != nil {
				t.Fatal(err)
			}
			f.cookie, f.actor = &http.Cookie{Name: auth.CookieName, Value: token}, p
			for range 2 {
				response, aborted = serveWriteAuthorityRequest(t, f.h, f.request(t, "claim"))
				if aborted || response.Code != 200 {
					t.Fatal("eligible retry failed", response.Code, aborted)
				}
				f.balances(t, 100, 20)
			}
		})
	}
}

func TestReferralRewardsUseCurrentEligibilityAndFrozenPolicy(t *testing.T) {
	for _, change := range []string{"invitee-email", "disable-new-referrals"} {
		t.Run(change, func(t *testing.T) {
			f := newReferralAuthorityFixture(t, "claim", true)
			store := &referralAuthorityCreditStore{Store: f.currency}
			reached := false
			store.beforeCredit = func() {
				reached = true
				if change == "invitee-email" {
					f.verifyInviteeEmail(t, false)
				} else {
					f.change(t, "policy", nil)
				}
			}
			f.s.SetCurrencyStore(store)
			response, aborted := serveWriteAuthorityRequest(t, f.h, f.request(t, "claim"))
			if !reached || aborted {
				t.Fatal("claim missed the credit boundary", reached, aborted)
			}
			if change == "invitee-email" {
				if response.Code != 409 {
					t.Fatal("lost email verification was accepted", response.Code)
				}
				f.balances(t, 0, 0)
			} else {
				if response.Code != 200 {
					t.Fatal("new registration policy canceled frozen rewards", response.Code)
				}
				f.balances(t, 100, 20)
			}
		})
	}
}

func TestReferralRewardsRecheckAtCreditBoundary(t *testing.T) {
	for _, change := range []string{"logout", "outage", "suspension", "invitee-suspension", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			f := newReferralAuthorityFixture(t, "claim")
			r := f.request(t, "claim")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r = r.WithContext(ctx)
			reached := false
			store := &referralAuthorityCreditStore{Store: f.currency}
			store.beforeCredit = func() {
				reached = true
				if change == "invitee-suspension" {
					u := f.invitee
					_, err := f.m.UpdateUser(t.Context(), f.owner, u.ID, u.Version, auth.UserInput{Username: u.Username, DisplayName: u.DisplayName, Locale: u.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					f.change(t, change, cancel)
				}
			}
			f.s.SetCurrencyStore(store)
			response, aborted := serveWriteAuthorityRequest(t, f.h, r)
			if !reached {
				t.Fatal("claim never reached currency store")
			}
			balances := make([]int64, 2)
			for i, id := range []int64{f.user.ID, f.invitee.ID} {
				var err error
				balances[i], err = f.currency.Balance(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
			}
			if change == "allowed" {
				if aborted || response.Code != 200 || !reflect.DeepEqual(balances, []int64{100, 20}) {
					t.Fatal("eligible credit failed", balances)
				}
				return
			}
			if !reflect.DeepEqual(balances, []int64{0, 0}) {
				t.Error("revoked or ineligible reward credited balances", balances)
			}
			if change == "cancel" {
				if !aborted {
					t.Error("canceled credit did not abort")
				}
			} else if response.Code == 200 && change != "invitee-suspension" {
				t.Error("revoked credit returned success")
			}
		})
	}
}
