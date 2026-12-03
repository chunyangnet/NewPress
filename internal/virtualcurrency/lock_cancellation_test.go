package virtualcurrency

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

type currencyLockReceipt struct {
	Entries []Entry
	FP      string
}

type currencyLockSpend struct {
	Entry Entry
	Found bool
}

type currencyLockAction struct {
	name  string
	write bool
	added int
	zero  any
	run   func(context.Context) (any, error)
}

func currencyLockFixture(t testing.TB, backend string) (*FileStore, []currencyLockAction) {
	t.Helper()
	s := lookupLedger(t, backend, 100)
	cfg := s.data.Settings
	cfg.CheckInEnabled = true
	cfg, err := s.UpdateSettings(context.Background(), cfg.Version, cfg)
	if err != nil {
		t.Fatal(err)
	}
	spend := SpendInput{UserID: 1, Amount: 1, ExpectedVersion: cfg.Version, RequestID: "lock-receipt-original", Reason: "lock fixture"}
	if _, _, err = s.Spend(context.Background(), spend); err != nil {
		t.Fatal(err)
	}
	pending := spend
	pending.RequestID = "lock-purchase-pending"
	actions := []currencyLockAction{
		{name: "ready", run: func(ctx context.Context) (any, error) { return nil, s.Ready(ctx) }},
		{name: "settings", zero: Settings{}, run: func(ctx context.Context) (any, error) { return s.Settings(ctx) }},
		{name: "update-settings", write: true, zero: Settings{}, run: func(ctx context.Context) (any, error) { return s.UpdateSettings(ctx, cfg.Version, cfg) }},
		{name: "balance", zero: int64(0), run: func(ctx context.Context) (any, error) { return s.Balance(ctx, 1) }},
		{name: "history", zero: []Entry(nil), run: func(ctx context.Context) (any, error) { return s.History(ctx, 1, 0, 5) }},
		{name: "wallet", zero: Wallet{}, run: func(ctx context.Context) (any, error) { return s.Wallet(ctx, 1, 0, 5) }},
		{name: "adjust", write: true, added: 1, zero: Entry{}, run: func(ctx context.Context) (any, error) {
			return s.Adjust(ctx, Adjustment{ActorID: 9, UserID: 1, Delta: 2, ExpectedVersion: cfg.Version, RequestID: "lock-adjust-pending", Reason: "lock fixture"})
		}},
		{name: "credit", write: true, added: 1, zero: Entry{}, run: func(ctx context.Context) (any, error) {
			return s.Credit(ctx, CreditInput{UserID: 1, Amount: 2, ExpectedVersion: cfg.Version, RequestID: "lock-credit-pending", Source: "lock fixture"})
		}},
		{name: "transfer", write: true, added: 2, zero: TransferResult{}, run: func(ctx context.Context) (any, error) {
			return s.Transfer(ctx, TransferInput{UserID: 1, RecipientID: 2, Amount: 2, ExpectedVersion: cfg.Version, RequestID: "lock-transfer-pending"})
		}},
		{name: "reward", write: true, added: 1, zero: RewardResult{}, run: func(ctx context.Context) (any, error) {
			return s.Reward(ctx, RewardInput{UserID: 1, Kind: RewardCheckIn, ExpectedVersion: cfg.Version, RequestID: "lock-checkin-pending", VerifiedEmail: true})
		}},
		{name: "receipt", zero: currencyLockReceipt{}, run: func(ctx context.Context) (any, error) {
			e, fp, err := s.Receipt(ctx, 1, lookupTransferRequest)
			return currencyLockReceipt{e, fp}, err
		}},
		{name: "purchases", zero: []Entry(nil), run: func(ctx context.Context) (any, error) { return s.PurchaseHistory(ctx, 1) }},
		{name: "spend-receipt", zero: currencyLockSpend{}, run: func(ctx context.Context) (any, error) {
			e, found, err := s.SpendReceipt(ctx, spend)
			return currencyLockSpend{e, found}, err
		}},
		{name: "spend", write: true, added: 1, zero: currencyLockSpend{}, run: func(ctx context.Context) (any, error) {
			e, found, err := s.Spend(ctx, pending)
			return currencyLockSpend{e, found}, err
		}},
		{name: "cancel-spend", write: true, added: 1, zero: currencyLockSpend{}, run: func(ctx context.Context) (any, error) {
			e, found, err := s.CancelSpend(ctx, pending)
			return currencyLockSpend{e, found}, err
		}},
	}
	return s, actions
}

func TestCurrencyStoreCancellationWhileContended(t *testing.T) {
	_, prototypes := currencyLockFixture(t, "memory")
	for _, backend := range []string{"memory", "file"} {
		for actionIndex, prototype := range prototypes {
			for _, holder := range []string{"writer", "reader"} {
				// A second reader must be allowed through; checked separately below.
				if holder == "reader" && !prototype.write {
					continue
				}
				for _, phase := range []string{"already-cancelled", "cancel-with-holder-retained", "deadline-with-holder-retained"} {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", backend, prototype.name, holder, phase), func(t *testing.T) {
						s, actions := currencyLockFixture(t, backend)
						action := actions[actionIndex]
						t.Log("operation:", action.name)
						before := cloneState(s.data)
						beforeDigest, beforeExists := s.digest, s.exists
						var beforeFile []byte
						if s.path != "" {
							var err error
							beforeFile, err = os.ReadFile(s.path)
							if err != nil {
								t.Fatal(err)
							}
						}
						ctx, cancel := context.WithCancel(t.Context())
						if phase == "deadline-with-holder-retained" {
							cancel()
							ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
						}
						defer cancel()
						if phase == "already-cancelled" {
							cancel()
						}
						unlock := s.mu.Unlock
						if holder == "reader" {
							s.mu.RLock()
							unlock = s.mu.RUnlock
						} else {
							s.mu.Lock()
						}
						locked := true
						defer func() {
							if locked {
								unlock()
							}
						}()
						type result struct {
							value any
							err   error
						}
						started, done := make(chan struct{}), make(chan result, 1)
						go func() { close(started); value, err := action.run(ctx); done <- result{value, err} }()
						<-started
						if phase == "cancel-with-holder-retained" {
							cancel()
						}
						<-ctx.Done()
						var got result
						select {
						case got = <-done:
						case <-time.After(250 * time.Millisecond):
							t.Error("cancelled operation still waits for unrelated holder:", action.name)
							unlock()
							locked = false
							select {
							case got = <-done:
							case <-time.After(2 * time.Second):
								t.Fatal("operation stuck after release")
							}
						}
						if !errors.Is(got.err, ctx.Err()) || !reflect.DeepEqual(got.value, action.zero) {
							t.Fatalf("got %#v / %v, want zero / %v", got.value, got.err, ctx.Err())
						}
						if locked {
							unlock()
							locked = false
						}
						if !reflect.DeepEqual(before, s.data) || s.digest != beforeDigest || s.exists != beforeExists {
							t.Fatal("cancelled operation changed ledger")
						}
						if s.path != "" {
							afterFile, err := os.ReadFile(s.path)
							if err != nil || !reflect.DeepEqual(beforeFile, afterFile) {
								t.Fatal("cancelled operation changed file", err)
							}
						}
						live, stop := context.WithTimeout(t.Context(), 2*time.Second)
						defer stop()
						if _, err := action.run(live); err != nil {
							t.Fatal("normal retry failed", action.name, err)
						}
						if len(s.data.Entries) != len(before.Entries)+action.added || validateFileState(s.data) != nil {
							t.Fatal("retry changed entry count or invalidated ledger")
						}
						committed := cloneState(s.data)
						if action.write {
							_, err := action.run(live)
							if action.name == "update-settings" {
								if !errors.Is(err, ErrConflict) {
									t.Fatal("stale settings retry did not conflict", err)
								}
							} else if err != nil {
								t.Fatal("idempotent retry failed", err)
							}
							if !reflect.DeepEqual(committed, s.data) {
								t.Fatal("retry committed twice")
							}
						}
						if s.path != "" {
							reopened, err := NewFileStore(s.path)
							if err != nil || !reflect.DeepEqual(committed, reopened.data) {
								t.Fatal("reopened ledger differs", err)
							}
						}
						if err := s.Ready(live); err != nil {
							t.Fatal("retry left store unavailable", err)
						}
					})
				}
			}
		}
	}
}

func TestCurrencyStoreConcurrentReaders(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			s, actions := currencyLockFixture(t, backend)
			s.mu.RLock()
			defer s.mu.RUnlock()
			for _, action := range actions {
				if action.write {
					continue
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				if _, err := action.run(ctx); err != nil {
					t.Error("reader blocked another reader", action.name, err)
				}
				cancel()
			}
		})
	}
}

func TestCurrencyStoreCancelledQueueLeavesLiveRequests(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, holder := range []string{"writer", "reader"} {
			t.Run(backend+"/"+holder, func(t *testing.T) {
				s, actions := currencyLockFixture(t, backend)
				before := cloneState(s.data)
				unlock := s.mu.Unlock
				if holder == "reader" {
					s.mu.RLock()
					unlock = s.mu.RUnlock
				} else {
					s.mu.Lock()
				}
				locked := true
				defer func() {
					if locked {
						unlock()
					}
				}()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				const waiters = 32
				done := make(chan error, waiters)
				var started sync.WaitGroup
				started.Add(waiters)
				for i := range waiters {
					action := actions[7] // credit waits behind either kind of holder
					if holder == "writer" && i%2 == 0 {
						action = actions[5]
					}
					go func() { started.Done(); _, err := action.run(ctx); done <- err }()
				}
				started.Wait()
				cancel()
				timer := time.NewTimer(250 * time.Millisecond)
				defer timer.Stop()
				for received := 0; received < waiters; received++ {
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							t.Error("unexpected cancelled waiter result", err)
						}
					case <-timer.C:
						t.Errorf("%d cancelled requests retained behind holder", waiters-received)
						unlock()
						locked = false
						for ; received < waiters; received++ {
							<-done
						}
					}
				}
				if locked {
					unlock()
					locked = false
				}
				if !reflect.DeepEqual(before, s.data) {
					t.Fatal("cancelled queue changed ledger")
				}
				live, stop := context.WithTimeout(t.Context(), 2*time.Second)
				defer stop()
				if _, err := actions[7].run(live); err != nil {
					t.Fatal("live writer failed after queue cancellation", err)
				}
				if _, err := actions[5].run(live); err != nil {
					t.Fatal("live reader failed after queue cancellation", err)
				}
				if len(s.data.Entries) != len(before.Entries)+1 || validateFileState(s.data) != nil {
					t.Fatal("queue damaged ledger")
				}
			})
		}
	}
}

func BenchmarkCurrencyLockReads(b *testing.B) {
	s := lookupLedger(b, "memory", 100)
	for _, mode := range []string{"background", "cancelable"} {
		ctx, cancel := context.WithCancel(context.Background())
		if mode == "background" {
			cancel()
			ctx = context.Background()
		}
		b.Run(mode, func(b *testing.B) {
			for _, parallel := range []bool{false, true} {
				b.Run(fmt.Sprintf("parallel=%t", parallel), func(b *testing.B) {
					if balance, err := s.Balance(ctx, 1); err != nil || balance != 90 {
						b.Fatal(balance, err)
					}
					b.ReportAllocs()
					read := func() {
						if balance, err := s.Balance(ctx, 1); err != nil || balance != 90 {
							b.Error(balance, err)
						}
					}
					if parallel {
						b.RunParallel(func(pb *testing.PB) {
							for pb.Next() {
								read()
							}
						})
					} else {
						for b.Loop() {
							read()
						}
					}
				})
			}
		})
		cancel()
	}
}
