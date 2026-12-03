package virtualcurrency

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
)

func walletReadFixture(tb testing.TB, backend string) (*FileStore, time.Time, []Entry) {
	tb.Helper()
	s := lookupLedger(tb, backend, 5000)
	d := cloneState(s.data)
	d.Settings.CheckInEnabled = true
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	add := func(e Entry, request, fp string) {
		e.ID, e.OperationID = d.NextEntryID, d.NextOpID
		key := strconv.FormatInt(e.UserID, 10)
		e.Balance = d.Balances[key] + e.Delta
		d.Balances[key] = e.Balance
		d.Entries = append(d.Entries, e)
		d.Operations = append(d.Operations, Operation{ID: e.OperationID, ActorID: e.ActorID, RequestID: request, Fingerprint: fp, EntryIDs: []int64{e.ID}})
		d.NextEntryID++
		d.NextOpID++
	}
	add(Entry{UserID: 2, Delta: 100, Kind: "credit", Reason: "wallet fixture", CreatedAt: now.Add(-48 * time.Hour)}, "wallet-fixture-credit", CreditFingerprint(2, 100, "wallet fixture"))
	for _, cancel := range []bool{false, true} {
		amount, kind, delta, request := int64(4), PurchasePayment, int64(-4), "wallet-fixture-purchase"
		if cancel {
			amount, kind, delta, request = 7, PurchaseCanceled, 0, "wallet-fixture-cancel"
		}
		add(Entry{UserID: 2, ActorID: 2, Delta: delta, PurchaseAmount: amount, Kind: kind, Reason: "wallet purchase", CreatedAt: now.Add(-48 * time.Hour)}, request, SpendFingerprint(2, amount, "wallet purchase"))
	}
	rewards := []struct {
		kind          string
		delta, source int64
		ago           time.Duration
		request       string
	}{
		{RewardCheckIn, 3, 0, 25 * time.Hour, "wallet-checkin-old"},
		{RewardRegistration, 11, 2, 24 * time.Hour, ""},
		{RewardPublication, 13, 901, 24*time.Hour - time.Nanosecond, ""},
		{RewardCheckIn, 5, 0, time.Hour, "wallet-checkin-latest"},
		{RewardCheckIn, 2, 0, 3 * time.Hour, "wallet-checkin-outoforder"},
	}
	for _, reward := range rewards {
		created := now.Add(-reward.ago)
		actor, request, fp, err := RewardIdentity(RewardInput{UserID: 2, SourceID: reward.source, Kind: reward.kind, RequestID: reward.request, ExpectedVersion: 1, OccurredAt: created})
		if err != nil {
			tb.Fatal(err)
		}
		add(Entry{UserID: 2, ActorID: actor, SourceID: reward.source, Delta: reward.delta, Kind: reward.kind, Reason: RewardReason(reward.kind), CreatedAt: created}, request, fp)
	}
	for i, amount := range []int64{6, 4, 3} {
		created := now.Add(-[]time.Duration{23 * time.Hour, 24 * time.Hour, 26 * time.Hour}[i])
		first, operation := d.NextEntryID, d.NextOpID
		for _, e := range []Entry{
			{ID: first, OperationID: operation, UserID: 2, PeerID: 3, ActorID: 2, Delta: -amount, Kind: "transfer_out", CreatedAt: created},
			{ID: first + 1, OperationID: operation, UserID: 3, PeerID: 2, ActorID: 2, Delta: amount, Kind: "transfer_in", CreatedAt: created},
		} {
			key := strconv.FormatInt(e.UserID, 10)
			e.Balance = d.Balances[key] + e.Delta
			d.Balances[key] = e.Balance
			d.Entries = append(d.Entries, e)
		}
		d.Operations = append(d.Operations, Operation{ID: operation, ActorID: 2, RequestID: fmt.Sprintf("wallet-fixture-transfer-%d", i), Fingerprint: TransferFingerprint(3, amount), EntryIDs: []int64{first, first + 1}})
		d.NextEntryID += 2
		d.NextOpID++
	}
	if err := validateFileState(d); err != nil {
		tb.Fatal("invalid mixed wallet fixture", err)
	}
	if err := s.persist(context.Background(), d); err != nil {
		tb.Fatal(err)
	}
	if backend == "file" {
		var err error
		s, err = NewFileStore(s.path)
		if err != nil {
			tb.Fatal(err)
		}
	}
	s.now = func() time.Time { return now }
	var owned []Entry
	for _, e := range d.Entries {
		if e.UserID == 2 {
			owned = append(owned, e)
		}
	}
	if len(owned) != 12 || d.Balances["2"] != 127 {
		tb.Fatal("mixed fixture expectations are wrong", len(owned), d.Balances["2"])
	}
	return s, now, owned
}

func expectedWalletPage(owned []Entry, before int64, limit int) []Entry {
	result := make([]Entry, 0)
	for i := len(owned) - 1; i >= 0 && len(result) < limit; i-- {
		if before == 0 || owned[i].ID < before {
			result = append(result, owned[i])
		}
	}
	return result
}

func TestWalletReadResultsAndPagination(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			s, now, owned := walletReadFixture(t, backend)
			beforeState := cloneState(s.data)
			cursors := []int64{0, 1, 2, math.MaxInt64}
			for _, e := range owned {
				cursors = append(cursors, e.ID, e.ID+1)
			}
			for phase := 0; phase < 2; phase++ {
				if phase == 1 && s.path != "" {
					var err error
					s, err = NewFileStore(s.path)
					if err != nil {
						t.Fatal(err)
					}
					s.now = func() time.Time { return now }
				}
				settings, err := s.Settings(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				for _, cursor := range cursors {
					for _, limit := range []int{1, 5, MaxHistoryPage} {
						wantEntries := expectedWalletPage(owned, cursor, limit)
						entries, err := s.History(t.Context(), 2, cursor, limit)
						if err != nil || !reflect.DeepEqual(entries, wantEntries) {
							t.Fatalf("history cursor=%d limit=%d got=%+v want=%+v err=%v", cursor, limit, entries, wantEntries, err)
						}
						wallet, err := s.Wallet(t.Context(), 2, cursor, limit)
						want := Wallet{Settings: settings, Balance: 127, Entries: wantEntries, TransferredToday: 6, RewardedToday: 20, NextCheckInAt: now.Add(23 * time.Hour)}
						if err != nil || !reflect.DeepEqual(wallet, want) {
							t.Fatalf("wallet cursor=%d limit=%d got=%+v want=%+v err=%v", cursor, limit, wallet, want, err)
						}
					}
				}
				purchases, err := s.PurchaseHistory(t.Context(), 2)
				wantPurchases := []Entry{owned[2]}
				if err != nil || !reflect.DeepEqual(purchases, wantPurchases) {
					t.Fatal("purchase filtering changed", purchases, wantPurchases, err)
				}
				if !reflect.DeepEqual(s.data, beforeState) {
					t.Fatal("reads changed committed state")
				}
			}
		})
	}
}

// Return the observed error, then cancel the real context. This models a
// cancellation racing the initial successful probe, without sleeps.
type walletCancelAfterProbe struct {
	context.Context
	cancel context.CancelFunc
	calls  int
}

func (c *walletCancelAfterProbe) Err() error {
	err := c.Context.Err()
	c.calls++
	if c.calls == 1 {
		c.cancel()
	}
	return err
}

type walletReadOutput struct {
	Entries []Entry
	Wallet  Wallet
}

func callWalletRead(ctx context.Context, s *FileStore, kind string, user int64) (walletReadOutput, error) {
	var result walletReadOutput
	var err error
	switch kind {
	case "history":
		result.Entries, err = s.History(ctx, user, 0, MaxHistoryPage)
	case "wallet":
		result.Wallet, err = s.Wallet(ctx, user, 0, MaxHistoryPage)
	case "purchases":
		result.Entries, err = s.PurchaseHistory(ctx, user)
	default:
		panic("unknown wallet read")
	}
	return result, err
}

func TestWalletReadCancellationAfterProbe(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"history", "wallet", "purchases"} {
			for _, user := range []int64{2, 999} {
				t.Run(fmt.Sprintf("%s/%s/user=%d", backend, kind, user), func(t *testing.T) {
					s := lookupLedger(t, backend, 100)
					before := cloneState(s.data)
					base, cancel := context.WithCancel(t.Context())
					defer cancel()
					ctx := &walletCancelAfterProbe{Context: base, cancel: cancel}
					result, err := callWalletRead(ctx, s, kind, user)
					if !errors.Is(base.Err(), context.Canceled) {
						t.Fatal("fixture never cancelled the real context")
					}
					if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(result, walletReadOutput{}) {
						t.Fatalf("cancelled %s returned a result: %+v err=%v", kind, result, err)
					}
					if !reflect.DeepEqual(before, s.data) {
						t.Fatal("cancelled read changed state")
					}
					if _, err = callWalletRead(t.Context(), s, kind, user); err != nil {
						t.Fatal("retry failed", err)
					}
				})
			}
		}
	}
}

func TestWalletReadCancellationAfterClock(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, user := range []int64{1, 2, 999} {
			t.Run(fmt.Sprintf("%s/user=%d", backend, user), func(t *testing.T) {
				s := lookupLedger(t, backend, 1000)
				before := cloneState(s.data)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				now := s.now
				s.now = func() time.Time { cancel(); return now() }
				wallet, err := s.Wallet(ctx, user, 0, MaxHistoryPage)
				s.now = now
				if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(err, context.Canceled) || !reflect.DeepEqual(wallet, Wallet{}) {
					t.Fatal("cancelled wallet exposed a partial snapshot", wallet, err)
				}
				if !reflect.DeepEqual(before, s.data) {
					t.Fatal("cancelled wallet changed state")
				}
				if _, err = s.Wallet(t.Context(), user, 0, MaxHistoryPage); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestWalletReadCommitAndOwnership(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			s := lookupLedger(t, backend, 100)
			in := CreditInput{UserID: 2, Amount: 4, ExpectedVersion: 1, RequestID: "wallet-publication-credit", Source: "wallet test"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			now := s.now
			s.now = func() time.Time { cancel(); return now() }
			if _, err := s.Credit(ctx, in); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			s.now = now
			if s.path != "" {
				raw, err := os.ReadFile(s.path)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(s.path, []byte("external change"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err = s.Credit(t.Context(), in); !errors.Is(err, ErrStoreUnavailable) {
					t.Fatal(err)
				}
				if err = os.WriteFile(s.path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			wallet, err := s.Wallet(t.Context(), 2, 0, MaxHistoryPage)
			if err != nil || wallet.Balance != 10 || len(wallet.Entries) != 1 {
				t.Fatal("failed commit published an entry", wallet, err)
			}
			credit, err := s.Credit(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			transfer, err := s.Transfer(t.Context(), TransferInput{UserID: 2, RecipientID: 3, Amount: 3, ExpectedVersion: 1, RequestID: "wallet-publication-transfer"})
			if err != nil {
				t.Fatal(err)
			}
			for phase := 0; phase < 2; phase++ {
				if phase == 1 && s.path != "" {
					s, err = NewFileStore(s.path)
					if err != nil {
						t.Fatal(err)
					}
				}
				wallet, err = s.Wallet(t.Context(), 2, 0, MaxHistoryPage)
				if err != nil || wallet.Balance != 11 || len(wallet.Entries) != 3 || wallet.Entries[0] != transfer.Sent || wallet.Entries[1] != credit {
					t.Fatal("committed entries missing", wallet, err)
				}
				wallet.Entries[0].UserID, wallet.Entries[0].Balance = 999, -1
				entries, err := s.History(t.Context(), 3, 0, MaxHistoryPage)
				if err != nil || len(entries) != 1 || entries[0] != transfer.Received {
					t.Fatal("peer history missing", entries, err)
				}
				entries[0].ID = -1
				wallet, err = s.Wallet(t.Context(), 2, 0, MaxHistoryPage)
				if err != nil || wallet.Balance != 11 || wallet.Entries[0] != transfer.Sent {
					t.Fatal("returned data aliases state", wallet, err)
				}
			}
			if err := validateFileState(s.data); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWalletReadConcurrentPublication(t *testing.T) {
	s := lookupLedger(t, "memory", 100)
	var wg sync.WaitGroup
	failures := make(chan error, 4)
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				wallet, err := s.Wallet(t.Context(), 2, 0, MaxHistoryPage)
				if err != nil || len(wallet.Entries) == 0 || wallet.Balance != wallet.Entries[0].Balance || wallet.Balance < 10 || wallet.Balance > 40 {
					failures <- fmt.Errorf("inconsistent wallet: %+v/%v", wallet, err)
					return
				}
				for i, e := range wallet.Entries {
					if e.UserID != 2 || i > 0 && wallet.Entries[i-1].ID <= e.ID {
						failures <- fmt.Errorf("unordered or foreign entry: %+v", e)
						return
					}
				}
			}
		}()
	}
	for i := 0; i < 30; i++ {
		if _, err := s.Credit(t.Context(), CreditInput{UserID: 2, Amount: 1, ExpectedVersion: 1, RequestID: fmt.Sprintf("wallet-concurrent-%04d", i), Source: "wallet test"}); err != nil {
			t.Error(err)
			break
		}
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if err := validateFileState(s.data); err != nil {
		t.Fatal(err)
	}
}

func TestWalletReadEmptyStore(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			path := ""
			if backend == "file" {
				path = filepath.Join(t.TempDir(), "currency.json")
			}
			s, err := NewFileStore(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"history", "wallet", "purchases"} {
				value, err := callWalletRead(t.Context(), s, kind, 999)
				if err != nil {
					t.Fatal(kind, err)
				}
				if kind == "wallet" {
					if value.Wallet.Entries == nil || len(value.Wallet.Entries) != 0 || value.Wallet.Balance != 0 || value.Wallet.Settings.Version != 1 {
						t.Fatal(value)
					}
				} else if value.Entries == nil || len(value.Entries) != 0 {
					t.Fatal(kind, value)
				}
			}
		})
	}
}

func BenchmarkWalletReadWork(b *testing.B) {
	for _, size := range []int{100, 5000, 50000} {
		b.Run(fmt.Sprintf("entries=%d", size+2), func(b *testing.B) {
			s := lookupLedger(b, "file", size)
			s.now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }
			ctx := context.Background()
			checks := []struct {
				name string
				run  func() error
			}{
				{"history-quiet", func() error {
					entries, err := s.History(ctx, 2, 0, MaxHistoryPage)
					if err != nil || len(entries) != 1 || entries[0].ID != int64(size)+2 {
						return fmt.Errorf("quiet history: %v", err)
					}
					return nil
				}},
				{"history-deep-cursor", func() error {
					entries, err := s.History(ctx, 1, 2, MaxHistoryPage)
					if err != nil || len(entries) != 1 || entries[0].ID != 1 {
						return fmt.Errorf("deep history: %v", err)
					}
					return nil
				}},
				{"wallet-quiet", func() error {
					wallet, err := s.Wallet(ctx, 2, 0, MaxHistoryPage)
					if err != nil || wallet.Balance != 10 || len(wallet.Entries) != 1 || wallet.Entries[0].ID != int64(size)+2 || wallet.TransferredToday != 0 || wallet.RewardedToday != 0 || !wallet.NextCheckInAt.IsZero() {
						return fmt.Errorf("quiet wallet: %v", err)
					}
					return nil
				}},
				{"wallet-busy", func() error {
					wallet, err := s.Wallet(ctx, 1, 0, MaxHistoryPage)
					if err != nil || wallet.Balance != int64(size)-10 || len(wallet.Entries) != MaxHistoryPage || wallet.Entries[0].ID != int64(size)+1 || wallet.TransferredToday != 10 || wallet.RewardedToday != 0 || !wallet.NextCheckInAt.IsZero() {
						return fmt.Errorf("busy wallet: %v", err)
					}
					return nil
				}},
			}
			for _, check := range checks {
				b.Run(check.name, func(b *testing.B) {
					if err := check.run(); err != nil {
						b.Fatal(err)
					}
					b.ReportAllocs()
					for b.Loop() {
						if err := check.run(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
