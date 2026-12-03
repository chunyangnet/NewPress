package linkpage

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type metadataRoundTripper func(*http.Request) (*http.Response, error)

func (f metadataRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type metadataCancelBody struct {
	io.Reader
	cancel context.CancelFunc
	closed bool
}

func TestLinkMetadataTransportCancellation(t *testing.T) {
	for _, boundary := range []string{"headers", "body"} {
		t.Run(boundary, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if boundary == "body" {
					w.Header().Set("Content-Type", "text/html")
					w.Header().Set("Content-Length", "10000")
					_, _ = io.WriteString(w, "<html>")
					w.(http.Flusher).Flush()
				}
				close(started)
				<-r.Context().Done()
				close(stopped)
			}))
			defer remote.Close()
			address, _ := url.Parse(remote.URL)
			transport := remote.Client().Transport.(*http.Transport).Clone()
			transport.TLSClientConfig.ServerName = address.Hostname()
			transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, address.Host)
			}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				m, err := extractMetadata(ctx, client, "https://example.com/", nil)
				if m != (Metadata{}) {
					err = errors.New("cancelled request returned partial metadata")
				}
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatal("extractor stopped before transport", err)
			case <-time.After(3 * time.Second):
				t.Fatal("transport did not start")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal("transport cancellation lost", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("extractor did not stop")
			}
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("remote request stayed open")
			}
		})
	}
}

func (b *metadataCancelBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if b.cancel != nil {
		cancel := b.cancel
		b.cancel = nil
		cancel()
	}
	return n, err
}
func (b *metadataCancelBody) Close() error { b.closed = true; return nil }

func TestLinkMetadataFetchCancellation(t *testing.T) {
	for _, boundary := range []string{"before-request", "headers", "body", "deadline"} {
		t.Run(boundary, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if boundary == "deadline" {
				cancel()
				var stop context.CancelFunc
				ctx, stop = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
				defer stop()
			} else if boundary == "before-request" {
				cancel()
			}
			body := &metadataCancelBody{Reader: strings.NewReader("<html><title>Example</title></html>")}
			if boundary == "body" {
				body.cancel = cancel
			}
			calls := 0
			client := &http.Client{Transport: metadataRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls++
				if boundary == "headers" {
					cancel()
					return nil, ctx.Err()
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Request: r}, nil
			})}
			data, _, _, err := fetch(ctx, client, "https://example.com/", 1024)
			if !errors.Is(err, ctx.Err()) || len(data) != 0 {
				t.Fatal("cancellation lost", err, ctx.Err(), len(data))
			}
			if (boundary == "before-request" || boundary == "deadline") && calls != 0 {
				t.Error("cancelled fetch reached transport", calls)
			}
			if boundary == "body" && !body.closed {
				t.Error("cancelled response body not closed")
			}
		})
	}
}
