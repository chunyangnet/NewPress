package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
	"newpress.local/newpress/internal/mediausage"
)

func (s *Server) mediaMutationContext(r *http.Request, csrf string) context.Context {
	return media.WithWriteAccess(r.Context(), func(ctx context.Context) error {
		p, err := s.originalSessionPrincipal(ctx, r)
		if err != nil {
			return err
		}
		if p.Username == "" {
			return auth.ErrSessionNotFound
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && (len(r.Header.Values("X-CSRF-Token")) != 1 || r.Header.Get("X-CSRF-Token") != csrf) {
			return auth.ErrSessionForbidden
		}
		if !p.Can(auth.CapabilityAdminAccess) || !p.Can(auth.CapabilityMediaWrite) || !s.auth.CheckCSRF(p, csrf) {
			return auth.ErrSessionForbidden
		}
		return ctx.Err()
	})
}

func (s *Server) mediaMutationAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	// A failed reference scan or version conflict may also have waited. Do not
	// render management details using the earlier request identity after it.
	if accessErr := media.CheckWriteAccess(r.Context()); accessErr != nil {
		err = accessErr
	}
	// Session lookups and reference scans have their own budgets. If only that
	// child operation expired, preserve the recoverable 503 for the live caller.
	if r.Context().Err() != nil || (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) &&
		!errors.Is(err, auth.ErrSessionUnavailable) && !errors.Is(err, mediausage.ErrUnavailable) {
		panic(http.ErrAbortHandler)
	}
	if !errors.Is(err, auth.ErrSessionNotFound) && !errors.Is(err, auth.ErrSessionForbidden) && !errors.Is(err, auth.ErrSessionUnavailable) {
		return false
	}
	w.Header().Del("Location")
	w.Header().Del("Content-Length")
	w.Header().Del("ETag")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return s.privateReadAuthError(w, r, err)
	}
	status, message := http.StatusForbidden, "当前权限已变化，请刷新后重试"
	if errors.Is(err, auth.ErrSessionNotFound) {
		status, message = http.StatusUnauthorized, "登录已失效，请重新登录后继续"
	}
	if errors.Is(err, auth.ErrSessionUnavailable) {
		status, message = http.StatusServiceUnavailable, "登录状态暂时无法确认，请稍后重试"
		w.Header().Set("Retry-After", "5")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderError(w, status, message)
	return true
}
