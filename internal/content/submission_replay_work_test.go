package content

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/idempotency"
)

func TestSubmissionReplaySurvivesUnavailableWriter(t *testing.T) {
	for _, action := range []string{"create", "save", "snippet_draft"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "content.json")
			r, err := NewFileRepository(path, false)
			if err != nil {
				t.Fatal(err)
			}
			u := Submission{Key: submissionDigest("original"), Fingerprint: submissionDigest("body"), Action: "create", Input: PostInput{Title: "Committed content", Slug: "committed-content"}}
			if action == "save" {
				p, e := r.Create(t.Context(), u.Input)
				if e != nil {
					t.Fatal(e)
				}
				u.Action, u.PostID, u.Version = "save", p.ID, p.Version
				u.Input.Title = "Committed update"
			} else if action == "snippet_draft" {
				a, _, _, draft := draftFixture(t, r)
				u = draftConfirm(t, r, draft, a)
			}
			original, err := r.Submit(t.Context(), u)
			if err != nil {
				t.Fatal(err)
			}
			r, err = NewFileRepository(path, false)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path+".bak", 0700); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				again, err := r.Submit(t.Context(), u)
				if err != nil || !again.Replayed || !reflect.DeepEqual(again.Receipt, original.Receipt) {
					t.Errorf("committed replay depended on new disk writes: %+v %v", again, err)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil || string(before) != string(after) {
				t.Fatal("confirmation changed content bytes", err)
			}
			other := Submission{Key: submissionDigest("new request"), Fingerprint: submissionDigest("new body"), Action: "create", Input: PostInput{Title: "New content must still fail"}}
			if _, err := r.Submit(t.Context(), other); err == nil {
				t.Fatal("new submission bypassed the unavailable durable writer")
			}
		})
	}
}

func TestSubmissionReplayKeepsFileIntegrityAndAuthority(t *testing.T) {
	for _, scenario := range []string{"foreign_bytes", "missing_primary", "fingerprint", "snippet_permission", "snippet_removed"} {
		t.Run(scenario, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "content.json")
			r, err := NewFileRepository(path, false)
			if err != nil {
				t.Fatal(err)
			}
			a, _, _, draft := draftFixture(t, r)
			u := draftConfirm(t, r, draft, a)
			result, err := r.Submit(t.Context(), u)
			if err != nil {
				t.Fatal(err)
			}
			var want error
			switch scenario {
			case "foreign_bytes":
				b, _ := os.ReadFile(path)
				if err := os.WriteFile(path, append(b, '\n'), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing_primary":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "fingerprint":
				u.SnippetDraft = nil
				u.Fingerprint = submissionDigest("different body")
				want = idempotency.ErrConflict
			case "snippet_permission":
				guard := *u.SnippetDraft
				guard.Access.WriteOwn, guard.Access.Manage = false, false
				u.SnippetDraft = &guard
				want = ErrSnippetPermission
			case "snippet_removed":
				p, e := r.ChangeStatus(t.Context(), result.Receipt.PostID, Mutation{ExpectedVersion: 1}, StatusTrash)
				if e != nil {
					t.Fatal(e)
				}
				if _, e := r.BulkChangeStatus(t.Context(), BulkStatusChange{Status: StatusTrash, Delete: true, Items: []BulkMutation{{ID: p.ID, ExpectedVersion: p.Version}}}); e != nil {
					t.Fatal(e)
				}
				want = ErrSubmissionResultUnavailable
			}
			_, err = r.Submit(t.Context(), u)
			if err == nil || want != nil && !errors.Is(err, want) {
				t.Fatalf("replay bypassed %s: %v; want %v", scenario, err, want)
			}
		})
	}
}

func TestSubmissionWaitCancellation(t *testing.T) {
	for _, kind := range []string{"memory", "file", "file_inner"} {
		for _, action := range []string{"lookup", "submit", "ready", "create"} {
			if kind == "memory" && action == "ready" || kind == "file_inner" && action != "lookup" || kind == "memory" && action == "create" {
				continue
			}
			t.Run(kind+"/"+action, func(t *testing.T) {
				memory := NewMemoryRepository(false)
				var repo Repository = memory
				var lock sync.Locker = &memory.mu
				var file *FileRepository
				if kind != "memory" {
					var err error
					file, err = NewFileRepository(filepath.Join(t.TempDir(), "content.json"), false)
					if err != nil {
						t.Fatal(err)
					}
					repo, lock = file, &file.mu
					if kind == "file_inner" {
						lock = &file.state.mu
					}
				}
				u := Submission{Key: submissionDigest("wait"), Fingerprint: submissionDigest("body"), Action: "create", Input: PostInput{Title: "Cancelled write"}}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				lock.Lock()
				started, done := make(chan struct{}), make(chan error, 1)
				go func() {
					close(started)
					var err error
					switch action {
					case "lookup":
						_, err = repo.FindSubmission(ctx, u.Key, u.Fingerprint)
					case "submit":
						_, err = repo.Submit(ctx, u)
					case "ready":
						err = file.Ready(ctx)
					case "create":
						_, err = repo.Create(ctx, u.Input)
					}
					done <- err
				}()
				<-started
				// Observe the actual blocked call, including on the old sync.RWMutex
				// implementation; a started goroutine alone is not queue admission.
				deadline := time.Now().Add(2 * time.Second)
				for {
					stack := make([]byte, 1<<20)
					n := runtime.Stack(stack, true)
					queued := false
					for _, g := range strings.Split(string(stack[:n]), "\n\n") {
						if strings.Contains(g, "TestSubmissionWaitCancellation.func1.1") &&
							(strings.Contains(g, "sync.(*RWMutex).") || strings.Contains(g, "semaphore.(*Weighted).Acquire")) {
							queued = true
							break
						}
					}
					if queued {
						break
					}
					if time.Now().After(deadline) {
						cancel()
						lock.Unlock()
						<-done
						t.Fatal("request did not reach the contended lock")
					}
					runtime.Gosched()
				}
				cancel()
				select {
				case err := <-done:
					lock.Unlock()
					if !errors.Is(err, context.Canceled) {
						t.Fatal("cancellation identity lost", err)
					}
				case <-time.After(200 * time.Millisecond):
					lock.Unlock()
					<-done
					t.Fatal("cancelled request waited for the holder to release its lock")
				}
				all, err := repo.ListAdmin(t.Context(), AdminQuery{Limit: 1})
				if err != nil || all.Total != 0 {
					t.Fatal("cancelled write changed content", all.Total, err)
				}
			})
		}
	}
}
