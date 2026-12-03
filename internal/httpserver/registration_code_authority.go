package httpserver

import (
	"context"
	"net/http"

	"newpress.local/newpress/internal/auth"
)

// The store supplies its locked/transaction context. Revalidate only the
// request's original selected session; later cookies cannot replace it.
func (s *Server) registrationCodeWriteAccess(ctx context.Context, r *http.Request) error {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return err
	}
	if p.UserID <= 0 {
		return auth.ErrSessionNotFound
	}
	if !p.Can(auth.CapabilityAdminAccess) || !p.Can(auth.CapabilitySettingsManage) || !s.auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
		return auth.ErrSessionForbidden
	}
	return ctx.Err()
}

func (s *Server) registrationCodeWriteContext(r *http.Request) context.Context {
	return auth.WithWriteAuthorization(r.Context(), func(bound context.Context) error {
		return s.registrationCodeWriteAccess(bound, r)
	})
}

func (s *Server) writeRegistrationCodeJSON(w http.ResponseWriter, r *http.Request, value any) {
	writePrivateJSON(w, r, http.StatusOK, value, nil, func() error {
		return s.adminReadAccess(r, auth.CapabilitySettingsManage)
	}, func(err error) {
		s.registrationCodeError(w, r, err)
	})
}
