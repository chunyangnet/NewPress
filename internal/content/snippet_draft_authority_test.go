package content

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func snippetDraftAuthorityStore(t *testing.T, kind string) (Repository, *MemoryRepository, *storeRWMutex, string) {
	t.Helper()
	if kind == "memory" {
		r := NewMemoryRepository(false)
		return r, r, &r.mu, ""
	}
	path := filepath.Join(t.TempDir(), "content.json")
	r, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	return r, r.state, &r.mu, path
}

func TestSnippetDraftQueuedAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, replay := range []bool{false, true} {
			name := "create"
			if replay {
				name = "replay"
			}
			for _, change := range []string{"revoked", "own", "foreign", "identity", "cancel", "unavailable", "allowed"} {
				t.Run(kind+"/"+name+"/"+change, func(t *testing.T) {
					r, _, mu, _ := snippetDraftAuthorityStore(t, kind)
					a, _, _, u := draftFixture(t, r)
					if change == "foreign" {
						a.UserID = 8
						a.Identity = "user:8"
					}
					a.WriteOwn = false // A broad editor may lack the explicit own-only bit.
					request := draftConfirm(t, r, u, a)
					if replay {
						if _, err := r.Submit(t.Context(), request); err != nil {
							t.Fatal(err)
						}
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var changed atomic.Bool
					unavailable := errors.New("authority store unavailable")
					ctx = WithSnippetDraftAccess(ctx, func(context.Context) (SnippetAccess, error) {
						current := a
						if changed.Load() {
							switch change {
							case "revoked":
								current.Read = false
							case "own", "foreign":
								current.Manage = false
								current.WriteOwn = true
							case "identity":
								current.UserID++
							case "unavailable":
								return SnippetAccess{}, unavailable
							}
						}
						return current, nil
					})
					mu.RLock()
					done := make(chan error, 1)
					go func() { _, err := r.Submit(ctx, request); done <- err }()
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
					case "foreign":
						if !replay {
							want = ErrNotFound
						}
					case "cancel":
						want = context.Canceled
					case "unavailable":
						want = unavailable
					}
					if !errors.Is(err, want) {
						t.Fatalf("got %v, want %v", err, want)
					}
					all, e := r.ListAdmin(t.Context(), AdminQuery{Limit: 10})
					wantCount := 1
					if replay || want == nil {
						wantCount = 2
					}
					if e != nil || all.Total != wantCount {
						t.Fatal("unexpected committed drafts", all.Total, wantCount, e)
					}
				})
			}
		}
	}
}

func TestSnippetDraftLateCommitAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, change := range []string{"revoked", "own", "foreign", "cancel", "allowed"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				r, _, _, path := snippetDraftAuthorityStore(t, kind)
				a, _, _, u := draftFixture(t, r)
				if change == "foreign" {
					a.UserID = 8
					a.Identity = "user:8"
				}
				a.WriteOwn = false
				request := draftConfirm(t, r, u, a)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reached := false
				var before []byte
				var published *MemoryRepository
				var staged atomic.Bool
				if kind == "memory" {
					mem := r.(*MemoryRepository)
					clock := mem.now
					calls := 0
					mem.now = func() time.Time {
						calls++
						if calls >= 2 {
							staged.Store(true)
						}
						return clock()
					}
				} else {
					var err error
					before, err = os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					published = r.(*FileRepository).searchState.Load()
				}
				ctx = WithSnippetDraftAccess(ctx, func(context.Context) (SnippetAccess, error) {
					late := staged.Load()
					if kind == "file" {
						files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".newpress-content-*.tmp"))
						if err != nil {
							t.Fatal(err)
						}
						late = len(files) > 0
						if late {
							info, err := os.Stat(files[0])
							if err != nil || info.Size() == 0 {
								t.Fatal("durable candidate not prepared", err)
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
							current.Manage = false
							current.WriteOwn = true
						case "cancel":
							cancel()
						}
					}
					return current, nil
				})
				_, err := r.Submit(ctx, request)
				var want error
				switch change {
				case "revoked":
					want = ErrSnippetPermission
				case "foreign":
					want = ErrNotFound
				case "cancel":
					want = context.Canceled
				}
				if !reached || !errors.Is(err, want) {
					t.Fatalf("late boundary=%v error=%v want=%v", reached, err, want)
				}
				if want != nil {
					if _, e := r.FindSubmission(t.Context(), request.Key, request.Fingerprint); !errors.Is(e, ErrNotFound) {
						t.Fatal("partial receipt", e)
					}
					all, e := r.ListAdmin(t.Context(), AdminQuery{Limit: 10})
					if e != nil || all.Total != 1 {
						t.Fatal("partial post", all.Total, e)
					}
					if kind == "file" {
						after, e := os.ReadFile(path)
						if e != nil || !bytes.Equal(before, after) || r.(*FileRepository).searchState.Load() != published {
							t.Fatal("failed commit published candidate", e)
						}
						reopened, e := NewFileRepository(path, false)
						if e != nil {
							t.Fatal(e)
						}
						all, e = reopened.ListAdmin(t.Context(), AdminQuery{Limit: 10})
						if e != nil || all.Total != 1 {
							t.Fatal("restart found partial post", e)
						}
					}
				}
				if path != "" {
					files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".newpress-content-*.tmp"))
					if len(files) > 0 {
						t.Fatal("temporary file leaked", files)
					}
				}
			})
		}
	}
}

func TestSnippetDraftPreviewWaitCancellation(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		t.Run(kind, func(t *testing.T) {
			r, _, mu, _ := snippetDraftAuthorityStore(t, kind)
			a, _, _, u := draftFixture(t, r)
			mu.Lock()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := r.PreviewSnippetDraft(ctx, u, a); done <- err }()
			select {
			case err := <-done:
				mu.Unlock()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				mu.Unlock()
				<-done
				t.Fatal("cancelled preview waited for the writer")
			}
		})
	}
}
