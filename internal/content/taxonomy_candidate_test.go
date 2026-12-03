package content

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaxonomyCandidateRetainedStates(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run(fmt.Sprint(rejected), func(t *testing.T) {
			file := autosaveCandidateFile(t)
			parent, child, _ := taxonomyAuthorityFixture(t, file)
			var retained []*MemoryRepository
			var snapshots [][]byte
			for _, op := range []string{"create", "update", "delete"} {
				retained = append(retained, file.state)
				snapshots = append(snapshots, contentCandidateBytes(t, file.state))
				ctx := t.Context()
				denied := errors.New("candidate rejected")
				if rejected {
					ctx = WithTaxonomyWriteCheck(ctx, func(context.Context) error {
						files, _ := filepath.Glob(filepath.Join(filepath.Dir(file.path), ".newpress-content-*.tmp"))
						if len(files) > 0 {
							return denied
						}
						return nil
					})
				}
				err := runTaxonomyMutation(ctx, file, op, parent)
				if rejected {
					if !errors.Is(err, denied) {
						t.Fatal(err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if op == "update" {
						parent, err = file.GetTermByID(t.Context(), parent.ID)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				for i, old := range retained {
					if !bytes.Equal(snapshots[i], contentCandidateBytes(t, old)) {
						t.Fatal("changed retained snapshot", op, i)
					}
				}
				loaded, err := NewFileRepository(file.path, false)
				if err != nil {
					t.Fatal(err)
				}
				loaded.state.now = file.state.now
				if !bytes.Equal(contentCandidateBytes(t, file.state), contentCandidateBytes(t, loaded.state)) {
					t.Fatal("durable candidate mismatch", op)
				}
			}
			if !rejected {
				// A later full content mutation must detach shared history/metadata.
				post, err := file.GetByID(t.Context(), 1)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = file.ChangeStatus(t.Context(), 1, Mutation{ExpectedVersion: post.Version}, StatusPrivate); err != nil {
					t.Fatal(err)
				}
				for i, old := range retained {
					if !bytes.Equal(snapshots[i], contentCandidateBytes(t, old)) {
						t.Fatal("later post write changed retained state", i)
					}
				}
				got, err := file.GetTermByID(t.Context(), child.ID)
				if err != nil || got.ParentID != 0 {
					t.Fatal(got, err)
				}
			}
			// Expiry pruning is the one read that mutates a retained owner map.
			if rejected {
				return
			} // No new state was published in this branch.
			old := retained[0]
			a := old.autosaves[2]["user:1"]
			old.now = func() time.Time { return a.ExpiresAt }
			if _, err := old.GetAutosave(t.Context(), 2, "user:1"); !errors.Is(err, ErrAutosaveNotFound) {
				t.Fatal(err)
			}
			if _, ok := file.state.autosaves[2]["user:1"]; !ok {
				t.Fatal("expiry pruning changed current state")
			}
		})
	}
}

func TestTaxonomyCandidateKeepsSnippetReceipts(t *testing.T) {
	file, request, updates := snippetReceiptCloneFixture(t)
	old := file.state
	before := contentCandidateBytes(t, old)
	term, err := file.GetTermByID(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.UpdateTerm(t.Context(), term.ID, TermMutation{ExpectedVersion: term.Version}, TermInput{Taxonomy: term.Taxonomy, Name: "Renamed", Slug: term.Slug}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, contentCandidateBytes(t, old)) {
		t.Fatal("history mutated")
	}
	result, err := file.ApplySnippetUpdate(t.Context(), request, snippetManager())
	if err != nil || !result.Replayed {
		t.Fatal("lost old snippet receipt", err)
	}
	for _, update := range updates {
		result, err := file.ApplySnippetUpdate(t.Context(), update, snippetManager())
		if err != nil || result.Replayed {
			t.Fatal("lost snippet receipt", err)
		}
	}
	if !bytes.Equal(before, contentCandidateBytes(t, old)) {
		t.Fatal("later snippet write changed retained state")
	}
}

func taxonomyBenchmarkState(b *testing.B, posts, versions, owners int) *MemoryRepository {
	b.Helper()
	r := NewMemoryRepository(false)
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return stamp }
	for i := range r.terms {
		r.terms[i].CreatedAt, r.terms[i].UpdatedAt = stamp, stamp
	}
	for i := range posts {
		p, err := r.Create(b.Context(), PostInput{Title: fmt.Sprintf("post-%d", i), Slug: fmt.Sprintf("post-%d", i), ContentSource: "<p>" + strings.Repeat("x", 1024) + "</p>"})
		if err != nil {
			b.Fatal(err)
		}
		p.Version = int64(versions)
		r.posts[i] = p
		r.revisions[p.ID] = nil
		for v := range versions {
			snapshot := clonePost(p)
			snapshot.Version = int64(v + 1)
			r.revisions[p.ID] = append(r.revisions[p.ID], Revision{ID: r.nextRevisionID, PostID: p.ID, Version: snapshot.Version, Snapshot: snapshot, Actor: "editor", CreatedAt: stamp})
			r.nextRevisionID++
		}
		if owners > 0 {
			r.autosaves[p.ID] = make(map[string]Autosave)
		}
		for owner := range owners {
			key := fmt.Sprintf("user:%d", owner+1)
			r.autosaves[p.ID][key] = Autosave{PostID: p.ID, OwnerKey: key, SourceVersion: p.Version, Snapshot: clonePost(p), UpdatedAt: stamp, ExpiresAt: stamp.Add(time.Hour)}
		}
	}
	return r
}

func BenchmarkTaxonomyFileRename(b *testing.B) {
	for _, shape := range []struct {
		name                    string
		posts, versions, owners int
	}{{"small", 10, 1, 0}, {"history", 100, 40, 2}} {
		b.Run(shape.name, func(b *testing.B) {
			state := taxonomyBenchmarkState(b, shape.posts, shape.versions, shape.owners)
			path := filepath.Join(b.TempDir(), "content.json")
			if _, err := writeContentState(b.Context(), path, state); err != nil {
				b.Fatal(err)
			}
			file, err := NewFileRepository(path, false)
			if err != nil {
				b.Fatal(err)
			}
			file.state.now = state.now
			term, err := file.GetTermByID(b.Context(), 1)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				term, err = file.UpdateTerm(b.Context(), term.ID, TermMutation{ExpectedVersion: term.Version}, TermInput{Taxonomy: term.Taxonomy, Name: "Renamed", Slug: term.Slug})
				if err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if _, err = NewFileRepository(path, false); err != nil {
				b.Fatal(err)
			}
			if info, err := os.Stat(path); err == nil {
				b.ReportMetric(float64(info.Size()), "file-bytes")
			}
		})
	}
}

func BenchmarkTaxonomyCandidate(b *testing.B) {
	state := taxonomyBenchmarkState(b, 100, 40, 2)
	for _, strategy := range []string{"full", "taxonomy"} {
		b.Run(strategy, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var candidate *MemoryRepository
				if strategy == "full" {
					candidate = cloneContentState(state)
				} else {
					candidate = cloneTaxonomyContentState(state)
				}
				if len(candidate.revisions) != len(state.revisions) {
					b.Fatal("lost history")
				}
			}
		})
	}
}
