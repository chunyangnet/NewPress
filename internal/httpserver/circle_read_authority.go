package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/community"
)

func (s *Server) circleProjection(r *http.Request, management bool) (circlesPageView, func() error, error) {
	previous, signedIn := s.currentAdmin(r)
	versions := make(map[string]int64)
	v, err := s.circleProjectionMode(r, management, versions)
	access := func() error {
		// Read versions first: it may wait for a store lock or a connection.
		// Resolve the original session and module again after that wait.
		if err := community.CheckReadVersions(r.Context(), s.circles, versions); err != nil {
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
			// The workspace also includes capability-dependent navigation.
			// A changed principal needs a newly prepared view.
			if !slices.Equal(previous.Capabilities, current.Capabilities) {
				return auth.ErrSessionForbidden
			}
		}
		if !s.config.CommunityEnabled || !s.moduleEnabled("community") {
			return errCircleWriteDisabled
		}
		return r.Context().Err()
	}
	return v, access, err
}

func (s *Server) circleReadError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Del("Content-Length")
	if errors.Is(err, community.ErrConflict) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.writeAPIError(w, r, http.StatusConflict, "community.conflict", "圈子内容或权限已更新，请刷新后重试", nil)
		} else {
			s.renderError(w, http.StatusConflict, "圈子内容或权限已更新，请刷新后重试")
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.circleAttachmentError(w, r, err)
		return
	}
	status, message := http.StatusServiceUnavailable, "圈子暂时不可用，请稍后重试"
	switch {
	case errors.Is(err, auth.ErrSessionNotFound):
		status, message = http.StatusUnauthorized, "登录已失效，请重新登录后继续"
	case errors.Is(err, auth.ErrSessionForbidden), errors.Is(err, community.ErrForbidden):
		status, message = http.StatusForbidden, "当前权限已变化，请刷新后重试"
	case errors.Is(err, errCircleWriteDisabled), errors.Is(err, community.ErrNotFound):
		status, message = http.StatusNotFound, "圈子或话题当前不可用"
	case errors.Is(err, community.ErrInvalid):
		status, message = http.StatusBadRequest, "请检查圈子查询条件"
	}
	s.renderError(w, status, message)
}

func (s *Server) renderCircleRead(w http.ResponseWriter, r *http.Request, page string, data pageView, access func() error) {
	s.renderChecked(w, http.StatusOK, page, data, r, func() bool {
		if err := access(); err != nil {
			s.circleReadError(w, r, err)
			return false
		}
		w.Header().Set("Cache-Control", "no-store")
		return true
	}, access)
}
