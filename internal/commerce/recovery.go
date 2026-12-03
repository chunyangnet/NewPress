package commerce

import (
	"context"
	"errors"
	"sort"
	"time"
)

var errRecoveryChanged = errors.New("commerce recovery candidate changed")

func (s *Service) recoverable(o Order) bool {
	return o.Status == "paid" || o.Kind == "exchange" && o.Status == "pending" ||
		o.Kind == "shop" && o.Status == "review" && s.ReviewShop != nil
}

// Recover retries already verified entitlements and interrupted internal
// exchanges. It never creates or captures a new external payment.
func (s *Service) Recover(ctx context.Context) error {
	state, err := s.Backend.Read(ctx)
	if err != nil {
		return err
	}
	pending := []Order{}
	var latest time.Time
	for _, o := range state.Orders {
		if s.recoverable(o) {
			pending = append(pending, o)
			if o.UpdatedAt.After(latest) {
				latest = o.UpdatedAt
			}
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].UpdatedAt.Equal(pending[j].UpdatedAt) {
			return pending[i].ID < pending[j].ID
		}
		return pending[i].UpdatedAt.Before(pending[j].UpdatedAt)
	})
	if len(pending) > 50 {
		pending = pending[:50]
	}
	for _, o := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Advance only this attempt before calling another store. A cancelled
		// operation or persistent review must not keep occupying the oldest batch,
		// and a restart must retain progress. Leave unattempted candidates untouched.
		err := s.Backend.Update(ctx, func(st *State) error {
			v, ok := st.Orders[o.ID]
			if !ok || !s.recoverable(v) || v.Kind != o.Kind || v.Status != o.Status || !v.UpdatedAt.Equal(o.UpdatedAt) {
				return errRecoveryChanged
			}
			v.UpdatedAt = time.Now().UTC()
			if !v.UpdatedAt.After(latest) {
				v.UpdatedAt = latest.Add(time.Nanosecond)
			}
			st.Orders[v.ID] = v
			o = v
			return nil
		})
		if errors.Is(err, errRecoveryChanged) {
			continue
		}
		if err != nil {
			return err
		}
		latest = o.UpdatedAt
		if o.Kind == "shop" && o.Status == "review" && s.ReviewShop != nil {
			_ = s.ReviewShop(ctx, shopSettlement(o))
		} else if o.Kind == "exchange" {
			_, _ = s.finishExchange(ctx, o)
		} else {
			_, _ = s.Fulfill(ctx, o.ID)
		}
	}
	return s.recoverRedemptions(ctx, state)
}
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		task, cancel := context.WithTimeout(ctx, 25*time.Second)
		_ = s.Recover(task)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
