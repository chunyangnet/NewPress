package audit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/community"
	"newpress.local/newpress/internal/navigation"
)

type auditWaitFixture struct {
	path string
	run  func(context.Context) error
	read func(context.Context) error
}

func newAuditWaitFixture(t *testing.T, dir string, ledger *audit.Ledger, operation, passwordHash string) auditWaitFixture {
	t.Helper()
	f := auditWaitFixture{path: filepath.Join(dir, "fact.json")}
	switch {
	case strings.HasPrefix(operation, "comment-"):
		s, err := comment.NewFileStore(f.path, false, ledger)
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.Create(t.Context(), comment.CreateInput{PostID: 1, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Kept body", Status: comment.StatusApproved})
		if err != nil {
			t.Fatal(err)
		}
		f.read = func(ctx context.Context) error { _, err := s.Get(ctx, c.ID); return err }
		f.run = s.Ready
		if operation != "comment-ready" {
			f.run = func(ctx context.Context) error {
				if operation == "comment-guarded" {
					ctx = comment.WithWriteAuthorization(ctx, func(ctx context.Context) error { return ctx.Err() })
				}
				_, err := s.Edit(ctx, c.ID, comment.Mutation{ExpectedVersion: c.Version, Actor: "moderator"}, comment.EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: "Changed body"})
				return err
			}
		}
	case strings.HasPrefix(operation, "users-"):
		s, err := auth.NewFileUserStore(f.path, ledger)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
			t.Fatal(err)
		}
		input := auth.UserInput{Username: "audit-reader", Email: "reader@example.test", DisplayName: "Reader", RoleSlugs: []string{"subscriber"}}
		u, err := s.CreateUser(t.Context(), auth.UserMutation{Actor: "test"}, input, passwordHash)
		if err != nil {
			t.Fatal(err)
		}
		f.read = func(ctx context.Context) error { _, err := s.GetUser(ctx, u.ID); return err }
		f.run = func(ctx context.Context) error {
			switch operation {
			case "users-ready":
				return s.Ready(ctx)
			case "users-update":
				input.DisplayName = "Updated"
				_, err = s.UpdateUser(ctx, u.ID, auth.UserMutation{ExpectedVersion: u.Version}, input)
			case "users-create":
				input.Username, input.Email = "second-reader", "second@example.test"
				_, err = s.CreateUser(ctx, auth.UserMutation{}, input, passwordHash)
			case "users-password":
				_, err = s.UpdateUserPassword(ctx, u.ID, auth.UserMutation{ExpectedVersion: u.Version}, passwordHash)
			case "users-login":
				err = s.RecordUserLogin(ctx, u.ID, time.Now().UTC())
			case "users-profile":
				_, err = s.UpdateProfile(ctx, u.ID, auth.UserMutation{ExpectedVersion: u.Version}, auth.ProfileInput{DisplayName: "Changed profile", Locale: "en-US"})
			case "users-oauth":
				_, err = s.UpdateOAuthBinding(ctx, u.ID, u.Version, "github", strings.Repeat("a", 64))
			case "users-roles":
				err = s.EnsureRoles(ctx, []auth.Role{{Slug: "extra", Name: "Extra", Capabilities: []string{auth.CapabilityProfileWriteOwn}}})
			case "users-access":
				_, token, tokenErr := auth.NewAccessToken(auth.AccessInvite, "invite@example.test", time.Now().UTC())
				if tokenErr != nil {
					return tokenErr
				}
				err = s.IssueAccess(ctx, token, "test")
			case "users-codes":
				_, err = s.MutateRegistrationCodes(ctx, auth.RegistrationCodeMutation{Action: "create", Codes: []string{"AUDIT-CANCEL"}, Rules: auth.RegistrationCodeRules{Enabled: true, MaxUses: 3}}, "test", time.Now().UTC())
			default:
				return fmt.Errorf("unknown user operation %s", operation)
			}
			return err
		}
	case strings.HasPrefix(operation, "navigation-"):
		s, err := navigation.NewFileStore(f.path, false, ledger)
		if err != nil {
			t.Fatal(err)
		}
		m, err := s.Create(t.Context(), navigation.MenuInput{Name: "Original", Slug: "original"}, "test")
		if err != nil {
			t.Fatal(err)
		}
		f.read = func(ctx context.Context) error { _, err := s.Get(ctx, m.ID); return err }
		f.run = s.Ready
		if operation == "navigation-update" {
			f.run = func(ctx context.Context) error {
				_, err := s.Update(ctx, m.ID, navigation.Mutation{ExpectedVersion: m.Version, Actor: "test"}, navigation.MenuInput{Name: "Changed", Slug: m.Slug})
				return err
			}
		}
	case strings.HasPrefix(operation, "community-"):
		s, err := community.NewFileStore(f.path, ledger)
		if err != nil {
			t.Fatal(err)
		}
		actor, now := community.Actor{ID: 1, Admin: true}, time.Now().UTC()
		_, err = s.Apply(t.Context(), "audit", actor, community.Command{Action: "create", Key: "audit-create-0001", Name: "Audit", JoinPolicy: "open", Visibility: "public", OwnerID: 1}, now)
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.Get(t.Context(), "audit")
		if err != nil {
			t.Fatal(err)
		}
		f.read = func(ctx context.Context) error { _, err := s.Get(ctx, "audit"); return err }
		switch operation {
		case "community-ready":
			f.run = s.Ready
		case "community-apply":
			f.run = func(ctx context.Context) error {
				_, err := s.Apply(ctx, "audit", actor, community.Command{Action: "topic", Key: "audit-topic-00001", Version: c.Version, Title: "Topic", Body: "New body", Kind: "discussion"}, now)
				return err
			}
		case "community-activity":
			f.run = func(ctx context.Context) error { _, err := s.PendingActivity(ctx, now, 10); return err }
		case "community-paging":
			f.run = func(ctx context.Context) error { _, err := s.PendingActivityAfter(ctx, now, 10, ""); return err }
		case "community-ack":
			f.run = func(ctx context.Context) error { return s.AckActivity(ctx, "missing") }
		}
	case operation == "ledger-list":
		f.path = ""
		f.run = func(ctx context.Context) error { _, err := ledger.List(ctx, audit.Query{}); return err }
		f.read = func(context.Context) error { _ = ledger.Records(); return nil }
	default:
		t.Fatal("unknown operation", operation)
	}
	return f
}

func TestSharedAuditCancellation(t *testing.T) {
	hash, err := auth.HashPassword("Shared audit cancellation fixture")
	if err != nil {
		t.Fatal(err)
	}
	operations := []string{"comment-ready", "comment-update", "comment-guarded", "users-ready", "users-update", "users-create", "users-password", "users-login", "users-profile", "users-oauth", "users-roles", "users-access", "users-codes", "navigation-ready", "navigation-update", "community-ready", "community-apply", "community-activity", "community-paging", "community-ack", "ledger-list"}
	for _, operation := range operations {
		for _, outcome := range []string{"cancel", "deadline", "allowed"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				dir := t.TempDir()
				ledger, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				f := newAuditWaitFixture(t, dir, ledger, operation, hash)
				var before []byte
				if f.path != "" {
					before, err = os.ReadFile(f.path)
					if err != nil {
						t.Fatal(err)
					}
				}
				records := len(ledger.Records())
				entered, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				go func() {
					other := filepath.Join(dir, "other.json")
					_, err := ledger.ApplyFile("wait_fixture", audit.Event{Action: "fixture.updated", ObjectType: "fixture", ObjectID: "1", Actor: "system"}, []byte("{}"), other, func() error { close(entered); <-release; return os.WriteFile(other, []byte("{}"), 0600) })
					holderDone <- err
				}()
				<-entered
				held := true
				unlock := func() {
					if held {
						close(release)
						held = false
						if err := <-holderDone; err != nil {
							t.Error(err)
						}
					}
				}
				defer unlock()
				ctx, cancel := context.WithCancel(t.Context())
				if outcome == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), time.Second)
				}
				defer cancel()
				started, done := make(chan string, 1), make(chan error, 1)
				go func() {
					buf := make([]byte, 80)
					n := runtime.Stack(buf, false)
					started <- strings.Fields(string(buf[:n]))[1]
					done <- f.run(ctx)
				}()
				id := <-started
				waiting := false
				until := time.Now().Add(800 * time.Millisecond)
				for time.Now().Before(until) {
					buf := make([]byte, 1<<20)
					n := runtime.Stack(buf, true)
					for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
						if strings.HasPrefix(stack, "goroutine "+id+" [") && strings.Contains(stack, "newpress.local/newpress/internal/audit.") && (strings.Contains(stack, "[sync.Mutex.Lock]") || strings.Contains(stack, "[select]")) {
							waiting = true
							break
						}
					}
					if waiting {
						break
					}
					runtime.Gosched()
				}
				if !waiting {
					unlock()
					t.Fatalf("request did not reach audit wait: %v", <-done)
				}
				if outcome == "allowed" {
					unlock()
				} else if outcome == "cancel" {
					cancel()
				} else {
					<-ctx.Done()
				}
				completionLimit := 250 * time.Millisecond
				if outcome == "allowed" {
					// A successful write includes durable fsync/replace work.
					// Keep the strict cancellation bound only for canceled waits.
					completionLimit = 3 * time.Second
				}
				select {
				case err = <-done:
				case <-time.After(completionLimit):
					if outcome == "allowed" {
						t.Error("authorized request did not finish after audit lock release")
					} else {
						t.Error("cancelled request still waits while audit holder remains locked")
					}
					unlock()
					select {
					case err = <-done:
					case <-time.After(time.Second):
						t.Fatal("request did not recover")
					}
				}
				if outcome == "allowed" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if !errors.Is(err, ctx.Err()) {
					t.Error("cancellation was lost", err, ctx.Err())
				}
				// A cancelled waiter must release its own store lock before the
				// unrelated audit writer finishes. This keeps ordinary reads usable.
				probe := make(chan error, 1)
				go func() { probe <- f.read(t.Context()) }()
				select {
				case err := <-probe:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(250 * time.Millisecond):
					t.Error("cancelled audit waiter retained store lock")
					unlock()
					<-probe
				}
				unlock()
				if f.path != "" {
					after, err := os.ReadFile(f.path)
					if err != nil || !bytes.Equal(before, after) {
						t.Error("cancelled audit waiter changed fact", err)
					}
				}
				if len(ledger.Records()) != records+2 || ledger.Ready() != nil {
					t.Error("cancelled waiter changed audit beyond holder commit")
				}
				if err := f.run(t.Context()); err != nil {
					t.Error("cancelled waiter poisoned an authorized retry", err)
				}
			})
		}
	}
}
