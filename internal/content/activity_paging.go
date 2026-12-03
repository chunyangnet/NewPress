package content

import (
	"context"
	"time"

	"newpress.local/newpress/internal/activity"
)

func (r *MemoryRepository) PendingActivityAfter(ctx context.Context, now time.Time, limit int, after string) ([]activity.Event, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer r.mu.RUnlock()
	page := activity.PendingAfter(r.activities, now, limit, after)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return page, nil
}

func (r *FileRepository) PendingActivityAfter(ctx context.Context, now time.Time, limit int, after string) ([]activity.Event, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer r.mu.RUnlock()
	return r.state.PendingActivityAfter(ctx, now, limit, after)
}
