package plugin

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMarketWaitersRespectCancellation(t *testing.T) {
	for _, operation := range []string{"refresh", "automatic", "install plugin", "update plugin", "install theme", "update theme"} {
		t.Run(operation, func(t *testing.T) {
			m, catalog, key, _ := mirrorFixture(t)
			signed := signCatalog(t, catalog, key)
			started, release := make(chan struct{}), make(chan struct{})
			var startedOnce, releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			m.client = &http.Client{Transport: marketTransport(func(r *http.Request) (*http.Response, error) {
				startedOnce.Do(func() { close(started) })
				select {
				case <-release:
					return catalogResponse(signed), nil
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			})}
			holderCtx, stopHolder := context.WithTimeout(context.Background(), 5*time.Second)
			holder := make(chan error, 1)
			go func() { holder <- m.Refresh(holderCtx) }()
			<-started
			t.Cleanup(func() {
				defer stopHolder()
				unblock()
				if err := <-holder; err != nil {
					t.Error("original operation did not finish", err)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "refresh":
					err = m.Refresh(ctx)
				case "automatic":
					err = m.RefreshIfStale(ctx, time.Hour)
				case "install plugin":
					err = m.InstallWithProgress(ctx, "missing", "", nil)
				case "update plugin":
					err = m.Update(ctx, "missing", "", "", "", nil)
				case "install theme":
					err = m.InstallTheme(ctx, nil, "missing", "", nil)
				case "update theme":
					err = m.UpdateTheme(ctx, nil, "missing", "", "", "", nil)
				}
				done <- err
			}()
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Error("cancelled waiter returned", err)
				}
			case <-time.After(time.Second):
				unblock()
				<-done
				t.Fatal("cancelled waiter remained blocked behind a network operation")
			}
		})
	}
}

func TestAutomaticMarketRefreshRecoversFromClockRollback(t *testing.T) {
	for _, previousError := range []string{"", "previous failure"} {
		t.Run(previousError, func(t *testing.T) {
			m, catalog, key, _ := mirrorFixture(t)
			signed := signCatalog(t, catalog, key)
			m.view.Checked, m.view.Expires = time.Now().Add(time.Hour), catalog.Expires
			m.view.Error = previousError
			var calls atomic.Int32
			m.client = &http.Client{Transport: marketTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return catalogResponse(signed), nil
			})}
			if err := m.RefreshIfStale(t.Context(), time.Hour); err != nil {
				t.Fatal("future timestamp suppressed recovery", err)
			}
			if calls.Load() != 2 || m.View().Checked.After(time.Now()) || m.View().Error != "" {
				t.Fatal("clock rollback did not refresh both mirrors", calls.Load(), m.View())
			}
		})
	}
}
