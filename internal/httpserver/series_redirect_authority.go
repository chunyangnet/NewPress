package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

// bindSeriesRedirectWrite rechecks the original session after request parsing,
// storage lock waits and transaction work. The initial principal is retained
// so a fallback cookie cannot silently replace the session that authorized the
// request.
func (s *Server) bindSeriesRedirectWrite(r *http.Request, initial auth.Principal, capability, csrf string) *http.Request {
	original := r
	return r.WithContext(content.WithSeriesRedirectWriteCheck(r.Context(), func(ctx context.Context) error {
		p, err := s.originalSessionPrincipal(ctx, original)
		if err != nil {
			return err
		}
		if p.Username == "" {
			return auth.ErrSessionNotFound
		}
		if initial.UserID != p.UserID || initial.Username != p.Username ||
			!s.auth.Configured() || !p.Can(auth.CapabilityAdminAccess) || !p.Can(capability) ||
			!s.sameOriginRequest(original) || !s.auth.CheckCSRF(p, csrf) {
			return auth.ErrSessionForbidden
		}
		if strings.HasPrefix(original.URL.Path, "/api/") {
			tokens := original.Header.Values("X-CSRF-Token")
			if len(tokens) != 1 || tokens[0] != csrf {
				return auth.ErrSessionForbidden
			}
		}
		return ctx.Err()
	}))
}

func (s *Server) seriesRedirectWriteAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if accessErr := content.CheckSeriesRedirectWrite(r.Context()); accessErr != nil {
		err = accessErr
	}
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if !errors.Is(err, auth.ErrSessionNotFound) && !errors.Is(err, auth.ErrSessionForbidden) && !errors.Is(err, auth.ErrSessionUnavailable) {
		return false
	}
	w.Header().Del("Location")
	w.Header().Del("Content-Length")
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
