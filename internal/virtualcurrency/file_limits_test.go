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
	"testing"
	"time"
)

// Build valid mixed ledgers in a single commit. Timestamps deliberately do not
// follow entry ID order; the same fixture also exercises file reconstruction.
type limitLedgerBuilder struct {
	d fileState
}

func (b *limitLedgerBuilder) single(user, actor, source, delta int64, kind, request, reason, fp string, at time.Time) Entry {
	e := Entry{ID: b.d.NextEntryID, OperationID: b.d.NextOpID, UserID: user, ActorID: actor, SourceID: source, Delta: delta, Kind: kind, Reason: reason, CreatedAt: at}
	key := strconv.FormatInt(user, 10)
	e.Balance = b.d.Balances[key] + delta
	b.d.Balances[key] = e.Balance
	b.d.Entries = append(b.d.Entries, e)
	b.d.Operations = append(b.d.Operations, Operation{ID: e.OperationID, ActorID: actor, RequestID: request, Fingerprint: fp, EntryIDs: []int64{e.ID}})
	b.d.NextEntryID++
	b.d.NextOpID++
	return e
}

func (b *limitLedgerBuilder) credit(user, amount int64, at time.Time) {
	b.single(user, 0, 0, amount, "credit", fmt.Sprintf("limit-credit-%012d", b.d.NextOpID), "limit fixture", CreditFingerprint(user, amount, "limit fixture"), at)
}

func (b *limitLedgerBuilder) reward(tb testing.TB, user, amount int64, kind string, at time.Time) Entry {
	tb.Helper()
	in := RewardInput{UserID: user, Kind: kind, ExpectedVersion: 1, OccurredAt: at, RequestID: fmt.Sprintf("limit-checkin-%012d", b.d.NextOpID)}
	if kind == RewardPublication {
		in.SourceID = b.d.NextOpID
	} else if kind == RewardRegistration {
		in.SourceID = user
	}
	actor, request, fp, err := RewardIdentity(in)
	if err != nil {
		tb.Fatal(err)
	}
	return b.single(user, actor, in.SourceID, amount, kind, request, RewardReason(kind), fp, at)
}

func (b *limitLedgerBuilder) transfer(user, peer, amount int64, at time.Time) {
	first, operation := b.d.NextEntryID, b.d.NextOpID
	for _, e := range []Entry{
		{ID: first, OperationID: operation, UserID: user, PeerID: peer, ActorID: user, Delta: -amount, Kind: "transfer_out", CreatedAt: at},
		{ID: first + 1, OperationID: operation, UserID: peer, PeerID: user, ActorID: user, Delta: amount, Kind: "transfer_in", CreatedAt: at},
	} {
		key := strconv.FormatInt(e.UserID, 10)
		e.Balance = b.d.Balances[key] + e.Delta
		b.d.Balances[key] = e.Balance
		b.d.Entries = append(b.d.Entries, e)
	}
	b.d.Operations = append(b.d.Operations, Operation{ID: operation, ActorID: user, RequestID: fmt.Sprintf("limit-transfer-%012d", operation), Fingerprint: TransferFingerprint(peer, amount), EntryIDs: []int64{first, first + 1}})
	b.d.NextEntryID += 2
	b.d.NextOpID++
}

func limitFixture(tb testing.TB, backend string, fill func(*limitLedgerBuilder, time.Time)) (*FileStore, time.Time) {
	tb.Helper()
	path := ""
	if backend == "file" {
		path = filepath.Join(tb.TempDir(), "currency.json")
	}
	s, err := NewFileStore(path)
	if err != nil {
		tb.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	b := &limitLedgerBuilder{d: cloneState(s.data)}
	c := &b.d.Settings
	c.Enabled, c.AllowTransfers, c.CheckInEnabled, c.RegistrationEnabled, c.PublicationEnabled = true, true, true, true, true
	c.RequireVerifiedEmail = false
	c.MaxTransfer, c.DailyTransferLimit = 10, 10
	c.CheckInReward, c.RegistrationReward, c.PublicationReward = 1, 1, 1
	c.DailyRewardLimit, c.DailyIssuanceLimit, c.PublicationDailyLimit = 10, 20, 5
	c.RegistrationSince, c.PublicationSince = now.Add(-365*24*time.Hour), now.Add(-365*24*time.Hour)
	fill(b, now)
	if err = validateFileState(b.d); err != nil {
		tb.Fatal("invalid limit fixture", err)
	}
	if err = s.persist(context.Background(), b.d); err != nil {
		tb.Fatal(err)
	}
	if backend == "file" {
		s, err = NewFileStore(path)
		if err != nil {
			tb.Fatal(err)
		}
	}
	s.now = func() time.Time { return now }
	return s, now
}

func limitTransferInput(s *FileStore) TransferInput {
	return TransferInput{UserID: 2, RecipientID: 4, Amount: 1, ExpectedVersion: s.data.Settings.Version, RequestID: "limit-transfer-attempt"}
}

func limitRewardInput(s *FileStore, now time.Time) RewardInput {
	return RewardInput{UserID: 2, Kind: RewardPublication, SourceID: 999999, OccurredAt: now, ContentLength: 1000, ExpectedVersion: s.data.Settings.Version}
}

func TestCurrencyLimitCancellationAtClock(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"transfer", "reward"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.credit(2, 100, now)
					b.transfer(2, 3, 10, now)
					b.reward(t, 3, 20, RewardCheckIn, now)
					for i := 0; i < 1000; i++ {
						b.credit(5, 1, now)
					}
				})
				before := cloneState(s.data)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s.now = func() time.Time { cancel(); return now }
				var err error
				if kind == "transfer" {
					var result TransferResult
					result, err = s.Transfer(ctx, limitTransferInput(s))
					if result != (TransferResult{}) {
						t.Error("cancelled transfer returned a receipt", result)
					}
				} else {
					var result RewardResult
					result, err = s.Reward(ctx, limitRewardInput(s, now))
					if result != (RewardResult{}) {
						t.Error("cancelled reward returned a receipt", result)
					}
				}
				if !errors.Is(err, context.Canceled) || !errors.Is(ctx.Err(), context.Canceled) {
					t.Error("cancelled scan returned quota result", err)
				}
				if !reflect.DeepEqual(s.data, before) {
					t.Fatal("cancelled scan changed the ledger")
				}
				s.now = func() time.Time { return now }
				if _, err = s.Transfer(t.Context(), limitTransferInput(s)); !errors.Is(err, ErrRateLimit) {
					t.Fatal("lock or transfer quota changed", err)
				}
				if _, err = s.Reward(t.Context(), limitRewardInput(s, now)); !errors.Is(err, ErrRewardLimit) {
					t.Fatal("reward quota changed", err)
				}
			})
		}
	}
}

type limitCancelProbe struct {
	context.Context
	cancel context.CancelFunc
	calls  int
}

func (c *limitCancelProbe) Err() error {
	err := c.Context.Err()
	c.calls++
	// Two lock probes, then cancellation after scanning has started. Returning
	// the sampled error requires a later probe to observe the real cancellation.
	if c.calls == 4 {
		c.cancel()
	}
	return err
}

func TestCurrencyLimitCancellationDuringScan(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"transfer", "reward", "checkin"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.credit(2, 100, now)
					b.transfer(2, 3, 10, now)
					for i := 0; i < 1500; i++ {
						b.reward(t, 2, 1, RewardPublication, now)
					}
				})
				base, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx := &limitCancelProbe{Context: base, cancel: cancel}
				before := cloneState(s.data)
				var err error
				if kind == "transfer" {
					_, err = s.Transfer(ctx, limitTransferInput(s))
				} else {
					in := limitRewardInput(s, now)
					if kind == "checkin" {
						in.Kind, in.SourceID, in.RequestID = RewardCheckIn, 0, "limit-new-checkin"
					}
					_, err = s.Reward(ctx, in)
				}
				if !errors.Is(base.Err(), context.Canceled) || !errors.Is(err, context.Canceled) {
					t.Errorf("scan did not observe cancellation: probes=%d base=%v result=%v", ctx.calls, base.Err(), err)
				}
				if !reflect.DeepEqual(s.data, before) {
					t.Fatal("cancelled scan changed ledger")
				}
				if _, err = s.Balance(t.Context(), 2); err != nil {
					t.Fatal("writer lock not released", err)
				}
			})
		}
	}
}

func TestCurrencyLimitTransferBoundaries(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, limit := range []int64{8, 9} {
			t.Run(fmt.Sprintf("%s/limit=%d", backend, limit), func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.d.Settings.MaxTransfer, b.d.Settings.DailyTransferLimit = 1, limit
					b.credit(2, 100, now)
					b.credit(5, 100, now)
					b.transfer(2, 3, 5, now.Add(-time.Hour))
					b.transfer(5, 2, 10, now)
					b.transfer(2, 3, 20, now.Add(-24*time.Hour))
					b.transfer(2, 3, 1, now.Add(time.Hour))
					b.transfer(2, 3, 2, now.Add(-24*time.Hour+time.Nanosecond))
					b.transfer(2, 3, 30, now.Add(-48*time.Hour))
				})
				in := limitTransferInput(s)
				result, err := s.Transfer(t.Context(), in)
				if limit == 8 {
					if !errors.Is(err, ErrRateLimit) {
						t.Fatal("over quota accepted", result, err)
					}
					return
				}
				if err != nil || result.Replayed {
					t.Fatal("exact quota rejected", result, err)
				}
				for phase := 0; phase < 2; phase++ {
					if phase == 1 && s.path != "" {
						s, err = NewFileStore(s.path)
						if err != nil {
							t.Fatal(err)
						}
						s.now = func() time.Time { return now }
					}
					replayed, err := s.Transfer(t.Context(), in)
					if err != nil || !replayed.Replayed || replayed.Sent != result.Sent {
						t.Fatal("replay lost", replayed, err)
					}
					in.RequestID = "limit-transfer-over-budget"
					if _, err = s.Transfer(t.Context(), in); !errors.Is(err, ErrRateLimit) {
						t.Fatal("new transfer ignored committed usage", err)
					}
					in.RequestID = "limit-transfer-attempt"
				}
			})
		}
	}
}

func TestCurrencyLimitRewardBoundaries(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"exact", "user", "global", "publications"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.d.Settings.DailyRewardLimit, b.d.Settings.DailyIssuanceLimit, b.d.Settings.PublicationDailyLimit = 9, 16, 3
					if kind == "user" {
						b.d.Settings.DailyRewardLimit = 8
					}
					if kind == "global" {
						b.d.Settings.DailyIssuanceLimit = 15
					}
					if kind == "publications" {
						b.d.Settings.PublicationDailyLimit = 2
					}
					b.reward(t, 2, 5, RewardPublication, now.Add(-time.Hour))
					b.reward(t, 3, 7, RewardRegistration, now)
					b.reward(t, 2, 100, RewardPublication, now.Add(-24*time.Hour))
					b.reward(t, 2, 1, RewardCheckIn, now.Add(time.Hour))
					b.reward(t, 2, 2, RewardPublication, now.Add(-24*time.Hour+time.Nanosecond))
					b.reward(t, 2, 100, RewardPublication, now.Add(-48*time.Hour))
					for i := 0; i < 100; i++ {
						b.credit(5, 1, now)
					}
				})
				in := limitRewardInput(s, now)
				result, err := s.Reward(t.Context(), in)
				if kind != "exact" {
					if !errors.Is(err, ErrRewardLimit) {
						t.Fatal("over budget accepted", result, err)
					}
					return
				}
				if err != nil || result.Replayed {
					t.Fatal("exact budget rejected", result, err)
				}
				for phase := 0; phase < 2; phase++ {
					if phase == 1 && s.path != "" {
						s, err = NewFileStore(s.path)
						if err != nil {
							t.Fatal(err)
						}
						s.now = func() time.Time { return now }
					}
					replayed, err := s.Reward(t.Context(), in)
					if err != nil || !replayed.Replayed || replayed.Entry != result.Entry {
						t.Fatal("replay lost", replayed, err)
					}
					in.SourceID++
					if _, err = s.Reward(t.Context(), in); !errors.Is(err, ErrRewardLimit) {
						t.Fatal("new reward ignored committed budget", err)
					}
					in.SourceID--
				}
			})
		}
	}
}

func TestCurrencyLimitCheckInReplay(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, mode := range []string{"interval", "calendar_day"} {
			t.Run(backend+"/"+mode, func(t *testing.T) {
				var want Entry
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.d.Settings.CheckInMode, b.d.Settings.CheckInTimezone = mode, "Asia/Shanghai"
					b.d.Settings.CheckInIntervalHours = 48
					b.reward(t, 2, 1, RewardCheckIn, now.Add(-time.Hour))
					want = b.reward(t, 2, 1, RewardCheckIn, now.Add(-3*time.Hour))
					b.reward(t, 2, 1, RewardCheckIn, now.Add(-72*time.Hour))
					b.reward(t, 3, 100, RewardPublication, now)
					for i := 0; i < 100; i++ {
						b.credit(5, 1, now)
					}
				})
				in := RewardInput{UserID: 2, Kind: RewardCheckIn, RequestID: "limit-replay-new-request", ExpectedVersion: 1}
				before := cloneState(s.data)
				result, err := s.Reward(t.Context(), in)
				if err != nil || !result.Replayed || result.Entry != want || !reflect.DeepEqual(before, s.data) {
					t.Fatal("checkin precedence/order changed", result, want, err)
				}
				denied := errors.New("authority revoked")
				result, err = s.Reward(WithWriteAuthorization(t.Context(), func(context.Context) error { return denied }), in)
				if !errors.Is(err, denied) || result != (RewardResult{}) {
					t.Fatal("checkin replay skipped authority", result, err)
				}
				s.now = func() time.Time { return now.Add(49 * time.Hour) }
				result, err = s.Reward(t.Context(), in)
				if err != nil || result.Replayed || result.Entry.ID <= want.ID {
					t.Fatal("expired checkin replayed", result, err)
				}
			})
		}
	}
}

func TestCurrencyLimitSaturation(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"transfer", "reward"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.d.Settings.MaxBalance, b.d.Settings.DailyTransferLimit = math.MaxInt64, math.MaxInt64
					b.d.Settings.DailyRewardLimit, b.d.Settings.DailyIssuanceLimit = math.MaxInt64, math.MaxInt64
					b.credit(2, math.MaxInt64, now)
					b.transfer(2, 3, math.MaxInt64, now)
					b.transfer(3, 2, math.MaxInt64, now)
					b.transfer(2, 4, 2, now)
					b.reward(t, 5, math.MaxInt64, RewardRegistration, now)
					b.reward(t, 6, 2, RewardRegistration, now)
				})
				if kind == "transfer" {
					if _, err := s.Transfer(t.Context(), limitTransferInput(s)); !errors.Is(err, ErrRateLimit) {
						t.Fatal("overflow bypassed quota", err)
					}
				} else {
					if _, err := s.Reward(t.Context(), limitRewardInput(s, now)); !errors.Is(err, ErrRewardLimit) {
						t.Fatal("overflow bypassed budget", err)
					}
				}
			})
		}
	}
}

func TestCurrencyLimitFailedPublication(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"transfer", "reward"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, now := limitFixture(t, backend, func(b *limitLedgerBuilder, now time.Time) {
					b.credit(2, 100, now)
					b.d.Settings.MaxTransfer, b.d.Settings.DailyTransferLimit = 1, 1
					b.d.Settings.DailyRewardLimit, b.d.Settings.DailyIssuanceLimit = 1, 1
				})
				attempt := func(ctx context.Context, request int) error {
					if kind == "transfer" {
						in := limitTransferInput(s)
						in.RequestID = fmt.Sprintf("limit-publication-%d", request)
						_, err := s.Transfer(ctx, in)
						return err
					}
					in := limitRewardInput(s, now)
					in.SourceID += int64(request)
					_, err := s.Reward(ctx, in)
					return err
				}
				before := cloneState(s.data)
				denied := errors.New("revoked before publication")
				if err := attempt(WithWriteAuthorization(t.Context(), func(context.Context) error { return denied }), 1); !errors.Is(err, denied) {
					t.Fatal(err)
				}
				if s.path != "" {
					raw, err := os.ReadFile(s.path)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(s.path, []byte("external edit"), 0600); err != nil {
						t.Fatal(err)
					}
					if err = attempt(t.Context(), 1); !errors.Is(err, ErrStoreUnavailable) {
						t.Fatal(err)
					}
					if err = os.WriteFile(s.path, raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if !reflect.DeepEqual(before, s.data) {
					t.Fatal("failed write published ledger")
				}
				if err := attempt(t.Context(), 1); err != nil {
					t.Fatal("failed write consumed quota", err)
				}
				if err := attempt(t.Context(), 1); err != nil {
					t.Fatal("replay consumed quota", err)
				}
				wantErr := ErrRewardLimit
				if kind == "transfer" {
					wantErr = ErrRateLimit
				}
				if err := attempt(t.Context(), 2); !errors.Is(err, wantErr) {
					t.Fatal("committed quota not counted", err)
				}
				if err := validateFileState(s.data); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func BenchmarkCurrencyLimitWork(b *testing.B) {
	for _, backend := range []string{"memory", "file"} {
		for _, size := range []int{100, 5000, 50000} {
			for _, kind := range []string{"transfer_reject", "reward_reject", "checkin_replay", "reward_dense_reject"} {
				b.Run(fmt.Sprintf("%s/n=%d/%s", backend, size, kind), func(b *testing.B) {
					s, now := limitFixture(b, backend, func(f *limitLedgerBuilder, now time.Time) {
						f.credit(2, 100, now)
						f.transfer(2, 3, 10, now)
						f.reward(b, 2, 1, RewardCheckIn, now)
						f.reward(b, 3, 20, RewardCheckIn, now)
						for i := 0; i < size; i++ {
							if kind == "reward_dense_reject" {
								f.reward(b, 5, 1, RewardPublication, now)
							} else {
								f.credit(5, 1, now)
							}
						}
					})
					transfer := limitTransferInput(s)
					reward := limitRewardInput(s, now)
					if kind == "checkin_replay" {
						reward.Kind, reward.SourceID, reward.RequestID = RewardCheckIn, 0, "limit-benchmark-checkin"
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if kind == "transfer_reject" {
							if _, err := s.Transfer(context.Background(), transfer); !errors.Is(err, ErrRateLimit) {
								b.Fatal(err)
							}
						} else {
							result, err := s.Reward(context.Background(), reward)
							if kind == "checkin_replay" {
								if err != nil || !result.Replayed {
									b.Fatal(result, err)
								}
							} else if !errors.Is(err, ErrRewardLimit) {
								b.Fatal(err)
							}
						}
					}
				})
			}
		}
	}
}
