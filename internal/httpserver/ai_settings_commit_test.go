package httpserver

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/auth"
)

func TestAISettingsSaveRechecksPreparedFile(t *testing.T) {
	for _, change := range []string{"cancel", "logout", "outage", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, _, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
			path, body := aiAdminAuthoritySettings(t, s)
			before := s.aiSettings.Snapshot()
			disk, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reached := false
			boundary := func(int) {
				files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
				if err != nil {
					t.Fatal(err)
				}
				if len(files) == 0 {
					return
				}
				reached = true
				sessions.afterTouch = nil
				sessions.beforeGet = nil
				switch change {
				case "cancel":
					cancel()
				case "logout":
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				case "outage":
					sessions.getErr = auth.ErrSessionUnavailable
				}
			}
			if change == "logout" || change == "outage" {
				sessions.beforeGet = boundary
			} else {
				sessions.afterTouch = boundary
			}
			r := aiAdminAuthorityRequest(http.MethodPost, "settings", cookie, actor, ctx, body)
			w, aborted := serveWriteAuthorityRequest(t, s.captureSiteTime(s.sessionState(http.HandlerFunc(s.adminAISettingsSave))), r)
			after, err := os.ReadFile(path)
			if !reached || err != nil {
				t.Fatal("final persistence authority boundary was not reached", reached, err)
			}
			if change == "cancel" {
				if !aborted || w.Body.Len() != 0 || !bytes.Equal(disk, after) || s.aiSettings.Snapshot().Revision != before.Revision {
					t.Fatal("cancelled prepared write committed", w.Code, aborted)
				}
			} else if change != "allowed" {
				want := map[string]int{"logout": 401, "outage": 503}[change]
				if aborted || w.Code != want || !bytes.Equal(disk, after) || s.aiSettings.Snapshot().Revision != before.Revision {
					t.Fatal("lost authority committed prepared settings", w.Code, aborted)
				}
			} else if aborted || w.Code != http.StatusOK || bytes.Equal(disk, after) || s.aiSettings.Snapshot().Revision == before.Revision {
				t.Fatal("authorized settings write did not commit", w.Code, aborted)
			}
			files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
			if err != nil || len(files) != 0 {
				t.Fatal("settings write retained temporary credential file", files, err)
			}
		})
	}
}
