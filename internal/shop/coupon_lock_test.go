package shop

import (
	"context"
	"errors"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type couponUserLookup func(context.Context, int64) (auth.User, error)

func (lookup couponUserLookup) GetUser(ctx context.Context, id int64) (auth.User, error) {
	return lookup(ctx, id)
}

func TestCouponExpiryDuringAccountLookup(t *testing.T) {
	for _, action := range []string{"claim", "checkout"} {
		t.Run(action, func(t *testing.T) {
			p := item("book", "virtual", "direct")
			f := newFixture(t, p)
			c := couponFor(f, "BOOK10", "fixed", 10)
			saveCoupons(t, f, c)
			if action == "checkout" {
				if _, err := f.s.ClaimCoupon(t.Context(), 41, c.Code); err != nil {
					t.Fatal(err)
				}
			}
			catalog, err := f.s.Catalog(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			f.s.Users = couponUserLookup(func(_ context.Context, id int64) (auth.User, error) {
				f.now = c.EndsAt
				return auth.User{ID: id, Status: auth.UserStatusActive}, nil
			})
			if action == "claim" {
				_, err = f.s.ClaimCoupon(t.Context(), 41, c.Code)
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("expired claim: %v", err)
				}
			} else {
				_, err = f.s.Create(t.Context(), Purchase{QuoteInput: QuoteInput{Product: p.Key, Quantity: 1, Coupon: c.Code}, UserID: 41, Version: catalog.Version, RequestID: "book-expiry", Accepted: true})
				if !errors.Is(err, ErrIneligible) {
					t.Fatalf("expired checkout: %v", err)
				}
			}
			st, err := f.s.Backend.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(st.Orders) != 0 || st.Catalog.Products[0].Stock != p.Stock || action == "claim" && len(st.Claims) != 0 {
				t.Fatal("expired coupon changed inventory or claims")
			}
			for _, claim := range st.Claims {
				if claim.Status != "available" {
					t.Fatal(claim.Status)
				}
			}
		})
	}
}

func TestProviderRefundBeforeShopSettlementReleasesOnlyOriginalClaim(t *testing.T) {
	p := item("book", "virtual", "direct")
	f := newFixture(t, p)
	c := couponFor(f, "BOOK10", "fixed", 10)
	saveCoupons(t, f, c)
	claim, err := f.s.ClaimCoupon(t.Context(), 12, c.Code)
	if err != nil {
		t.Fatal(err)
	}
	use := func(in *Purchase) { in.Coupon = c.Code }
	first := f.create(t, p.Key, 12, use)
	receipt := PaymentReceipt{OrderID: first.ID, UserID: 12, Index: 0, Reference: "provider-early-refund", Amount: first.Total, Currency: first.Currency}
	if err = f.s.ReviewPayment(t.Context(), receipt); err != nil {
		t.Fatal(err)
	}
	st, err := f.s.Backend.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Claims[claim.ID].Status != "available" || !st.Orders[first.ID].Released || st.Catalog.Products[0].Stock != p.Stock {
		t.Fatal("unpaid reservation was not returned")
	}
	second := f.create(t, p.Key, 12, use)
	f.now = f.now.Add(time.Minute)
	if err = f.s.ReviewPayment(t.Context(), receipt); err != nil {
		t.Fatal(err)
	}
	late, err := f.s.MarkPaid(t.Context(), receipt)
	if err != nil || late.Status != "refund_required" || len(late.Deliveries) != 0 {
		t.Fatal("late receipt", late.Status, err)
	}
	second = f.pay(t, second, 0)
	wrong := receipt
	wrong.OrderID = second.ID
	if err = f.s.ReviewPayment(t.Context(), wrong); !errors.Is(err, ErrReused) {
		t.Fatalf("mismatched receipt: %v", err)
	}
	correct := wrong
	correct.Reference = second.Schedule[0].PaymentRef
	if err = f.s.ReviewPayment(t.Context(), correct); err != nil {
		t.Fatal(err)
	}
	f.restart(t)
	st, err = f.s.Backend.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	after := st.Claims[claim.ID]
	if after.Status != "used" || after.OrderID != second.ID || st.Catalog.Products[0].Stock != p.Stock-1 {
		t.Fatal("another order's claim or inventory changed", after.Status)
	}
}
