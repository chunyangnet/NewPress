package commerce

import (
	"context"
	"reflect"
	"testing"
	"time"

	"newpress.local/newpress/internal/payment"
)

// The provider returns after the store has moved to a newer attempt or a
// verified refund. The fixture exercises receipt ownership without external I/O.
type checkoutReplyFixture struct {
	*fakeProvider
	reply func(context.Context, payment.Request) (payment.Checkout, error)
}

func (f checkoutReplyFixture) Create(ctx context.Context, req payment.Request) (payment.Checkout, error) {
	return f.reply(ctx, req)
}

func TestCheckoutResponsePreservesCurrentOrder(t *testing.T) {
	for _, tc := range []struct {
		name          string
		newerAttempt  bool
		providerError error
	}{
		{"newer-receipt", true, nil},
		{"newer-lease", true, payment.ErrResponse},
		{"verified-refund", false, nil},
		{"verified-refund-after-provider-error", false, payment.ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCommerceFixture(t)
			var saved Order
			response := payment.Checkout{ProviderOrderID: "initial", URL: "https://checkout.example/initial"}
			fixture := checkoutReplyFixture{fakeProvider: f.provider, reply: func(ctx context.Context, req payment.Request) (payment.Checkout, error) {
				if tc.newerAttempt {
					err := f.service.Backend.Update(ctx, func(st *State) error {
						o := st.Orders[req.OrderID]
						o.CheckoutAttempts++
						if tc.providerError == nil {
							o.Checkout = payment.Checkout{ProviderOrderID: "current", URL: "https://checkout.example/current"}
							o.LeaseUntil = time.Time{}
						} else {
							o.LeaseUntil = time.Now().UTC().Add(time.Minute)
						}
						st.Orders[o.ID] = o
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					_, err := f.service.apply(ctx, req.OrderID, payment.Notification{OrderID: req.OrderID, Amount: req.Amount, Currency: req.Currency, Status: payment.Refunded})
					if err != nil {
						t.Fatal(err)
					}
				}
				var err error
				saved, err = f.service.Order(ctx, 2, req.OrderID)
				if err != nil {
					t.Fatal(err)
				}
				return response, tc.providerError
			}}
			f.service.ProviderFactory = func(payment.Config) (payment.Provider, error) { return fixture, nil }
			got, err := f.service.Create(t.Context(), Purchase{UserID: 2, Version: f.cfg.Version, Product: "credit", Channel: "gateway", RequestID: "receipt-owner-verification", Accepted: true})
			if err != nil {
				t.Fatalf("current order not returned: %v", err)
			}
			stored, err := f.restart(t).Order(t.Context(), 2, got.ID)
			if err != nil || !reflect.DeepEqual(got, stored) {
				t.Fatalf("returned order differs after reopen: %v", err)
			}
			if tc.newerAttempt {
				if !reflect.DeepEqual(stored, saved) {
					t.Error("an obsolete reply altered the current receipt or lease")
				}
			} else {
				if stored.Status != "review" || stored.ErrorCode != "refund_requires_reconciliation" || !stored.LeaseUntil.IsZero() {
					t.Error("checkout completion altered the verified refund outcome")
				}
				if tc.providerError == nil && !reflect.DeepEqual(stored.Checkout, response) {
					t.Error("missing receipt from the owning attempt")
				}
				if tc.providerError != nil && stored.Checkout.ProviderOrderID != "" {
					t.Error("a failed creation cannot supply a receipt")
				}
			}
		})
	}
}
