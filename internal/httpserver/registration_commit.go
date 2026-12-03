package httpserver

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/site"
)

var errRegistrationConditionsChanged = errors.New("registration conditions changed before commit")
var errRegistrationSettingsBusy = errors.New("registration settings update in progress")

// The store invokes this check after its own waits, immediately before its
// write/commit. Do not wait for settings locks while holding a user lock or SQL
// connection: a settings writer can need those resources to finish saving.
// This is a final validity check, not a lease spanning independent stores.
func (s *Server) registrationWriteContext(ctx context.Context, mode string, policy site.RegistrationPolicy, newAccount bool, pending oauthPending, expires time.Time) context.Context {
	return auth.WithWriteAuthorization(ctx, func(bound context.Context) error {
		currentMode, current, available := s.siteSettings.TryRegistrationPolicy()
		if !available {
			return errRegistrationSettingsBusy
		}
		if currentMode == "invite" && current.Referrals().Enabled {
			current.Fields.InvitationCode = "required"
		}
		if newAccount && currentMode != mode || !reflect.DeepEqual(policy, current) {
			return errRegistrationConditionsChanged
		}
		if pending.Provider != "" {
			config, available := s.accessSettings.TryRuntime()
			if !available {
				return errRegistrationSettingsBusy
			}
			valid := false
			for _, provider := range config.Providers {
				if provider.ID == pending.Provider && provider.Enabled && provider.ClientID != "" && provider.Secret != "" &&
					secretEqual(pending.Fingerprint, secretDigest(provider.ClientID+":"+provider.Secret)) {
					valid = true
					break
				}
			}
			if !valid || !time.Now().Before(pending.Expires) {
				return errRegistrationConditionsChanged
			}
		}
		if !expires.IsZero() && !time.Now().Before(expires) {
			return errRegistrationConditionsChanged
		}
		return bound.Err()
	})
}

func (s *Server) registrationCommitError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errRegistrationSettingsBusy) {
		s.writeAPIError(w, r, http.StatusConflict, "auth.registration_updating", "注册设置正在更新，请稍后重试", nil)
		return
	}
	if errors.Is(err, errRegistrationConditionsChanged) {
		s.writeAPIError(w, r, http.StatusConflict, "auth.registration_updated", "注册条件或验证凭据已变化，请刷新后重试", nil)
		return
	}
	s.accessError(w, r, err)
}

func earlierRegistrationExpiry(current, next time.Time) time.Time {
	if current.IsZero() || next.Before(current) {
		return next
	}
	return current
}
