package database

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"newpress.local/newpress/internal/auth"
)

func (r *UserRepository) GenerateReferral(ctx context.Context, id int64, p auth.ReferralPolicy, now time.Time) (auth.ReferralData, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return auth.ReferralData{}, err
	}
	defer tx.Rollback(ctx)
	u, err := queryAuthUserByID(ctx, tx, id, true)
	if err != nil {
		return auth.ReferralData{}, err
	}
	users := []auth.User{u}
	if err = hydrateUserRoles(ctx, tx, users); err != nil {
		return auth.ReferralData{}, err
	}
	if err := checkUserWrite(ctx, r.pool, tx); err != nil {
		return auth.ReferralData{}, err
	}
	d, err := auth.GenerateReferral(users[0], p, now)
	if err != nil {
		return d, err
	}
	if err = saveReferral(ctx, tx, id, d); err != nil {
		return d, err
	}
	// Referral IDs contain the bearer-code suffix and must not enter the audit.
	if err = insertAuthAudit(ctx, tx, auth.UserMutation{Actor: u.Username}, "user.referral_generated", id, map[string]any{"count": len(d.Codes)}); err != nil {
		return auth.ReferralData{}, err
	}
	return d, commitUserWrite(ctx, r.pool, tx)
}
func saveReferral(ctx context.Context, tx pgx.Tx, id int64, d auth.ReferralData) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE np_users SET referral=$2 WHERE id=$1`, id, b)
	return err
}
func (r *UserRepository) SetReferralCode(ctx context.Context, id int64, code string, enabled bool) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	u, err := queryAuthUserByID(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if err := checkUserWrite(ctx, r.pool, tx); err != nil {
		return err
	}
	found := false
	var version int64
	for i := range u.Referral.Codes {
		if u.Referral.Codes[i].ID == code {
			u.Referral.Codes[i].Enabled = enabled
			u.Referral.Codes[i].Version++
			u.Referral.Codes[i].UpdatedAt = time.Now().UTC()
			version = u.Referral.Codes[i].Version
			found = true
		}
	}
	if !found {
		return auth.ErrUserNotFound
	}
	if err = saveReferral(ctx, tx, id, u.Referral); err != nil {
		return err
	}
	if err = insertAuthAudit(ctx, tx, auth.UserMutation{Actor: u.Username}, "user.referral_toggled", id, map[string]any{"enabled": enabled, "version": version}); err != nil {
		return err
	}
	return commitUserWrite(ctx, r.pool, tx)
}

const referralOwnerPredicate = `referral ? 'inviter_id' AND referral->>'inviter_id'=$1`

func (r *UserRepository) CountReferralUsers(ctx context.Context, id int64) (int, error) {
	var count int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM np_users WHERE `+referralOwnerPredicate, strconv.FormatInt(id, 10)).Scan(&count)
	return count, err
}

func (r *UserRepository) ReferralUsers(ctx context.Context, id int64) ([]auth.User, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+userColumns+` FROM np_users u WHERE `+referralOwnerPredicate+` ORDER BY id`, strconv.FormatInt(id, 10))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auth.User{}
	for rows.Next() {
		u, err := scanAuthUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
func consumeReferral(ctx context.Context, tx pgx.Tx, id int64, input auth.UserInput) error {
	if input.ReferralHash == "" {
		return nil
	}
	// The expression index is derived from the JSON, including legacy records
	// and direct updates. Fetch at most two IDs so ambiguous ownership fails
	// closed without hydrating every account that has an invitation code.
	rows, err := tx.Query(ctx, `SELECT id FROM np_users WHERE np_referral_code_hashes(referral) @> ARRAY[$1]::text[] LIMIT 2`, input.ReferralHash)
	if err != nil {
		return err
	}
	var ownerID int64
	matches := 0
	for rows.Next() {
		if err := rows.Scan(&ownerID); err != nil {
			rows.Close()
			return err
		}
		matches++
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if matches != 1 || ownerID == id {
		return &auth.UserValidationError{Fields: map[string]string{"invitation_code": "邀请码不存在或归属不明确，请联系邀请人"}}
	}
	// Re-read under the owner's row lock: discovery is not proof of current
	// eligibility or remaining uses after a concurrent generation/disable.
	owner, err := queryAuthUserByID(ctx, tx, ownerID, true)
	if err != nil {
		return err
	}
	d, fact, err := auth.ReferralAttribution(owner, input.ReferralHash, input.ReferralPolicy, time.Now().UTC())
	if err != nil {
		return err
	}
	if err = saveReferral(ctx, tx, owner.ID, d); err != nil {
		return err
	}
	return saveReferral(ctx, tx, id, fact)
}
