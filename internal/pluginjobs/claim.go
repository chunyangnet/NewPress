package pluginjobs

import (
	"context"
	"time"
)

func claimDue(job Job, now time.Time) bool {
	if now.Before(job.UpdatedAt) {
		return false
	}
	if job.Status == "running" {
		return !job.LeaseUntil.After(now)
	}
	return (job.Status == "pending" || job.Status == "retry") && !job.AvailableAt.After(now)
}

func claimPrecedes(a, b Job) bool {
	if a.AvailableAt.Equal(b.AvailableAt) {
		return a.ID < b.ID
	}
	return a.AvailableAt.Before(b.AvailableAt)
}

// File claims inspect current state before allocating a writable copy. Other
// backends make the same decision inside their ordinary atomic update.
func (q *Queue) updateIf(ctx context.Context, needed func(State) (bool, error), change func(*State) error) error {
	if b, ok := q.Backend.(*FileBackend); ok {
		return b.updateIf(ctx, needed, change)
	}
	return q.Backend.Update(ctx, func(s *State) error {
		ok, err := needed(*s)
		if err != nil || !ok {
			return err
		}
		return change(s)
	})
}

// ValidateClaim compares private claim credentials, never a caller's task ID
// alone. It is a read check, not a transactional fence for external effects.
func ValidateClaim(current, claim Job, now time.Time) error {
	id, fingerprint, err := identity(Input{claim.Plugin, claim.Epoch, claim.Kind, claim.Key, claim.ActorID, claim.Payload})
	if err != nil || id != claim.ID || fingerprint != claim.Fingerprint || current.ID != claim.ID || current.Plugin != claim.Plugin || current.Epoch != claim.Epoch || current.ActorID != claim.ActorID || current.Kind != claim.Kind || current.Key != claim.Key || current.Fingerprint != claim.Fingerprint || current.Status != "running" || current.LeaseToken == "" || current.LeaseToken != claim.LeaseToken || current.Version != claim.Version || !current.LeaseUntil.Equal(claim.LeaseUntil) || !current.LeaseUntil.After(now) || now.Before(current.UpdatedAt) {
		return ErrAuthorization
	}
	return nil
}

func (q *Queue) CheckClaim(ctx context.Context, claim Job, now time.Time) error {
	return q.readState(ctx, func(state State) error {
		blocked, err := QuarantineWorkPolicy(state.Quarantines)
		if err != nil || blocked[claim.ID] {
			return ErrAuthorization
		}
		current, ok := state.Jobs[claim.ID]
		if !ok {
			return ErrAuthorization
		}
		return ValidateClaim(current, claim, now)
	})
}
