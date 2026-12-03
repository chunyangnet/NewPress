package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
)

// Measures response serialization plus a real in-memory session store. The
// entry-only mode reproduces the previous response path after authorization.
// Neither mode includes middleware, media reads, persistence or network I/O.
func BenchmarkMediaMutationResponse(b *testing.B) {
	hash, err := auth.HashPassword("Response benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	manager, err := auth.New(auth.Config{Username: "bench", PasswordHash: hash})
	if err != nil {
		b.Fatal(err)
	}
	token, actor, err := manager.AuthenticateContext(b.Context(), "media-bench", "bench", "Response benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	s := &Server{auth: manager}
	item := media.Item{ID: 1, Version: 2, Kind: media.KindImage, Filename: "bench.png", MIMEType: "image/png", Title: "Benchmark", Width: 96, Height: 48, SizeBytes: 8192, PublicURL: "/media/1/bench.png"}
	r := httptest.NewRequest(http.MethodPatch, "https://example.test/api/v1/admin/media/1", nil)
	r.Header.Set("X-CSRF-Token", actor.CSRFToken)
	r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: token, ok: true}))
	r = r.WithContext(s.mediaMutationContext(r, actor.CSRFToken))
	for _, mode := range []string{"entry-only", "guarded"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				if mode == "entry-only" {
					w.Header().Set("ETag", mediaAPIETag(item))
					w.Header().Set("Cache-Control", "private, no-store")
					writeJSON(w, http.StatusOK, mediaAPIItem(item))
				} else {
					s.writeMediaAPISuccess(w, r, item)
				}
				if w.Code != 200 || w.Body.Len() == 0 {
					b.Fatal("response failed", w.Code)
				}
			}
		})
	}
}
