package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/settingswrite"
)

func (s *Server) settingsWriteContext(r *http.Request, capability, csrf string) context.Context {
	return settingswrite.WithAccess(r.Context(), func(ctx context.Context) error {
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
		if !p.Can(auth.CapabilityAdminAccess) || !p.Can(capability) || !s.auth.CheckCSRF(p, csrf) {
			return auth.ErrSessionForbidden
		}
		return ctx.Err()
	})
}

func (s *Server) settingsWriteAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if accessErr := settingswrite.Check(r.Context()); accessErr != nil {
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

func (s *Server) redirectSettingsWrite(w http.ResponseWriter, r *http.Request, location string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", location)
	if s.settingsWriteAccessError(w, r, nil) {
		return
	}
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) writeSettingsJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	writePrivateJSON(w, r, status, value, nil, func() error { return settingswrite.Check(r.Context()) }, func(err error) {
		if !s.settingsWriteAccessError(w, r, err) {
			s.writeAPIError(w, r, 500, "settings.response_failed", "设置结果暂时无法返回，请刷新确认", nil)
		}
	})
}
