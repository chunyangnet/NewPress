package virtualcurrency

import (
	"context"
	"time"
)

// The caller holds the ledger write lock. Positions follow entry ID order,
// not time order: a clock rollback must not hide recent entries behind older
// ones. Derived indexes exclude unrelated entries without pruning by time.
func (s *FileStore) transferredSince(ctx context.Context, user int64, cutoff time.Time) (int64, error) {
	var spent int64
	for visited, position := range s.userEntryPositions[user] {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		e := &s.data.Entries[position]
		if e.Kind == "transfer_out" && e.CreatedAt.After(cutoff) {
			spent = saturatingAdd(spent, -e.Delta)
		}
	}
	return spent, ctx.Err()
}

func (s *FileStore) checkInReceipt(ctx context.Context, user int64, cfg Settings, now time.Time) (Entry, bool, error) {
	positions := s.userEntryPositions[user]
	rule := cfg.CheckInRule()
	for visited := 0; visited < len(positions); visited++ {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return Entry{}, false, err
			}
		}
		e := &s.data.Entries[positions[len(positions)-1-visited]]
		if e.Kind == RewardCheckIn && now.Before(rule.Next(e.CreatedAt)) {
			if err := ctx.Err(); err != nil {
				return Entry{}, false, err
			}
			return *e, true, nil
		}
	}
	return Entry{}, false, ctx.Err()
}

func (s *FileStore) rewardUsageSince(ctx context.Context, user int64, cutoff time.Time) (int64, int64, int, error) {
	var userTotal, globalTotal int64
	publicationCount := 0
	for visited, position := range s.rewardEntryPositions {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, 0, 0, err
			}
		}
		e := &s.data.Entries[position]
		if !e.CreatedAt.After(cutoff) {
			continue
		}
		// Reward deltas are strictly positive, as guaranteed by validation and
		// append paths. Saturation therefore does not depend on scan order.
		globalTotal = saturatingAdd(globalTotal, e.Delta)
		if e.UserID == user {
			userTotal = saturatingAdd(userTotal, e.Delta)
			if e.Kind == RewardPublication {
				publicationCount++
			}
		}
	}
	return userTotal, globalTotal, publicationCount, ctx.Err()
}
