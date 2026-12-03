package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

var errLinkPageReadDisabled = errors.New("link page reads disabled")

func (s *Server) linkPageReadAccess(r *http.Request, versions map[string]int64, administration bool) func() error {
	previous, signedIn := s.currentAdmin(r)
	previous.Capabilities = slices.Clone(previous.Capabilities)
	return func() error {
		if err := linkpage.CheckReadVersions(r.Context(), s.linkPages, versions); err != nil {
			return err
		}
		// A version lookup may wait for a lock or connection; resolve the
		// original session afterwards, before releasing the prepared output.
		if signedIn {
			current, err := s.originalSessionPrincipal(r.Context(), r)
			if err != nil {
				return err
			}
			if current.Username == "" {
				return auth.ErrSessionNotFound
			}
			if !slices.Equal(previous.Capabilities, current.Capabilities) || previous.CSRFToken != current.CSRFToken {
				return auth.ErrSessionForbidden
			}
			if administration && (!current.Can(auth.CapabilityAdminAccess) || !current.Can(auth.CapabilitySettingsManage)) {
				return auth.ErrSessionForbidden
			}
		} else if administration {
			if err := s.adminReadAccess(r, auth.CapabilitySettingsManage); err != nil {
				return err
			}
		}
		if !s.moduleEnabled("links") {
			return errLinkPageReadDisabled
		}
		return r.Context().Err()
	}
}

func (s *Server) linkPageReadError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Del("Location")
	w.Header().Del("Content-Length")
	status, message := http.StatusServiceUnavailable, "链接页面暂时不可用，请稍后重试"
	switch {
	case errors.Is(err, auth.ErrSessionNotFound):
		status, message = http.StatusUnauthorized, "登录已失效，请重新登录后继续"
	case errors.Is(err, auth.ErrSessionForbidden), errors.Is(err, linkpage.ErrForbidden):
		status, message = http.StatusForbidden, "当前权限已变化，请刷新后重试"
	case errors.Is(err, errLinkPageReadDisabled), errors.Is(err, linkpage.ErrNotFound):
		status, message = http.StatusNotFound, "链接页面或图标当前不可用"
	case errors.Is(err, linkpage.ErrConflict), errors.Is(err, linkpage.ErrChanged):
		status, message = http.StatusConflict, "链接内容已更新，请刷新后重试"
	case errors.Is(err, linkpage.ErrInvalid):
		status, message = http.StatusBadRequest, "请检查链接页面的查询条件"
	case errors.Is(err, auth.ErrSessionUnavailable):
		w.Header().Set("Retry-After", "5")
	}
	s.renderError(w, status, message)
}

func (s *Server) renderLinkPageRead(w http.ResponseWriter, r *http.Request, page string, data pageView, access func() error) {
	s.renderChecked(w, http.StatusOK, page, data, r, func() bool {
		w.Header().Set("Cache-Control", "no-store")
		if err := access(); err != nil {
			s.linkPageReadError(w, r, err)
			return false
		}
		return true
	}, access)
}

func (s *Server) writeLinkIcon(w http.ResponseWriter, r *http.Request, data []byte, target string, access func() error) {
	if err := access(); err != nil {
		s.linkPageReadError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if target != "" {
		// Resolve delivery first, then authorize before publishing Location.
		// An empty redirect body avoids echoing the delivery URL in HTML.
		w.Header().Set("Location", target)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusTemporaryRedirect)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	output := privateResponse(w, r, access)
	output.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		if _, err := output.Write(data); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
