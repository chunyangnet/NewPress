package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

var errSnippetDraftAPIDisabled = errors.New("snippet draft API disabled")

func (s *Server) snippetDraftAccess(ctx context.Context, r *http.Request) (content.SnippetAccess, error) {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return content.SnippetAccess{}, err
	}
	if !s.auth.Configured() || p.Username == "" {
		return content.SnippetAccess{}, auth.ErrSessionNotFound
	}
	if !p.Can(auth.CapabilityAdminAccess) || !s.sameOriginRequest(r) || len(r.Header.Values("X-CSRF-Token")) != 1 || !s.auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
		return content.SnippetAccess{}, auth.ErrSessionForbidden
	}
	a := snippetAccess(p)
	if err := content.CheckSnippetAccess(a, true); err != nil {
		return a, err
	}
	if err := s.snippetContentAPI(); err != nil {
		if errors.Is(err, errContentAPIDisabled) {
			err = errSnippetDraftAPIDisabled
		}
		return a, err
	}
	return a, ctx.Err()
}

// Authority failures contain no source or receipt details. Domain errors use
// private JSON separately so their field details cannot outlive the session.
func (s *Server) snippetDraftAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil || (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, auth.ErrSessionUnavailable) {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return true
	}
	if errors.Is(err, errSnippetSettingsBusy) {
		s.writeAPIError(w, r, 409, "snippet_draft.settings_updating", "内容设置正在更新，请保留页面并稍后核对同一次请求", nil)
		return true
	}
	if errors.Is(err, errSnippetDraftAPIDisabled) {
		s.writeAPIError(w, r, http.StatusNotFound, "request.not_found", "资源不存在", nil)
		return true
	}
	if errors.Is(err, content.ErrSnippetPermission) {
		s.writeAPIError(w, r, http.StatusForbidden, "snippet_draft.permission_denied", "当前账号无权生成或核对这份草稿", nil)
		return true
	}
	return false
}
