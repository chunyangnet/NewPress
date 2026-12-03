package comment

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func TestCommentWriteAuthorizationAuditWait(t *testing.T) {
	s, path, c := unicodeCommentFixture(t, "file")
	ledger, err := audit.Open(filepath.Join(filepath.Dir(path), "shared-audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s.audit = ledger
	c, err = s.ChangeStatus(t.Context(), c.ID, Mutation{ExpectedVersion: c.Version}, c.Status)
	if err != nil {
		t.Fatal(err)
	}
	before := commentWriteState(t, s)
	beforeRecords := len(ledger.Records())
	document, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another fact writer retains the audit protocol lock. Its own commit is
	// allowed; the comment must recheck authority after this wait.
	entered, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	other := filepath.Join(filepath.Dir(path), "other.json")
	go func() {
		_, err := ledger.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "navigation", ObjectID: "all", Actor: "system"}, []byte("{}"), other, func() error {
			close(entered)
			<-release
			return os.WriteFile(other, []byte("{}"), 0600)
		})
		holderDone <- err
	}()
	<-entered
	released := false
	defer func() {
		if !released {
			close(release)
			<-holderDone
		}
	}()
	denied := errors.New("comment authority revoked while audit waits")
	var revoked atomic.Bool
	prepared, done := make(chan struct{}), make(chan error, 1)
	checks := 0
	ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
		checks++
		var err error
		if revoked.Load() {
			err = denied
		}
		if checks == 3 {
			close(prepared)
		}
		return err
	})
	go func() {
		_, err := s.Edit(ctx, c.ID, Mutation{ExpectedVersion: c.Version, Actor: "moderator"}, EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: "Revoked edit"})
		done <- err
	}()
	// The first audit admission check succeeds while another fact is pending.
	// Its result must be discarded after the wait or audit sequence change.
	select {
	case <-prepared:
	case <-time.After(time.Second):
		t.Fatal("comment did not prepare its candidate")
	}
	revoked.Store(true)
	close(release)
	released = true
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("comment did not finish after audit release")
	}
	if !errors.Is(err, denied) || !bytes.Equal(before, commentWriteState(t, s)) {
		t.Fatal("revoked audit waiter committed", err)
	}
	if checks != 4 {
		t.Fatal("audit waiter did not recheck authority", checks)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(document, after) {
		t.Fatal("revoked audit waiter changed document", err)
	}
	if err := s.Ready(t.Context()); err != nil {
		t.Fatal("clean authorization denial poisoned store", err)
	}
	if len(ledger.Records()) != beforeRecords+2 {
		t.Fatal("revoked comment added audit records beyond the other fact commit")
	}
	if _, err := s.Edit(t.Context(), c.ID, Mutation{ExpectedVersion: c.Version, Actor: "moderator"}, EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: "Allowed retry"}); err != nil {
		t.Fatal("authorized retry failed", err)
	}
}
