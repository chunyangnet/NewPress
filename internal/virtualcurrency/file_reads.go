package virtualcurrency

import (
	"context"
	"sort"
	"strconv"
	"time"
)

// Positions are ascending in immutable entry ID order. Like the operation
// index, this derived index is built after validation and extended only after
// a successful commit, while the same ledger write lock is held.
func (s *FileStore) indexEntries(start int) {
	if s.userEntryPositions == nil {
		s.userEntryPositions = make(map[int64][]int, len(s.data.Balances))
		s.rewardEntryPositions = nil
		start = 0
	}
	for position := start; position < len(s.data.Entries); position++ {
		e := &s.data.Entries[position]
		s.userEntryPositions[e.UserID] = append(s.userEntryPositions[e.UserID], position)
		if IsReward(e.Kind) {
			s.rewardEntryPositions = append(s.rewardEntryPositions, position)
		}
	}
}

// Read helpers retain the caller's ledger read lock and return owned entries.
func (s *FileStore) currencyHistory(ctx context.Context, userID, before int64, limit int) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	positions := s.userEntryPositions[userID]
	end := len(positions)
	if before > 0 {
		end = sort.Search(end, func(i int) bool { return s.data.Entries[positions[i]].ID >= before })
	}
	result := make([]Entry, 0, min(limit, end))
	for i := end - 1; i >= 0 && len(result) < limit; i-- {
		result = append(result, s.data.Entries[positions[i]])
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *FileStore) readWallet(ctx context.Context, userID, before int64, limit int) (Wallet, error) {
	entries, err := s.currencyHistory(ctx, userID, before, limit)
	if err != nil {
		return Wallet{}, err
	}
	value := Wallet{Settings: s.settings(), Balance: s.data.Balances[strconv.FormatInt(userID, 10)], Entries: entries}
	cutoff := s.now().Add(-24 * time.Hour)
	for visited, position := range s.userEntryPositions[userID] {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return Wallet{}, err
			}
		}
		e := &s.data.Entries[position]
		if e.Kind == RewardCheckIn {
			next := value.Settings.CheckInRule().Next(e.CreatedAt)
			if next.After(value.NextCheckInAt) {
				value.NextCheckInAt = next
			}
		}
		if !e.CreatedAt.After(cutoff) {
			continue
		}
		if e.Kind == "transfer_out" {
			value.TransferredToday = saturatingAdd(value.TransferredToday, -e.Delta)
		}
		if IsReward(e.Kind) {
			value.RewardedToday = saturatingAdd(value.RewardedToday, e.Delta)
		}
	}
	if err := ctx.Err(); err != nil {
		return Wallet{}, err
	}
	return value, nil
}

func (s *FileStore) purchaseHistory(ctx context.Context, user int64) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	positions := s.userEntryPositions[user]
	entries := make([]Entry, 0)
	for visited := 0; visited < len(positions); visited++ {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		e := &s.data.Entries[positions[len(positions)-1-visited]]
		if e.Kind == PurchasePayment {
			entries = append(entries, *e)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}
