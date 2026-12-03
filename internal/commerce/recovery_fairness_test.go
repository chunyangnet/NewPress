package commerce

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/payment"
	"newpress.local/newpress/internal/progression"
	"newpress.local/newpress/internal/virtualcurrency"
)

func recoveryReviewOrders(t *testing.T, f commerceFixture, count int) []Order {
	t.Helper()
	f.service.SettleShop = func(context.Context, ShopSettlement) error { return nil }
	f.service.ReviewShop = func(context.Context, ShopSettlement) error { return nil }
	orders := make([]Order, 0, count)
	for i := range count {
		o, err := f.service.CreateShopPayment(t.Context(), ShopPayment{
			UserID: 2, OrderID: fmt.Sprintf("recovery-shop-%03d", i), Installment: 1,
			Amount: 100, Currency: "CNY", Title: "退款复核", Channel: "gateway", Accepted: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := notify(t, f.service, o, paidNotification(o)); err != nil {
			t.Fatal(err)
		}
		refund := paidNotification(o)
		refund.Status = payment.Refunded
		if err := notify(t, f.service, o, refund); err != nil {
			t.Fatal(err)
		}
		o, err = f.service.Order(t.Context(), 2, o.ID)
		if err != nil || o.Status != "review" || !o.ShopSettled || o.PaidAt.IsZero() {
			t.Fatal("refund review fixture lost settlement facts", o, err)
		}
		orders = append(orders, o)
	}
	return orders
}

func recoveryPaidOrder(t *testing.T, f commerceFixture) Order {
	t.Helper()
	o := f.purchase(t, "credit", "recovery-fair-paid-order")
	users := f.service.Users.(commerceUsers)
	active := users[2]
	suspended := active
	suspended.Status = auth.UserStatusSuspended
	users[2] = suspended
	err := notify(t, f.service, o, paidNotification(o))
	users[2] = active
	if !errors.Is(err, progression.ErrIneligible) {
		t.Fatal("fixture did not retain a verified payment for recovery", err)
	}
	o, err = f.service.Order(t.Context(), 2, o.ID)
	if err != nil || o.Status != "paid" || o.TransactionID == "" || balance(t, f.service, "main", 2) != 0 {
		t.Fatal("fixture paid order was fulfilled or lost verification", o, err)
	}
	return o
}

func TestCommerceRecoveryReviewBacklogDoesNotStarvePaidOrders(t *testing.T) {
	for _, mode := range []string{"successful-review", "failing-review", "missing-review-handler"} {
		t.Run(mode, func(t *testing.T) {
			f := newCommerceFixture(t)
			reviews := recoveryReviewOrders(t, f, 50)
			paid := recoveryPaidOrder(t, f)
			switch mode {
			case "failing-review":
				f.service.ReviewShop = func(context.Context, ShopSettlement) error { return ErrUnavailable }
			case "missing-review-handler":
				f.service.ReviewShop = nil
			}
			creates, queries := f.provider.creates.Load(), f.provider.queries.Load()
			if err := f.service.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.service = f.restart(t)
			if err := f.service.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			done, err := f.service.Order(t.Context(), 2, paid.ID)
			if err != nil || done.Status != "completed" || done.CreditEntry < 1 || balance(t, f.service, "main", 2) != paid.Credit {
				t.Fatal("old review records starved a verified paid order", done.Status, err)
			}
			for _, before := range reviews {
				after, err := f.service.Order(t.Context(), 2, before.ID)
				if err != nil || after.Status != "review" || after.ErrorCode != before.ErrorCode || after.TransactionID != before.TransactionID || after.ShopSettled != before.ShopSettled || !after.PaidAt.Equal(before.PaidAt) {
					t.Fatal("recovery changed manual reconciliation or payment evidence", after, err)
				}
			}
			if err := f.service.Recover(t.Context()); err != nil || balance(t, f.service, "main", 2) != paid.Credit {
				t.Fatal("fair recovery credited a payment twice", err)
			}
			if f.provider.creates.Load() != creates || f.provider.queries.Load() != queries {
				t.Fatal("recovery created or queried an external payment")
			}
		})
	}
}

func TestCommerceRecoveryCancelledReviewYieldsAfterRestart(t *testing.T) {
	f := newCommerceFixture(t)
	review := recoveryReviewOrders(t, f, 1)[0]
	paid := recoveryPaidOrder(t, f)
	creates, queries := f.provider.creates.Load(), f.provider.queries.Load()
	for attempt := range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		f.service.ReviewShop = func(context.Context, ShopSettlement) error {
			cancel()
			return context.Canceled
		}
		err := f.service.Recover(ctx)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal("recovery did not report cancellation", attempt, err)
		}
		f.service = f.restart(t)
	}
	done, err := f.service.Order(t.Context(), 2, paid.ID)
	if err != nil || done.Status != "completed" || balance(t, f.service, "main", 2) != paid.Credit {
		t.Fatal("cancelled oldest review starved a later verified payment", done.Status, err)
	}
	after, err := f.service.Order(t.Context(), 2, review.ID)
	if err != nil || after.Status != "review" || !after.UpdatedAt.After(review.UpdatedAt) || after.TransactionID != review.TransactionID {
		t.Fatal("cancelled review lost retry progress or payment evidence", after, err)
	}
	if f.provider.creates.Load() != creates || f.provider.queries.Load() != queries {
		t.Fatal("cancelled recovery initiated external payment work")
	}
}

type recoveryInterruptedSpend struct {
	virtualcurrency.Store
	virtualcurrency.SpendingStore
	beforeSpend func(context.Context) error
}

func (s *recoveryInterruptedSpend) Spend(ctx context.Context, in virtualcurrency.SpendInput) (virtualcurrency.Entry, bool, error) {
	if err := s.beforeSpend(ctx); err != nil {
		return virtualcurrency.Entry{}, false, err
	}
	return s.SpendingStore.Spend(ctx, in)
}

func TestCommerceRecoveryCancelledFulfillmentYieldsAfterRestart(t *testing.T) {
	for _, kind := range []string{"paid-shop", "pending-exchange"} {
		t.Run(kind, func(t *testing.T) {
			f := newCommerceFixture(t)
			setFailure := func(fail func(context.Context) error) {
				if kind == "paid-shop" {
					f.service.SettleShop = func(ctx context.Context, _ ShopSettlement) error { return fail(ctx) }
					return
				}
				coin, err := f.service.Currencies.Store(t.Context(), "main")
				if err != nil {
					t.Fatal(err)
				}
				interrupted := &recoveryInterruptedSpend{Store: coin, SpendingStore: coin.(virtualcurrency.SpendingStore), beforeSpend: fail}
				f.service.Currencies = overrideCatalog{Catalog: f.service.Currencies, key: "main", store: interrupted}
			}
			setFailure(func(context.Context) error { return ErrUnavailable })
			var poison Order
			var err error
			if kind == "paid-shop" {
				poison, err = f.service.CreateShopPayment(t.Context(), ShopPayment{UserID: 2, OrderID: "cancelled-shop-settlement", Installment: 1, Amount: 100, Currency: "CNY", Title: "结算恢复", Channel: "gateway", Accepted: true})
				if err != nil {
					t.Fatal(err)
				}
				err = notify(t, f.service, poison, paidNotification(poison))
			} else {
				poison, err = f.service.Exchange(t.Context(), ExchangeInput{UserID: 2, Version: f.cfg.Version, Amount: 10000, Rule: "main-bonus", RequestID: "cancelled-recovery-exchange", Accepted: true})
			}
			if !errors.Is(err, ErrUnavailable) {
				t.Fatal("fixture did not interrupt fulfillment", err)
			}
			poison, err = f.service.Order(t.Context(), 2, poison.ID)
			if err != nil {
				t.Fatal(err)
			}
			paid := recoveryPaidOrder(t, f)
			creates, queries := f.provider.creates.Load(), f.provider.queries.Load()
			for attempt := range 2 {
				ctx, cancel := context.WithCancel(t.Context())
				setFailure(func(context.Context) error { cancel(); return context.Canceled })
				err := f.service.Recover(ctx)
				cancel()
				if !errors.Is(err, context.Canceled) {
					t.Fatal("recovery lost cancellation", attempt, err)
				}
				f.service = f.restart(t)
			}
			done, err := f.service.Order(t.Context(), 2, paid.ID)
			if err != nil || done.Status != "completed" || balance(t, f.service, "main", 2) != paid.Credit {
				t.Fatal("cancelled oldest fulfillment starved a paid order", done.Status, err)
			}
			after, err := f.service.Order(t.Context(), 2, poison.ID)
			if err != nil || after.Status != poison.Status || !after.UpdatedAt.After(poison.UpdatedAt) || after.SourceEntry != poison.SourceEntry || after.TransactionID != poison.TransactionID {
				t.Fatal("interrupted fulfillment lost retry progress or evidence", after, err)
			}
			setFailure(func(context.Context) error { return nil })
			for range 2 {
				if err := f.service.Recover(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			recovered, err := f.service.Order(t.Context(), 2, poison.ID)
			if err != nil || recovered.Status != "completed" {
				t.Fatal("interrupted order was not recoverable after dependency returned", recovered, err)
			}
			wantBalance := paid.Credit
			if kind == "pending-exchange" {
				wantBalance -= poison.Amount
				if recovered.SourceEntry < 1 || balance(t, f.service, "bonus", 2) != poison.Credit {
					t.Fatal("exchange receipt or target credit lost", recovered)
				}
			}
			if balance(t, f.service, "main", 2) != wantBalance || f.provider.creates.Load() != creates || f.provider.queries.Load() != queries {
				t.Fatal("recovery repeated a debit, credit, or external payment")
			}
		})
	}
}

func TestCommerceRecoveryCancelledAttemptLeavesUnattemptedOrdersQueued(t *testing.T) {
	f := newCommerceFixture(t)
	reviews := recoveryReviewOrders(t, f, 3)
	paid := recoveryPaidOrder(t, f)
	sort.Slice(reviews, func(i, j int) bool { return reviews[i].ID < reviews[j].ID })
	tied := time.Now().Add(-time.Hour).UTC()
	if err := f.service.Backend.Update(t.Context(), func(st *State) error {
		for _, before := range reviews {
			o := st.Orders[before.ID]
			o.CreatedAt, o.UpdatedAt = tied, tied
			st.Orders[o.ID] = o
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for attempt := range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		var called string
		f.service.ReviewShop = func(_ context.Context, receipt ShopSettlement) error {
			called = receipt.PaymentID
			cancel()
			return context.Canceled
		}
		err := f.service.Recover(ctx)
		cancel()
		if !errors.Is(err, context.Canceled) || called != reviews[attempt].ID {
			t.Fatal("equal-time candidates did not receive deterministic fair attempts", attempt, called, err)
		}
		for _, untouched := range reviews[attempt+1:] {
			o, err := f.service.Order(t.Context(), 2, untouched.ID)
			if err != nil || !o.UpdatedAt.Equal(tied) {
				t.Fatal("cancellation advanced an unattempted review", o.ID, err)
			}
		}
		o, err := f.service.Order(t.Context(), 2, paid.ID)
		if err != nil || o.Status != "paid" || !o.UpdatedAt.Equal(paid.UpdatedAt) {
			t.Fatal("cancellation advanced an unattempted paid order", o, err)
		}
		f.service = f.restart(t)
	}
	f.service.ReviewShop = func(context.Context, ShopSettlement) error { return nil }
	if err := f.service.Recover(t.Context()); err != nil || balance(t, f.service, "main", 2) != paid.Credit {
		t.Fatal("paid order was lost behind cancelled attempts", err)
	}
}

func TestCommerceRecoveryAttemptCommitFailureDoesNotInvokeCallback(t *testing.T) {
	f := newCommerceFixture(t)
	review := recoveryReviewOrders(t, f, 1)[0]
	calls := 0
	f.service.ReviewShop = func(context.Context, ShopSettlement) error { calls++; return nil }
	backend := &interruptCommit{Backend: f.service.Backend, status: "review"}
	backend.armed.Store(true)
	f.service.Backend = backend
	if err := f.service.Recover(t.Context()); !errors.Is(err, errCommitInterrupted) || calls != 0 {
		t.Fatal("callback ran before retry progress committed", calls, err)
	}
	unchanged, err := f.service.Order(t.Context(), 2, review.ID)
	if err != nil || !unchanged.UpdatedAt.Equal(review.UpdatedAt) || unchanged.Status != "review" {
		t.Fatal("failed attempt commit published retry progress", unchanged, err)
	}
	if err := f.service.Recover(t.Context()); err != nil || calls != 1 {
		t.Fatal("failed attempt could not be retried", calls, err)
	}
}

type recoveryReadBarrier struct {
	Backend
	reads   atomic.Int32
	ready   chan struct{}
	release chan struct{}
}

func (b *recoveryReadBarrier) Read(ctx context.Context) (State, error) {
	state, err := b.Backend.Read(ctx)
	if err == nil && b.reads.Add(1) <= 2 {
		b.ready <- struct{}{}
		select {
		case <-b.release:
		case <-ctx.Done():
			return State{}, ctx.Err()
		}
	}
	return state, err
}

func TestCommerceRecoveryConcurrentSnapshotsAttemptReviewOnce(t *testing.T) {
	f := newCommerceFixture(t)
	recoveryReviewOrders(t, f, 1)
	var calls atomic.Int32
	f.service.ReviewShop = func(context.Context, ShopSettlement) error { calls.Add(1); return nil }
	barrier := &recoveryReadBarrier{Backend: f.service.Backend, ready: make(chan struct{}, 2), release: make(chan struct{})}
	f.service.Backend = barrier
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- f.service.Recover(ctx) }()
	}
	for range 2 {
		select {
		case <-barrier.ready:
		case <-ctx.Done():
			t.Fatal("concurrent recovery did not reach snapshot barrier", ctx.Err())
		}
	}
	close(barrier.release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("two stale recovery snapshots attempted the same review", calls.Load())
	}
}

func TestCommerceRecoveryRetainsRetryOrderAfterClockMovesBack(t *testing.T) {
	for _, kind := range []string{"paid-shop", "pending-exchange"} {
		t.Run(kind, func(t *testing.T) {
			f := newCommerceFixture(t)
			var poison Order
			var err error
			if kind == "paid-shop" {
				f.service.SettleShop = func(context.Context, ShopSettlement) error { return ErrUnavailable }
				poison, err = f.service.CreateShopPayment(t.Context(), ShopPayment{UserID: 2, OrderID: "clock-regression-shop", Installment: 1, Amount: 100, Currency: "CNY", Title: "结算时间恢复", Channel: "gateway", Accepted: true})
				if err != nil {
					t.Fatal(err)
				}
				err = notify(t, f.service, poison, paidNotification(poison))
			} else {
				coin, e := f.service.Currencies.Store(t.Context(), "main")
				if e != nil {
					t.Fatal(e)
				}
				interrupted := &recoveryInterruptedSpend{Store: coin, SpendingStore: coin.(virtualcurrency.SpendingStore), beforeSpend: func(context.Context) error { return ErrUnavailable }}
				f.service.Currencies = overrideCatalog{Catalog: f.service.Currencies, key: "main", store: interrupted}
				poison, err = f.service.Exchange(t.Context(), ExchangeInput{UserID: 2, Version: f.cfg.Version, Amount: 10000, Rule: "main-bonus", RequestID: "clock-regression-exchange", Accepted: true})
				f.service.Currencies = f.service.Currencies.(overrideCatalog).Catalog
			}
			if !errors.Is(err, ErrUnavailable) {
				t.Fatal("fixture did not interrupt settlement", err)
			}
			paid := recoveryPaidOrder(t, f)
			future := time.Now().Add(time.Hour).UTC()
			latest := future.Add(time.Minute)
			if err := f.service.Backend.Update(t.Context(), func(st *State) error {
				o := st.Orders[poison.ID]
				o.UpdatedAt = future
				st.Orders[o.ID] = o
				o = st.Orders[paid.ID]
				o.UpdatedAt = latest
				st.Orders[o.ID] = o
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := f.service.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.service = f.restart(t)
			after, err := f.service.Order(t.Context(), 2, poison.ID)
			if err != nil || !after.UpdatedAt.After(latest) {
				t.Fatal("settlement commit reset the persisted recovery order after clock regression", after.UpdatedAt, err)
			}
			wantStatus := "paid"
			if kind == "pending-exchange" {
				wantStatus = "cancelled"
				if after.SourceEntry < 1 {
					t.Fatal("exchange cancellation receipt was lost")
				}
			}
			done, err := f.service.Order(t.Context(), 2, paid.ID)
			if err != nil || after.Status != wantStatus || done.Status != "completed" || balance(t, f.service, "main", 2) != paid.Credit {
				t.Fatal("clock regression lost payment or cancellation evidence", after.Status, done.Status, err)
			}
		})
	}
}
