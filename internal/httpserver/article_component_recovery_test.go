package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/articlewidgets"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/virtualcurrency"
)

type componentAmbiguousReceiptLedger struct {
	virtualcurrency.Store
	first, unsent       bool
	transfers, receipts int
	afterReceipt        func()
}

func (l *componentAmbiguousReceiptLedger) Transfer(ctx context.Context, in virtualcurrency.TransferInput) (virtualcurrency.TransferResult, error) {
	l.transfers++
	if l.first && l.unsent {
		l.first = false
		return virtualcurrency.TransferResult{}, context.DeadlineExceeded
	}
	result, err := l.Store.Transfer(ctx, in)
	if l.first && err == nil {
		l.first = false
		return virtualcurrency.TransferResult{}, context.DeadlineExceeded
	}
	return result, err
}

func (l *componentAmbiguousReceiptLedger) Receipt(ctx context.Context, actor int64, request string) ([]virtualcurrency.Entry, string, error) {
	l.receipts++
	entries, fp, err := l.Store.Receipt(ctx, actor, request)
	if l.afterReceipt != nil {
		l.afterReceipt()
	}
	return entries, fp, err
}

func TestArticleComponentPausedReceiptRecovery(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, phase := range []string{"committed", "unsent", "currency-disabled", "revoked", "outage", "private", "config", "cancel"} {
			t.Run(backend+"/"+phase, func(t *testing.T) {
				s, handler, manager, sessions, ownerCookie, owner := newSettingsPageSessionServer(t)
				reader, cookie, actor := createAndLoginTestUser(t, manager, owner, "receipt-reader", "receipt-reader@example.test", "Reader", "subscriber")
				path := ""
				if backend == "file" {
					path = filepath.Join(t.TempDir(), "widgets")
				}
				s.articleComponents = articlewidgets.NewStore(path)
				base, cfg := currencyHTTPStore(t, s, false)
				ledger := &componentAmbiguousReceiptLedger{Store: base, first: true, unsent: phase == "unsent"}
				s.SetCurrencyStore(ledger)
				if _, err := base.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: owner.UserID, Delta: 10000, ExpectedVersion: cfg.Version, RequestID: "http-packet-recovery-funds", Reason: "test"}); err != nil {
					t.Fatal(err)
				}
				c := testComponent("redpacket")
				c.Mode, c.Currency, c.Amount, c.Count = "login", "main", "1.00", 2
				post, err := s.repository.Create(t.Context(), content.PostInput{AuthorID: owner.UserID, Title: "Receipt recovery", Slug: "packet-receipt-recovery", Status: content.StatusPublish, ContentSource: componentSource(c)})
				if err != nil {
					t.Fatal(err)
				}
				url := fmt.Sprintf("https://example.test/api/v1/article-components/%d/%s", post.ID, c.ID)
				request := func(ctx context.Context, cookie *http.Cookie, token, action string) *http.Request {
					payload := currencyJSON(t, map[string]any{"action": action, "fingerprint": c.Fingerprint()})
					r := httptest.NewRequest(http.MethodPost, url, strings.NewReader(payload)).WithContext(ctx)
					r.AddCookie(cookie)
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Origin", "https://example.test")
					r.Header.Set("X-CSRF-Token", token)
					return r
				}
				for _, action := range []string{"activate", "claim", "pause"} {
					ck, token, want := ownerCookie, owner.CSRFToken, http.StatusOK
					if action == "claim" {
						ck, token, want = cookie, actor.CSRFToken, http.StatusServiceUnavailable
					}
					response, aborted := serveWriteAuthorityRequest(t, handler, request(t.Context(), ck, token, action))
					if aborted || response.Code != want {
						t.Fatalf("setup %s: status=%d aborted=%v body=%s", action, response.Code, aborted, response.Body.String())
					}
				}
				if path != "" {
					s.articleComponents = articlewidgets.NewStore(path)
				}
				if phase == "currency-disabled" {
					cfg.Enabled, cfg.AllowTransfers = false, false
					if _, err := base.UpdateSettings(t.Context(), cfg.Version, cfg); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if phase == "cancel" {
					ledger.afterReceipt = cancel
				}
				r := request(ctx, cookie, actor.CSRFToken, "claim")
				r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
					switch phase {
					case "revoked":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					case "outage":
						sessions.getErr = errors.New("private receipt session backend error")
					case "private":
						if _, err := s.repository.ChangeStatus(t.Context(), post.ID, content.Mutation{ExpectedVersion: post.Version}, content.StatusPrivate); err != nil {
							t.Fatal(err)
						}
					case "config":
						input := inputFromPost(post)
						changed := c
						changed.Count++
						input.ContentSource = componentSource(changed)
						if _, err := s.repository.Update(t.Context(), post.ID, content.Mutation{ExpectedVersion: post.Version}, input); err != nil {
							t.Fatal(err)
						}
					}
				}}
				response, aborted := serveWriteAuthorityRequest(t, handler, r)
				want := http.StatusOK
				switch phase {
				case "unsent", "config":
					want = http.StatusConflict
				case "revoked":
					want = http.StatusUnauthorized
				case "outage":
					want = http.StatusServiceUnavailable
				case "private":
					want = http.StatusNotFound
				}
				if phase == "cancel" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatalf("cancelled receipt response: status=%d aborted=%v bytes=%d", response.Code, aborted, response.Body.Len())
					}
				} else if aborted || response.Code != want {
					t.Fatalf("phase=%s status=%d want=%d aborted=%v body=%s", phase, response.Code, want, aborted, response.Body.String())
				}
				if ledger.transfers != 1 {
					t.Fatal("paused HTTP retry invoked Transfer")
				}
				if phase == "revoked" || phase == "outage" || phase == "private" || phase == "config" {
					if ledger.receipts != 0 {
						t.Fatal("unauthorized request queried receipt")
					}
				}
				if phase == "outage" && (response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private receipt session")) {
					t.Fatal("outage leaked details or invalidated cookie", response.Header(), response.Body.String())
				}
				if path != "" {
					s.articleComponents = articlewidgets.NewStore(path)
				}
				state, err := s.articleComponents.State(t.Context(), post.ID, owner.UserID, c, fmt.Sprintf("u:%d", reader.ID))
				recovered := phase == "committed" || phase == "currency-disabled"
				if err != nil || state.Active || (recovered && (state.Claimed != 1 || state.Pending != 0 || !state.Participated)) || (!recovered && (state.Claimed != 0 || state.Pending != 1)) {
					t.Fatal("HTTP recovery state mismatch", state, err)
				}
				from, _ := base.Balance(t.Context(), owner.UserID)
				to, _ := base.Balance(t.Context(), reader.ID)
				wantFrom, wantTo := int64(9900), int64(100)
				if phase == "unsent" {
					wantFrom, wantTo = 10000, 0
				}
				if from != wantFrom || to != wantTo {
					t.Fatalf("balances=%d/%d want=%d/%d", from, to, wantFrom, wantTo)
				}
				if phase == "cancel" {
					ledger.afterReceipt = nil
					response, aborted = serveWriteAuthorityRequest(t, handler, request(t.Context(), cookie, actor.CSRFToken, "claim"))
					if aborted || response.Code != http.StatusOK || ledger.transfers != 1 {
						t.Fatal("cancelled receipt could not recover on retry", response.Code, aborted)
					}
				}
			})
		}
	}
}
