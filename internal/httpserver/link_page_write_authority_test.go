package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/linkpage"
)

type delayedLinkPageWriteStore struct {
	linkpage.Store
	before       func()
	beforeCommit func()
	calls        int
}

func (s *delayedLinkPageWriteStore) Apply(ctx context.Context, slug string, actor linkpage.Actor, cmd linkpage.Command, now time.Time) (linkpage.Result, error) {
	s.calls++
	runAutosaveBoundary(&s.before)
	if s.beforeCommit != nil {
		parent, checks := ctx, 0
		ctx = linkpage.WithWriteActor(ctx, func(bound context.Context) (linkpage.Actor, error) {
			checks++
			if checks == 2 {
				runAutosaveBoundary(&s.beforeCommit)
			}
			return linkpage.ResolveWriteActor(parent, actor)
		})
	}
	return s.Store.Apply(ctx, slug, actor, cmd, now)
}

func linkPageWriteFixture(t *testing.T, user int64, operation string) (*linkpage.FileStore, string, string, linkpage.Command) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "links.json")
	base, err := linkpage.NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	actor := linkpage.Actor{ID: user, Admin: true}
	settings := linkpage.Defaults()
	now := time.Now().UTC()
	_, err = base.Apply(t.Context(), "authority", actor, linkpage.Command{Action: "create", Key: "link-authority-create", ExpectedUserID: user, Settings: &settings}, now)
	if err != nil {
		t.Fatal(err)
	}
	slug := "authority"
	cmd := linkpage.Command{Action: operation, Key: "link-authority-write", ExpectedUserID: user, Version: 1}
	switch operation {
	case "create":
		slug, cmd.Version, cmd.Settings = "new-authority", 0, &settings
	case "configure":
		settings.Name = "PRIVATE-LINK-CONFIGURATION"
		cmd.Settings = &settings
	case "save_item", "replay", "delete_item":
		cmd.Action = "save_item"
		cmd.Item = &linkpage.Item{Name: "PRIVATE-LINK-ITEM", URL: "https://example.com/", Enabled: true}
		if operation != "save_item" {
			result, err := base.Apply(t.Context(), slug, actor, cmd, now)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "delete_item" {
				cmd = linkpage.Command{Action: "delete_item", Key: "link-authority-delete", ExpectedUserID: user, Version: result.Version, ItemID: result.ItemID}
			}
		}
	default:
		t.Fatal("unknown fixture operation", operation)
	}
	return base, path, slug, cmd
}

func TestLinkPageDelayedWriteAuthority(t *testing.T) {
	for _, operation := range []string{"create", "configure", "save_item", "delete_item", "replay"} {
		for _, boundary := range []string{"body", "store", "commit"} {
			for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "csrf", "module", "allowed"} {
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
					user, cookie, principal := createAndLoginTestUser(t, manager, owner, "link-writer", "link-writer@example.test", "Link writer", "administrator")
					base, path, slug, cmd := linkPageWriteFixture(t, principal.UserID, operation)
					before, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					beforeBoard, err := base.Get(t.Context(), "authority")
					if err != nil {
						t.Fatal(err)
					}
					payload, err := json.Marshal(cmd)
					if err != nil {
						t.Fatal(err)
					}
					r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-pages/"+slug, bytes.NewReader(payload))
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					r.Header.Set("Origin", "https://example.test")
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("X-CSRF-Token", principal.CSRFToken)
					changed := false
					after := func() {
						changed = true
						switch change {
						case "module":
							accountAuthorityModule(t, s, "links", false)
						case "csrf":
							r.Header.Set("X-CSRF-Token", "changed-token")
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}
					wrapped := &delayedLinkPageWriteStore{Store: base}
					s.SetLinkPageStore(wrapped)
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					} else if boundary == "commit" {
						wrapped.beforeCommit = after
					} else {
						wrapped.before = after
					}
					w, aborted := commentAuthorityServe(handler, r)
					if !changed {
						t.Fatal("write boundary not reached", w.Code)
					}
					current, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					board, err := base.Get(t.Context(), "authority")
					if err != nil {
						t.Fatal(err)
					}
					if w.Header().Get("Cache-Control") != "no-store" {
						t.Error("missing private cache policy")
					}
					if change == "allowed" {
						var result linkpage.Result
						if aborted || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Replay != (operation == "replay") || bytes.Equal(before, current) != (operation == "replay") {
							t.Fatal("authorized write/replay failed", aborted, w.Code, result)
						}
					} else {
						want := http.StatusUnauthorized
						if change == "permission" || change == "csrf" {
							want = http.StatusForbidden
						}
						if change == "module" {
							want = http.StatusNotFound
						}
						beforeJSON, _ := json.Marshal(beforeBoard)
						afterJSON, _ := json.Marshal(board)
						if !bytes.Equal(before, current) || !bytes.Equal(beforeJSON, afterJSON) {
							t.Error("revoked write changed memory, disk or receipts")
						}
						if _, err := base.Get(t.Context(), "new-authority"); err == nil {
							t.Error("revoked request created board")
						}
						if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
							t.Fatalf("revoked link write: aborted=%t status=%d want=%d", aborted, w.Code, want)
						}
					}
				})
			}
		}
	}
}
