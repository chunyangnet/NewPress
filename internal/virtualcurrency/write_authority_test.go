package virtualcurrency

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

var errCurrencyWriteRevoked = errors.New("original currency authority revoked")

func TestCurrencyWriteAuthorizationAfterLockWait(t *testing.T) {
	_, prototypes := currencyLockFixture(t, "memory")
	for _, backend := range []string{"memory", "file"} {
		for index, prototype := range prototypes {
			if !prototype.write {
				continue
			}
			for _, outcome := range []string{"revoked", "cancel-at-check", "allowed"} {
				t.Run(backend+"/"+prototype.name+"/"+outcome, func(t *testing.T) {
					s, actions := currencyLockFixture(t, backend)
					action := actions[index]
					before := cloneState(s.data)
					var beforeBytes []byte
					if backend == "file" {
						var e error
						beforeBytes, e = os.ReadFile(s.path)
						if e != nil {
							t.Fatal(e)
						}
					}
					parent, cancel := context.WithCancel(t.Context())
					defer cancel()
					var revoked atomic.Bool
					var checks atomic.Int32
					ctx := WithWriteAuthorization(parent, func(context.Context) error {
						checks.Add(1)
						if outcome == "cancel-at-check" {
							cancel()
							return nil
						}
						if revoked.Load() {
							return errCurrencyWriteRevoked
						}
						return nil
					})
					s.mu.RLock()
					locked := true
					defer func() {
						if locked {
							s.mu.RUnlock()
						}
					}()
					done := make(chan error, 1)
					go func() { _, e := action.run(ctx); done <- e }()
					waitCurrencyWriter(t, &s.mu)
					if checks.Load() != 0 {
						t.Fatal("authority checked before lock admission")
					}
					revoked.Store(outcome == "revoked")
					s.mu.RUnlock()
					locked = false
					var err error
					select {
					case err = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("write did not finish after unlock")
					}
					if checks.Load() == 0 {
						t.Error("write bypassed authorization")
					}
					if outcome == "allowed" {
						if err != nil || reflect.DeepEqual(before, s.data) {
							t.Fatalf("allowed mutation failed: %v", err)
						}
						return
					}
					want := errCurrencyWriteRevoked
					if outcome == "cancel-at-check" {
						want = context.Canceled
					}
					if !errors.Is(err, want) || !reflect.DeepEqual(before, s.data) {
						t.Errorf("rejected write: err=%v mutated=%v", err, !reflect.DeepEqual(before, s.data))
					}
					if backend == "file" {
						after, e := os.ReadFile(s.path)
						if e != nil || string(beforeBytes) != string(after) {
							t.Error("rejected mutation changed persisted ledger")
						}
						reopened, e := NewFileStore(s.path)
						if e != nil || !reflect.DeepEqual(before, reopened.data) {
							t.Error("reopened ledger differs after denial")
						}
					}
					// Denial must not consume the idempotency key or poison a later trusted retry.
					if _, err = action.run(t.Context()); err != nil || reflect.DeepEqual(before, s.data) {
						t.Errorf("retry failed: %v", err)
					}
				})
			}
		}
	}
}

func TestCatalogWriteAuthorizationAfterLockWait(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, outcome := range []string{"revoked", "cancel-at-check", "allowed"} {
			t.Run(backend+"/"+outcome, func(t *testing.T) {
				c := catalogRequestFixture(t, backend)
				before, err := c.List(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				var revoked atomic.Bool
				var checks atomic.Int32
				ctx := WithWriteAuthorization(parent, func(context.Context) error {
					checks.Add(1)
					if outcome == "cancel-at-check" {
						cancel()
						return nil
					}
					if revoked.Load() {
						return errCurrencyWriteRevoked
					}
					return nil
				})
				c.mu.RLock()
				locked := true
				defer func() {
					if locked {
						c.mu.RUnlock()
					}
				}()
				done := make(chan error, 1)
				go func() { _, _, e := c.Create(ctx, catalogRequestInput()); done <- e }()
				waitCurrencyWriter(t, &c.mu)
				revoked.Store(outcome == "revoked")
				c.mu.RUnlock()
				locked = false
				select {
				case err = <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("catalog write did not finish")
				}
				after, e := c.List(t.Context())
				if e != nil {
					t.Fatal(e)
				}
				if checks.Load() == 0 {
					t.Error("catalog bypassed authority")
				}
				if outcome == "allowed" {
					if err != nil || len(after) != len(before)+1 {
						t.Fatalf("allowed creation: %v", err)
					}
					return
				}
				want := errCurrencyWriteRevoked
				if outcome == "cancel-at-check" {
					want = context.Canceled
				}
				if !errors.Is(err, want) || !reflect.DeepEqual(before, after) {
					t.Errorf("rejected creation: %v catalog_changed=%v", err, !reflect.DeepEqual(before, after))
				}
				if _, _, e = c.Create(t.Context(), catalogRequestInput()); e != nil {
					t.Errorf("trusted retry failed: %v", e)
				}
			})
		}
	}
}

// The first ledger preparation is authorized. Revocation while waiting for the
// main ledger must still prevent publication of the new catalog entry.
func TestCatalogWriteAuthorizationAfterPrimaryLedgerWait(t *testing.T) {
	c := catalogRequestFixture(t, "file")
	primary := c.stores[DefaultCurrencyKey].(*FileStore)
	if err := primary.persist(t.Context(), cloneState(primary.data)); err != nil {
		t.Fatal(err)
	}
	before, err := c.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var revoked atomic.Bool
	var checks atomic.Int32
	ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
		checks.Add(1)
		if revoked.Load() {
			return errCurrencyWriteRevoked
		}
		return nil
	})
	primary.mu.RLock()
	locked := true
	defer func() {
		if locked {
			primary.mu.RUnlock()
		}
	}()
	done := make(chan error, 1)
	go func() { _, _, e := c.Create(ctx, catalogRequestInput()); done <- e }()
	waitCurrencyWriter(t, &primary.mu)
	if checks.Load() != 1 {
		t.Error("fixture did not authorize exactly the unpublished child ledger")
	}
	revoked.Store(true)
	primary.mu.RUnlock()
	locked = false
	select {
	case err = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("primary wait did not finish")
	}
	if !errors.Is(err, errCurrencyWriteRevoked) || checks.Load() != 2 {
		t.Fatalf("catalog commit was not rechecked: %v checks=%d", err, checks.Load())
	}
	after, e := c.List(t.Context())
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("revoked creation published a catalog entry", e)
	}
	reopened, e := NewFileCatalog(c.root)
	if e != nil {
		t.Fatal("unpublished empty ledger broke recovery", e)
	}
	if _, replayed, e := reopened.Create(t.Context(), catalogRequestInput()); e != nil || replayed {
		t.Fatal("authorized retry could not adopt the empty ledger", e, replayed)
	}
}

func TestCurrencyAuthorizationGuardContract(t *testing.T) {
	for _, outcome := range []string{"trusted", "allowed", "denied", "already-canceled", "cancel-in-check"} {
		t.Run(outcome, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			ctx := parent
			if outcome != "trusted" {
				ctx = WithWriteAuthorization(parent, func(context.Context) error {
					checks++
					if outcome == "denied" {
						return errCurrencyWriteRevoked
					}
					if outcome == "cancel-in-check" {
						cancel()
					}
					return nil
				})
			}
			if outcome == "already-canceled" {
				cancel()
			}
			err := CheckWriteAuthorization(ctx)
			var want error
			if outcome == "denied" {
				want = errCurrencyWriteRevoked
			}
			if outcome == "already-canceled" || outcome == "cancel-in-check" {
				want = context.Canceled
			}
			wantChecks := 1
			if outcome == "trusted" || outcome == "already-canceled" {
				wantChecks = 0
			}
			if !errors.Is(err, want) || checks != wantChecks {
				t.Fatalf("guard=%v checks=%d", err, checks)
			}
		})
	}
}

func TestCurrencyWriteAuthorizationOnReplay(t *testing.T) {
	_, prototypes := currencyLockFixture(t, "memory")
	for _, backend := range []string{"memory", "file"} {
		for index, prototype := range prototypes {
			if !prototype.write || prototype.name == "update-settings" {
				continue
			}
			t.Run(backend+"/"+prototype.name, func(t *testing.T) {
				s, actions := currencyLockFixture(t, backend)
				action := actions[index]
				if _, err := action.run(t.Context()); err != nil {
					t.Fatal(err)
				}
				before := cloneState(s.data)
				checks := 0
				ctx := WithWriteAuthorization(t.Context(), func(context.Context) error { checks++; return errCurrencyWriteRevoked })
				if _, err := action.run(ctx); !errors.Is(err, errCurrencyWriteRevoked) || checks != 1 || !reflect.DeepEqual(before, s.data) {
					t.Fatalf("replay bypassed original authority: err=%v checks=%d", err, checks)
				}
				if _, err := action.run(t.Context()); err != nil || !reflect.DeepEqual(before, s.data) {
					t.Fatal("trusted replay did not remain idempotent", err)
				}
			})
		}
		for _, kind := range []string{"checkin-period", "catalog"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				checks := 0
				ctx := WithWriteAuthorization(t.Context(), func(context.Context) error { checks++; return errCurrencyWriteRevoked })
				if kind == "catalog" {
					c := catalogRequestFixture(t, backend)
					if _, _, err := c.Create(t.Context(), catalogRequestInput()); err != nil {
						t.Fatal(err)
					}
					if item, replayed, err := c.Create(ctx, catalogRequestInput()); !errors.Is(err, errCurrencyWriteRevoked) || replayed || item.Key != "" || checks != 1 {
						t.Fatalf("catalog replay bypassed guard: %v checks=%d", err, checks)
					}
					return
				}
				s, actions := currencyLockFixture(t, backend)
				for _, action := range actions {
					if action.name == "reward" {
						if _, err := action.run(t.Context()); err != nil {
							t.Fatal(err)
						}
					}
				}
				before := cloneState(s.data)
				_, err := s.Reward(ctx, RewardInput{UserID: 1, Kind: RewardCheckIn, ExpectedVersion: s.data.Settings.Version, RequestID: "authority-new-request-same-period", VerifiedEmail: true})
				if !errors.Is(err, errCurrencyWriteRevoked) || checks != 1 || !reflect.DeepEqual(before, s.data) {
					t.Fatalf("checkin period replay bypassed guard: %v checks=%d", err, checks)
				}
			})
		}
	}
}
