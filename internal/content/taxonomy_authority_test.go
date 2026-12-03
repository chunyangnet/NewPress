package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func taxonomyAuthorityFixture(t *testing.T, r Repository) (Term, Term, Post) {
	t.Helper()
	parent, err := r.CreateTerm(t.Context(), TermInput{Taxonomy: TaxonomyCategory, Name: "Parent", Slug: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := r.CreateTerm(t.Context(), TermInput{Taxonomy: TaxonomyCategory, Name: "Child", Slug: "child", ParentID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	post, err := r.Create(t.Context(), PostInput{Title: "classified", CategoryIDs: []int64{parent.ID, child.ID}, TagNames: []string{"kept"}, ContentSource: "<p>unchanged body</p>"})
	if err != nil {
		t.Fatal(err)
	}
	return parent, child, post
}

func runTaxonomyMutation(ctx context.Context, r Repository, op string, term Term) error {
	input := TermInput{Taxonomy: TaxonomyCategory, Name: "Changed " + op, Slug: "changed-" + op}
	switch op {
	case "create":
		_, err := r.CreateTerm(ctx, input)
		return err
	case "update":
		_, err := r.UpdateTerm(ctx, term.ID, TermMutation{ExpectedVersion: term.Version}, input)
		return err
	default:
		return r.DeleteTerm(ctx, term.ID, TermMutation{ExpectedVersion: term.Version})
	}
}

func taxonomySnapshot(t *testing.T, r Repository, postID int64) []byte {
	t.Helper()
	terms, err := r.ListTerms(t.Context(), TermQuery{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	post, err := r.GetByID(t.Context(), postID)
	if err != nil {
		t.Fatal(err)
	}
	revisions, err := r.ListRevisions(t.Context(), postID, 100)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{terms, post, revisions})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTaxonomyQueuedAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"create", "update", "delete"} {
			for _, change := range []string{"allowed", "denied", "unavailable", "cancel"} {
				t.Run(kind+"/"+op+"/"+change, func(t *testing.T) {
					t.Parallel()
					r, _, mu, path := snippetDraftAuthorityStore(t, kind)
					term, _, post := taxonomyAuthorityFixture(t, r)
					before := taxonomySnapshot(t, r, post.ID)
					var fileBefore []byte
					if path != "" {
						fileBefore, _ = os.ReadFile(path)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var changed atomic.Bool
					denied := errors.New("taxonomy authority revoked")
					unavailable := errors.New("taxonomy authority unavailable")
					ctx = WithTaxonomyWriteCheck(ctx, func(context.Context) error {
						if changed.Load() {
							if change == "denied" {
								return denied
							}
							if change == "unavailable" {
								return unavailable
							}
						}
						return nil
					})
					mu.RLock()
					done := make(chan error, 1)
					go func() { done <- runTaxonomyMutation(ctx, r, op, term) }()
					waitContentWriter(t, mu)
					changed.Store(true)
					if change == "cancel" {
						cancel()
					}
					mu.RUnlock()
					err := <-done
					var want error
					switch change {
					case "denied":
						want = denied
					case "unavailable":
						want = unavailable
					case "cancel":
						want = context.Canceled
					}
					if !errors.Is(err, want) {
						t.Errorf("got %v, want %v", err, want)
					}
					if want != nil {
						if !bytes.Equal(before, taxonomySnapshot(t, r, post.ID)) {
							t.Error("denied write changed terms, post or history")
						}
						if path != "" {
							after, _ := os.ReadFile(path)
							if !bytes.Equal(fileBefore, after) {
								t.Error("denied write replaced file")
							}
						}
					}
				})
			}
		}
	}
}

func TestTaxonomyLateAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"create", "update", "delete"} {
			for _, change := range []string{"allowed", "denied", "cancel"} {
				t.Run(kind+"/"+op+"/"+change, func(t *testing.T) {
					t.Parallel()
					r, memory, _, path := snippetDraftAuthorityStore(t, kind)
					term, _, post := taxonomyAuthorityFixture(t, r)
					before := taxonomySnapshot(t, r, post.ID)
					var fileBefore []byte
					if path != "" {
						fileBefore, _ = os.ReadFile(path)
					}
					late, reached := false, false
					if kind == "memory" {
						clock := memory.now
						memory.now = func() time.Time { late = true; return clock() }
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					denied := errors.New("late taxonomy revocation")
					ctx = WithTaxonomyWriteCheck(ctx, func(context.Context) error {
						if kind == "file" {
							files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".newpress-content-*.tmp"))
							late = len(files) > 0
							if late {
								info, err := os.Stat(files[0])
								if err != nil || info.Size() == 0 {
									t.Fatal("empty candidate", err)
								}
							}
						}
						if late {
							reached = true
							if change == "denied" {
								return denied
							}
							if change == "cancel" {
								cancel()
							}
						}
						return nil
					})
					err := runTaxonomyMutation(ctx, r, op, term)
					var want error
					if change == "denied" {
						want = denied
					}
					if change == "cancel" {
						want = context.Canceled
					}
					if !reached || !errors.Is(err, want) {
						t.Errorf("late=%v got %v want %v", reached, err, want)
					}
					if want != nil {
						if !bytes.Equal(before, taxonomySnapshot(t, r, post.ID)) {
							t.Error("partial terms, relations or history published")
						}
						if path != "" {
							after, _ := os.ReadFile(path)
							if !bytes.Equal(fileBefore, after) {
								t.Error("candidate replaced file")
							}
							reopened, err := NewFileRepository(path, false)
							if err != nil {
								t.Fatal(err)
							}
							if !bytes.Equal(before, taxonomySnapshot(t, reopened, post.ID)) {
								t.Error("denied candidate survived reopen")
							}
						}
					}
				})
			}
		}
	}
}

func TestTaxonomyCancelledLockWait(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, op := range []string{"create", "update", "delete", "get", "list", "archive"} {
			t.Run(kind+"/"+op, func(t *testing.T) {
				t.Parallel()
				r, _, mu, _ := snippetDraftAuthorityStore(t, kind)
				term, _, _ := taxonomyAuthorityFixture(t, r)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				observed := &taxonomyWaitContext{Context: ctx, entered: make(chan struct{})}
				ctx = observed
				mu.Lock()
				done := make(chan error, 1)
				go func() {
					var err error
					switch op {
					case "get":
						_, err = r.GetTermByID(ctx, term.ID)
					case "list":
						_, err = r.ListTerms(ctx, TermQuery{})
					case "archive":
						_, _, _, err = r.ListPublishedByTerm(ctx, term.Taxonomy, term.Slug, 10, 0)
					default:
						err = runTaxonomyMutation(ctx, r, op, term)
					}
					done <- err
				}()
				// Done is requested by the contended semaphore wait, whereas the
				// early validation uses Err. Keep the holder locked on cancellation.
				select {
				case <-observed.entered:
				case <-time.After(250 * time.Millisecond):
					t.Error("storage wait ignored the request context")
				}
				cancel()
				select {
				case err := <-done:
					mu.Unlock()
					if !errors.Is(err, context.Canceled) {
						t.Error(err)
					}
				case <-time.After(750 * time.Millisecond):
					mu.Unlock()
					<-done
					t.Error("cancelled request retained by storage lock")
				}
			})
		}
	}
}

type taxonomyWaitContext struct {
	context.Context
	once    sync.Once
	entered chan struct{}
}

func (c *taxonomyWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func TestTaxonomyCancelledCount(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		t.Run(kind, func(t *testing.T) {
			r, mem, _, _ := snippetDraftAuthorityStore(t, kind)
			term, _, _ := taxonomyAuthorityFixture(t, r)
			if file, ok := r.(*FileRepository); ok {
				mem = file.state
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := mem.now
			mem.now = func() time.Time { cancel(); return clock() }
			got, err := r.GetTermByID(ctx, term.ID)
			if !errors.Is(err, context.Canceled) || got.ID != 0 {
				t.Error("cancelled count returned term", got, err)
			}
		})
	}
}

func TestTaxonomyDeleteRefreshesChildRelations(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		t.Run(kind, func(t *testing.T) {
			r, _, _, path := snippetDraftAuthorityStore(t, kind)
			parent, child, post := taxonomyAuthorityFixture(t, r)
			if err := r.DeleteTerm(t.Context(), parent.ID, TermMutation{ExpectedVersion: parent.Version}); err != nil {
				t.Fatal(err)
			}
			check := func(r Repository) {
				got, err := r.GetByID(t.Context(), post.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(got.Categories) != 1 || got.Categories[0].ID != child.ID || got.Categories[0].ParentID != 0 || got.Categories[0].Version != child.Version+1 || got.Category != child.Name {
					t.Errorf("stale child relation: %+v", got.Categories)
				}
				if got.Version != post.Version || got.ContentSource != post.ContentSource {
					t.Error("taxonomy edit changed content revision")
				}
			}
			check(r)
			if path != "" {
				reopened, err := NewFileRepository(path, false)
				if err != nil {
					t.Fatal(err)
				}
				check(reopened)
			}
		})
	}
}

func TestTaxonomyCounterOverflowAtomic(t *testing.T) {
	for _, op := range []string{"create", "update", "delete-child"} {
		t.Run(op, func(t *testing.T) {
			r := NewMemoryRepository(false)
			parent, child, post := taxonomyAuthorityFixture(t, r)
			switch op {
			case "create":
				r.nextTermID = math.MaxInt64 - 1
			case "update":
				r.terms[r.termIndexLocked(parent.ID)].Version = math.MaxInt64
				parent.Version = math.MaxInt64
			case "delete-child":
				r.terms[r.termIndexLocked(child.ID)].Version = math.MaxInt64
			}
			before := taxonomySnapshot(t, r, post.ID)
			err := runTaxonomyMutation(t.Context(), r, op, parent)
			if err == nil || !bytes.Equal(before, taxonomySnapshot(t, r, post.ID)) {
				t.Errorf("overflow not rejected atomically: %v", err)
			}
		})
	}
}
