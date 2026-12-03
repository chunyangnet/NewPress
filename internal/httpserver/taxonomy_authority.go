package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

func (s *Server) taxonomyWriteAccess(ctx context.Context, r *http.Request, csrf string) error {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return err
	}
	if !s.auth.Configured() || p.Username == "" {
		return auth.ErrSessionNotFound
	}
	if !p.Can(auth.CapabilityAdminAccess) || !p.Can(auth.CapabilityTaxonomyManage) || !s.sameOriginRequest(r) || !s.auth.CheckCSRF(p, csrf) {
		return auth.ErrSessionForbidden
	}
	return ctx.Err()
}

func (s *Server) taxonomyPageAccess(r *http.Request, original auth.Principal, readOnly bool) error {
	if readOnly {
		return s.adminReadAccess(r, auth.CapabilityTaxonomyManage)
	}
	p, err := s.originalSessionPrincipal(r.Context(), r)
	if err != nil {
		return err
	}
	if !s.auth.Configured() || p.Username == "" {
		return auth.ErrSessionNotFound
	}
	// The prepared page includes capability-dependent navigation and forms.
	if !p.Can(auth.CapabilityAdminAccess) || !p.Can(auth.CapabilityTaxonomyManage) || !slices.Equal(original.Capabilities, p.Capabilities) || original.CSRFToken != p.CSRFToken {
		return auth.ErrSessionForbidden
	}
	return r.Context().Err()
}

func (s *Server) taxonomyAuthorityError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil || (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, auth.ErrSessionUnavailable) {
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, auth.ErrSessionNotFound) || errors.Is(err, auth.ErrSessionForbidden) || errors.Is(err, auth.ErrSessionUnavailable) {
		w.Header().Del("Location")
		w.Header().Del("Content-Length")
		return s.privateReadAuthError(w, r, err)
	}
	return false
}

func (s *Server) bindTaxonomyWrite(r *http.Request, csrf string) *http.Request {
	original := r
	return r.WithContext(content.WithTaxonomyWriteCheck(r.Context(), func(ctx context.Context) error {
		return s.taxonomyWriteAccess(ctx, original, csrf)
	}))
}
