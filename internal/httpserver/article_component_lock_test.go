package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/articlewidgets"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/virtualcurrency"
)

type componentBlockedBalance struct {
	virtualcurrency.Store
	entered chan struct{}
	release chan struct{}
}

func (l *componentBlockedBalance) Balance(ctx context.Context, user int64) (int64, error) {
	balance, err := l.Store.Balance(ctx, user)
	close(l.entered)
	select {
	case <-l.release:
		return balance, err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestArticleComponentReadCancellationDuringLedgerWait(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, phase := range []string{"cancel", "deadline", "live"} {
			t.Run(backend+"/"+phase, func(t *testing.T) {
				s, handler, _, repo, _, owner := newPersistentAdminTestServer(t)
				path := ""
				if backend == "file" {
					path = filepath.Join(t.TempDir(), "widgets")
				}
				s.articleComponents = articlewidgets.NewStore(path)
				poll := testComponent("poll")
				post := createWidgetPost(t, repo, content.PostInput{AuthorID: owner.UserID, Title: "Lock waiter", Slug: "component-lock-waiter", Status: content.StatusPublish, ContentSource: componentSource(poll)})
				ledger, cfg := currencyHTTPStore(t, s, false)
				if _, err := ledger.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: owner.UserID, Delta: 10000, ExpectedVersion: cfg.Version, RequestID: "component-lock-funds", Reason: "test"}); err != nil {
					t.Fatal(err)
				}
				packet := testComponent("redpacket")
				packet.ID, packet.Mode, packet.Currency, packet.Amount, packet.Count = "component_lock_holder", "login", "main", "1.00", 2
				blocked := &componentBlockedBalance{Store: ledger, entered: make(chan struct{}), release: make(chan struct{})}
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(blocked.release) }) }
				holderDone := make(chan error, 1)
				go func() {
					holderDone <- s.articleComponents.Activate(t.Context(), post.ID+1, owner.UserID, packet, blocked, true)
				}()
				defer func() {
					release()
					select {
					case err := <-holderDone:
						if err != nil {
							t.Errorf("lock holder failed: %v", err)
						}
					case <-time.After(2 * time.Second):
						t.Error("lock holder did not complete after release")
					}
				}()
				select {
				case <-blocked.entered:
				case <-time.After(2 * time.Second):
					t.Fatal("ledger balance wait was not reached")
				}
				ctx, cancel := context.WithCancel(t.Context())
				if phase == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
				}
				defer cancel()
				request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://example.test/api/v1/article-components/%d/%s", post.ID, poll.ID), nil).WithContext(ctx)
				type outcome struct {
					response *httptest.ResponseRecorder
					aborted  bool
				}
				done := make(chan outcome, 1)
				go func() {
					response, aborted := serveWriteAuthorityRequest(t, handler, request)
					done <- outcome{response, aborted}
				}()
				select {
				case result := <-done:
					t.Fatalf("request bypassed exclusive holder: status=%d aborted=%v", result.response.Code, result.aborted)
				case <-time.After(25 * time.Millisecond):
				}
				if phase == "live" {
					release()
				} else {
					if phase == "cancel" {
						cancel()
					}
					<-ctx.Done()
				}
				started := time.Now()
				var result outcome
				select {
				case result = <-done:
					t.Logf("%s request returned after %s", phase, time.Since(started))
				case <-time.After(250 * time.Millisecond):
					t.Errorf("%s request still waits on the unrelated ledger after %s", phase, time.Since(started))
					release()
					select {
					case result = <-done:
					case <-time.After(2 * time.Second):
						t.Fatal("request did not return after ledger release")
					}
				}
				if phase == "live" {
					if result.aborted || result.response.Code != http.StatusOK {
						t.Fatalf("live read failed: status=%d aborted=%v", result.response.Code, result.aborted)
					}
				} else if !result.aborted || result.response.Body.Len() != 0 {
					t.Fatalf("cancelled read wrote a response: status=%d bytes=%d aborted=%v", result.response.Code, result.response.Body.Len(), result.aborted)
				}
				release()
				state, err := s.articleComponents.State(t.Context(), post.ID+1, owner.UserID, packet, "")
				if err != nil || !state.Active {
					t.Fatalf("cancelled waiter affected holder: state=%+v err=%v", state, err)
				}
				balance, err := ledger.Balance(t.Context(), owner.UserID)
				if err != nil || balance != 10000 {
					t.Fatalf("activation changed balance: balance=%d err=%v", balance, err)
				}
			})
		}
	}
}
