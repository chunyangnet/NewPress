package payment

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

func BenchmarkPayPalOperationNetworkWork(b *testing.B) {
	for _, mode := range []string{"inspect", "capture", "webhook_capture"} {
		for _, expiry := range []string{"valid", "missing"} {
			b.Run(mode+"/"+expiry, func(b *testing.B) {
				approved, completed := jsonBytes(paypalOrderData("APPROVED")), jsonBytes(paypalOrderData("COMPLETED"))
				event := jsonBytes(map[string]any{"id": "event", "event_type": "CHECKOUT.ORDER.APPROVED", "resource": paypalOrderData("APPROVED")})
				tokenData := map[string]any{"access_token": "token", "token_type": "Bearer"}
				if expiry == "valid" {
					tokenData["expires_in"] = 3600
				}
				token, verified := jsonBytes(tokenData), jsonBytes(map[string]string{"verification_status": "SUCCESS"})
				tokens, requests, reads, captures := 0, 0, 0, 0
				p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					requests++
					body := completed
					switch r.URL.Path {
					case "/v1/oauth2/token":
						tokens++
						body = token
					case "/v1/notifications/verify-webhook-signature":
						body = verified
					case "/v2/checkout/orders/ORDER123":
						reads++
						if mode != "inspect" && reads%2 == 1 {
							body = approved
						}
					case "/v2/checkout/orders/ORDER123/capture":
						captures++
					default:
						b.Fatal("unexpected request", r.URL.Path)
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
				})})
				if err != nil {
					b.Fatal(err)
				}
				headers, orderID := paypalNetworkHeaders(), request("USD").OrderID
				b.ReportAllocs()
				for b.Loop() {
					var n Notification
					switch mode {
					case "inspect":
						n, err = p.(Inspector).Inspect(b.Context(), "ORDER123", orderID)
					case "capture":
						n, err = p.Query(b.Context(), "ORDER123", orderID)
					case "webhook_capture":
						n, err = p.Verify(b.Context(), headers, event)
					}
					if err != nil || n.Status != Paid {
						b.Fatal(n, err)
					}
				}
				if mode != "inspect" && captures != b.N {
					b.Fatal("unexpected captures", captures)
				}
				b.ReportMetric(float64(tokens)/float64(b.N), "oauth/op")
				b.ReportMetric(float64(requests)/float64(b.N), "requests/op")
			})
		}
	}
}
