package content

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/contenthtml"
)

func snippetAuthorityFixture(t *testing.T, r Repository, foreign bool) (SnippetAccess, Snippet, Post, SnippetUpdate) {
	t.Helper()
	a := SnippetAccess{UserID: 17, Identity: "user:17", Actor: "editor", Read: true, Manage: true}
	s, err := r.SaveSnippet(t.Context(), 0, Mutation{}, SnippetInput{"shared", "<p>first</p>", SnippetShared}, a)
	if err != nil {
		t.Fatal(err)
	}
	author := a.UserID
	if foreign {
		author++
	}
	p, err := r.Create(t.Context(), PostInput{Title: "source", AuthorID: author, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: s.ID, Version: s.CurrentVersion})})
	if err != nil {
		t.Fatal(err)
	}
	s, err = r.SaveSnippet(t.Context(), s.ID, Mutation{ExpectedVersion: s.Version}, SnippetInput{"shared", "<p>second</p>", SnippetShared}, a)
	if err != nil {
		t.Fatal(err)
	}
	u := SnippetUpdate{SnippetID: s.ID, SnippetVersion: s.Version, Items: []SnippetSelection{{ID: p.ID, Version: p.Version}}}
	plan, err := r.PreviewSnippetUpdate(t.Context(), u, a)
	if err != nil {
		t.Fatal(err)
	}
	u.Digest, u.RequestKey = plan.Digest, strings.Repeat("a", 64)
	return a, s, p, u
}

func runSnippetAuthorityOperation(ctx context.Context, r Repository, op string, a SnippetAccess, s Snippet, u SnippetUpdate) error {
	switch op {
	case "create":
		_, err := r.SaveSnippet(ctx, 0, Mutation{}, SnippetInput{"new", "<p>new</p>", SnippetShared}, a)
		return err
	case "save":
		_, err := r.SaveSnippet(ctx, s.ID, Mutation{ExpectedVersion: s.Version}, SnippetInput{"updated", "<p>updated</p>", SnippetShared}, a)
		return err
	case "withdraw", "withdraw-replay":
		_, err := r.WithdrawSnippet(ctx, s.ID, Mutation{ExpectedVersion: s.Version}, a)
		return err
	default:
		_, err := r.ApplySnippetUpdate(ctx, u, a)
		return err
	}
}

func TestSnippetQueuedAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"create", "save", "withdraw", "withdraw-replay", "apply", "replay"} {
			for _, change := range []string{"allowed", "revoked", "identity", "own", "foreign", "unavailable", "cancel"} {
				t.Run(kind+"/"+op+"/"+change, func(t *testing.T) {
					t.Parallel()
					r, _, mu, path := snippetDraftAuthorityStore(t, kind)
					a, s, p, u := snippetAuthorityFixture(t, r, change == "foreign")
					if op == "replay" {
						if _, err := r.ApplySnippetUpdate(t.Context(), u, a); err != nil {
							t.Fatal(err)
						}
					}
					if op == "withdraw-replay" {
						var err error
						s, err = r.WithdrawSnippet(t.Context(), s.ID, Mutation{ExpectedVersion: s.Version}, a)
						if err != nil {
							t.Fatal(err)
						}
					}
					var before []byte
					if path != "" {
						var err error
						before, err = os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var changed atomic.Bool
					unavailable := errors.New("authority unavailable")
					ctx = WithSnippetAccess(ctx, func(context.Context) (SnippetAccess, error) {
						current := a
						if changed.Load() {
							switch change {
							case "revoked":
								current.Read = false
							case "identity":
								current.Identity = "user:18"
							case "own", "foreign":
								current.Manage, current.WriteOwn = false, true
							case "unavailable":
								return current, unavailable
							}
						}
						return current, nil
					})
					mu.RLock()
					done := make(chan error, 1)
					go func() { done <- runSnippetAuthorityOperation(ctx, r, op, a, s, u) }()
					waitContentWriter(t, mu)
					changed.Store(true)
					if change == "cancel" {
						cancel()
					}
					mu.RUnlock()
					err := <-done
					var want error
					switch change {
					case "revoked", "identity":
						want = ErrSnippetPermission
					case "unavailable":
						want = unavailable
					case "cancel":
						want = context.Canceled
					case "own", "foreign":
						if op != "replay" && (op != "apply" || change == "foreign") {
							want = ErrSnippetPermission
						}
					}
					if !errors.Is(err, want) {
						t.Errorf("got %v, want %v", err, want)
					}
					if want != nil && path != "" {
						after, err := os.ReadFile(path)
						if err != nil || !bytes.Equal(before, after) {
							t.Error("denied write changed file", err)
						}
					}
					current, err := r.GetByID(t.Context(), p.ID)
					version := p.Version
					if op == "replay" || op == "apply" && want == nil {
						version++
					}
					if err != nil || current.Version != version {
						t.Error("partial or duplicated update", current.Version, version, err)
					}
				})
			}
		}
	}
}

func TestSnippetLateCommitAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"create", "save", "withdraw", "apply"} {
			for _, change := range []string{"allowed", "revoked", "own", "foreign", "cancel"} {
				t.Run(kind+"/"+op+"/"+change, func(t *testing.T) {
					t.Parallel()
					r, mem, _, path := snippetDraftAuthorityStore(t, kind)
					a, s, p, u := snippetAuthorityFixture(t, r, change == "foreign")
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					late, reached := false, false
					var before []byte
					var published *MemoryRepository
					if kind == "memory" {
						clock := mem.now
						mem.now = func() time.Time { late = true; return clock() }
					} else {
						var err error
						before, err = os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						published = r.(*FileRepository).searchState.Load()
					}
					ctx = WithSnippetAccess(ctx, func(context.Context) (SnippetAccess, error) {
						if kind == "file" {
							files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".newpress-content-*.tmp"))
							late = len(files) > 0
							if late {
								info, err := os.Stat(files[0])
								if err != nil || info.Size() == 0 {
									t.Fatal("candidate not flushed", err)
								}
							}
						}
						current := a
						if late {
							reached = true
							switch change {
							case "revoked":
								current.Read = false
							case "own", "foreign":
								current.Manage, current.WriteOwn = false, true
							case "cancel":
								cancel()
							}
						}
						return current, nil
					})
					err := runSnippetAuthorityOperation(ctx, r, op, a, s, u)
					var want error
					switch change {
					case "revoked", "foreign":
						want = ErrSnippetPermission
					case "own":
						if op != "apply" {
							want = ErrSnippetPermission
						}
					case "cancel":
						want = context.Canceled
					}
					if !reached || !errors.Is(err, want) {
						t.Errorf("late=%v, got %v, want %v", reached, err, want)
					}
					if want != nil {
						got, err := r.GetSnippet(t.Context(), s.ID, a)
						if err != nil || got.Version != s.Version {
							t.Error("snippet changed after rejection", got.Version, err)
						}
						current, err := r.GetByID(t.Context(), p.ID)
						if err != nil || current.Version != p.Version || current.ContentSource != p.ContentSource {
							t.Error("post changed after rejection", err)
						}
						if path != "" {
							after, err := os.ReadFile(path)
							if err != nil || !bytes.Equal(before, after) || published != r.(*FileRepository).searchState.Load() {
								t.Error("candidate published", err)
							}
							if _, err = NewFileRepository(path, false); err != nil {
								t.Error("reopen", err)
							}
						}
						if op == "apply" {
							result, err := r.ApplySnippetUpdate(t.Context(), u, a)
							if err != nil || result.Replayed {
								t.Error("rejected write left a receipt", result.Replayed, err)
							}
						}
					}
					if path != "" {
						files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".newpress-content-*.tmp"))
						if len(files) != 0 {
							t.Error("temp files leaked", files)
						}
					}
				})
			}
		}
	}
}

func TestSnippetLockWaitCancellation(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"list", "detail", "summary", "resolve", "impacts", "preview", "create", "save", "withdraw", "apply"} {
			t.Run(kind+"/"+op, func(t *testing.T) {
				t.Parallel()
				r, _, mu, _ := snippetDraftAuthorityStore(t, kind)
				a, s, _, u := snippetAuthorityFixture(t, r, false)
				// File impacts use an immutable snapshot and need not wait on the
				// outer file lock. Hold the snapshot lock for this exact read path.
				if kind == "file" && op == "impacts" {
					mu = &r.(*FileRepository).searchState.Load().mu
				}
				mu.Lock()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
				defer cancel()
				done := make(chan error, 1)
				go func() {
					var err error
					switch op {
					case "list":
						_, err = r.ListSnippets(ctx, a, 24, 0)
					case "detail":
						_, err = r.GetSnippet(ctx, s.ID, a)
					case "summary":
						_, err = r.GetSnippetPage(ctx, s.ID, a, 0, 24)
					case "resolve":
						_, err = r.ResolveSnippets(ctx, []contenthtml.SnippetKey{{ID: s.ID, Version: s.CurrentVersion}})
					case "impacts":
						_, err = r.SnippetImpacts(ctx, s.ID, a, 24, 0)
					case "preview":
						_, err = r.PreviewSnippetUpdate(ctx, u, a)
					default:
						err = runSnippetAuthorityOperation(ctx, r, op, a, s, u)
					}
					done <- err
				}()
				select {
				case err := <-done:
					mu.Unlock()
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					mu.Unlock()
					<-done
					t.Fatal("cancelled request stayed queued")
				}
			})
		}
	}
}

func TestSnippetReadMetadataAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, change := range []string{"allowed", "scope", "withdraw", "reshare", "post-version", "foreign"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				r, _, _, _ := snippetDraftAuthorityStore(t, kind)
				a, s, p, _ := snippetAuthorityFixture(t, r, change == "foreign")
				g := SnippetReadGuard{Snippets: []Snippet{s}, Posts: []SnippetSelection{{ID: p.ID, Version: p.Version}}, Write: true}
				current := a
				var want error
				switch change {
				case "scope":
					g.Manage = true
					current.Manage, current.WriteOwn = false, true
					want = ErrSnippetPermission
				case "foreign":
					current.Manage, current.WriteOwn = false, true
					want = ErrSnippetPermission
				case "withdraw", "reshare":
					withdrawn, err := r.WithdrawSnippet(t.Context(), s.ID, Mutation{ExpectedVersion: s.Version}, a)
					if err != nil {
						t.Fatal(err)
					}
					current.Manage, current.WriteOwn = false, true
					want = ErrNotFound
					if change == "reshare" {
						if _, err = r.SaveSnippet(t.Context(), s.ID, Mutation{ExpectedVersion: withdrawn.Version}, SnippetInput{"again", "<p>new period</p>", SnippetShared}, a); err != nil {
							t.Fatal(err)
						}
						want = ErrVersionConflict
					}
				case "post-version":
					if _, err := r.ChangeStatus(t.Context(), p.ID, Mutation{ExpectedVersion: p.Version}, StatusPrivate); err != nil {
						t.Fatal(err)
					}
					want = ErrVersionConflict
				}
				ctx := WithSnippetAccess(t.Context(), func(context.Context) (SnippetAccess, error) { return current, nil })
				if err := r.CheckSnippetRead(ctx, g, a); !errors.Is(err, want) {
					t.Fatal(fmt.Sprint(err), want)
				}
			})
		}
	}
}
