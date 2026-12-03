package messaging

import "context"

// Count without copying messages, assembling conversations or sorting a page.
func (s *FileStore) Unread(ctx context.Context, user int64) (UnreadCounts, error) {
	if err := ctx.Err(); err != nil {
		return UnreadCounts{}, err
	}
	if user <= 0 {
		return UnreadCounts{}, ErrInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var counts UnreadCounts
	for _, message := range s.data.Messages {
		if message.RecipientID == user && message.ReadAt == nil {
			counts.Messages++
		}
	}
	for _, notice := range s.data.Notices {
		if notice.UserID == user && notice.ReadAt == nil {
			counts.Notices++
		}
	}
	return counts, ctx.Err()
}
