package httpserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"newpress.local/newpress/internal/aieditor"
)

func TestAIUsageCleanupReleasesWorkerWhileSettingsBusy(t *testing.T) {
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	observation, err := s.observeAI(t.Context(), "", aieditor.Connection{Model: "m"}, "text", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !s.aiState.acquire(1) {
		t.Fatal("fixture slot already held")
	}
	release := holdAISettingsWriter(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s.aiState.release(1)
		observation.finish(ctx)
	}()
	select {
	case <-done:
		if !s.aiState.acquire(1) {
			t.Error("cleanup returned without releasing worker slot")
		} else {
			s.aiState.release(1)
		}
		release()
		if report, err := s.aiTelemetry.ReportContext(t.Context(), aieditor.UsageFilter{Start: "2000-01-01", End: "2100-01-01"}); err != nil || report.Totals.Requests != 0 {
			t.Error("timed out cleanup unexpectedly recorded usage", report.Totals, err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Error("cancelled worker remained occupied by usage settings wait")
		release()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("accounting did not recover")
		}
	}
}

func TestAIObservationCancelsSettingsWait(t *testing.T) {
	for _, dependency := range []string{"ai", "site"} {
		t.Run(dependency, func(t *testing.T) {
			s, _, _, _, _, _ := newPersistentAdminTestServer(t)
			var release func()
			if dependency == "ai" {
				release = holdAISettingsWriter(t, s)
			} else {
				start, unlock, _ := holdExportSiteSettings(t, s)
				start()
				release = unlock
			}
			defer release()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				observation, err := s.observeAI(ctx, "", aieditor.Connection{Model: "m"}, "text", 1)
				if observation != nil {
					t.Error("cancelled observation returned partial accounting")
				}
				done <- err
			}()
			select {
			case <-done:
				t.Fatal("observation passed held settings writer")
			case <-time.After(25 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal("observation lost cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("observation ignored cancellation")
			}
		})
	}
}
