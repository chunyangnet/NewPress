package database

import (
	"context"

	"newpress.local/newpress/internal/messaging"
	"newpress.local/newpress/internal/notification"
)

func (s *MessagingRepository) Unread(ctx context.Context, user int64) (messaging.UnreadCounts, error) {
	var counts messaging.UnreadCounts
	if user <= 0 {
		return counts, messaging.ErrInvalid
	}
	// One statement gives both read states the same PostgreSQL snapshot.
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM np_messages WHERE recipient_id=$1 AND read_at IS NULL),
		(SELECT count(*) FROM np_message_notifications WHERE user_id=$1 AND read_at IS NULL)`, user).Scan(&counts.Messages, &counts.Notices)
	return counts, err
}

func (s *NotificationRepository) UnreadCount(ctx context.Context, user int64) (int, error) {
	if user <= 0 {
		return 0, notification.ErrInvalid
	}
	count := 0
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM np_notifications WHERE user_id=$1 AND read_at IS NULL AND cleared_at IS NULL`, user).Scan(&count)
	return count, err
}
