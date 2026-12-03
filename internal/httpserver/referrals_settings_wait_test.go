package httpserver

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"newpress.local/newpress/internal/site"
)

type referralSettingsWaitRepository struct {
	entered, release chan struct{}
}

func (*referralSettingsWaitRepository) Load(context.Context) ([]byte, bool, error) {
	return nil, false, nil
}
func (*referralSettingsWaitRepository) Create(context.Context, string, []byte) (bool, error) {
	return true, nil
}
func (repo *referralSettingsWaitRepository) CompareAndSwap(ctx context.Context, _, _ string, _ []byte) (bool, error) {
	close(repo.entered)
	select {
	case <-repo.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// A settings writer can retain its mutex while waiting for a SQL connection.
// A referral transaction already holding that connection must not wait for the
// settings mutex. Retain the persistence barrier until the request responds.
func TestReferralGenerationDoesNotWaitForSettingsPersistence(t *testing.T) {
	f := newReferralAuthorityFixture(t, "generate")
	repo := &referralSettingsWaitRepository{entered: make(chan struct{}), release: make(chan struct{})}
	manager, err := site.NewManagerWithRepository(t.Context(), repo, "", f.s.siteSettings.Snapshot().Settings)
	if err != nil {
		t.Fatal(err)
	}
	f.s.siteSettings = manager
	current := manager.Snapshot()
	current.Settings.Identity.Tagline = "Settings writer is waiting"
	saved := make(chan error, 1)
	f.users.beforeWrite = func() {
		go func() {
			_, _, err := manager.Save(current.Revision, current.Settings)
			saved <- err
		}()
		<-repo.entered
	}
	type result struct {
		response *httptest.ResponseRecorder
		aborted  bool
	}
	done := make(chan result, 1)
	r := f.request(t, "generate")
	go func() {
		response, aborted := serveWriteAuthorityRequest(t, f.h, r)
		done <- result{response, aborted}
	}()
	select {
	case got := <-done:
		if got.aborted || got.response.Code != 409 {
			t.Error("busy settings should reject generation safely", got.response.Code, got.aborted)
		}
		close(repo.release)
	case <-time.After(3 * time.Second):
		t.Error("referral write waited for settings persistence while retaining its user lock or SQL connection")
		close(repo.release)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("request did not recover after settings persistence finished")
		}
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	u, err := f.m.GetUser(t.Context(), f.user.ID)
	if err != nil || len(u.Referral.Codes) != 0 {
		t.Fatal("settings contention allowed a referral change", err)
	}
}
