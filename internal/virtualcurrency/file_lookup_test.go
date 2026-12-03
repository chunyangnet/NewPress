package virtualcurrency

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

const lookupTransferRequest = "lookup-transfer-final"

// Seed a valid append-only ledger in one commit, outside benchmark timing.
// Both the commit and file reopen use production entry points.
func lookupLedger(tb testing.TB, backend string, size int) *FileStore {
	tb.Helper()
	path := ""
	if backend == "file" {
		path = filepath.Join(tb.TempDir(), "currency.json")
	}
	s, err := NewFileStore(path)
	if err != nil {
		tb.Fatal(err)
	}
	d := cloneState(s.data)
	d.Settings.Enabled, d.Settings.AllowTransfers = true, true
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= size; i++ {
		id := int64(i)
		e := Entry{ID: id, OperationID: id, UserID: 1, Delta: 1, Balance: id, Kind: "credit", Reason: "lookup fixture", CreatedAt: now}
		d.Entries = append(d.Entries, e)
		d.Operations = append(d.Operations, Operation{ID: id, RequestID: fmt.Sprintf("lookup-credit-%012d", i), Fingerprint: CreditFingerprint(1, 1, "lookup fixture"), EntryIDs: []int64{id}})
	}
	first, op := int64(size)+1, int64(size)+1
	d.Entries = append(d.Entries,
		Entry{ID: first, OperationID: op, UserID: 1, PeerID: 2, ActorID: 1, Delta: -10, Balance: int64(size) - 10, Kind: "transfer_out", CreatedAt: now},
		Entry{ID: first + 1, OperationID: op, UserID: 2, PeerID: 1, ActorID: 1, Delta: 10, Balance: 10, Kind: "transfer_in", CreatedAt: now})
	d.Operations = append(d.Operations, Operation{ID: op, ActorID: 1, RequestID: lookupTransferRequest, Fingerprint: TransferFingerprint(2, 10), EntryIDs: []int64{first, first + 1}})
	d.Balances = map[string]int64{"1": int64(size) - 10, "2": 10}
	d.NextEntryID, d.NextOpID = first+2, op+1
	if err = validateFileState(d); err != nil {
		tb.Fatal("invalid lookup fixture", err)
	}
	if err = s.persist(context.Background(), d); err != nil {
		tb.Fatal(err)
	}
	if backend == "file" {
		s, err = NewFileStore(path)
		if err != nil {
			tb.Fatal(err)
		}
	}
	return s
}

func TestFileLookupLargeReceiptsAndIsolation(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			s := lookupLedger(t, backend, 50000)
			for _, position := range []int{1, 25000, 50000} {
				request := fmt.Sprintf("lookup-credit-%012d", position)
				entries, fp, err := s.Receipt(t.Context(), 0, request)
				if err != nil || len(entries) != 1 || entries[0].ID != int64(position) || fp != CreditFingerprint(1, 1, "lookup fixture") {
					t.Fatalf("position %d: %+v/%s/%v", position, entries, fp, err)
				}
				entries[0].ID = -1
				again, _, err := s.Receipt(t.Context(), 0, request)
				if err != nil || len(again) != 1 || again[0].ID != int64(position) {
					t.Fatal("receipt aliases the ledger", again, err)
				}
			}
			for _, actor := range []int64{0, 2, math.MaxInt64} {
				entries, fp, err := s.Receipt(t.Context(), actor, lookupTransferRequest)
				if err != nil || len(entries) != 0 || fp != "" {
					t.Fatal("request leaked across actor namespace", actor, entries, fp, err)
				}
			}
			entries, fp, err := s.Receipt(t.Context(), 1, lookupTransferRequest)
			if err != nil || len(entries) != 2 || entries[0].ID != 50001 || entries[1].ID != 50002 || fp != TransferFingerprint(2, 10) {
				t.Fatal("transfer pair missing", entries, fp, err)
			}
			entries, fp, err = s.Receipt(t.Context(), 0, "lookup-missing-request")
			if err != nil || len(entries) != 0 || fp != "" {
				t.Fatal("missing request found", entries, fp, err)
			}
			cfg := s.data.Settings
			cfg.Enabled, cfg.AllowTransfers = false, false
			if _, err = s.UpdateSettings(t.Context(), cfg.Version, cfg); err != nil {
				t.Fatal(err)
			}
			before := cloneState(s.data)
			result, err := s.Transfer(t.Context(), TransferInput{UserID: 1, RecipientID: 2, Amount: 10, ExpectedVersion: cfg.Version, RequestID: lookupTransferRequest})
			if err != nil || !result.Replayed || result.Sent.ID != 50001 || result.Received.ID != 50002 || !reflect.DeepEqual(before, s.data) {
				t.Fatal("completed transfer not replayed without mutation", result, err)
			}
			if _, err = s.Transfer(t.Context(), TransferInput{UserID: 1, RecipientID: 2, Amount: 11, ExpectedVersion: cfg.Version, RequestID: lookupTransferRequest}); !errors.Is(err, ErrIdempotencyConflict) {
				t.Fatal("mismatched replay accepted", err)
			}
		})
	}
}

func TestFileLookupAppendAndReopen(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			path := ""
			if backend == "file" {
				path = filepath.Join(t.TempDir(), "currency.json")
			}
			s, cfg := testCurrency(t, path)
			seedCurrency(t, s, cfg, 1, 10000)
			cfg.CheckInEnabled = true
			var err error
			cfg, err = s.UpdateSettings(t.Context(), cfg.Version, cfg)
			if err != nil {
				t.Fatal(err)
			}
			type receipt struct {
				actor       int64
				request, fp string
				entries     []Entry
			}
			var expected []receipt
			shared := "lookup-shared-request"
			adjust := Adjustment{ActorID: 99, UserID: 1, Delta: 30, ExpectedVersion: cfg.Version, RequestID: shared, Reason: "adjust"}
			credit := CreditInput{UserID: 1, Amount: 40, ExpectedVersion: cfg.Version, RequestID: shared, Source: "credit"}
			transfer := TransferInput{UserID: 1, RecipientID: 2, Amount: 50, ExpectedVersion: cfg.Version, RequestID: shared}
			spend := SpendInput{UserID: 1, Amount: 60, ExpectedVersion: cfg.Version, RequestID: "lookup-purchase-request", Reason: "purchase"}
			cancel := SpendInput{UserID: 1, Amount: 70, ExpectedVersion: cfg.Version, RequestID: "lookup-cancel-request", Reason: "cancel"}
			reward := RewardInput{UserID: 1, Kind: RewardCheckIn, ExpectedVersion: cfg.Version, RequestID: "lookup-checkin-request", VerifiedEmail: true}
			a, err := s.Adjust(t.Context(), adjust)
			if err != nil {
				t.Fatal(err)
			}
			expected = append(expected, receipt{99, shared, AdjustmentFingerprint(1, 30, "adjust"), []Entry{a}})
			c, err := s.Credit(t.Context(), credit)
			if err != nil {
				t.Fatal(err)
			}
			expected = append(expected, receipt{0, shared, CreditFingerprint(1, 40, "credit"), []Entry{c}})
			tr, err := s.Transfer(t.Context(), transfer)
			if err != nil {
				t.Fatal(err)
			}
			expected = append(expected, receipt{1, shared, TransferFingerprint(2, 50), []Entry{tr.Sent, tr.Received}})
			p, replay, err := s.Spend(t.Context(), spend)
			if err != nil || replay {
				t.Fatal(p, replay, err)
			}
			expected = append(expected, receipt{1, spend.RequestID, SpendFingerprint(1, 60, "purchase"), []Entry{p}})
			cancelled, replay, err := s.CancelSpend(t.Context(), cancel)
			if err != nil || replay {
				t.Fatal(cancelled, replay, err)
			}
			expected = append(expected, receipt{1, cancel.RequestID, SpendFingerprint(1, 70, "cancel"), []Entry{cancelled}})
			r, err := s.Reward(t.Context(), reward)
			if err != nil {
				t.Fatal(err)
			}
			_, _, rewardFP, _ := RewardIdentity(reward)
			expected = append(expected, receipt{1, reward.RequestID, rewardFP, []Entry{r.Entry}})
			for phase := 0; phase < 2; phase++ {
				if phase == 1 && path != "" {
					s, err = NewFileStore(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				for _, want := range expected {
					got, fp, err := s.Receipt(t.Context(), want.actor, want.request)
					if err != nil || fp != want.fp || !reflect.DeepEqual(got, want.entries) {
						t.Fatal("receipt changed", phase, want.request, got, fp, err)
					}
				}
				before := cloneState(s.data)
				if got, err := s.Adjust(t.Context(), adjust); err != nil || got != a {
					t.Fatal(got, err)
				}
				if got, err := s.Credit(t.Context(), credit); err != nil || got != c {
					t.Fatal(got, err)
				}
				if got, err := s.Transfer(t.Context(), transfer); err != nil || !got.Replayed || got.Sent != tr.Sent || got.Received != tr.Received {
					t.Fatal(got, err)
				}
				if got, replay, err := s.Spend(t.Context(), spend); err != nil || !replay || got != p {
					t.Fatal(got, replay, err)
				}
				if got, replay, err := s.CancelSpend(t.Context(), cancel); err != nil || !replay || got != cancelled {
					t.Fatal(got, replay, err)
				}
				if got, err := s.Reward(t.Context(), reward); err != nil || !got.Replayed || got.Entry != r.Entry {
					t.Fatal(got, err)
				}
				if !reflect.DeepEqual(before, s.data) {
					t.Fatal("replays mutated the ledger")
				}
			}
			if err := validateFileState(s.data); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFileLookupFailedCommitDoesNotPublish(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			path := ""
			if backend == "file" {
				path = filepath.Join(t.TempDir(), "currency.json")
			}
			s, cfg := testCurrency(t, path)
			seedCurrency(t, s, cfg, 1, 1000)
			in := Adjustment{ActorID: 99, UserID: 1, Delta: 10, ExpectedVersion: cfg.Version, RequestID: "lookup-failed-commit", Reason: "test"}
			before := cloneState(s.data)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			now := s.now
			s.now = func() time.Time { cancel(); return now() }
			if _, err := s.Adjust(ctx, in); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			s.now = now
			if !reflect.DeepEqual(before, s.data) {
				t.Fatal("cancelled commit changed ledger")
			}
			if got, fp, err := s.Receipt(t.Context(), 99, in.RequestID); err != nil || len(got) != 0 || fp != "" {
				t.Fatal("cancelled receipt visible", got, fp, err)
			}
			if path != "" {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, []byte("external edit"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err = s.Adjust(t.Context(), in); !errors.Is(err, ErrStoreUnavailable) {
					t.Fatal(err)
				}
				if got, fp, err := s.Receipt(t.Context(), 99, in.RequestID); err != nil || len(got) != 0 || fp != "" {
					t.Fatal("failed receipt visible", got, fp, err)
				}
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			entry, err := s.Adjust(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if path != "" {
				s, err = NewFileStore(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			got, fp, err := s.Receipt(t.Context(), 99, in.RequestID)
			if err != nil || len(got) != 1 || got[0] != entry || fp != AdjustmentFingerprint(1, 10, "test") {
				t.Fatal("retry receipt missing", got, fp, err)
			}
			if len(s.data.Entries) != len(before.Entries)+1 || len(s.data.Operations) != len(before.Operations)+1 {
				t.Fatal("failed commit published an operation")
			}
		})
	}
}

func TestFileLookupConcurrentPublication(t *testing.T) {
	s := lookupLedger(t, "memory", 100)
	var wg sync.WaitGroup
	errors := make(chan error, 8)
	for reader := 0; reader < 6; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				entries, fp, err := s.Receipt(t.Context(), 1, lookupTransferRequest)
				if err != nil || len(entries) != 2 || entries[0].ID != 101 || entries[1].ID != 102 || fp != TransferFingerprint(2, 10) {
					errors <- fmt.Errorf("receipt: %v/%v/%s", entries, err, fp)
					return
				}
			}
		}()
	}
	for i := 0; i < 30; i++ {
		in := CreditInput{UserID: 1, Amount: 1, ExpectedVersion: 1, RequestID: fmt.Sprintf("lookup-concurrent-%04d", i), Source: "concurrent"}
		if _, err := s.Credit(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		got, _, err := s.Receipt(t.Context(), 0, in.RequestID)
		if err != nil || len(got) != 1 || got[0].ID != int64(103+i) {
			t.Fatal("committed receipt missing", got, err)
		}
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	if err := validateFileState(s.data); err != nil {
		t.Fatal(err)
	}
}

func TestFileLookupEntryBounds(t *testing.T) {
	entries := []Entry{{ID: 1, UserID: 5}, {ID: 2, UserID: 6}}
	for _, id := range []int64{math.MinInt64, -1, 0, 3, math.MaxInt64} {
		if got := findEntry(entries, id); got != (Entry{}) {
			t.Fatal(id, got)
		}
	}
	for _, want := range entries {
		if got := findEntry(entries, want.ID); got != want {
			t.Fatal(got, want)
		}
	}
	if got := findEntry(nil, 1); got != (Entry{}) {
		t.Fatal(got)
	}
}

func BenchmarkFileReceiptLookup(b *testing.B) {
	for _, size := range []int{100, 5000, 50000} {
		b.Run(fmt.Sprintf("operations=%d", size+1), func(b *testing.B) {
			s := lookupLedger(b, "file", size)
			ctx := context.Background()
			creditFP := CreditFingerprint(1, 1, "lookup fixture")
			transferFP := TransferFingerprint(2, 10)
			checks := []struct {
				name string
				run  func() error
			}{
				{"oldest", func() error {
					got, fp, err := s.Receipt(ctx, 0, "lookup-credit-000000000001")
					if err != nil || len(got) != 1 || got[0].ID != 1 || fp != creditFP {
						return fmt.Errorf("oldest receipt: %v", err)
					}
					return nil
				}},
				{"latest", func() error {
					got, fp, err := s.Receipt(ctx, 1, lookupTransferRequest)
					if err != nil || len(got) != 2 || got[0].ID != int64(size)+1 || got[1].ID != int64(size)+2 || fp != transferFP {
						return fmt.Errorf("latest receipt: %v", err)
					}
					return nil
				}},
				{"missing", func() error {
					got, fp, err := s.Receipt(ctx, 1, "lookup-missing-request")
					if err != nil || len(got) != 0 || fp != "" {
						return fmt.Errorf("missing receipt: %v", err)
					}
					return nil
				}},
				{"transfer-replay", func() error {
					got, err := s.Transfer(ctx, TransferInput{UserID: 1, RecipientID: 2, Amount: 10, ExpectedVersion: 1, RequestID: lookupTransferRequest})
					if err != nil || !got.Replayed || got.Sent.ID != int64(size)+1 || got.Received.ID != int64(size)+2 {
						return fmt.Errorf("transfer replay: %v", err)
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
