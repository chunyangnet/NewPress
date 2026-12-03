package payment

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
)

// Measure local validation/allocation work with deterministic transport replies.
// OAuth and payment endpoint requests still go through client.do, but this is
// not a PayPal network latency benchmark.
func BenchmarkPayPalOrderSnapshot(b *testing.B) {
	approved := jsonBytes(paypalOrderData("APPROVED"))
	completed := jsonBytes(paypalOrderData("COMPLETED"))
	token := jsonBytes(map[string]string{"access_token": "token", "token_type": "Bearer"})
	captured := jsonBytes(map[string]string{"id": "ORDER123", "status": "COMPLETED"})
	for _, mode := range []string{"inspect", "capture"} {
		b.Run(mode, func(b *testing.B) {
			requests, reads, captures := 0, 0, 0
			client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				body := token
				switch r.URL.Path {
				case "/v1/oauth2/token":
				case "/v2/checkout/orders/ORDER123":
					reads++
					body = completed
					if mode == "capture" && reads%2 == 1 {
						body = approved
					}
				case "/v2/checkout/orders/ORDER123/capture":
					captures++
					body = captured
				default:
					b.Fatal("unexpected request", r.Method, r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
			})}
			p, err := New(Config{Provider: "paypal", AppID: "app", Secret: "secret", WebhookID: "hook", MerchantID: "seller", Sandbox: true}, client)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				var n Notification
				if mode == "capture" {
					n, err = p.Query(context.Background(), "ORDER123", request("USD").OrderID)
				} else {
					n, err = p.(Inspector).Inspect(context.Background(), "ORDER123", request("USD").OrderID)
				}
				if err != nil || n.Status != Paid || n.TransactionID != "CAP123" {
					b.Fatal(n, err)
				}
			}
			wantRequests, wantCaptures := b.N*2, 0
			if mode == "capture" {
				wantRequests, wantCaptures = b.N*6, b.N
			}
			if requests != wantRequests || captures != wantCaptures {
				b.Fatal("request/capture count changed", requests, captures, wantRequests, wantCaptures)
			}
		})
	}
}
