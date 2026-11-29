package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/update"
)

func TestUpdateHistoryAPIAuthenticatesAndProtectsBackups(t *testing.T) {
	s, handler, users, _, cookie, owner := newPersistentAdminTestServer(t)
	root := t.TempDir()
	m, err := update.New(root, "1.0.0", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s.SetUpdates(m)
	_, editor, principal := createAndLoginTestUser(t, users, owner, "history-editor", "history-editor@example.test", "Editor", "editor")
	const origin = "https://example.test"
	const endpoint = origin + "/api/v1/admin/updates/history"
	for _, c := range []*http.Cookie{nil, editor} {
		w := serveCookieRequest(handler, "GET", endpoint, c, nil)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := serveCookieRequest(handler, "GET", endpoint, cookie, nil)
	var h update.History
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &h) != nil || h.Policy.Backups != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		csrf   string
		want   int
	}{{nil, "", 401}, {editor, principal.CSRFToken, 403}, {cookie, "", 403}} {
		r := httptest.NewRequest("POST", endpoint+"/cleanup", strings.NewReader(`{}`))
		if tc.cookie != nil {
			r.AddCookie(tc.cookie)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", tc.csrf)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = serveAdminCommentAPI(handler, cookie, owner.CSRFToken, "PUT", endpoint+"/policy", fmt.Sprintf(`{"revision":%q,"backups":2,"releases":2}`, h.Revision), "", origin)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := strings.Repeat("a", 32)
	archive := filepath.Join(root, "backup-"+id+".zip")
	os.WriteFile(archive, []byte("keep"), 0600)
	w = serveAdminCommentAPI(handler, cookie, owner.CSRFToken, "POST", endpoint+"/cleanup", fmt.Sprintf(`{"id":%q}`, "backup:"+id), "", origin)
	if w.Code != 422 {
		t.Fatal("latest backup deletion", w.Code, w.Body.String())
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal("protected backup deleted")
	}
	w = serveAdminCommentAPI(handler, cookie, owner.CSRFToken, "POST", endpoint+"/cleanup", `{"id":"../../outside"}`, "", origin)
	if w.Code != 422 {
		t.Fatal("accepted path", w.Code)
	}
}
