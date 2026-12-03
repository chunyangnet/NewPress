package httpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

const linkPageReadMarker = "PRIVATE-LINK-READ"

type linkPageReadSnapshotStore struct {
	linkpage.Store
	after func()
}

func (s *linkPageReadSnapshotStore) Get(ctx context.Context, slug string) (linkpage.Board, error) {
	b, err := s.Store.Get(ctx, slug)
	runAutosaveBoundary(&s.after)
	return b, err
}
func (s *linkPageReadSnapshotStore) List(ctx context.Context) ([]linkpage.Board, error) {
	b, err := s.Store.List(ctx)
	runAutosaveBoundary(&s.after)
	return b, err
}

func linkPageReadFixture(t *testing.T, s *Server, owner auth.Principal, media bool) (*linkpage.FileStore, linkpage.Item, []byte) {
	t.Helper()
	base, err := linkpage.NewFileStore("")
	if err != nil {
		t.Fatal(err)
	}
	actor := linkpage.Actor{ID: owner.UserID, Admin: true}
	settings := linkpage.Defaults()
	settings.Name = linkPageReadMarker + "-BOARD"
	now := time.Now().UTC()
	if _, err = base.Apply(t.Context(), "read-authority", actor, linkpage.Command{Action: "create", Key: "link-read-create", ExpectedUserID: owner.UserID, Settings: &settings}, now); err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	item := linkpage.Item{Name: linkPageReadMarker + "-ITEM", URL: "https://example.com/", Enabled: true, Logo: base64.StdEncoding.EncodeToString(encoded.Bytes())}
	if media {
		item.Logo = ""
		item.LogoURL = "/media/41/PRIVATE-LINK-READ.png"
	}
	result, err := base.Apply(t.Context(), "read-authority", actor, linkpage.Command{Action: "save_item", Key: "link-read-item", ExpectedUserID: owner.UserID, Version: 1, Item: &item}, now)
	if err != nil {
		t.Fatal(err)
	}
	board, err := base.Get(t.Context(), "read-authority")
	if err != nil {
		t.Fatal(err)
	}
	item = board.Items[0]
	if item.ID != result.ItemID {
		t.Fatal("fixture item missing")
	}
	s.SetLinkPageStore(base)
	data, err := linkpage.DecodeLogo(item.Logo)
	if !media && err != nil {
		t.Fatal(err)
	}
	return base, item, data
}

func linkPageReadPath(endpoint string, item int64) string {
	return map[string]string{"directory": "/links/", "page": "/links/read-authority/", "admin-directory": "/admin/features/links/", "admin-board": "/admin/features/links/?edit=read-authority", "admin-item": fmt.Sprintf("/admin/features/links/?edit=read-authority&item=%d", item), "icon": fmt.Sprintf("/links/read-authority/icons/%d", item), "media-icon": fmt.Sprintf("/links/read-authority/icons/%d", item)}[endpoint]
}

func linkPageReadChange(t *testing.T, s *Server, base *linkpage.FileStore, owner auth.Principal, item linkpage.Item, change string) {
	t.Helper()
	if change == "module" {
		accountAuthorityModule(t, s, "links", false)
		return
	}
	b, err := base.Get(t.Context(), "read-authority")
	if err != nil {
		t.Fatal(err)
	}
	cmd := linkpage.Command{Action: "configure", Key: "link-read-change", ExpectedUserID: owner.UserID, Version: b.Version, Settings: &b.Settings}
	if change == "board-hidden" {
		b.Settings.Enabled = false
	} else {
		item.Enabled = false
		cmd.Action, cmd.Settings, cmd.Item = "save_item", nil, &item
	}
	if _, err := base.Apply(t.Context(), b.Slug, linkpage.Actor{ID: owner.UserID, Admin: true}, cmd, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

func TestLinkPageReadRechecksAfterSnapshot(t *testing.T) {
	for _, endpoint := range []string{"directory", "page", "admin-directory", "admin-board", "admin-item", "icon", "media-icon"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "board-hidden", "item-hidden", "allowed"} {
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
				user, cookie, _ := createAndLoginTestUser(t, manager, owner, "link-reader", "link-reader@example.test", "Link reader", "administrator")
				base, item, png := linkPageReadFixture(t, s, owner, endpoint == "media-icon")
				changed := false
				s.SetLinkPageStore(&linkPageReadSnapshotStore{Store: base, after: func() {
					changed = true
					switch change {
					case "module", "board-hidden", "item-hidden":
						linkPageReadChange(t, s, base, owner, item, change)
					default:
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}})
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+linkPageReadPath(endpoint, item.ID), nil)
				r.AddCookie(cookie)
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("snapshot not reached", w.Code)
				}
				want := map[string]int{"logout": 401, "logout-with-fallback": 401, "suspension": 401, "permission": 403, "module": 404, "board-hidden": 409, "item-hidden": 409, "allowed": 200}[change]
				if endpoint == "media-icon" && change == "allowed" {
					want = 307
				}
				if aborted || w.Code != want {
					t.Error("read authority response", aborted, w.Code, want)
				}
				if change == "allowed" {
					switch endpoint {
					case "icon":
						if !bytes.Equal(w.Body.Bytes(), png) {
							t.Error("allowed icon differs")
						}
					case "media-icon":
						if w.Header().Get("Location") != item.LogoURL {
							t.Error("allowed redirect missing")
						}
					default:
						if !strings.Contains(w.Body.String(), linkPageReadMarker) {
							t.Error("allowed view missing")
						}
					}
				} else if strings.Contains(w.Body.String(), linkPageReadMarker) || w.Header().Get("Location") != "" || endpoint == "icon" && bytes.Equal(w.Body.Bytes(), png) {
					t.Error("stale content or redirect exposed")
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("missing private cache policy", w.Header().Get("Cache-Control"))
				}
			})
		}
	}
}

func TestLinkPageReadAnonymousChanges(t *testing.T) {
	for _, endpoint := range []string{"directory", "page", "icon", "media-icon"} {
		for _, change := range []string{"module", "board-hidden", "item-hidden", "allowed"} {
			t.Run(endpoint+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, _, owner := newPersistentAdminTestServer(t)
				base, item, png := linkPageReadFixture(t, s, owner, endpoint == "media-icon")
				changed := false
				s.SetLinkPageStore(&linkPageReadSnapshotStore{Store: base, after: func() {
					changed = true
					if change != "allowed" {
						linkPageReadChange(t, s, base, owner, item, change)
					}
				}})
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+linkPageReadPath(endpoint, item.ID), nil)
				w, aborted := commentAuthorityServe(handler, r)
				want := 409
				if change == "allowed" {
					want = 200
					if endpoint == "media-icon" {
						want = 307
					}
				} else if change == "module" {
					want = 404
				}
				if !changed || aborted || w.Code != want {
					t.Error("anonymous stale response", changed, aborted, w.Code, want)
				}
				if change != "allowed" && (strings.Contains(w.Body.String(), linkPageReadMarker) || w.Header().Get("Location") != "" || endpoint == "icon" && bytes.Equal(w.Body.Bytes(), png)) {
					t.Error("anonymous content exposed")
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("missing no-store")
				}
			})
		}
	}
}
