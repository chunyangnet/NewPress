package payment

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

func paypalResponseUnit(order map[string]any) map[string]any {
	return order["purchase_units"].([]any)[0].(map[string]any)
}

// Each canonical response after a capture must independently bind the order,
// payee and amount, without borrowing the approved response's fields or slice.
func TestPayPalPostCaptureResponseIsIndependent(t *testing.T) {
	cases := []struct {
		name   string
		change func(map[string]any)
	}{
		{"id_missing", func(d map[string]any) { delete(d, "id") }},
		{"id_null", func(d map[string]any) { d["id"] = nil }},
		{"intent_missing", func(d map[string]any) { delete(d, "intent") }},
		{"intent_null", func(d map[string]any) { d["intent"] = nil }},
		{"intent_changed", func(d map[string]any) { d["intent"] = "AUTHORIZE" }},
		{"reference_missing", func(d map[string]any) { delete(paypalResponseUnit(d), "custom_id") }},
		{"reference_null", func(d map[string]any) { paypalResponseUnit(d)["custom_id"] = nil }},
		{"payee_missing", func(d map[string]any) { delete(paypalResponseUnit(d), "payee") }},
		{"payee_null", func(d map[string]any) { paypalResponseUnit(d)["payee"] = nil }},
		{"merchant_missing", func(d map[string]any) { paypalResponseUnit(d)["payee"] = map[string]string{} }},
		{"merchant_null", func(d map[string]any) { paypalResponseUnit(d)["payee"] = map[string]any{"merchant_id": nil} }},
		{"amount_missing", func(d map[string]any) { delete(paypalResponseUnit(d), "amount") }},
		{"amount_null", func(d map[string]any) { paypalResponseUnit(d)["amount"] = nil }},
		{"currency_missing", func(d map[string]any) { delete(paypalResponseUnit(d)["amount"].(map[string]string), "currency_code") }},
		{"value_missing", func(d map[string]any) { delete(paypalResponseUnit(d)["amount"].(map[string]string), "value") }},
		{"value_null", func(d map[string]any) {
			paypalResponseUnit(d)["amount"] = map[string]any{"currency_code": "USD", "value": nil}
		}},
		{"units_missing", func(d map[string]any) { delete(d, "purchase_units") }},
		{"units_null", func(d map[string]any) { d["purchase_units"] = nil }},
		{"units_empty", func(d map[string]any) { d["purchase_units"] = []any{} }},
		{"merchant_changed", func(d map[string]any) { paypalResponseUnit(d)["payee"] = map[string]string{"merchant_id": "other"} }},
		{"reference_changed", func(d map[string]any) { paypalResponseUnit(d)["custom_id"] = "other-order" }},
		{"amount_changed", func(d map[string]any) { paypalResponseUnit(d)["amount"].(map[string]string)["value"] = "99.00" }},
		{"payments_missing", func(d map[string]any) { delete(paypalResponseUnit(d), "payments") }},
	}
	for _, entry := range []string{"query", "approval_webhook"} {
		for _, test := range cases {
			t.Run(entry+"/"+test.name, func(t *testing.T) {
				final := paypalOrderData("COMPLETED")
				test.change(final)
				var captures, reads atomic.Int32
				var repaired atomic.Bool
				client := mockClient(t, func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/v1/oauth2/token":
						jsonReply(w, map[string]string{"access_token": "token", "token_type": "Bearer"})
					case "/v1/notifications/verify-webhook-signature":
						jsonReply(w, map[string]string{"verification_status": "SUCCESS"})
					case "/v2/checkout/orders/ORDER123":
						reads.Add(1)
						if repaired.Load() {
							jsonReply(w, paypalOrderData("COMPLETED"))
						} else if captures.Load() == 0 {
							jsonReply(w, paypalOrderData("APPROVED"))
						} else {
							jsonReply(w, final)
						}
					case "/v2/checkout/orders/ORDER123/capture":
						if r.Method != http.MethodPost || r.Header.Get("PayPal-Request-Id") != "cap_ORDER123" {
							t.Error("capture request contract")
						}
						captures.Add(1)
						jsonReply(w, map[string]string{"id": "ORDER123", "status": "COMPLETED"})
					default:
						t.Error("unexpected request", r.Method, r.URL.Path)
						w.WriteHeader(500)
					}
				})
				p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, client)
				if err != nil {
					t.Fatal(err)
				}
				checks := 0
				ctx := WithCaptureCheck(t.Context(), func(_ context.Context, n Notification) error {
					checks++
					if n.OrderID != request("USD").OrderID || n.Amount != 1234 || n.Currency != "USD" {
						t.Error("capture check terms changed", n)
					}
					return nil
				})
				var result Notification
				if entry == "query" {
					result, err = p.Query(ctx, "ORDER123", request("USD").OrderID)
				} else {
					h := http.Header{"Paypal-Auth-Algo": {"SHA256withRSA"}, "Paypal-Cert-Url": {"https://api-m.sandbox.paypal.com/cert"}, "Paypal-Transmission-Id": {"transmission"}, "Paypal-Transmission-Sig": {"signature"}, "Paypal-Transmission-Time": {"2026-12-01T00:00:00Z"}}
					body := jsonBytes(map[string]any{"id": "approval-event", "event_type": "CHECKOUT.ORDER.APPROVED", "resource": paypalOrderData("APPROVED")})
					result, err = p.Verify(ctx, h, body)
				}
				if !errors.Is(err, ErrResponse) || result != (Notification{}) {
					t.Errorf("incomplete/changed canonical order accepted: %+v, %v", result, err)
				}
				if captures.Load() != 1 || reads.Load() != 2 || checks != 1 {
					t.Fatal("fixture did not exercise capture/refetch", captures.Load(), reads.Load(), checks)
				}
				// A capture already happened. Reconcile a later complete response
				// without submitting a second capture.
				repaired.Store(true)
				result, err = p.Query(t.Context(), "ORDER123", request("USD").OrderID)
				if err != nil || result.Status != Paid || result.TransactionID != "CAP123" || result.Amount != 1234 || captures.Load() != 1 {
					t.Fatal("reconciliation failed or captured twice", result, err, captures.Load())
				}
			})
		}
	}
}
