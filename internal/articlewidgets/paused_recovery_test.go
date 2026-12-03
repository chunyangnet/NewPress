package articlewidgets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/virtualcurrency"
)

type ambiguousPacketLedger struct {
	virtualcurrency.Store
	outcome                        string
	first                          bool
	transfers, forwarded, receipts int
	last                           virtualcurrency.TransferInput
	transform                      func([]virtualcurrency.Entry, string, error) ([]virtualcurrency.Entry, string, error)
	afterReceipt                   func()
}

func (l *ambiguousPacketLedger) Transfer(ctx context.Context, in virtualcurrency.TransferInput) (virtualcurrency.TransferResult, error) {
	l.transfers++
	l.last = in
	if l.first && l.outcome == "unsent" {
		l.first = false
		return virtualcurrency.TransferResult{}, context.DeadlineExceeded
	}
	l.forwarded++
	result, err := l.Store.Transfer(ctx, in)
	if l.first && err == nil {
		l.first = false
		return virtualcurrency.TransferResult{}, context.DeadlineExceeded
	}
	return result, err
}

func (l *ambiguousPacketLedger) Receipt(ctx context.Context, actor int64, request string) ([]virtualcurrency.Entry, string, error) {
	l.receipts++
	entries, fp, err := l.Store.Receipt(ctx, actor, request)
	if l.transform != nil {
		entries, fp, err = l.transform(entries, fp, err)
	}
	if l.afterReceipt != nil {
		l.afterReceipt()
	}
	return entries, fp, err
}

type pausedPacketFixture struct {
	store  *Store
	ledger *ambiguousPacketLedger
	config Config
	ctx    context.Context
	path   string
}

func newPausedPacketFixture(t *testing.T, backend, scope, outcome, change string) pausedPacketFixture {
	t.Helper()
	ledgerPath := filepath.Join(t.TempDir(), "currency.json")
	base, err := virtualcurrency.NewFileStore(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := virtualcurrency.DefaultSettings()
	cfg.Enabled, cfg.AllowTransfers, cfg.Precision = true, true, 2
	cfg, err = base.UpdateSettings(t.Context(), 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = base.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: 1, UserID: 1, Delta: 10000, ExpectedVersion: cfg.Version, RequestID: "packet-recovery-initial-funds", Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	path := ""
	if backend == "file" {
		path = filepath.Join(t.TempDir(), "widgets")
	}
	s := NewStore(path)
	c := example("redpacket")
	c.Amount, c.Count = "1.00", 2
	ctx := WithScope(t.Context(), scope)
	l := &ambiguousPacketLedger{Store: base, outcome: outcome, first: true}
	if err = s.Activate(ctx, 1, 1, c, l, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(ctx, 1, 1, 2, c, l); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected ambiguous first result: %v", err)
	}
	if state, err := s.State(ctx, 1, 1, c, "u:2"); err != nil || state.Pending != 1 || !state.PendingSelf || state.Claimed != 0 {
		t.Fatal("durable intent missing", state, err)
	}
	base, err = virtualcurrency.NewFileStore(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	l.Store = base
	if path != "" {
		s = NewStore(path)
	}
	if change == "paused-currency-disabled" {
		cfg.Enabled, cfg.AllowTransfers = false, false
	}
	if change == "paused-settings-changed" {
		cfg.Name += " changed"
	}
	if change == "paused-currency-disabled" || change == "paused-settings-changed" {
		if _, err = base.UpdateSettings(t.Context(), cfg.Version, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if change != "active" {
		if err = s.Activate(ctx, 1, 1, c, l, false); err != nil {
			t.Fatal(err)
		}
	}
	return pausedPacketFixture{store: s, ledger: l, config: c, ctx: ctx, path: path}
}

func checkPausedPacketBalances(t *testing.T, f pausedPacketFixture, sent bool) {
	t.Helper()
	from, e1 := f.ledger.Store.Balance(t.Context(), 1)
	to, e2 := f.ledger.Store.Balance(t.Context(), 2)
	wantFrom, wantTo := int64(10000), int64(0)
	if sent {
		wantFrom, wantTo = 9900, 100
	}
	if e1 != nil || e2 != nil || from != wantFrom || to != wantTo {
		t.Fatalf("balances=%d/%d want=%d/%d errors=%v/%v", from, to, wantFrom, wantTo, e1, e2)
	}
	t.Logf("durable balances=%d/%d; expected sent=%v", from, to, sent)
}

func TestPausedPacketRecoversOnlyCommittedReceipt(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, scope := range []string{"article", "shop"} {
			for _, outcome := range []string{"committed", "unsent"} {
				for _, change := range []string{"paused", "paused-currency-disabled", "paused-settings-changed", "active"} {
					t.Run(backend+"/"+scope+"/"+outcome+"/"+change, func(t *testing.T) {
						value := ""
						if scope == "shop" {
							value = "shop:packet-product"
						}
						f := newPausedPacketFixture(t, backend, value, outcome, change)
						paused := change != "active"
						checkPausedPacketBalances(t, f, outcome == "committed")
						beforeTransfers, beforeForwarded := f.ledger.transfers, f.ledger.forwarded
						state, err := f.store.Claim(f.ctx, 1, 1, 2, f.config, f.ledger)
						if paused && outcome == "unsent" {
							if !errors.Is(err, ErrClosed) {
								t.Fatal("paused uncommitted intent was not closed", state, err)
							}
							state, err = f.store.State(f.ctx, 1, 1, f.config, "u:2")
							if err != nil || state.Pending != 1 || state.Claimed != 0 || !state.PendingSelf {
								t.Fatal("uncommitted intent was lost", state, err)
							}
						} else if err != nil || state.Claimed != 1 || state.Pending != 0 || !state.Participated || state.Active == paused {
							t.Fatalf("committed result not recovered: outcome=%s paused=%v state=%+v err=%v", outcome, paused, state, err)
						}
						if paused && (f.ledger.transfers != beforeTransfers || f.ledger.forwarded != beforeForwarded) {
							t.Fatal("paused recovery invoked Transfer")
						}
						checkPausedPacketBalances(t, f, outcome == "committed" || !paused)
						if f.path != "" {
							f.store = NewStore(f.path)
						}
						state, err = f.store.State(f.ctx, 1, 1, f.config, "u:2")
						if err != nil || state.Active == paused || state.Pending+state.Claimed != 1 {
							t.Fatal("reopened state changed", state, err)
						}
						if paused {
							if _, err = f.store.Claim(f.ctx, 1, 1, 3, f.config, f.ledger); !errors.Is(err, ErrClosed) {
								t.Fatal("pause allowed a new claimant", err)
							}
							if f.ledger.transfers != beforeTransfers {
								t.Fatal("new paused claimant invoked Transfer")
							}
						}
						if outcome == "committed" || !paused {
							transfers, receipts := f.ledger.transfers, f.ledger.receipts
							if replay, err := f.store.Claim(f.ctx, 1, 1, 2, f.config, f.ledger); err != nil || replay.Claimed != 1 || f.ledger.transfers != transfers || f.ledger.receipts != receipts {
								t.Fatal("completed receipt was not cached", replay, err)
							}
						}
					})
				}
			}
		}
	}
}

func packetPendingRequest(t *testing.T, f pausedPacketFixture, request string) {
	t.Helper()
	k := scopedKey(f.ctx, 1, 1, f.config)
	var d Record
	if f.path == "" {
		d = f.store.memory[k]
	} else {
		raw, err := os.ReadFile(filepath.Join(f.path, k+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
	}
	claim := d.Claims["u:2"]
	claim.RequestID = request
	d.Claims["u:2"] = claim
	if f.path == "" {
		f.store.memory[k] = d
		return
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.path, k+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPausedPacketReceiptValidationAndRetry(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, fault := range []string{"valid-reordered", "lookup-error", "empty-result", "empty-entries", "fingerprint", "extra-entry", "amount", "recipient", "peer", "actor", "operation", "entry-id", "kind", "negative-balance", "request-id", "cancel"} {
			t.Run(backend+"/"+fault, func(t *testing.T) {
				f := newPausedPacketFixture(t, backend, "", "committed", "paused")
				checkPausedPacketBalances(t, f, true)
				ctx, cancel := context.WithCancel(f.ctx)
				defer cancel()
				want := virtualcurrency.ErrStoreUnavailable
				if fault == "valid-reordered" {
					want = nil
				}
				if fault == "empty-result" {
					want = ErrClosed
				}
				if fault == "cancel" {
					want = context.Canceled
					f.ledger.afterReceipt = cancel
				}
				originalRequest := f.ledger.last.RequestID
				if fault == "request-id" {
					packetPendingRequest(t, f, "another-valid-but-wrong-request-id")
				}
				f.ledger.transform = func(entries []virtualcurrency.Entry, fp string, err error) ([]virtualcurrency.Entry, string, error) {
					switch fault {
					case "lookup-error":
						return nil, "", virtualcurrency.ErrStoreUnavailable
					case "empty-result":
						return nil, "", nil
					case "empty-entries":
						return nil, fp, nil
					case "fingerprint":
						fp = "wrong"
					case "extra-entry":
						entries = append(entries, entries[0])
					case "valid-reordered":
						entries[0], entries[1] = entries[1], entries[0]
					case "amount":
						entries[1].Delta++
					case "recipient":
						entries[1].UserID++
					case "peer":
						entries[0].PeerID++
					case "actor":
						entries[1].ActorID++
					case "operation":
						entries[1].OperationID++
					case "entry-id":
						entries[1].ID = entries[0].ID
					case "kind":
						entries[1].Kind = "admin_adjustment"
					case "negative-balance":
						entries[0].Balance = -1
					}
					return entries, fp, err
				}
				state, err := f.store.Claim(ctx, 1, 1, 2, f.config, f.ledger)
				if !errors.Is(err, want) {
					t.Fatalf("fault=%s state=%+v err=%v want=%v", fault, state, err, want)
				}
				if f.ledger.transfers != 1 || f.ledger.forwarded != 1 {
					t.Fatal("receipt recovery invoked Transfer")
				}
				if fault == "request-id" && f.ledger.receipts != 0 {
					t.Fatal("queried a foreign request namespace")
				}
				if f.path != "" {
					f.store = NewStore(f.path)
				}
				state, err = f.store.State(f.ctx, 1, 1, f.config, "u:2")
				if err != nil || state.Active || (fault == "valid-reordered" && (state.Claimed != 1 || state.Pending != 0)) || (fault != "valid-reordered" && (state.Claimed != 0 || state.Pending != 1)) {
					t.Fatal("failed lookup changed pending state", state, err)
				}
				checkPausedPacketBalances(t, f, true)
				f.ledger.transform, f.ledger.afterReceipt = nil, nil
				if fault == "request-id" {
					packetPendingRequest(t, f, originalRequest)
				}
				state, err = f.store.Claim(f.ctx, 1, 1, 2, f.config, f.ledger)
				if err != nil || state.Claimed != 1 || state.Pending != 0 || !state.Participated || state.Active || f.ledger.transfers != 1 {
					t.Fatal("verified receipt could not recover after retry", state, err)
				}
				checkPausedPacketBalances(t, f, true)
			})
		}
	}
}
