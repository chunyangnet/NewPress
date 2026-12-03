package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVerificationChallengeCancellation(t *testing.T) {
	for _, outcome := range []string{"cancel", "allowed"} {
		t.Run(outcome, func(t *testing.T) {
			s, h, _, _, _, _ := newPersistentAdminTestServer(t)
			settings := s.verification.Store.Snapshot()
			settings.Enabled = true
			if _, err := s.verification.Store.Save(settings); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/verification/challenge", strings.NewReader(`{"scene":"comment"}`)).WithContext(ctx)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://example.test")
			reached := false
			r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
				reached = true
				if outcome == "cancel" {
					cancel()
				}
			}}
			w, aborted := serveWriteAuthorityRequest(t, h, r)
			if !reached {
				t.Fatal("request body boundary not reached")
			}
			if outcome == "cancel" {
				if !aborted || w.Body.Len() != 0 {
					t.Error("canceled request returned challenge data", aborted, w.Code, w.Body.Len())
				}
			} else if aborted || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data:image/png;base64,") {
				t.Error("authorized challenge missing", aborted, w.Code)
			}
		})
	}
}
