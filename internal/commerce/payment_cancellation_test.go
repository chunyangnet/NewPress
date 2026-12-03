package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/payment"
	"newpress.local/newpress/internal/virtualcurrency"
)

func TestCommercePayPalCancellationPreservesReconciliation(t *testing.T) {
	for _, entry := range []string{"sync", "approval_webhook"} {
		for _, boundary := range []string{"oauth", "order", "capture", "final_order"} {
			t.Run(entry+"/"+boundary, func(t *testing.T) {
				f := newCommerceFixture(t)
				sealed, err := f.service.Vault.Seal(payment.Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true})
				if err != nil {
					t.Fatal(err)
				}
				cfg := f.cfg
				cfg.Channels[0].Provider, cfg.Channels[0].Currency, cfg.Channels[0].SealedConfig = "paypal", "USD", sealed
				for i := range cfg.Products {
					cfg.Products[i].Currency = "USD"
				}
				f.cfg, err = f.service.UpdateSettings(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				order := f.purchase(t, "credit", "payment-cancel-recovery")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cancelled, captures, tokens := false, 0, 0
				orderData := func() map[string]any {
					amount, _ := payment.FormatAmount(order.Amount, order.Currency)
					unit := map[string]any{"custom_id": order.ID, "payee": map[string]string{"merchant_id": "seller"}, "amount": map[string]string{"value": amount, "currency_code": order.Currency}}
					state := "APPROVED"
					if captures > 0 {
						state = "COMPLETED"
						unit["payments"] = map[string]any{"captures": []any{map[string]any{"id": "CAP_CANCEL", "status": "COMPLETED", "final_capture": true, "amount": unit["amount"]}}}
					}
					return map[string]any{"id": order.Checkout.ProviderOrderID, "intent": "CAPTURE", "status": state, "purchase_units": []any{unit}}
				}
				f.service.ProviderFactory = nil
				f.service.Client = &http.Client{Transport: resourcePaymentTransport(func(r *http.Request) (*http.Response, error) {
					var data any
					point := ""
					switch r.URL.Path {
					case "/v1/oauth2/token":
						tokens++
						point = "oauth"
						data = map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 3600}
					case "/v1/notifications/verify-webhook-signature":
						data = map[string]string{"verification_status": "SUCCESS"}
					case "/v2/checkout/orders/" + order.Checkout.ProviderOrderID:
						point = "order"
						if captures > 0 {
							point = "final_order"
						}
						data = orderData()
					case "/v2/checkout/orders/" + order.Checkout.ProviderOrderID + "/capture":
						captures++
						point = "capture"
						data = map[string]string{"status": "COMPLETED"}
					default:
						t.Errorf("unexpected provider request: %s", r.URL.Path)
					}
					body, _ := json.Marshal(data)
					if point == boundary && !cancelled {
						cancelled = true
						cancel()
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
				})}
				if entry == "sync" {
					_, err = f.service.Sync(ctx, order.UserID, order.ID)
				} else {
					body, _ := json.Marshal(map[string]any{"id": "EV_CANCEL", "event_type": "CHECKOUT.ORDER.APPROVED", "resource": orderData()})
					h := http.Header{"Paypal-Auth-Algo": {"SHA256withRSA"}, "Paypal-Cert-Url": {"https://api-m.sandbox.paypal.com/cert"}, "Paypal-Transmission-Id": {"transmission"}, "Paypal-Transmission-Sig": {"signature"}, "Paypal-Transmission-Time": {"2026-12-01T00:00:00Z"}}
					_, err = f.service.Notify(ctx, order.ID, h, body)
				}
				if !errors.Is(err, context.Canceled) || !cancelled {
					t.Errorf("cancelled provider operation lost its cause: %v", err)
				}
				wantCaptures := 0
				if boundary == "capture" || boundary == "final_order" {
					wantCaptures = 1
				}
				current, err := f.service.Order(t.Context(), order.UserID, order.ID)
				if err != nil || !reflect.DeepEqual(current, order) || balance(t, f.service, "main", order.UserID) != 0 || captures != wantCaptures {
					t.Fatalf("cancelled operation changed entitlement or started extra capture: %s %v captures=%d", current.Status, err, captures)
				}
				if tokens != 1 {
					t.Errorf("cancelled operation repeated OAuth exchange: %d", tokens)
				}
				f.service.Backend, err = NewFileBackend(filepath.Join(f.dir, "commerce.json"))
				if err != nil {
					t.Fatal(err)
				}
				f.service.Currencies, err = virtualcurrency.NewFileCatalog(filepath.Join(f.dir, "currencies"))
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 2; i++ {
					current, err = f.service.Sync(t.Context(), order.UserID, order.ID)
					if err != nil || current.Status != "completed" || current.TransactionID != "CAP_CANCEL" || balance(t, f.service, "main", order.UserID) != order.Credit || captures != 1 {
						t.Fatalf("reconciliation lost or duplicated payment: %s %v captures=%d", current.Status, err, captures)
					}
				}
			})
		}
	}
}
