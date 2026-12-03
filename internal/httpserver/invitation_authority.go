package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/auth"
)

var errInvitationRegistrationClosed = errors.New("invitation registration is closed")

// Revalidate the session selected on entry, including its current role and CSRF
// value. The supplied context may carry the store's locked read or transaction.
func (s *Server) invitationAccess(ctx context.Context, r *http.Request, write bool) error {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return err
	}
	if p.UserID <= 0 {
		return auth.ErrSessionNotFound
	}
	if !p.Can(auth.CapabilityUsersManage) || write && !s.auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
		return auth.ErrSessionForbidden
	}
	return ctx.Err()
}

func (s *Server) invitationWriteContext(r *http.Request, issue bool) context.Context {
	return auth.WithWriteAuthorization(r.Context(), func(bound context.Context) error {
		if err := s.invitationAccess(bound, r, true); err != nil {
			return err
		}
		if issue {
			// A settings save may be waiting for the user store/SQL pool held
			// by this callback. Do not wait for that save while authorizing.
			mode, _, available := s.siteSettings.TryRegistrationPolicy()
			if !available {
				return errRegistrationSettingsBusy
			}
			if mode == "closed" {
				return errInvitationRegistrationClosed
			}
		}
		return bound.Err()
	})
}

func (s *Server) invitationError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return
	}
	if errors.Is(err, errInvitationRegistrationClosed) {
		s.writeAPIError(w, r, http.StatusConflict, "auth.registration_closed", "请先在站点设置中启用邀请注册或开放注册", nil)
		return
	}
	s.registrationCommitError(w, r, err)
}
