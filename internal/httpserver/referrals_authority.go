package httpserver

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"newpress.local/newpress/internal/auth"
)

var errReferralPolicyChanged = errors.New("referral generation policy changed")
var errReferralPolicyBusy = errors.New("referral policy update in progress")
var errReferralRewardChanged = errors.New("referral reward eligibility changed")

func (s *Server) referralError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return
	}
	if errors.Is(err, errReferralPolicyBusy) {
		s.writeAPIError(w, r, http.StatusConflict, "referral.settings_updating", "邀请设置正在更新，请稍后重试", nil)
		return
	}
	if errors.Is(err, errReferralPolicyChanged) || errors.Is(err, errReferralRewardChanged) {
		s.writeAPIError(w, r, http.StatusConflict, "referral.conditions_changed", "邀请条件已变化，请刷新后重试", nil)
		return
	}
	s.accessError(w, r, err)
}

func (s *Server) refreshReferralAccess(w http.ResponseWriter, r *http.Request, write bool) (*http.Request, auth.Principal, bool) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	current, ok := s.freshSessionRequest(w, r)
	if !ok {
		return nil, auth.Principal{}, false
	}
	p, ok := s.socialPrincipal(w, current, write)
	return current, p, ok
}

// Capture the selected token; later cookies cannot replace a revoked session.
// The callback uses the storage-supplied context for locked or transaction reads.
func (s *Server) bindReferralWrite(r *http.Request, previous auth.Principal, action string, policy auth.ReferralPolicy) {
	_, token, hadSession := s.currentAdminSession(r)
	csrf := r.Header.Get("X-CSRF-Token")
	ctx := auth.WithWriteAuthorization(r.Context(), func(ctx context.Context) error {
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
		if action == "generate" {
			currentPolicy, available := s.siteSettings.TryReferralPolicy()
			if !available {
				return errReferralPolicyBusy
			}
			if !reflect.DeepEqual(policy, currentPolicy) {
				return errReferralPolicyChanged
			}
		}
		return ctx.Err()
	})
	*r = *r.WithContext(ctx)
}

// Reward amounts and attribution are frozen at registration. Eligibility still
// has to be current when each credit commits, after any currency-store wait.
func (s *Server) referralRewardAuthorization(ctx context.Context, inviteeID int64, expected auth.ReferralData) error {
	if err := auth.CheckWriteAuthorization(ctx); err != nil {
		return err
	}
	invitee, err := s.auth.GetUser(ctx, inviteeID)
	if err != nil {
		return err
	}
	f := invitee.Referral
	if f.InviterID != expected.InviterID || f.CodeID != expected.CodeID || f.Currency != expected.Currency ||
		f.InviterReward != expected.InviterReward || f.InviteeReward != expected.InviteeReward ||
		f.RequireVerifiedEmail != expected.RequireVerifiedEmail || invitee.Status != auth.UserStatusActive ||
		f.RequireVerifiedEmail && invitee.EmailVerifiedAt == nil {
		return errReferralRewardChanged
	}
	owner, err := s.auth.GetUser(ctx, f.InviterID)
	if err != nil {
		return err
	}
	if owner.Status != auth.UserStatusActive {
		return errReferralRewardChanged
	}
	return ctx.Err()
}
