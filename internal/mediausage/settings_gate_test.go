package mediausage

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"runtime"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
)

func TestSettingsMediaGateCancellation(t *testing.T) {
	for _, area := range []string{"site", "theme"} {
		for _, action := range []string{"save", "reset", "import"} {
			t.Run(area+"/"+action, func(t *testing.T) {
				t.Parallel()
				s, _ := newUsageTestService(t, content.NewMemoryRepository(false))
				beforeSite, beforeTheme := s.settings.Snapshot(), s.themes.SettingsSnapshot()
				var exported bytes.Buffer
				if area == "site" {
					if err := s.settings.Export(&exported); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := s.themes.ExportSettings(&exported); err != nil {
						t.Fatal(err)
					}
				}
				s.gate.Lock()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					var err error
					if area == "site" {
						switch action {
						case "save":
							candidate := beforeSite.Settings
							candidate.Identity.Title = "After"
							_, _, err = s.settings.SaveContext(ctx, beforeSite.Revision, candidate)
						case "reset":
							_, err = s.settings.ResetContext(ctx, beforeSite.Revision)
						case "import":
							_, _, err = s.settings.ImportContext(ctx, &exported, beforeSite.Revision)
						}
					} else {
						switch action {
						case "save":
							candidate := s.themes.SettingsSnapshot().Values
							candidate["paper_color"] = "#123456"
							_, _, err = s.themes.SaveSettingsRevisionContext(ctx, beforeTheme.Revision, candidate)
						case "reset":
							_, err = s.themes.ResetSettingsRevisionContext(ctx, beforeTheme.Revision)
						case "import":
							_, _, err = s.themes.ImportSettingsRevisionContext(ctx, &exported, beforeTheme.Revision)
						}
					}
					done <- err
				}()
				until := time.Now().Add(2 * time.Second)
				for s.gate.permits.TryAcquire(0) && time.Now().Before(until) {
					runtime.Gosched()
				}
				queued := !s.gate.permits.TryAcquire(0)
				cancel()
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Error(err)
					}
				case <-time.After(time.Second):
					s.gate.Unlock()
					<-done
					t.Fatal("cancelled settings retained at resource gate")
				}
				s.gate.Unlock()
				if !queued {
					t.Error("fixture did not reach resource gate queue")
				}
				if !reflect.DeepEqual(beforeSite, s.settings.Snapshot()) || !reflect.DeepEqual(beforeTheme, s.themes.SettingsSnapshot()) {
					t.Fatal("cancelled guard changed settings")
				}
				release, _, err := s.HoldValuesContext(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				release()
			})
		}
	}
}
