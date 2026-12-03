package payment

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type paymentReadFunc func([]byte) (int, error)

func (f paymentReadFunc) Read(b []byte) (int, error) { return f(b) }

func TestPaymentRequestCancellationIdentity(t *testing.T) {
	for _, cause := range []string{"cancel", "deadline"} {
		for _, stage := range []string{"before_request", "transport", "body_error", "body_eof"} {
			t.Run(cause+"/"+stage, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				want := context.Canceled
				if cause == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
					want = context.DeadlineExceeded
				}
				defer cancel()
				stop := func() {
					if cause == "cancel" {
						cancel()
					}
					<-ctx.Done()
				}
				calls := 0
				c := &client{http: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if stage == "transport" || stage == "before_request" {
						stop()
						return nil, ctx.Err()
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Private": {"hidden"}}, Body: io.NopCloser(paymentReadFunc(func(b []byte) (int, error) {
						stop()
						if stage == "body_eof" {
							return copy(b, "{}"), io.EOF
						}
						return 0, ctx.Err()
					})), Request: r}, nil
				})}}
				if stage == "before_request" {
					stop()
				}
				body, headers, err := c.do(ctx, http.MethodGet, "https://gateway.example/query?key=merchant-secret", "", nil, nil)
				if !errors.Is(err, want) || body != nil || headers != nil {
					t.Fatalf("cancelled request returned data or lost cause: body=%q headers=%v error=%v; want %v", body, headers, err, want)
				}
				if stage == "before_request" && calls != 0 {
					t.Fatalf("already cancelled request reached transport %d times", calls)
				}
				if strings.Contains(err.Error(), "merchant-secret") {
					t.Fatal("cancellation error exposed merchant credentials")
				}
			})
		}
	}
}

func TestPaymentClientTimeoutIdentity(t *testing.T) {
	for _, stage := range []string{"transport", "body"} {
		t.Run(stage, func(t *testing.T) {
			c := &client{http: &http.Client{Timeout: 20 * time.Millisecond, Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				if stage == "transport" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Request: r, Body: io.NopCloser(paymentReadFunc(func([]byte) (int, error) {
					<-r.Context().Done()
					return 0, r.Context().Err()
				}))}, nil
			})}}
			_, _, err := c.do(t.Context(), http.MethodGet, "https://gateway.example/?key=private", "", nil, nil)
			if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "private") {
				t.Fatalf("client timeout lost safe deadline identity: %v", err)
			}
		})
	}
}

func TestPaymentNetworkErrorRedaction(t *testing.T) {
	for _, stage := range []string{"transport", "body", "status", "oversize"} {
		t.Run(stage, func(t *testing.T) {
			c := &client{http: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				if stage == "transport" {
					return nil, errors.New("merchant-secret in low-level failure")
				}
				status, body := 200, io.Reader(strings.NewReader("{}"))
				switch stage {
				case "body":
					body = paymentReadFunc(func([]byte) (int, error) { return 0, errors.New("merchant-secret") })
				case "status":
					status = 401
				case "oversize":
					body = strings.NewReader(strings.Repeat("x", maxBody+1))
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Request: r, Body: io.NopCloser(body)}, nil
			})}}
			body, _, err := c.do(t.Context(), http.MethodGet, "https://gateway.example/?key=merchant-secret", "", nil, nil)
			if !errors.Is(err, ErrResponse) || body != nil || strings.Contains(err.Error(), "merchant-secret") {
				t.Fatalf("network failure leaked data or credentials: %v", err)
			}
		})
	}
}

func TestPaymentDefaultConnectionPoolReused(t *testing.T) {
	first, err := New(Config{Provider: "stripe", APIKey: "account-one", Secret: "secret-one"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(Config{Provider: "stripe", APIKey: "account-two", Secret: "secret-two"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := first.(*stripe), second.(*stripe)
	if a.http.Transport != b.http.Transport {
		t.Fatal("recreating providers per order creates a new idle connection pool")
	}
	transport := a.http.Transport.(*http.Transport)
	if transport.Proxy != nil || transport.DialContext == nil || a.http.Jar != nil || b.http.Jar != nil {
		t.Fatal("shared transport lost explicit routing or introduced shared cookies")
	}
	if a.headers("").Get("Authorization") != "Bearer account-one" || b.headers("").Get("Authorization") != "Bearer account-two" {
		t.Fatal("sharing network connections mixed merchant credentials")
	}
	if a.http.CheckRedirect(&http.Request{}, nil) != http.ErrUseLastResponse || b.http.CheckRedirect(&http.Request{}, nil) != http.ErrUseLastResponse {
		t.Fatal("sharing network connections enabled redirects")
	}
}

func BenchmarkPaymentProviderConstruction(b *testing.B) {
	for b.Loop() {
		if _, err := New(Config{Provider: "stripe", APIKey: "account", Secret: "secret"}, nil); err != nil {
			b.Fatal(err)
		}
	}
}
