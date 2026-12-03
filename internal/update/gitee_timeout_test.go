package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGiteeClientBoundsResponseHeadersWithoutShorteningDownloads(t *testing.T) {
	client := newGitee().client
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected Gitee transport %T", client.Transport)
	}
	if transport.ResponseHeaderTimeout != giteeResponseHeaderTimeout || transport.MaxResponseHeaderBytes != giteeMaxResponseHeaderBytes {
		t.Fatalf("Gitee response headers are not bounded: timeout=%s max=%d", transport.ResponseHeaderTimeout, transport.MaxResponseHeaderBytes)
	}
	if client.Timeout != giteeRequestTimeout {
		t.Fatalf("Gitee streaming request timeout changed: got %s want %s", client.Timeout, giteeRequestTimeout)
	}
}

type giteeWrappedTransport struct{ http.RoundTripper }

func TestGiteeClientPreservesWrappedDefaultTransport(t *testing.T) {
	original := http.DefaultTransport
	wrapped := &giteeWrappedTransport{original}
	http.DefaultTransport = wrapped
	t.Cleanup(func() { http.DefaultTransport = original })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := newGitee()
	if client.client.Transport != wrapped {
		t.Fatal("custom default transport was not retained")
	}
	client.base = server.URL
	response, err := client.get(t.Context(), testSource(), "/commits/main", "")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}

func TestGiteeHeaderTimeoutRejectsStalledSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	client := newGitee()
	defer client.client.CloseIdleConnections()
	transport := client.client.Transport.(*http.Transport)
	transport.ResponseHeaderTimeout = 20 * time.Millisecond
	client.client.Timeout = time.Second
	client.base = server.URL

	started := time.Now()
	_, err := client.get(context.Background(), testSource(), "/raw/updates.zip", strings.Repeat("a", 40))
	if err == nil || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("stalled response headers were not bounded: elapsed=%s err=%v", time.Since(started), err)
	}
	if strings.Contains(err.Error(), testSource().Token) || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("transport error exposed private request details: %v", err)
	}
}
