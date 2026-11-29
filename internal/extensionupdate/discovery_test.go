package extensionupdate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/extension"
	"newpress.local/newpress/internal/plugin"
)

func TestMarketCheckDue(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name     string
		view     plugin.MarketView
		interval time.Duration
		want     bool
	}{
		{"disabled", plugin.MarketView{Configured: true}, 0, false},
		{"unconfigured", plugin.MarketView{}, time.Hour, false},
		{"first check", plugin.MarketView{Configured: true}, time.Hour, true},
		{"recent", plugin.MarketView{Configured: true, Checked: now.Add(-time.Minute), Expires: now.Add(time.Hour)}, time.Hour, false},
		{"overdue", plugin.MarketView{Configured: true, Checked: now.Add(-2 * time.Hour), Expires: now.Add(time.Hour)}, time.Hour, true},
		{"clock rollback", plugin.MarketView{Configured: true, Checked: now.Add(time.Hour), Expires: now.Add(time.Hour)}, time.Hour, true},
		{"expired", plugin.MarketView{Configured: true, Checked: now.Add(-time.Minute), Expires: now.Add(-time.Second)}, time.Hour, true},
		{"failure backoff", plugin.MarketView{Configured: true, Checked: now.Add(-time.Minute), Error: "offline"}, time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := marketCheckDue(tc.view, tc.interval, now); got != tc.want {
				t.Fatalf("due=%v want %v", got, tc.want)
			}
		})
	}
}

func TestScheduledChecksIsolateFailuresAndPreserveInstallationReceipt(t *testing.T) {
	s, market, request := serviceFixture(t)
	if _, err := s.Start(request); err != nil {
		t.Fatal(err)
	}
	if job := awaitJob(t, s, "plugin"); job.Phase != "succeeded" {
		t.Fatal(job)
	}
	before, err := os.ReadFile(s.stateFile)
	if err != nil {
		t.Fatal(err)
	}
	var plugins, themes atomic.Int32
	market.work = func(ctx context.Context, p extension.Progress) error {
		if p != nil {
			t.Error("automatic check invoked a package mutation")
		}
		plugins.Add(1)
		market.mu.Lock()
		market.view.Checked, market.view.Error = time.Now().UTC(), "plugin mirror offline"
		market.mu.Unlock()
		return errors.New("plugin mirror offline")
	}
	themeMarket := &fakeMarket{view: plugin.MarketView{Configured: true}}
	themeMarket.work = func(ctx context.Context, p extension.Progress) error {
		if p != nil {
			t.Error("automatic check invoked a package mutation")
		}
		themes.Add(1)
		themeMarket.mu.Lock()
		themeMarket.view.Checked, themeMarket.view.Expires = time.Now().UTC(), time.Now().Add(time.Hour)
		themeMarket.mu.Unlock()
		return nil
	}
	s.themeMarket = themeMarket
	if !s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("check did not start")
	}
	s.wg.Wait()
	if plugins.Load() != 1 || themes.Load() != 1 {
		t.Fatal("one failed market suppressed another", plugins.Load(), themes.Load())
	}
	if s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("fresh or failed catalog retried before the configured interval")
	}
	if after, err := os.ReadFile(s.stateFile); err != nil || !bytes.Equal(before, after) {
		t.Fatal("automatic check changed installation receipt", err)
	}
	if job := s.Job("plugin"); job.Phase != "succeeded" || job.Action != "update" {
		t.Fatal("last installation result lost", job)
	}
}

func TestScheduledChecksReserveOperationsAndCloseCancels(t *testing.T) {
	s, market, request := serviceFixture(t)
	started := make(chan struct{})
	market.work = func(ctx context.Context, _ extension.Progress) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	if !s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("check did not start")
	}
	<-started
	if !s.Busy() || !s.Checking() || s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("discovery slot was not reserved")
	}
	if _, err := s.Start(request); !errors.Is(err, extension.ErrBusy) {
		t.Fatal("installation overlapped discovery", err)
	}
	if job := s.Job("plugin"); job.Phase != "other" || job.ID != "" || job.Slug != "" {
		t.Fatal("background discovery exposed an install/cancel receipt", job)
	}
	s.Close()
	if s.Busy() || s.Checking() || s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("closed service retained discovery work")
	}
	if _, err := os.Stat(s.stateFile); !os.IsNotExist(err) {
		t.Fatal("scheduled check wrote a user job receipt", err)
	}
}

func TestScheduledChecksSkipActiveJobsAndCoalesceSharedCatalog(t *testing.T) {
	s, market, request := serviceFixture(t)
	started := make(chan struct{})
	market.work = func(ctx context.Context, _ extension.Progress) error { close(started); <-ctx.Done(); return ctx.Err() }
	job, err := s.Start(request)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("discovery overlapped active installation")
	}
	if err := s.Cancel("plugin", job.ID); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	var hits atomic.Int32
	market.work = func(context.Context, extension.Progress) error {
		hits.Add(1)
		market.mu.Lock()
		market.view.Checked = time.Now().UTC()
		market.mu.Unlock()
		return nil
	}
	if !s.CheckScheduled(t.Context(), time.Hour) {
		t.Fatal("check did not start after cancellation")
	}
	s.wg.Wait()
	if hits.Load() != 1 {
		t.Fatal("legacy shared catalog refreshed twice", hits.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.CheckScheduled(ctx, time.Minute) {
		t.Fatal("cancelled context started work")
	}
}

func TestAllBundledPluginsStayWithCoreUpdates(t *testing.T) {
	s, market, _ := serviceFixture(t)
	for _, manifest := range plugin.BundledManifests() {
		market.view.Plugins = append(market.view.Plugins, plugin.Release{Manifest: manifest})
	}
	snapshot, err := s.Snapshot("plugin", "stable")
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range snapshot.Cards {
		if plugin.IsBundledSlug(card.Slug) && (!card.Builtin || card.HasUpdate) {
			t.Fatal("bundled plugin offered as independent update", card)
		}
	}
}
