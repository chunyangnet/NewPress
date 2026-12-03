package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHealthcheckRequiresDirectHealthyEndpoint(t *testing.T) {
	var redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health/ready":
			http.Redirect(w, r, "/welcome", http.StatusFound)
		case "/health/live":
			w.WriteHeader(http.StatusOK)
		default:
			redirected.Add(1)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	t.Setenv("NEWPRESS_HEALTHCHECK_URL", server.URL)
	if err := healthcheckCommand(nil); err != nil {
		t.Fatal(err)
	}
	if err := healthcheckCommand([]string{"--ready"}); err == nil || redirected.Load() != 0 {
		t.Fatalf("redirected readiness probe: err=%v, followed=%d", err, redirected.Load())
	}
}
