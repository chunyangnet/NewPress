package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

var errLinkPageWriteDisabled = errors.New("link page writes disabled")

func (s *Server) linkPageWriteActor(ctx context.Context, r *http.Request) (linkpage.Actor, error) {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return linkpage.Actor{}, err
	}
	if p.UserID <= 0 {
		return linkpage.Actor{}, auth.ErrSessionNotFound
	}
	tokens := r.Header.Values("X-CSRF-Token")
	if !p.Can(auth.CapabilityAdminAccess) || !p.Can(auth.CapabilitySettingsManage) || len(tokens) != 1 || !s.auth.CheckCSRF(p, tokens[0]) {
		return linkpage.Actor{}, auth.ErrSessionForbidden
	}
	if !s.moduleEnabled("links") {
		return linkpage.Actor{}, errLinkPageWriteDisabled
	}
	return linkpage.Actor{ID: p.UserID, Admin: true}, ctx.Err()
}

func (s *Server) linkPageWriteError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return
	}
	status, code, message := http.StatusServiceUnavailable, "links.unavailable", "暂时无法保存，请保留当前输入后重试。"
	switch {
	case errors.Is(err, errLinkPageWriteDisabled):
		status, code, message = http.StatusNotFound, "module.disabled", "链接功能已暂停"
	case errors.Is(err, linkpage.ErrInvalid):
		status, code, message = http.StatusUnprocessableEntity, "links.invalid", linkpage.ErrInvalid.Error()
	case errors.Is(err, linkpage.ErrCapacity):
		status, code, message = http.StatusUnprocessableEntity, "links.capacity", linkpage.ErrCapacity.Error()
	case errors.Is(err, linkpage.ErrConflict):
		status, code, message = http.StatusConflict, "links.conflict", linkpage.ErrConflict.Error()
	case errors.Is(err, linkpage.ErrChanged):
		status, code, message = http.StatusConflict, "links.changed", linkpage.ErrChanged.Error()
	case errors.Is(err, linkpage.ErrNotFound):
		status, code, message = http.StatusNotFound, "links.not_found", linkpage.ErrNotFound.Error()
	case errors.Is(err, linkpage.ErrForbidden):
		status, code, message = http.StatusForbidden, "links.forbidden", linkpage.ErrForbidden.Error()
	default:
		slog.Error("link page write failed", "error", err)
	}
	s.writeAPIError(w, r, status, code, message, nil)
}
