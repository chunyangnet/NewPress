package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/articlewidgets"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/shop"
	"newpress.local/newpress/internal/virtualcurrency"
)

func TestArticleComponentWriteRevocationAfterBody(t *testing.T) {
	for _, action := range []string{"vote", "claim", "activate", "pause"} {
		for _, change := range []string{"logout", "logout-with-fallback", "logout-with-same-account", "suspension", "outage", "private", "config", "removed", "cancel", "allowed"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				s, handler, manager, sessions, ownerCookie, owner := newSettingsPageSessionServer(t)
				repo := s.repository
				reader, cookie, actor := createAndLoginTestUser(t, manager, owner, "component-actor", "component-actor@example.test", "Reader", "subscriber")
				ledger, cfg := currencyHTTPStore(t, s, false)
				c := testComponent("redpacket")
				c.Mode, c.Currency, c.Amount, c.Count = "login", "main", "1.00", 2
				author := owner.UserID
				if action == "vote" {
					c = testComponent("poll")
				}
				if action == "activate" || action == "pause" {
					author = reader.ID
				}
				post, err := repo.Create(t.Context(), content.PostInput{AuthorID: author, Title: "Authority", Slug: "component-authority", Status: content.StatusPublish, ContentSource: componentSource(c)})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := ledger.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: author, Delta: 10000, ExpectedVersion: cfg.Version, RequestID: "component-authority-funds", Reason: "test"}); err != nil {
					t.Fatal(err)
				}
				if action == "claim" || action == "pause" {
					if err := s.articleComponents.Activate(t.Context(), post.ID, author, c, ledger, true); err != nil {
						t.Fatal(err)
					}
				}
				before, err := s.articleComponents.State(t.Context(), post.ID, author, c, fmt.Sprintf("u:%d", reader.ID))
				if err != nil {
					t.Fatal(err)
				}
				fromBefore, _ := ledger.Balance(t.Context(), author)
				toBefore, _ := ledger.Balance(t.Context(), reader.ID)
				payload := currencyJSON(t, map[string]any{"action": action, "value": 1, "fingerprint": c.Fingerprint()})
				request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("https://example.test/api/v1/article-components/%d/%s", post.ID, c.ID), strings.NewReader(payload))
				request.AddCookie(cookie)
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				if change == "logout-with-same-account" {
					token, _, err := manager.AuthenticateContext(t.Context(), "component-fallback", reader.Username, "Account password for "+reader.Username+" 2026")
					if err != nil {
						t.Fatal(err)
					}
					request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
				}
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Origin", "https://example.test")
				request.Header.Set("X-CSRF-Token", actor.CSRFToken)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(ctx)
				changed := false
				request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
					changed = true
					switch change {
					case "logout", "logout-with-fallback", "logout-with-same-account":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					case "suspension":
						user, err := manager.GetUser(t.Context(), reader.ID)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}}); err != nil {
							t.Fatal(err)
						}
					case "outage":
						sessions.getErr = errors.New("private component session storage failure")
					case "cancel":
						cancel()
					case "private":
						if _, err := repo.ChangeStatus(t.Context(), post.ID, content.Mutation{ExpectedVersion: post.Version}, content.StatusPrivate); err != nil {
							t.Fatal(err)
						}
					case "config", "removed":
						input := inputFromPost(post)
						updated := c
						if change == "config" {
							updated.Title += " changed"
							input.ContentSource = componentSource(updated)
						}
						if change == "removed" {
							input.ContentSource = "<p>Component removed</p>"
						}
						if _, err := repo.Update(t.Context(), post.ID, content.Mutation{ExpectedVersion: post.Version}, input); err != nil {
							t.Fatal(err)
						}
					}
				}}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				after, err := s.articleComponents.State(t.Context(), post.ID, author, c, fmt.Sprintf("u:%d", reader.ID))
				if err != nil {
					t.Fatal(err)
				}
				fromAfter, _ := ledger.Balance(t.Context(), author)
				toAfter, _ := ledger.Balance(t.Context(), reader.ID)
				if !changed {
					t.Fatal("body boundary was not reached")
				}
				if change == "allowed" {
					if aborted || response.Code != 200 || reflect.DeepEqual(before, after) {
						t.Fatalf("authorized action failed: %d %s", response.Code, response.Body.String())
					}
					if action == "claim" && (fromAfter != fromBefore-100 || toAfter != toBefore+100 || after.Claimed != before.Claimed+1 || after.Pending != 0) {
						t.Fatal("claim did not settle exactly once")
					}
					return
				}
				if !reflect.DeepEqual(before, after) || fromBefore != fromAfter || toBefore != toAfter {
					t.Fatalf("%s/%s changed component/ledger: status=%d state_changed=%v balances=%d/%d -> %d/%d", action, change, response.Code, !reflect.DeepEqual(before, after), fromBefore, toBefore, fromAfter, toAfter)
				}
				if change == "cancel" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatal("cancelled action was not aborted")
					}
					return
				}
				want := http.StatusUnauthorized
				switch change {
				case "outage":
					want = 503
				case "private", "removed":
					want = 404
				case "config":
					want = 409
				}
				if aborted || response.Code != want {
					t.Fatalf("%s/%s status=%d want=%d aborted=%v body=%s", action, change, response.Code, want, aborted, response.Body.String())
				}
				if change == "outage" {
					if response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private component") {
						t.Fatal("session outage was not recoverable")
					}
					sessions.getErr = nil
					retry := serveContentAPI(handler, cookie, http.MethodPost, request.URL.String(), payload, map[string]string{"Content-Type": "application/json", "Origin": "https://example.test", "X-CSRF-Token": actor.CSRFToken})
					if retry.Code != 200 {
						t.Fatal("retry failed after session storage recovered", retry.Code, retry.Body.String())
					}
				}
			})
		}
	}
}

type componentRevokingCatalog struct {
	virtualcurrency.Catalog
	afterStore func()
}

func (c *componentRevokingCatalog) Store(ctx context.Context, key string) (virtualcurrency.Store, error) {
	s, err := c.Catalog.Store(ctx, key)
	if c.afterStore != nil {
		after := c.afterStore
		c.afterStore = nil
		after()
	}
	return s, err
}

type componentRevokingLedger struct {
	virtualcurrency.Store
	afterBalance func()
}

func (l *componentRevokingLedger) Balance(ctx context.Context, id int64) (int64, error) {
	b, err := l.Store.Balance(ctx, id)
	if l.afterBalance != nil {
		after := l.afterBalance
		l.afterBalance = nil
		after()
	}
	return b, err
}

func TestArticleComponentWriteRevocationAfterBusinessRead(t *testing.T) {
	for _, boundary := range []string{"currency-catalog", "currency-balance"} {
		t.Run(boundary, func(t *testing.T) {
			s, h, manager, repo, cookie, owner := newPersistentAdminTestServer(t)
			ledger, cfg := currencyHTTPStore(t, s, false)
			c := testComponent("redpacket")
			c.Mode, c.Currency, c.Amount, c.Count = "login", "main", "1.00", 2
			post := createWidgetPost(t, repo, content.PostInput{AuthorID: owner.UserID, Title: "Business read", Slug: "component-business", Status: content.StatusPublish, ContentSource: componentSource(c)})
			if _, err := ledger.Adjust(t.Context(), virtualcurrency.Adjustment{ActorID: owner.UserID, UserID: owner.UserID, Delta: 10000, ExpectedVersion: cfg.Version, RequestID: "component-business-funds", Reason: "test"}); err != nil {
				t.Fatal(err)
			}
			changed := false
			revoke := func() {
				changed = true
				if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
					t.Fatal(err)
				}
			}
			if boundary == "currency-catalog" {
				s.currencyCatalog = &componentRevokingCatalog{Catalog: s.currencyCatalog, afterStore: revoke}
			} else {
				s.currencyCatalog = virtualcurrency.NewMemoryCatalog(&componentRevokingLedger{Store: ledger, afterBalance: revoke})
			}
			url := fmt.Sprintf("https://example.test/api/v1/article-components/%d/%s", post.ID, c.ID)
			r := serveContentAPI(h, cookie, "POST", url, currencyJSON(t, map[string]any{"action": "activate", "fingerprint": c.Fingerprint()}), authenticatedAPIHeaders(owner))
			state, err := s.articleComponents.State(t.Context(), post.ID, owner.UserID, c, "u:1")
			if !changed || r.Code != 401 || err != nil || state.Active {
				t.Fatalf("stale activation after %s: reached=%v status=%d active=%v error=%v", boundary, changed, r.Code, state.Active, err)
			}
		})
	}
}

func TestArticleComponentGuestIdentitySurvivesUnrelatedLogout(t *testing.T) {
	s, h, manager, repo, ownerCookie, owner := newPersistentAdminTestServer(t)
	c := testComponent("poll")
	c.Mode = "guest"
	post := createWidgetPost(t, repo, content.PostInput{AuthorID: owner.UserID, Title: "Guest", Slug: "component-guest-authority", Status: content.StatusPublish, ContentSource: componentSource(c)})
	url := fmt.Sprintf("https://example.test/api/v1/article-components/%d/%s", post.ID, c.ID)
	get := serveContentAPI(h, ownerCookie, "GET", url, "", nil)
	var response struct {
		Token string `json:"csrf_token"`
	}
	decodeAPIResponse(t, get, &response)
	var visitor *http.Cookie
	for _, cookie := range get.Result().Cookies() {
		if cookie.Name == componentCookie {
			visitor = cookie
		}
	}
	if visitor == nil || response.Token == "" {
		t.Fatal("missing guest credentials")
	}
	r := httptest.NewRequest("POST", url, strings.NewReader(currencyJSON(t, map[string]any{"action": "vote", "value": 1, "fingerprint": c.Fingerprint()})))
	r.AddCookie(ownerCookie)
	r.AddCookie(visitor)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://example.test")
	r.Header.Set("X-CSRF-Token", response.Token)
	r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
		if err := manager.RevokeSessionContext(t.Context(), ownerCookie.Value); err != nil {
			t.Fatal(err)
		}
	}}
	w, aborted := serveWriteAuthorityRequest(t, h, r)
	if aborted || w.Code != 200 {
		t.Fatal("guest was incorrectly tied to unrelated login", w.Code, w.Body.String())
	}
	state, err := s.articleComponents.State(t.Context(), post.ID, owner.UserID, c, fmt.Sprintf("u:%d", owner.UserID))
	if err != nil || state.Total != 1 || state.Participated {
		t.Fatal("guest upgraded to account identity", state, err)
	}
}

func TestShopComponentWriteRechecksContentAfterBody(t *testing.T) {
	for _, change := range []string{"disabled", "config", "removed", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, h, _, _, cookie, owner := newPersistentAdminTestServer(t)
			backend, err := shop.NewFileBackend("")
			if err != nil {
				t.Fatal(err)
			}
			s.SetShopService(&shop.Service{Backend: backend})
			c := testComponent("poll")
			catalog := shop.InitialState().Catalog
			catalog.Enabled = true
			catalog.Products = []shop.Product{{Key: "authority", Title: "Authority", Kind: "virtual", Mode: "direct", Enabled: true, Currency: "CNY", Price: 100, Stock: 10, DescriptionSource: componentSource(c)}}
			save := func() {
				r := serveContentAPI(h, cookie, "PUT", "https://example.test/api/v1/admin/shop", currencyJSON(t, catalog), authenticatedAPIHeaders(owner))
				if r.Code != 200 {
					t.Fatal("save catalog", r.Code, r.Body.String())
				}
				var result struct {
					Catalog shop.Catalog `json:"catalog"`
				}
				decodeAPIResponse(t, r, &result)
				catalog = result.Catalog
			}
			save()
			r := httptest.NewRequest("POST", "https://example.test/api/v1/article-components/shop:authority/"+c.ID, strings.NewReader(currencyJSON(t, map[string]any{"action": "vote", "value": 1, "fingerprint": c.Fingerprint()})))
			r.AddCookie(cookie)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://example.test")
			r.Header.Set("X-CSRF-Token", owner.CSRFToken)
			r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
				switch change {
				case "disabled":
					catalog.Products[0].Enabled = false
				case "config":
					updated := c
					updated.Title += " changed"
					catalog.Products[0].DescriptionSource = componentSource(updated)
				case "removed":
					catalog.Products[0].DescriptionSource = "<p>Removed</p>"
				}
				if change != "allowed" {
					save()
				}
			}}
			w, aborted := serveWriteAuthorityRequest(t, h, r)
			state, err := s.articleComponents.State(articlewidgets.WithScope(t.Context(), "shop:authority"), 1, owner.UserID, c, fmt.Sprintf("u:%d", owner.UserID))
			want := 404
			if change == "config" {
				want = 409
			}
			if change == "allowed" {
				want = 200
			}
			if aborted || w.Code != want || err != nil || change != "allowed" && state.Total != 0 || change == "allowed" && state.Total != 1 {
				t.Fatalf("shop %s status=%d want=%d votes=%d error=%v", change, w.Code, want, state.Total, err)
			}
		})
	}
}
