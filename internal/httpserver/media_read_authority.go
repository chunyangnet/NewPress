package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
)

// The projection includes reference visibility, write controls and form CSRF.
// Keeping media.read after a role change does not authorize the old projection.
func (s *Server) mediaReadAccess(r *http.Request, previous auth.Principal) func() error {
	previous.RoleSlugs = slices.Clone(previous.RoleSlugs)
	previous.Capabilities = slices.Clone(previous.Capabilities)
	return func() error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		capability := auth.CapabilityMediaRead
		if r.Method == http.MethodPost {
			if err := media.CheckWriteAccess(r.Context()); err != nil {
				return err
			}
			capability = auth.CapabilityMediaWrite
		}
		if !s.auth.Configured() {
			return s.adminReadAccess(r, capability)
		}
		current, err := s.originalSessionPrincipal(r.Context(), r)
		if err != nil {
			return err
		}
		if current.Username == "" {
			return auth.ErrSessionNotFound
		}
		if !current.Can(auth.CapabilityAdminAccess) || !current.Can(capability) ||
			!slices.Equal(previous.RoleSlugs, current.RoleSlugs) ||
			!slices.Equal(previous.Capabilities, current.Capabilities) || previous.CSRFToken != current.CSRFToken {
			return auth.ErrSessionForbidden
		}
		return r.Context().Err()
	}
}

func (s *Server) mediaReadAccessError(w http.ResponseWriter, r *http.Request, access func() error, err error) bool {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	// Ordinary storage failures can also arrive after revocation. A report's
	// own deadline remains a recoverable error while the request is still live.
	if accessErr := access(); accessErr != nil {
		err = accessErr
	}
	if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
		panic(http.ErrAbortHandler)
	}
	if !errors.Is(err, auth.ErrSessionNotFound) && !errors.Is(err, auth.ErrSessionForbidden) && !errors.Is(err, auth.ErrSessionUnavailable) {
		return false
	}
	w.Header().Del("ETag")
	w.Header().Del("Content-Length")
	w.Header().Del("Location")
	w.Header().Set("Cache-Control", "no-store")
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
	s.renderError(w, status, message)
	return true
}

func (s *Server) writeMediaReadJSON(w http.ResponseWriter, r *http.Request, value any, headers func(), access func() error) {
	writePrivateJSON(w, r, http.StatusOK, value, headers, access, func(err error) {
		w.Header().Del("ETag")
		if !s.mediaReadAccessError(w, r, access, err) {
			s.writeAPIError(w, r, http.StatusInternalServerError, "media.response_failed", "媒体结果暂时无法返回，请稍后重试", nil)
		}
	})
}
