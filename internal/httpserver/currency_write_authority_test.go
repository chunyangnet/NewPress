package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/virtualcurrency"
)

func currencyAuthorityRequest(t *testing.T, operation string, cookie *http.Cookie, actor auth.Principal, recipient int64, cfg virtualcurrency.Settings) *http.Request {
	t.Helper()
	version := strconv.FormatInt(cfg.Version, 10)
	method, path, body := http.MethodPost, "/admin/currency/", ""
	form := url.Values{"csrf_token": {actor.CSRFToken}, "version": {version}}
	switch operation {
	case "settings-json", "settings-form":
		cfg.Name = "Reauthorized currency"
		dto := currencySettingsView(cfg)
		if operation == "settings-json" {
			method, path = http.MethodPut, "/api/v1/admin/currencies/main"
			body = currencyJSON(t, map[string]any{"settings": dto})
		} else {
			form.Set("action", "settings")
			var fields map[string]any
			if err := json.Unmarshal([]byte(currencyJSON(t, dto)), &fields); err != nil {
				t.Fatal(err)
			}
			for key, value := range fields {
				if key == "precision_locked" || key == "registration_since" || key == "publication_since" {
					continue
				}
				if enabled, ok := value.(bool); ok {
					if enabled {
						form.Set(key, "on")
					} else {
						form.Set(key, "off")
					}
				} else {
					form.Set(key, fmt.Sprint(value))
				}
			}
		}
	case "module-json", "module-form":
		if operation == "module-json" {
			method, path = http.MethodPatch, "/api/v1/admin/currencies/main/modules/identity"
			body = currencyJSON(t, map[string]any{"version": version, "values": map[string]any{"name": "Reauthorized currency"}})
		} else {
			form.Set("action", "settings")
			form.Set("module", "identity")
			form.Set("name", "Reauthorized currency")
			form.Set("enabled", "on")
			form.Set("symbol", cfg.Symbol)
			form.Set("precision", strconv.Itoa(cfg.Precision))
			form.Set("max_balance", currencyAmount(cfg.MaxBalance, cfg.Precision))
		}
	case "adjust-json", "adjust-form":
		if operation == "adjust-json" {
			path = "/api/v1/admin/currencies/main/adjust"
			body = currencyJSON(t, map[string]any{"user_id": strconv.FormatInt(recipient, 10), "delta": "1.00", "reason": "authority regression", "version": version, "request_id": "currency-authority-adjust"})
		} else {
			form.Set("action", "adjust")
			form.Set("user_id", strconv.FormatInt(recipient, 10))
			form.Set("delta", "1.00")
			form.Set("reason", "authority regression")
			form.Set("request_id", "currency-authority-adjust")
		}
	case "create-json", "create-form":
		if operation == "create-json" {
			path = "/api/v1/admin/currencies"
			body = `{"key":"guarded","name":"Guarded currency","symbol":"G","precision":2,"request_id":"currency-authority-create"}`
		} else {
			form.Del("version")
			form.Set("action", "create")
			form.Set("key", "guarded")
			form.Set("name", "Guarded currency")
			form.Set("symbol", "G")
			form.Set("precision", "2")
			form.Set("request_id", "currency-authority-create")
		}
	case "transfer":
		path = "/api/v1/social/wallets/main/transfer"
		body = currencyJSON(t, map[string]any{"recipient_id": strconv.FormatInt(recipient, 10), "amount": "1.00", "version": version, "request_id": "currency-authority-transfer"})
	case "check-in":
		path = "/api/v1/social/wallets/main/check-in"
		body = currencyJSON(t, map[string]any{"version": version, "request_id": "currency-authority-checkin"})
	case "sync":
		path, body = "/api/v1/social/wallets/main/sync", `{}`
	default:
		t.Fatal("unknown operation", operation)
	}
	if body == "" {
		body = form.Encode()
	}
	r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body))
	r.AddCookie(cookie)
	r.Header.Set("Origin", "https://example.test")
	r.Header.Set("X-CSRF-Token", actor.CSRFToken)
	r.Header.Set("Content-Type", "application/json")
	if strings.HasSuffix(operation, "-form") {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}

// Pause inside the storage adapter, after request parsing and business reads.
// The concrete store must use the propagated guard when the wait ends.
type currencyAuthorityDelayedStore struct {
	virtualcurrency.Store
	once             sync.Once
	reached, release chan struct{}
}

func (s *currencyAuthorityDelayedStore) wait() { s.once.Do(func() { close(s.reached); <-s.release }) }
func (s *currencyAuthorityDelayedStore) UpdateSettings(ctx context.Context, version int64, cfg virtualcurrency.Settings) (virtualcurrency.Settings, error) {
	s.wait()
	return s.Store.UpdateSettings(ctx, version, cfg)
}
func (s *currencyAuthorityDelayedStore) Adjust(ctx context.Context, in virtualcurrency.Adjustment) (virtualcurrency.Entry, error) {
	s.wait()
	return s.Store.Adjust(ctx, in)
}
func (s *currencyAuthorityDelayedStore) Transfer(ctx context.Context, in virtualcurrency.TransferInput) (virtualcurrency.TransferResult, error) {
	s.wait()
	return s.Store.Transfer(ctx, in)
}
func (s *currencyAuthorityDelayedStore) Reward(ctx context.Context, in virtualcurrency.RewardInput) (virtualcurrency.RewardResult, error) {
	s.wait()
	return s.Store.Reward(ctx, in)
}

func TestCurrencyWritesRecheckAuthorityAfterStoreDelay(t *testing.T) {
	for _, operation := range []string{"settings-json", "adjust-json", "transfer", "check-in", "sync"} {
		for _, change := range []string{"logout", "outage", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				s, handler, manager, sessions, _, owner := newSettingsPageSessionServer(t)
				store, cfg := currencyHTTPStore(t, s, true)
				cfg.RequireVerifiedEmail = false
				var err error
				cfg, err = store.UpdateSettings(t.Context(), cfg.Version, cfg)
				if err != nil {
					t.Fatal(err)
				}
				_, cookie, actor := createAndLoginTestUser(t, manager, owner, "currency-delayed", "currency-delayed@example.test", "Delayed actor", "administrator")
				if _, err = store.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: actor.UserID, Delta: 1000, ExpectedVersion: cfg.Version, RequestID: "currency-delay-seed", Reason: "delay seed"}); err != nil {
					t.Fatal(err)
				}
				delayed := &currencyAuthorityDelayedStore{Store: store, reached: make(chan struct{}), release: make(chan struct{})}
				s.SetCurrencyStore(delayed)
				before := snapshotCurrencyAuthority(t, s, store, actor.UserID, owner.UserID)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request := currencyAuthorityRequest(t, operation, cookie, actor, owner.UserID, cfg).WithContext(ctx)
				type result struct {
					response *httptest.ResponseRecorder
					aborted  bool
				}
				done := make(chan result, 1)
				go func() { r, a := serveWriteAuthorityRequest(t, handler, request); done <- result{r, a} }()
				released := false
				defer func() {
					if !released {
						close(delayed.release)
					}
				}()
				select {
				case <-delayed.reached:
				case <-time.After(5 * time.Second):
					t.Fatal("handler did not reach storage wait")
				}
				switch change {
				case "logout":
					if err = manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				case "outage":
					sessions.getErr = errors.New("private delayed currency session details")
				case "cancel":
					cancel()
				}
				close(delayed.release)
				released = true
				var resultValue result
				select {
				case resultValue = <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("handler did not finish after storage wait")
				}
				after := snapshotCurrencyAuthority(t, s, store, actor.UserID, owner.UserID)
				if change == "allowed" {
					want := 200
					if operation == "adjust-json" {
						want = 201
					}
					if resultValue.aborted || resultValue.response.Code != want || reflect.DeepEqual(before, after) {
						t.Fatalf("allowed delayed write failed: status=%d aborted=%v", resultValue.response.Code, resultValue.aborted)
					}
					return
				}
				if !reflect.DeepEqual(before, after) {
					t.Error("authority changed while waiting but ledger was mutated")
				}
				if change == "cancel" {
					if !resultValue.aborted {
						t.Error("cancelled delayed write was not aborted")
					}
					return
				}
				want := 401
				if change == "outage" {
					want = 503
				}
				if resultValue.aborted || resultValue.response.Code != want {
					t.Fatalf("delayed write: status=%d want=%d", resultValue.response.Code, want)
				}
			})
		}
	}
}

type currencyAuthoritySnapshot struct {
	Settings                       virtualcurrency.Settings
	ActorBalance, RecipientBalance int64
	History                        []virtualcurrency.Entry
	Catalog                        []virtualcurrency.Currency
}

type currencyAuthorityReceiptStore struct {
	virtualcurrency.Store
	afterReceipt func()
}

func (s *currencyAuthorityReceiptStore) Receipt(ctx context.Context, actor int64, requestID string) ([]virtualcurrency.Entry, string, error) {
	entries, fp, err := s.Store.Receipt(ctx, actor, requestID)
	s.afterReceipt()
	return entries, fp, err
}

func TestCurrencyTransferReplayRechecksAfterReceiptRead(t *testing.T) {
	for _, change := range []string{"logout", "outage", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, handler, manager, sessions, cookie, actor := newSettingsPageSessionServer(t)
			store, cfg := currencyHTTPStore(t, s, false)
			_, _, recipient := createAndLoginTestUser(t, manager, actor, "currency-recipient", "currency-recipient@example.test", "Receipt recipient", "subscriber")
			if _, err := store.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: actor.UserID, UserID: actor.UserID, Delta: 1000, ExpectedVersion: cfg.Version, RequestID: "currency-receipt-seed", Reason: "receipt seed"}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Transfer(t.Context(), virtualcurrency.TransferInput{UserID: actor.UserID, RecipientID: recipient.UserID, Amount: 100, ExpectedVersion: cfg.Version, RequestID: "currency-authority-transfer"}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.SetCurrencyStore(&currencyAuthorityReceiptStore{Store: store, afterReceipt: func() {
				switch change {
				case "logout":
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				case "outage":
					sessions.getErr = errors.New("private receipt session details")
				case "cancel":
					cancel()
				}
			}})
			before := snapshotCurrencyAuthority(t, s, store, actor.UserID, recipient.UserID)
			r := currencyAuthorityRequest(t, "transfer", cookie, actor, recipient.UserID, cfg).WithContext(ctx)
			response, aborted := serveWriteAuthorityRequest(t, handler, r)
			if !reflect.DeepEqual(before, snapshotCurrencyAuthority(t, s, store, actor.UserID, recipient.UserID)) {
				t.Fatal("receipt replay changed money or catalog")
			}
			if change == "cancel" {
				if !aborted {
					t.Fatal("canceled receipt read was not aborted")
				}
				return
			}
			want := 401
			if change == "outage" {
				want = 503
			}
			if change == "allowed" {
				want = 200
			}
			if aborted || response.Code != want {
				t.Fatalf("receipt authority: status=%d want=%d", response.Code, want)
			}
		})
	}
}

func snapshotCurrencyAuthority(t *testing.T, s *Server, store virtualcurrency.Store, actor, recipient int64) currencyAuthoritySnapshot {
	t.Helper()
	var result currencyAuthoritySnapshot
	var err error
	if result.Settings, err = store.Settings(t.Context()); err != nil {
		t.Fatal(err)
	}
	if result.ActorBalance, err = store.Balance(t.Context(), actor); err != nil {
		t.Fatal(err)
	}
	if result.RecipientBalance, err = store.Balance(t.Context(), recipient); err != nil {
		t.Fatal(err)
	}
	if result.History, err = store.History(t.Context(), actor, 0, 100); err != nil {
		t.Fatal(err)
	}
	if result.Catalog, err = s.currencyCatalog.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCurrencyWritesRecheckOriginalAuthorityAfterBody(t *testing.T) {
	operations := []string{"settings-json", "settings-form", "module-json", "module-form", "adjust-json", "adjust-form", "create-json", "create-form", "transfer", "check-in", "sync"}
	for _, operation := range operations {
		changes := []string{"logout", "outage", "cancel", "allowed"}
		if operation == "adjust-json" || operation == "adjust-form" || operation == "transfer" {
			changes = append(changes, "logout-with-fallback", "same-account-replacement", "suspension")
			if operation != "transfer" {
				changes = append(changes, "permission")
			}
		}
		for _, change := range changes {
			t.Run(operation+"/"+change, func(t *testing.T) {
				s, handler, manager, sessions, ownerCookie, owner := newSettingsPageSessionServer(t)
				store, cfg := currencyHTTPStore(t, s, true)
				cfg.RequireVerifiedEmail = false
				var err error
				if cfg, err = store.UpdateSettings(t.Context(), cfg.Version, cfg); err != nil {
					t.Fatal(err)
				}
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "currency-actor", "currency-actor@example.test", "Currency actor", "administrator")
				if _, err = store.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: actor.UserID, Delta: 1000, ExpectedVersion: cfg.Version, RequestID: "currency-authority-seed", Reason: "authority seed"}); err != nil {
					t.Fatal(err)
				}
				request := currencyAuthorityRequest(t, operation, cookie, actor, owner.UserID, cfg)
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				if change == "same-account-replacement" {
					// A valid replacement for the same account must not take over this request.
					token, _, e := manager.AuthenticateContext(t.Context(), "replacement", user.Username, "Account password for "+user.Username+" 2026")
					if e != nil {
						t.Fatal(e)
					}
					request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
				}
				before := snapshotCurrencyAuthority(t, s, store, actor.UserID, owner.UserID)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(ctx)
				changed := false
				request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
					changed = true
					switch change {
					case "logout", "logout-with-fallback", "same-account-replacement":
						if e := manager.RevokeSessionContext(t.Context(), cookie.Value); e != nil {
							t.Fatal(e)
						}
					case "outage":
						sessions.getErr = errors.New("private currency session storage details")
					case "cancel":
						cancel()
					case "permission", "suspension":
						status, role := auth.UserStatusActive, "subscriber"
						if change == "suspension" {
							status, role = auth.UserStatusSuspended, "administrator"
						}
						if _, e := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: status, RoleSlugs: []string{role}}); e != nil {
							t.Fatal(e)
						}
					}
				}}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				after := snapshotCurrencyAuthority(t, s, store, actor.UserID, owner.UserID)
				if !changed {
					t.Fatal("body barrier was not reached")
				}
				if change == "allowed" {
					want := 200
					if strings.HasSuffix(operation, "-form") {
						want = 303
					} else if operation == "create-json" || operation == "adjust-json" {
						want = 201
					}
					if aborted || response.Code != want || reflect.DeepEqual(before, after) {
						t.Fatalf("allowed write: status=%d aborted=%v mutated=%v body=%s", response.Code, aborted, !reflect.DeepEqual(before, after), response.Body.String())
					}
					return
				}
				if !reflect.DeepEqual(before, after) {
					t.Errorf("unauthorized write changed ledger or catalog: status=%d", response.Code)
				}
				if change == "cancel" {
					if !aborted {
						t.Errorf("cancelled request not aborted: status=%d", response.Code)
					}
					return
				}
				want := 401
				if change == "permission" {
					want = 403
				}
				if change == "outage" {
					want = 503
				}
				if aborted || response.Code != want {
					t.Errorf("revoked write: status=%d want=%d aborted=%v body=%s", response.Code, want, aborted, response.Body.String())
				}
				if change == "outage" && (response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private currency")) {
					t.Error("outage did not preserve session and hide storage details")
				}
			})
		}
	}
}
