package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/virtualcurrency"
)

// Select the original token once. A later valid cookie, even for the same user,
// cannot take over a write whose original session has been revoked.
func (s *Server) bindCurrencyWriteAuthorization(r *http.Request, previous auth.Principal, csrf string, admin bool) {
	_, token, hadSession := s.currentAdminSession(r)
	ctx := virtualcurrency.WithWriteAuthorization(r.Context(), func(ctx context.Context) error {
		if !hadSession {
			return auth.ErrSessionNotFound
		}
		current, err := s.auth.ResolveSession(ctx, token)
		if err != nil {
			return err
		}
		if current.UserID != previous.UserID || current.Username != previous.Username || !s.auth.CheckCSRF(current, csrf) {
			return auth.ErrSessionForbidden
		}
		if admin {
			if !current.Can(auth.CapabilityAdminAccess) || !current.Can(auth.CapabilitySettingsManage) {
				return auth.ErrSessionForbidden
			}
		} else if current.UserID <= 0 {
			return auth.ErrSessionForbidden
		}
		return ctx.Err()
	})
	*r = *r.WithContext(ctx)
}

func (s *Server) currencyAuthorityError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, auth.ErrSessionUnavailable) {
		s.sessionStorageError(w, r)
		return true
	}
	return false
}
