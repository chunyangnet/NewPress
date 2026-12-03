package httpserver

import (
	"bytes"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/site"
)

func TestInvitationSettingsWaitBoundaries(t *testing.T) {
	for _, scenario := range []string{"issue-body", "issue-store", "list-revoked", "list-allowed"} {
		t.Run(scenario, func(t *testing.T) {
			operation := "issue"
			if strings.HasPrefix(scenario, "list-") {
				operation = "list"
			}
			f := newInvitationAuthorityFixture(t, operation)
			repo := &referralSettingsWaitRepository{entered: make(chan struct{}), release: make(chan struct{})}
			manager, err := site.NewManagerWithRepository(t.Context(), repo, "", f.s.siteSettings.Snapshot().Settings)
			if err != nil {
				t.Fatal(err)
			}
			f.s.siteSettings = manager
			current := manager.Snapshot()
			current.Settings.Identity.Tagline = "Invitation settings save barrier"
			before, err := os.ReadFile(f.userPath)
			if err != nil {
				t.Fatal(err)
			}
			journal, err := os.ReadFile(f.journal)
			if err != nil {
				t.Fatal(err)
			}
			saved := make(chan error, 1)
			startSave := func() {
				go func() { _, _, err := manager.Save(current.Revision, current.Settings); saved <- err }()
				<-repo.entered
			}
			r := f.request(t, operation)
			if scenario == "issue-body" {
				r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: startSave}
			} else if operation == "issue" {
				f.users.beforeWrite = startSave
			} else {
				f.users.afterList = startSave
			}
			var once sync.Once
			release := func() { once.Do(func() { close(repo.release) }) }
			defer release()
			done := startRegistrationWaitRequest(t, f.h, r)
			select {
			case <-repo.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("settings writer never started")
			}
			if operation == "list" {
				deadline := time.Now().Add(3 * time.Second)
				parked := false
				for time.Now().Before(deadline) {
					buf := make([]byte, 1<<20)
					for _, stack := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
						waiting := strings.Contains(stack, "sync.runtime_SemacquireRWMutexR") || strings.Contains(stack, "(*Weighted).Acquire(")
						if strings.Contains(stack, "(*Server).adminInvitations(") && strings.Contains(stack, "(*Manager).Snapshot") && waiting {
							parked = true
							break
						}
					}
					if parked {
						break
					}
					time.Sleep(time.Millisecond)
				}
				if !parked {
					t.Fatal("invitation list did not reach the actual settings read wait")
				}
				if scenario == "list-revoked" {
					if err := f.m.RevokeSessionContext(t.Context(), f.cookie.Value); err != nil {
						t.Fatal(err)
					}
				}
				release()
			}
			var result registrationWaitResult
			select {
			case result = <-done:
				release()
			case <-time.After(3 * time.Second):
				t.Error("invitation issuance waited for settings persistence while holding store resources")
				release()
				result = registrationWaitResponse(t, done)
			}
			if err := <-saved; err != nil {
				t.Fatal(err)
			}
			want := http.StatusConflict
			if scenario == "list-revoked" {
				want = http.StatusUnauthorized
			}
			if scenario == "list-allowed" {
				want = http.StatusOK
			}
			if result.aborted || result.response.Code != want {
				t.Errorf("status=%d want=%d aborted=%v", result.response.Code, want, result.aborted)
			}
			if want != http.StatusOK && strings.Contains(result.response.Body.String(), "private-invitee") {
				t.Error("rejected request exposed invitee")
			}
			after, err := os.ReadFile(f.userPath)
			if err != nil {
				t.Fatal(err)
			}
			afterJournal, err := os.ReadFile(f.journal)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) || !bytes.Equal(journal, afterJournal) || len(f.mail.messages) != 0 {
				t.Error("settings wait allowed invitation mutation or delivery")
			}
		})
	}
}
