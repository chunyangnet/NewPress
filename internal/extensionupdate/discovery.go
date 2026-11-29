package extensionupdate

import (
	"context"
	"log/slog"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func marketCheckDue(view plugin.MarketView, interval time.Duration, now time.Time) bool {
	if !view.Configured || interval <= 0 {
		return false
	}
	elapsed := now.Sub(view.Checked)
	return view.Checked.IsZero() || elapsed < 0 || elapsed >= interval ||
		(view.Error == "" && !view.Expires.After(now))
}

func (s *Service) Checking() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checking
}

// CheckScheduled reserves the extension operation slot before returning. It
// never installs packages or overwrites the last user-initiated job receipt.
// The caller coordinates this reservation with core installation starts.
func (s *Service) CheckScheduled(ctx context.Context, interval time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.checking || s.job.Busy() || ctx.Err() != nil || interval <= 0 {
		return false
	}
	var kinds []string
	for _, kind := range []string{"plugin", "theme"} {
		if marketCheckDue(s.marketFor(kind).View(), interval, time.Now()) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) == 0 {
		return false
	}
	checkCtx, cancel := context.WithCancel(ctx)
	s.checking, s.checkCancel = true, cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			cancel()
			s.mu.Lock()
			s.checking, s.checkCancel = false, nil
			s.mu.Unlock()
			if recovered := recover(); recovered != nil {
				slog.Error("extension discovery panic", "panic", recovered)
			}
		}()
		for _, kind := range kinds {
			market := s.marketFor(kind)
			// A shared legacy catalog or a page refresh may already be fresh.
			if checkCtx.Err() != nil {
				return
			}
			if !marketCheckDue(market.View(), interval, time.Now()) {
				continue
			}
			// Each independent catalog gets its own deadline, including lock
			// waiting. One exhausted source must not consume the other's budget.
			err := refreshScheduledMarket(checkCtx, market, interval)
			if err != nil && checkCtx.Err() == nil {
				slog.Warn("scheduled extension check failed", "kind", kind, "error", err)
			}
		}
	}()
	return true
}

func refreshScheduledMarket(ctx context.Context, market Market, interval time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if coalesced, ok := market.(interface {
		RefreshIfStale(context.Context, time.Duration) error
	}); ok {
		// The real market repeats freshness checks after acquiring its lock;
		// a page refresh may have completed while this caller was waiting.
		return coalesced.RefreshIfStale(ctx, interval)
	}
	return market.Refresh(ctx)
}
