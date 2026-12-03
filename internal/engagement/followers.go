package engagement

import (
	"context"
	"sort"
)

// FollowerSource pages account relationships by user ID for publication fanout.
type FollowerSource interface {
	Followers(context.Context, int64, int64, int) ([]Entry, error)
}

func (s *FileStore) Followers(ctx context.Context, author, after int64, limit int) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if author <= 0 || after < 0 {
		return nil, ErrInvalid
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	positions := s.targets[targetKey{author, Follow}]
	start := sort.Search(len(positions), func(i int) bool {
		return s.data.Entries[positions[i]].UserID > after
	})
	items := make([]Entry, min(len(positions)-start, limit))
	for i := range items {
		items[i] = s.data.Entries[positions[start+i]]
	}
	return items, ctx.Err()
}
