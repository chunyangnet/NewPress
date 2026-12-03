package auth

import (
	"context"
	"strconv"
	"time"

	"newpress.local/newpress/internal/audit"
)

func (s *FileUserStore) applyReferral(users map[int64]storedUser, id int64, input UserInput, now time.Time) error {
	if input.ReferralHash == "" {
		return nil
	}
	ownerID := s.referralOwners[input.ReferralHash]
	owner, exists := users[ownerID]
	if !exists {
		// Registrations prepare only the new identity. Attribution clones the
		// owner's referral data before adding that changed row to the candidate.
		owner, exists = s.users[ownerID]
	}
	if !exists || ownerID == 0 || ownerID == id {
		return codeField("invitation_code", "邀请码不存在或归属不明确，请联系邀请人")
	}
	// The index only locates an owner. Current code status, usage and expiry
	// are still checked on the locked candidate before attribution is changed.
	d, fact, err := ReferralAttribution(s.userLocked(owner), input.ReferralHash, input.ReferralPolicy, now)
	if err != nil {
		return err
	}
	owner.Referral = d
	users[ownerID] = owner
	u := users[id]
	u.Referral = fact
	users[id] = u
	return nil
}

func (s *FileUserStore) GenerateReferral(ctx context.Context, id int64, p ReferralPolicy, now time.Time) (ReferralData, error) {
	if err := ctx.Err(); err != nil {
		return ReferralData{}, err
	}
	if err := s.mu.LockContext(ctx); err != nil {
		return ReferralData{}, err
	}
	defer s.mu.Unlock()
	if err := s.checkWriteAuthorizationLocked(ctx); err != nil {
		return ReferralData{}, err
	}
	u, ok := s.users[id]
	if !ok {
		return ReferralData{}, ErrUserNotFound
	}
	d, err := GenerateReferral(s.userLocked(u), p, now)
	if err != nil {
		return d, err
	}
	codeHash := RegistrationCodeHash(d.Codes[len(d.Codes)-1].Code)
	if _, exists := s.referralOwners[codeHash]; exists {
		return ReferralData{}, ErrRegistrationCodeConflict
	}
	u.Referral = d
	// Referral IDs are bearer-code suffixes; audit the owner and safe counts.
	event := audit.Event{Action: "user.referral_generated", ObjectType: "user", ObjectID: strconv.FormatInt(id, 10), Actor: u.Username, Metadata: map[string]any{"count": len(d.Codes)}}
	if err = s.persistCandidateReplacingUser(ctx, s.users, s.roles, s.nextUserID, s.nextRoleID, now, &event, s.accessTokens, s.registrationCodes, &u); err != nil {
		return ReferralData{}, err
	}
	s.users[id], s.updatedAt = u, now
	// Codes are append-only; ordinary user updates and attribution preserve
	// their identity. Publish this derived lookup only after durable success.
	s.referralOwners[codeHash] = id
	return CloneReferral(d), nil
}
func (s *FileUserStore) SetReferralCode(ctx context.Context, id int64, code string, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.mu.LockContext(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if err := s.checkWriteAuthorizationLocked(ctx); err != nil {
		return err
	}
	u, ok := s.users[id]
	if !ok {
		return ErrUserNotFound
	}
	found := false
	for _, c := range u.Referral.Codes {
		if c.ID == code {
			found = true
			break
		}
	}
	if !found {
		return ErrUserNotFound
	}
	// Only this user's referral data changes. Detach its nested slices before
	// preparing the candidate so a rejected write cannot mutate live state.
	u.Referral = CloneReferral(u.Referral)
	now := time.Now().UTC()
	var version int64
	for i := range u.Referral.Codes {
		if u.Referral.Codes[i].ID == code {
			u.Referral.Codes[i].Enabled = enabled
			u.Referral.Codes[i].Version++
			u.Referral.Codes[i].UpdatedAt = now
			version = u.Referral.Codes[i].Version
		}
	}
	event := audit.Event{Action: "user.referral_toggled", ObjectType: "user", ObjectID: strconv.FormatInt(id, 10), Actor: u.Username, Metadata: map[string]any{"enabled": enabled, "version": version}}
	if err := s.persistCandidateReplacingUser(ctx, s.users, s.roles, s.nextUserID, s.nextRoleID, now, &event, s.accessTokens, s.registrationCodes, &u); err != nil {
		return err
	}
	s.users[id], s.updatedAt = u, now
	return nil
}

func (s *FileUserStore) CountReferralUsers(ctx context.Context, id int64) (int, error) {
	if err := s.mu.RLockContext(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	count, scanned := 0, 0
	for _, u := range s.users {
		if scanned%64 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		scanned++
		if u.Referral.InviterID == id {
			count++
		}
	}
	return count, ctx.Err()
}
func (s *FileUserStore) ReferralUsers(ctx context.Context, id int64) ([]User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []User{}
	for _, u := range s.users {
		if u.Referral.InviterID == id {
			out = append(out, s.userLocked(u))
		}
	}
	return out, nil
}
