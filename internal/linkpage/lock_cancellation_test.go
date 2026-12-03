package linkpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func linkPageAuthorityFixture(t *testing.T, disk bool) (*FileStore, time.Time) {
	t.Helper()
	path := ""
	if disk {
		path = filepath.Join(t.TempDir(), "links.json")
	}
	s, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	settings := Defaults()
	_, err = s.Apply(t.Context(), "authority", Actor{ID: 1, Admin: true}, Command{Action: "create", Key: "authority-create-board", ExpectedUserID: 1, Settings: &settings}, now)
	if err != nil {
		t.Fatal(err)
	}
	return s, now
}
func linkPageAuthorityState(t *testing.T, s *FileStore) []byte {
	t.Helper()
	b, err := s.Get(t.Context(), "authority")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if s.path != "" {
		disk, err := os.ReadFile(s.path)
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, disk...)
	}
	return encoded
}
func linkPageWaitForLock(t *testing.T, id, method string) {
	t.Helper()
	until := time.Now().Add(time.Second)
	buf := make([]byte, 1<<20)
	for time.Now().Before(until) {
		n := runtime.Stack(buf, true)
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" [") && strings.Contains(stack, "internal/linkpage.(*FileStore)."+method+"(") && (strings.Contains(stack, "[sync.") || strings.Contains(stack, "[select]")) {
				return
			}
		}
		runtime.Gosched()
	}
	t.Fatal("request did not enter storage lock wait", method)
}

func TestLinkPageStoreWaitCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, method := range []string{"Ready", "Get", "List", "Apply"} {
			for _, phase := range []string{"already-cancelled", "cancel", "deadline", "allowed"} {
				t.Run(fmt.Sprintf("disk=%t/%s/%s", disk, method, phase), func(t *testing.T) {
					s, now := linkPageAuthorityFixture(t, disk)
					before := linkPageAuthorityState(t, s)
					s.mu.Lock()
					var release sync.Once
					unlock := func() { release.Do(s.mu.Unlock) }
					defer unlock()
					ctx, cancel := context.WithCancel(t.Context())
					if phase == "deadline" {
						cancel()
						ctx, cancel = context.WithTimeout(t.Context(), 300*time.Millisecond)
					}
					defer cancel()
					if phase == "already-cancelled" {
						cancel()
					}
					started, done := make(chan string, 1), make(chan error, 1)
					go func() {
						buf := make([]byte, 80)
						n := runtime.Stack(buf, false)
						started <- strings.Fields(string(buf[:n]))[1]
						var err error
						switch method {
						case "Ready":
							err = s.Ready(ctx)
						case "Get":
							_, err = s.Get(ctx, "authority")
						case "List":
							_, err = s.List(ctx)
						case "Apply":
							_, err = s.Apply(ctx, "authority", Actor{ID: 1, Admin: true}, Command{Action: "save_item", Key: "cancelled-link-page-write", Version: 1, ExpectedUserID: 1, Item: &Item{Name: "Queued link", URL: "https://example.com/", Enabled: true}}, now)
						}
						done <- err
					}()
					id := <-started
					if phase != "already-cancelled" {
						linkPageWaitForLock(t, id, method)
					}
					if phase == "allowed" {
						unlock()
					} else {
						if phase == "cancel" {
							cancel()
						}
						<-ctx.Done()
					}
					var err error
					select {
					case err = <-done:
					case <-time.After(200 * time.Millisecond):
						t.Error("cancelled caller still waits for lock holder")
						unlock()
						select {
						case err = <-done:
						case <-time.After(time.Second):
							t.Fatal("request did not recover after release")
						}
					}
					unlock()
					if phase == "allowed" {
						if err != nil {
							t.Fatal(err)
						}
					} else {
						if !errors.Is(err, ctx.Err()) || !bytes.Equal(before, linkPageAuthorityState(t, s)) {
							t.Fatal("cancelled request changed state", err)
						}
					}
					if err := s.Ready(t.Context()); err != nil {
						t.Fatal("cancellation leaked lock", err)
					}
				})
			}
		}
	}
}
