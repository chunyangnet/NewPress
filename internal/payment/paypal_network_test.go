package payment

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPayPalOperationTokenReuse(t *testing.T) {
	for _, entry := range []string{"query", "webhook"} {
		for _, expiry := range []string{"valid", "missing", "short", "huge", "negative"} {
			t.Run(entry+"/"+expiry, func(t *testing.T) {
				tokens, reads, captures, checks := 0, 0, 0, 0
				client := mockClient(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v1/oauth2/token" && r.Header.Get("Authorization") != "Bearer token" {
						t.Error("missing operation token", r.URL.Path)
					}
					switch r.URL.Path {
					case "/v1/oauth2/token":
						tokens++
						body := map[string]any{"access_token": "token", "token_type": "Bearer"}
						switch expiry {
						case "valid":
							body["expires_in"] = 3600
						case "short":
							body["expires_in"] = 1
						case "huge":
							body["expires_in"] = int64(9223372036854775807)
						case "negative":
							body["expires_in"] = -1
						}
						jsonReply(w, body)
					case "/v1/notifications/verify-webhook-signature":
						jsonReply(w, map[string]string{"verification_status": "SUCCESS"})
					case "/v2/checkout/orders/ORDER123":
						reads++
						state := "APPROVED"
						if reads%2 == 0 {
							state = "COMPLETED"
						}
						jsonReply(w, paypalOrderData(state))
					case "/v2/checkout/orders/ORDER123/capture":
						captures++
						if checks != captures || r.Header.Get("PayPal-Request-Id") != "cap_ORDER123" {
							t.Error("capture lost authority check or stable idempotency key", checks, captures)
						}
						jsonReply(w, map[string]string{"status": "COMPLETED"})
					default:
						t.Error("unexpected request", r.URL.Path)
						w.WriteHeader(500)
					}
				})
				p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, client)
				if err != nil {
					t.Fatal(err)
				}
				ctx := WithCaptureCheck(t.Context(), func(context.Context, Notification) error { checks++; return nil })
				for i := 1; i <= 2; i++ {
					var n Notification
					if entry == "query" {
						n, err = p.Query(ctx, "ORDER123", request("USD").OrderID)
					} else {
						n, err = p.Verify(ctx, paypalNetworkHeaders(), jsonBytes(map[string]any{"id": "event", "event_type": "CHECKOUT.ORDER.APPROVED", "resource": paypalOrderData("APPROVED")}))
					}
					if err != nil || n.Status != Paid || captures != i {
						t.Fatalf("operation failed: %v %v captures=%d", n, err, captures)
					}
					want := i
					if expiry != "valid" {
						want = i * 3
						if entry == "webhook" {
							want = i * 4
						}
					}
					if tokens != want {
						t.Errorf("OAuth requests=%d want=%d; reuse must be bounded to one operation and supported by expiry", tokens, want)
					}
				}
			})
		}
	}
}

func paypalNetworkHeaders() http.Header {
	return http.Header{"Paypal-Auth-Algo": {"SHA256withRSA"}, "Paypal-Cert-Url": {"https://api-m.sandbox.paypal.com/cert"}, "Paypal-Transmission-Id": {"transmission"}, "Paypal-Transmission-Sig": {"signature"}, "Paypal-Transmission-Time": {"2026-12-01T00:00:00Z"}}
}

func TestPayPalCachedTokenCannotBypassCaptureCheck(t *testing.T) {
	for _, stop := range []string{"deny", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied := errors.New("resource no longer available")
			tokens, captures, checks := 0, 0, 0
			p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, mockClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/oauth2/token":
					tokens++
					jsonReply(w, map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 3600})
				case "/v2/checkout/orders/ORDER123":
					jsonReply(w, paypalOrderData("APPROVED"))
				default:
					captures++
					w.WriteHeader(500)
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			ctx = WithCaptureCheck(ctx, func(context.Context, Notification) error {
				checks++
				if stop == "cancel" {
					cancel()
					return nil
				}
				return denied
			})
			_, err = p.Query(ctx, "ORDER123", request("USD").OrderID)
			want := denied
			if stop == "cancel" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || checks != 1 || captures != 0 || tokens != 1 {
				t.Fatalf("capture boundary: err=%v checks=%d captures=%d tokens=%d", err, checks, captures, tokens)
			}
		})
	}
}

func TestPayPalConcurrentOperationsKeepTokensSeparate(t *testing.T) {
	var tokens atomic.Int64
	var seen sync.Map
	completed := string(jsonBytes(paypalOrderData("COMPLETED")))
	p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		body := completed
		if r.URL.Path == "/v1/oauth2/token" {
			body = string(jsonBytes(map[string]any{"access_token": r.Context().Value(paypalTestOperationKey{}), "token_type": "Bearer", "expires_in": 3600}))
			tokens.Add(1)
		} else {
			want := "Bearer " + r.Context().Value(paypalTestOperationKey{}).(string)
			if r.Header.Get("Authorization") != want {
				t.Error("operation used another request's token")
			}
			seen.Store(want, true)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			ctx := context.WithValue(t.Context(), paypalTestOperationKey{}, strings.Repeat("x", i+1))
			n, e := p.(Inspector).Inspect(ctx, "ORDER123", request("USD").OrderID)
			if e != nil || n.Status != Paid {
				t.Errorf("concurrent inspection: %v %v", n, e)
			}
		})
	}
	wg.Wait()
	count := 0
	seen.Range(func(_, _ any) bool { count++; return true })
	if tokens.Load() != 20 || count != 20 {
		t.Fatalf("operation tokens escaped scope: requests=%d unique=%d", tokens.Load(), count)
	}
}

type paypalTestOperationKey struct{}

func TestPayPalOperationRefreshesExpiredToken(t *testing.T) {
	for _, refreshFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "refresh", true: "refresh_failure"}[refreshFails], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tokens, reads, captures := 0, 0, 0
				p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					var body any
					switch r.URL.Path {
					case "/v1/oauth2/token":
						tokens++
						if tokens == 2 && refreshFails {
							return nil, errors.New("refresh failed")
						}
						body = map[string]any{"access_token": strings.Repeat("t", tokens), "token_type": "Bearer", "expires_in": 6}
					case "/v2/checkout/orders/ORDER123":
						reads++
						state := "COMPLETED"
						if reads == 1 {
							time.Sleep(2 * time.Second) // Virtual time, beyond the token safety margin.
							state = "APPROVED"
						}
						body = paypalOrderData(state)
					case "/v2/checkout/orders/ORDER123/capture":
						captures++
						if r.Header.Get("Authorization") != "Bearer tt" {
							t.Error("capture used expired token")
						}
						body = map[string]string{"status": "COMPLETED"}
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(jsonBytes(body)))), Request: r}, nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				n, err := p.Query(t.Context(), "ORDER123", request("USD").OrderID)
				if refreshFails {
					if !errors.Is(err, ErrResponse) || captures != 0 || tokens != 2 {
						t.Fatalf("refresh failure initiated payment or retried: %v %d %d", err, captures, tokens)
					}
				} else if err != nil || n.Status != Paid || captures != 1 || tokens != 2 {
					t.Fatalf("expiry not respected: %v %v captures=%d tokens=%d", n, err, captures, tokens)
				}
			})
		})
	}
}

func TestPayPalCaptureNetworkFailureDoesNotReplay(t *testing.T) {
	for _, failure := range []string{"unauthorized", "lost_response"} {
		t.Run(failure, func(t *testing.T) {
			tokens, captures, reads := 0, 0, 0
			p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				status := 200
				var body any
				switch r.URL.Path {
				case "/v1/oauth2/token":
					tokens++
					body = map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 3600}
				case "/v2/checkout/orders/ORDER123":
					reads++
					body = paypalOrderData("APPROVED")
				case "/v2/checkout/orders/ORDER123/capture":
					captures++
					if failure == "lost_response" {
						return nil, errors.New("capture outcome unknown")
					}
					status = 401
					body = map[string]string{"error": "invalid_token"}
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(jsonBytes(body)))), Request: r}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Query(t.Context(), "ORDER123", request("USD").OrderID)
			if !errors.Is(err, ErrResponse) || captures != 1 || reads != 1 || tokens != 1 {
				t.Fatalf("capture failure retried or reported success: %v captures=%d reads=%d tokens=%d", err, captures, reads, tokens)
			}
		})
	}
}
