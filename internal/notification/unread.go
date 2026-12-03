package notification

import "context"

// Badges need no event payloads, recipient copies or content resolution.
func (s *FileStore) UnreadCount(ctx context.Context, user int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if user <= 0 {
		return 0, ErrInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := 0
	for _, notice := range s.state.Notices {
		if notice.UserID == user && notice.ReadAt == nil && notice.ClearedAt == nil {
			count++
		}
	}
	return count, ctx.Err()
}
