package commerce

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/payment"
	"newpress.local/newpress/internal/virtualcurrency"
)

func TestCommercePayPalIncompleteFinalOrderCannotFulfill(t *testing.T) {
	for _, entry := range []string{"sync", "approval_webhook"} {
		for _, shape := range []string{"missing_payee", "null_amount", "changed_intent"} {
			t.Run(entry+"/"+shape, func(t *testing.T) {
				f := newCommerceFixture(t)
				config := payment.Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}
				sealed, err := f.service.Vault.Seal(config)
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
				order := f.purchase(t, "credit", "paypal-incomplete-final-order")
				var captures atomic.Int32
				var repaired atomic.Bool
				orderData := func(completed bool) map[string]any {
					amount, _ := payment.FormatAmount(order.Amount, order.Currency)
					unit := map[string]any{"custom_id": order.ID, "payee": map[string]string{"merchant_id": "seller"}, "amount": map[string]string{"value": amount, "currency_code": order.Currency}}
					state := "APPROVED"
					if completed {
						state = "COMPLETED"
						unit["payments"] = map[string]any{"captures": []any{map[string]any{"id": "CAP_SNAPSHOT", "status": "COMPLETED", "final_capture": true, "amount": unit["amount"]}}}
					}
					result := map[string]any{"id": order.Checkout.ProviderOrderID, "intent": "CAPTURE", "status": state, "purchase_units": []any{unit}}
					if completed && !repaired.Load() {
						switch shape {
						case "missing_payee":
							delete(unit, "payee")
						case "null_amount":
							unit["amount"] = nil
						case "changed_intent":
							result["intent"] = "AUTHORIZE"
						}
					}
					return result
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					var response any
					switch r.URL.Path {
					case "/v1/oauth2/token":
						response = map[string]string{"access_token": "token", "token_type": "Bearer"}
					case "/v1/notifications/verify-webhook-signature":
						response = map[string]string{"verification_status": "SUCCESS"}
					case "/v2/checkout/orders/" + order.Checkout.ProviderOrderID:
						response = orderData(captures.Load() > 0)
					case "/v2/checkout/orders/" + order.Checkout.ProviderOrderID + "/capture":
						if r.Header.Get("PayPal-Request-Id") != "cap_"+order.Checkout.ProviderOrderID {
							t.Error("missing stable capture identity")
						}
						captures.Add(1)
						response = map[string]string{"id": order.Checkout.ProviderOrderID, "status": "COMPLETED"}
					default:
						t.Error("unexpected request", r.Method, r.URL.Path)
						w.WriteHeader(500)
						return
					}
					_ = json.NewEncoder(w).Encode(response)
				}))
				t.Cleanup(server.Close)
				target, _ := url.Parse(server.URL)
				f.service.ProviderFactory = nil
				f.service.Client = &http.Client{Timeout: 3 * time.Second, Transport: resourcePaymentTransport(func(r *http.Request) (*http.Response, error) {
					copy := r.Clone(r.Context())
					u := *r.URL
					u.Scheme, u.Host = target.Scheme, target.Host
					copy.URL = &u
					return http.DefaultTransport.RoundTrip(copy)
				})}
				if entry == "sync" {
					_, err = f.service.Sync(t.Context(), order.UserID, order.ID)
				} else {
					headers := http.Header{"Paypal-Auth-Algo": {"SHA256withRSA"}, "Paypal-Cert-Url": {"https://api-m.sandbox.paypal.com/cert"}, "Paypal-Transmission-Id": {"transmission"}, "Paypal-Transmission-Sig": {"signature"}, "Paypal-Transmission-Time": {"2026-12-01T00:00:00Z"}}
					body, _ := json.Marshal(map[string]any{"id": "EV_SNAPSHOT", "event_type": "CHECKOUT.ORDER.APPROVED", "resource": orderData(false)})
					_, err = f.service.Notify(t.Context(), order.ID, headers, body)
				}
				if !errors.Is(err, payment.ErrResponse) {
					t.Error("invalid canonical response accepted by commerce", err)
				}
				current, err := f.service.Order(t.Context(), order.UserID, order.ID)
				if err != nil || !reflect.DeepEqual(current, order) || balance(t, f.service, "main", order.UserID) != 0 || captures.Load() != 1 {
					t.Error("unverified payment changed order or granted credit", current.Status, current.CreditEntry, err, captures.Load())
				}
				// Reopen the durable stores: rejection must survive restart, and
				// a later complete response must settle the captured money once.
				f.service.Backend, err = NewFileBackend(filepath.Join(f.dir, "commerce.json"))
				if err != nil {
					t.Fatal(err)
				}
				f.service.Currencies, err = virtualcurrency.NewFileCatalog(filepath.Join(f.dir, "currencies"))
				if err != nil {
					t.Fatal(err)
				}
				repaired.Store(true)
				for i := 0; i < 2; i++ {
					current, err = f.service.Sync(t.Context(), order.UserID, order.ID)
					if err != nil || current.Status != "completed" || current.TransactionID != "CAP_SNAPSHOT" || current.CreditEntry < 1 || balance(t, f.service, "main", order.UserID) != order.Credit || captures.Load() != 1 {
						t.Fatal("reconciliation failed or duplicated capture/credit", current.Status, err, captures.Load())
					}
				}
			})
		}
	}
}
