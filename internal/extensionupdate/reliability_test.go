package extensionupdate

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"newpress.local/newpress/internal/extension"
	"newpress.local/newpress/internal/plugin"
)

type queuedDiscoveryMarket struct {
	*fakeMarket
	entered chan struct{}
	release chan struct{}
}

func (m *queuedDiscoveryMarket) RefreshIfStale(ctx context.Context, interval time.Duration) error {
	close(m.entered)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.release:
	}
	if !marketCheckDue(m.View(), interval, time.Now()) {
		return nil
	}
	return m.Refresh(ctx)
}

func TestScheduledCheckCoalescesWithPageRefreshWhileQueued(t *testing.T) {
	s, market, _ := serviceFixture(t)
	queued := &queuedDiscoveryMarket{fakeMarket: market, entered: make(chan struct{}), release: make(chan struct{})}
	s.market = queued
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(queued.release) }) }
	t.Cleanup(unblock)
	var duplicateChecks atomic.Int32
	market.work = func(context.Context, extension.Progress) error {
		duplicateChecks.Add(1)
		return nil
	}
	if !s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("scheduled check did not start")
	}
	select {
	case <-queued.entered:
	case <-time.After(time.Second):
		t.Fatal("scheduled check bypassed the market's freshness guard")
	}
	// Another caller completed the page check before releasing the market.
	market.mu.Lock()
	market.view.Checked, market.view.Expires = time.Now(), time.Now().Add(time.Hour)
	market.mu.Unlock()
	unblock()
	s.wg.Wait()
	if duplicateChecks.Load() != 0 {
		t.Fatal("scheduled check repeated a page refresh completed while queued")
	}
}

func TestScheduledCatalogTimeoutDoesNotSuppressOtherKind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, market, _ := serviceFixture(t)
		market.work = func(ctx context.Context, _ extension.Progress) error {
			<-ctx.Done()
			return ctx.Err()
		}
		var themeChecks int
		themes := &fakeMarket{view: plugin.MarketView{Configured: true}}
		themes.work = func(ctx context.Context, _ extension.Progress) error {
			if err := ctx.Err(); err != nil {
				t.Error("theme check inherited an exhausted plugin deadline", err)
			}
			themeChecks++
			return nil
		}
		s.themeMarket = themes
		if !s.CheckScheduled(t.Context(), time.Hour) {
			t.Fatal("scheduled check did not start")
		}
		s.wg.Wait()
		if themeChecks != 1 || s.Checking() || s.Busy() {
			t.Fatal("one catalog timeout suppressed the other catalog", themeChecks)
		}
	})
}

func TestCancellationAfterSwitchDoesNotClaimUnchangedInstallation(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			s, market, request := serviceFixture(t)
			market.work = func(_ context.Context, progress extension.Progress) error {
				progress.Report("switching", 0, 0)
				// Package commit can succeed before a shared-authority write
				// returns cancellation. This result cannot establish rollback.
				return cause
			}
			if _, err := s.Start(request); err != nil {
				t.Fatal(err)
			}
			job := awaitJob(t, s, "plugin")
			if job.Phase != "interrupted" || !strings.Contains(job.Message, "核对当前版本") || strings.Contains(job.Message, "保持原状") {
				t.Fatal("ambiguous switch was reported as a clean cancellation", job)
			}
		})
	}
}
