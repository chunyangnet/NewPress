package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/feedback"
)

var errFeedbackReadDisabled = errors.New("feedback reads disabled")

func (s *Server) feedbackReadAccess(r *http.Request, versions map[string]int64, administration bool) func() error {
	previous, signedIn := s.currentAdmin(r)
	previous.RoleSlugs = slices.Clone(previous.RoleSlugs)
	previous.Capabilities = slices.Clone(previous.Capabilities)
	return func() error {
		// Checking versions may itself wait for a lock or connection. Resolve
		// the original session after that wait, including role-based grants.
		if err := feedback.CheckReadVersions(r.Context(), s.feedback, versions); err != nil {
			return err
		}
		if signedIn {
			current, err := s.originalSessionPrincipal(r.Context(), r)
			if err != nil {
				return err
			}
			if current.Username == "" {
				return auth.ErrSessionNotFound
			}
			if !slices.Equal(previous.RoleSlugs, current.RoleSlugs) || !slices.Equal(previous.Capabilities, current.Capabilities) || previous.CSRFToken != current.CSRFToken {
				return auth.ErrSessionForbidden
			}
			if administration && (!current.Can(auth.CapabilityAdminAccess) || !current.Can(auth.CapabilitySettingsManage)) {
				return auth.ErrSessionForbidden
			}
		} else if administration {
			// Preserve the existing loopback setup page when auth is not configured.
			if err := s.adminReadAccess(r, auth.CapabilitySettingsManage); err != nil {
				return err
			}
		}
		// Administrators must still be able to configure a disabled module.
		if !administration && !s.moduleEnabled("feedback") {
			return errFeedbackReadDisabled
		}
		return r.Context().Err()
	}
}

func (s *Server) feedbackProjection(r *http.Request) (feedbackPageView, func() error, error) {
	versions := make(map[string]int64)
	access := s.feedbackReadAccess(r, versions, false)
	v, err := s.feedbackProjectionSnapshot(r, versions)
	return v, access, err
}

func (s *Server) feedbackReadError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Del("Content-Length")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if errors.Is(err, errFeedbackReadDisabled) {
			s.writeAPIError(w, r, http.StatusNotFound, "module.disabled", "反馈功能已暂停", nil)
		} else if !s.privateReadAuthError(w, r, err) {
			s.feedbackError(w, r, err)
		}
		return
	}
	status, message := http.StatusServiceUnavailable, "板块暂时不可用，请稍后重试"
	switch {
	case errors.Is(err, auth.ErrSessionNotFound):
		status, message = http.StatusUnauthorized, "登录已失效，请重新登录后继续"
	case errors.Is(err, auth.ErrSessionForbidden), errors.Is(err, feedback.ErrForbidden):
		status, message = http.StatusForbidden, "当前权限已变化，请刷新后重试"
	case errors.Is(err, errFeedbackReadDisabled), errors.Is(err, feedback.ErrNotFound):
		status, message = http.StatusNotFound, "板块或反馈当前不可用"
	case errors.Is(err, feedback.ErrConflict):
		status, message = http.StatusConflict, "反馈内容或权限已更新，请刷新后重试"
	case errors.Is(err, feedback.ErrInvalid):
		status, message = http.StatusBadRequest, "请检查反馈查询条件"
	case errors.Is(err, auth.ErrSessionUnavailable):
		w.Header().Set("Retry-After", "5")
	}
	s.renderError(w, status, message)
}

func (s *Server) renderFeedbackRead(w http.ResponseWriter, r *http.Request, page string, data pageView, access func() error) {
	s.renderChecked(w, http.StatusOK, page, data, r, func() bool {
		if err := access(); err != nil {
			s.feedbackReadError(w, r, err)
			return false
		}
		w.Header().Set("Cache-Control", "no-store")
		return true
	}, access)
}
