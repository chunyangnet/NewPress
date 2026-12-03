package comment

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func TestCommentWriteAuthorization(t *testing.T) {
	for _, mode := range []string{"volatile", "file"} {
		for _, operation := range []string{"create", "create-once", "edit", "restore", "reply", "status", "bulk", "delete"} {
			for _, boundary := range []string{"waiting", "commit", "allowed", "after-commit-gate"} {
				t.Run(mode+"/"+operation+"/"+boundary, func(t *testing.T) {
					s, path, c := unicodeCommentFixture(t, mode)
					var ledger *audit.Ledger
					var records []audit.Record
					if mode == "file" {
						var err error
						ledger, err = audit.Open(filepath.Join(filepath.Dir(path), "write-authority.jsonl"))
						if err != nil {
							t.Fatal(err)
						}
						s.audit = ledger
						c, err = s.ChangeStatus(t.Context(), c.ID, Mutation{ExpectedVersion: c.Version}, c.Status)
						if err != nil {
							t.Fatal(err)
						}
						records = ledger.Records()
					}
					before := commentWriteState(t, s)
					var document []byte
					if path != "" {
						var err error
						document, err = os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
					}
					denied := errors.New("original comment authority revoked")
					var revoked atomic.Bool
					checks, finalCheck := 0, 2
					if operation == "create-once" {
						finalCheck = 3 // Receipt admission, create admission, final commit.
					}
					if ledger != nil {
						finalCheck++ // Admission before entering the shared audit protocol.
					}
					ctx := WithWriteAuthorization(t.Context(), func(context.Context) error {
						checks++
						if revoked.Load() || boundary == "commit" && checks == finalCheck {
							return denied
						}
						if boundary == "after-commit-gate" && checks == finalCheck {
							// This successful final gate admits the commit. A later
							// authorization loss must not discard a committed result.
							revoked.Store(true)
						}
						return nil
					})
					var empty bool
					var err error
					if boundary == "waiting" {
						observed := &stateObservedContext{Context: ctx, entered: make(chan struct{})}
						s.mu.Lock()
						done := make(chan struct{})
						go func() {
							empty, err = commentCancelledMutation(observed, s, c, operation)
							close(done)
						}()
						select {
						case <-observed.entered:
						case <-time.After(time.Second):
							s.mu.Unlock()
							<-done
							t.Fatal("write did not enter lock acquisition")
						}
						revoked.Store(true)
						s.mu.Unlock()
						select {
						case <-done:
						case <-time.After(2 * time.Second):
							t.Fatal("write remained blocked after release")
						}
					} else {
						empty, err = commentCancelledMutation(ctx, s, c, operation)
					}
					success := boundary == "allowed" || boundary == "after-commit-gate"
					after := commentWriteState(t, s)
					if success {
						if err != nil || checks != finalCheck || bytes.Equal(before, after) {
							t.Fatal("authorized commit lost", checks, finalCheck, err)
						}
					} else {
						wantChecks := finalCheck
						if boundary == "waiting" {
							wantChecks = 1
						}
						if !errors.Is(err, denied) || !empty || checks != wantChecks || !bytes.Equal(before, after) {
							t.Fatal("revoked write changed state or lost denial", checks, wantChecks, empty, err)
						}
						if ledger != nil && !reflect.DeepEqual(records, ledger.Records()) {
							t.Fatal("revoked write appended audit records")
						}
					}
					if path != "" {
						stored, err := os.ReadFile(path)
						if err != nil || !success && !bytes.Equal(document, stored) {
							t.Fatal("revoked write changed file", err)
						}
						reopened, err := NewFileStore(path, false, ledger)
						if err != nil || !bytes.Equal(after, commentWriteState(t, reopened)) {
							t.Fatal("committed memory and disk diverged", err)
						}
					}
					if !success {
						if _, err := commentCancelledMutation(t.Context(), s, c, operation); err != nil {
							t.Fatal("authorized retry failed", err)
						}
					}
				})
			}
		}
	}
}

func TestCommentWriteAuthorizationNoopAndReplay(t *testing.T) {
	for _, mode := range []string{"volatile", "file"} {
		for _, operation := range []string{"noop-edit", "receipt-replay"} {
			t.Run(mode+"/"+operation, func(t *testing.T) {
				s, _, c := unicodeCommentFixture(t, mode)
				request := submissionFixture("write-authority-replay")
				if _, err := s.CreateOnce(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				before := commentWriteState(t, s)
				denied := errors.New("write authorization unavailable")
				ctx := WithWriteAuthorization(t.Context(), func(context.Context) error { return denied })
				var err error
				if operation == "noop-edit" {
					var value Comment
					value, err = s.Edit(ctx, c.ID, Mutation{ExpectedVersion: c.Version, Actor: "editor"}, EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: c.ContentSource})
					if value != (Comment{}) {
						t.Error("revoked no-op returned comment")
					}
				} else {
					var value SubmissionResult
					value, err = s.CreateOnce(ctx, request)
					if value != (SubmissionResult{}) {
						t.Error("revoked replay returned receipt")
					}
				}
				if !errors.Is(err, denied) || !bytes.Equal(before, commentWriteState(t, s)) {
					t.Fatal("no-op/replay bypassed original authority", err)
				}
			})
		}
	}
}
