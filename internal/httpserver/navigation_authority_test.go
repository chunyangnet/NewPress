package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/navigation"
)

const navigationPrivateMarker = "PRIVATE-NAVIGATION-AUTHORITY"

type navigationBoundaryStore struct {
	navigation.Store
	after  map[string]func()
	fail   map[string]error
	writes int
}

func (s *navigationBoundaryStore) finish(operation string, err error) error {
	if change := s.after[operation]; change != nil {
		delete(s.after, operation)
		change()
	}
	if failure := s.fail[operation]; failure != nil {
		return failure
	}
	return err
}
func (s *navigationBoundaryStore) Snapshot(ctx context.Context) (navigation.Snapshot, error) {
	v, err := s.Store.Snapshot(ctx)
	return v, s.finish("snapshot", err)
}
func (s *navigationBoundaryStore) Get(ctx context.Context, id int64) (navigation.Menu, error) {
	v, err := s.Store.Get(ctx, id)
	return v, s.finish("get", err)
}
func (s *navigationBoundaryStore) FindCreation(ctx context.Context, key, fingerprint string) (navigation.CreationResult, error) {
	v, err := s.Store.FindCreation(ctx, key, fingerprint)
	return v, s.finish("receipt", err)
}
func (s *navigationBoundaryStore) Create(ctx context.Context, input navigation.MenuInput, actor string) (navigation.Menu, error) {
	s.writes++
	v, err := s.Store.Create(ctx, input, actor)
	return v, s.finish("create", err)
}
func (s *navigationBoundaryStore) CreateOnce(ctx context.Context, input navigation.Creation) (navigation.CreationResult, error) {
	s.writes++
	v, err := s.Store.CreateOnce(ctx, input)
	return v, s.finish("create-once", err)
}
func (s *navigationBoundaryStore) Update(ctx context.Context, id int64, m navigation.Mutation, input navigation.MenuInput) (navigation.Menu, error) {
	s.writes++
	if err := s.fail["update"]; err != nil {
		return navigation.Menu{}, s.finish("update", err)
	}
	v, err := s.Store.Update(ctx, id, m, input)
	return v, s.finish("update", err)
}
func (s *navigationBoundaryStore) ReplaceItems(ctx context.Context, id int64, m navigation.Mutation, input []navigation.ItemInput) (navigation.Menu, error) {
	s.writes++
	v, err := s.Store.ReplaceItems(ctx, id, m, input)
	return v, s.finish("items", err)
}
func (s *navigationBoundaryStore) Delete(ctx context.Context, id int64, m navigation.Mutation) error {
	s.writes++
	return s.finish("delete", s.Store.Delete(ctx, id, m))
}

type navigationBoundaryRepository struct {
	content.Repository
	after func()
	calls int
	err   error
}

func (r *navigationBoundaryRepository) ListAdmin(ctx context.Context, q content.AdminQuery) (content.AdminList, error) {
	r.calls++
	v, err := r.Repository.ListAdmin(ctx, q)
	runAutosaveBoundary(&r.after)
	if r.err != nil {
		err = r.err
	}
	return v, err
}

type navigationSecurityFixture struct {
	s       *Server
	store   *navigationBoundaryStore
	manager *auth.Manager
	users   *auth.FileUserStore
	fault   *aiGenerationFaultStore
	cookie  *http.Cookie
	actor   auth.Principal
	menu    navigation.Menu
	ctx     context.Context
	cancel  context.CancelFunc
	changed bool
}

func newNavigationSecurityFixture(t *testing.T) *navigationSecurityFixture {
	t.Helper()
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	m, users, sessions, cookie, actor := dashboardAuthorityIdentity(t, s, []string{auth.CapabilityAdminAccess, auth.CapabilityNavigationManage})
	fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
	sessions.SessionStore = fault
	menu, err := s.navigation.Create(t.Context(), navigation.MenuInput{Name: navigationPrivateMarker, Slug: "private-authority", Description: navigationPrivateMarker}, actor.Username)
	if err != nil {
		t.Fatal(err)
	}
	store := &navigationBoundaryStore{Store: s.navigation, after: map[string]func(){}, fail: map[string]error{}}
	s.navigation = store
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &navigationSecurityFixture{s: s, store: store, manager: m, users: users, fault: fault, cookie: cookie, actor: actor, menu: menu, ctx: ctx, cancel: cancel}
}

func (f *navigationSecurityFixture) change(t *testing.T, kind string) {
	t.Helper()
	f.changed = true
	if kind == "suspension" {
		u, err := f.users.GetUser(t.Context(), f.actor.UserID)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.users.UpdateUser(t.Context(), u.ID, auth.UserMutation{ExpectedVersion: u.Version}, auth.UserInput{Username: u.Username, Email: u.Email, DisplayName: u.DisplayName, Locale: u.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"dashboard-role"}})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	aiUsageChange(t, f.s, f.manager, f.users, f.fault, f.cookie, kind, "", f.cancel)
}

func (f *navigationSecurityFixture) request(t *testing.T, action, change string) *http.Request {
	t.Helper()
	method, path, body := "GET", "/api/v1/admin/navigation/menus", ""
	api := !strings.HasPrefix(action, "html-") && action != "page"
	base := path + "/" + strconv.FormatInt(f.menu.ID, 10)
	switch action {
	case "detail":
		path = base
	case "sources":
		path = "/api/v1/admin/navigation/sources"
	case "page":
		path = "/admin/navigation/"
	case "create", "create-once":
		method, body = "POST", `{"name":"`+navigationPrivateMarker+`","slug":"created-authority"}`
	case "update":
		method, path, body = "PATCH", base, `{"name":"Updated `+navigationPrivateMarker+`"}`
	case "items":
		method, path, body = "PUT", base+"/items", `{"items":[{"id":-1,"label":"`+navigationPrivateMarker+`","url":"/"}]}`
	case "delete":
		method, path = "DELETE", base
	}
	if strings.HasPrefix(action, "html-") {
		operation := strings.TrimPrefix(action, "html-")
		method, path = "POST", "/admin/navigation/"
		form := url.Values{"csrf_token": {f.actor.CSRFToken}, "action": {operation}}
		if operation != "create" {
			form.Set("id", strconv.FormatInt(f.menu.ID, 10))
			form.Set("version", strconv.FormatInt(f.menu.Version, 10))
		}
		if operation == "create" || operation == "update" {
			form.Set("name", navigationPrivateMarker)
			form.Set("slug", "created-authority")
		}
		if operation == "save_items" {
			form.Set("items_json", `[{"id":-1,"label":"`+navigationPrivateMarker+`","url":"/"}]`)
		}
		body = form.Encode()
	}
	r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body)).WithContext(f.ctx)
	r.AddCookie(f.cookie)
	if change == "fallback" {
		token, _, err := f.manager.AuthenticateContext(t.Context(), "nav-fallback", f.actor.Username, "Account password for "+f.actor.Username+" 2026")
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	}
	if method != "GET" {
		r.Header.Set("Origin", "https://example.test")
		if api {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-CSRF-Token", f.actor.CSRFToken)
		} else {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		r.Header.Set("If-Match", navigationMenuAPIETag(f.menu))
	}
	if action == "create-once" {
		r.Header.Set("Idempotency-Key", "nav-authority-creation")
	}
	return r
}

func navigationDenied(t *testing.T, f *navigationSecurityFixture, r *http.Request, w *httptest.ResponseRecorder, aborted bool, change string) {
	t.Helper()
	if !f.changed {
		t.Fatal("authorization boundary not reached")
	}
	if change == "cancel" {
		if !aborted || w.Body.Len() != 0 {
			t.Fatal("cancelled request produced output", aborted, w.Code, w.Body.String())
		}
		return
	}
	want := map[string]int{"logout": 401, "fallback": 401, "suspension": 401, "permission": 403, "outage": 503}[change]
	if !strings.HasPrefix(r.URL.Path, "/api/") && want == 401 {
		want = 303
	}
	if aborted || w.Code != want || strings.Contains(w.Body.String(), navigationPrivateMarker) || strings.Contains(w.Body.String(), "PRIVATE-SESSION-DETAIL") {
		t.Fatalf("revoked response: status=%d want=%d aborted=%v body=%.350s", w.Code, want, aborted, w.Body.String())
	}
	for _, name := range []string{"ETag", "Last-Modified", "Idempotency-Replayed"} {
		if w.Header().Get(name) != "" {
			t.Errorf("revoked response retained %s", name)
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("revoked response was cacheable")
	}
	if change == "outage" && (w.Header().Get("Retry-After") != "5" || w.Header().Get("Set-Cookie") != "") {
		t.Error("outage discarded cookie or retry policy")
	}
}

func TestNavigationAuthorityReads(t *testing.T) {
	for _, surface := range []string{"list", "list-cached", "detail", "detail-cached", "sources", "sources-cached", "page-snapshot", "page-sources"} {
		for _, change := range []string{"logout", "fallback", "permission", "suspension", "outage", "cancel", "allowed"} {
			t.Run(surface+"/"+change, func(t *testing.T) {
				t.Parallel()
				f := newNavigationSecurityFixture(t)
				action := strings.TrimSuffix(surface, "-cached")
				if strings.HasPrefix(action, "page-") {
					action = "page"
				}
				r := f.request(t, action, change)
				if strings.HasSuffix(surface, "-cached") {
					cached := httptest.NewRecorder()
					f.s.routes().ServeHTTP(cached, f.request(t, action, "allowed"))
					if cached.Code != 200 || cached.Header().Get("ETag") == "" {
						t.Fatal("cache fixture", cached.Code)
					}
					r.Header.Set("If-None-Match", cached.Header().Get("ETag"))
				}
				after := func() { f.change(t, change) }
				if action == "sources" || surface == "page-sources" {
					f.s.repository = &navigationBoundaryRepository{Repository: f.s.repository, after: after}
				} else if action == "detail" {
					f.store.after["get"] = after
				} else {
					f.store.after["snapshot"] = after
				}
				w, aborted := commentAuthorityServe(f.s.routes(), r)
				if change == "allowed" {
					want := 200
					if strings.HasSuffix(surface, "-cached") {
						want = 304
					}
					if !f.changed || aborted || w.Code != want {
						t.Fatal("authorized read failed", f.changed, aborted, w.Code)
					}
					return
				}
				navigationDenied(t, f, r, w, aborted, change)
				if repo, ok := f.s.repository.(*navigationBoundaryRepository); ok && repo.calls != 1 {
					t.Error("continued reading sources after lost authority", repo.calls)
				}
			})
		}
	}
}

func TestNavigationAuthorityMutations(t *testing.T) {
	for _, action := range []string{"create", "create-once", "update", "items", "delete", "html-create", "html-update", "html-save_items", "html-delete"} {
		for _, change := range []string{"logout", "fallback", "permission", "suspension", "outage", "cancel", "allowed"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				t.Parallel()
				f := newNavigationSecurityFixture(t)
				before, err := f.store.Store.Snapshot(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				r := f.request(t, action, change)
				after := func() { f.change(t, change) }
				if action == "delete" {
					f.store.after["get"] = after
				} else {
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
				}
				w, aborted := commentAuthorityServe(f.s.routes(), r)
				if change == "allowed" {
					if !f.changed || aborted || w.Code >= 400 || f.store.writes != 1 {
						t.Fatal("authorized mutation failed", f.changed, aborted, w.Code, f.store.writes, w.Body.String())
					}
					return
				}
				navigationDenied(t, f, r, w, aborted, change)
				current, err := f.store.Store.Snapshot(t.Context())
				if err != nil || f.store.writes != 0 || navigation.SnapshotRevision(current) != navigation.SnapshotRevision(before) {
					t.Fatal("revoked mutation entered store or changed data", f.store.writes, err)
				}
			})
		}
	}
}

func TestNavigationAuthorityReplayAndConflictReads(t *testing.T) {
	for _, boundary := range []string{"receipt-miss", "receipt-hit", "receipt-conflict", "replay-get", "conflict-get", "html-conflict-get"} {
		for _, change := range []string{"logout", "fallback", "permission", "outage", "cancel", "allowed"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				f := newNavigationSecurityFixture(t)
				action := "create-once"
				if boundary == "receipt-hit" || boundary == "replay-get" || boundary == "receipt-conflict" {
					w := httptest.NewRecorder()
					f.s.routes().ServeHTTP(w, f.request(t, action, "allowed"))
					if w.Code != 201 {
						t.Fatal(w.Code, w.Body.String())
					}
					f.store.writes = 0
				}
				if strings.Contains(boundary, "conflict-get") {
					action = "update"
					if boundary == "html-conflict-get" {
						action = "html-update"
					}
					f.store.fail["update"] = navigation.ErrVersionConflict
				}
				r := f.request(t, action, change)
				if boundary == "receipt-conflict" {
					r.Header.Set("Idempotency-Key", "nav-authority-creation")
					r.Body = io.NopCloser(strings.NewReader(`{"name":"Different","slug":"different"}`))
				}
				after := func() { f.change(t, change) }
				switch boundary {
				case "replay-get":
					f.store.after["get"] = after
				case "conflict-get", "html-conflict-get":
					f.store.after["update"] = func() { f.store.after["get"] = after }
				default:
					f.store.after["receipt"] = after
				}
				before, err := f.store.Store.Snapshot(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				w, aborted := commentAuthorityServe(f.s.routes(), r)
				if change == "allowed" {
					want := 201
					if boundary == "receipt-conflict" || boundary == "html-conflict-get" {
						want = 409
					}
					if boundary == "conflict-get" {
						want = 412
					}
					if !f.changed || aborted || w.Code != want {
						t.Fatal("allowed replay/error failed", f.changed, aborted, w.Code, w.Body.String())
					}
					return
				}
				navigationDenied(t, f, r, w, aborted, change)
				current, err := f.store.Store.Snapshot(t.Context())
				if err != nil || navigation.SnapshotRevision(current) != navigation.SnapshotRevision(before) {
					t.Fatal("revoked replay changed data", err)
				}
				wantWrites := 0
				if strings.Contains(boundary, "conflict-get") {
					wantWrites = 1
				}
				if f.store.writes != wantWrites {
					t.Error("unexpected mutation calls", f.store.writes, wantWrites)
				}
			})
		}
	}
}
