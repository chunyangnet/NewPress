package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestObjectStorageFileConflictAndUnconfirmedMoveOutcomes(t *testing.T) {
	for _, scenario := range []string{"target-created", "source-changed", "delete-response-lost"} {
		t.Run(scenario, func(t *testing.T) {
			s, handler, _, _, cookie, actor := newPersistentAdminTestServer(t)
			dav := &storageAuthorityDAV{objects: map[string]string{"assets/source.txt": "original"}}
			dav.onRead = func(method, key, _ string) {
				dav.mu.Lock()
				defer dav.mu.Unlock()
				if scenario == "target-created" && method == http.MethodGet && strings.Contains(key, "newpress-upload-") {
					dav.objects["assets/target.txt"] = "other client"
				}
				if scenario == "source-changed" && method == http.MethodGet && key == "assets/target.txt" {
					dav.objects["assets/source.txt"] = "new source"
				}
			}
			remote := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario != "delete-response-lost" || r.Method != http.MethodDelete {
					dav.ServeHTTP(w, r)
					return
				}
				// Commit the conditional delete, then lose its response on the wire.
				dav.ServeHTTP(httptest.NewRecorder(), r)
				connection, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = connection.Close()
			})
			version := configureStorageAuthorityDAV(t, s, remote)
			body, _ := json.Marshal(map[string]any{"action": "move", "profile": "test", "key": "assets/source.txt", "target_profile": "test", "target": "assets/target.txt", "expected_version": version, "expected_user_id": actor.UserID})
			request := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/plugins/object-storage/files/action", strings.NewReader(string(body)))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Origin", "https://example.test")
			request.Header.Set("X-CSRF-Token", actor.CSRFToken)
			request.AddCookie(cookie)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			var envelope struct {
				Error struct{ Code, Message string }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err, response.Body.String())
			}
			wantStatus, wantCode, wantMessage := http.StatusConflict, "storage.move_incomplete", "已停止删除"
			if scenario == "target-created" {
				wantCode, wantMessage = "storage.target_exists", "目标文件已存在"
			} else if scenario == "delete-response-lost" {
				wantStatus, wantMessage = http.StatusBadGateway, "来源删除结果未确认"
			}
			if response.Code != wantStatus || envelope.Error.Code != wantCode || !strings.Contains(envelope.Error.Message, wantMessage) {
				t.Fatalf("wrong result: %d %s", response.Code, response.Body.String())
			}
			if strings.Contains(response.Body.String(), "fixture-password") || strings.Contains(response.Body.String(), "127.0.0.1") {
				t.Fatal("raw backend details leaked")
			}
			dav.mu.Lock()
			defer dav.mu.Unlock()
			if scenario == "target-created" {
				if dav.objects["assets/target.txt"] != "other client" || dav.objects["assets/source.txt"] != "original" || dav.deletes != 0 || dav.moves != 0 {
					t.Fatal("target conflict changed original data")
				}
			} else {
				if dav.objects["assets/target.txt"] != "original" || dav.moves != 1 {
					t.Fatal("incomplete move lost its copied destination")
				}
				if scenario == "source-changed" && (dav.objects["assets/source.txt"] != "new source" || dav.deletes != 0) {
					t.Fatal("new source removed")
				}
				if scenario == "delete-response-lost" && dav.deletes != 1 {
					t.Fatal("lost response triggered an unsafe retry or rollback", dav.deletes)
				}
			}
		})
	}
}
