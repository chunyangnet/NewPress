package comment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// Include a wide target tree and unrelated roots. The five-level variant uses
// the production depth limit; all documents are valid inputs to the file store.
func deletionForest(size int, shape string) map[int64]Comment {
	items := make(map[int64]Comment, size)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for id := int64(1); id <= int64(size); id++ {
		parent := int64(0)
		if id > 1 && id <= int64(size/2) && shape != "leaf" {
			parent = 1
			if shape == "levels" {
				if id <= MaxThreadDepth {
					parent = id - 1
				} else {
					parent = 1 + id%int64(MaxThreadDepth-1)
				}
			}
		}
		items[id] = Comment{ID: id, PostID: 1, ParentID: parent, Version: 1, AuthorName: "Fixture", AuthorEmail: "fixture@example.test", Status: StatusApproved, ContentSource: "Comment", ContentHTML: "<p>Comment</p>", CreatedAt: now, UpdatedAt: now}
	}
	return items
}

// A bounded ancestor walk is an independent oracle; it does not perform the
// descendant traversal used by deletion and never mutates the source map.
func deletionExpected(items map[int64]Comment, root int64) []int64 {
	var ids []int64
	for id := range items {
		for ancestor, depth := id, 0; ancestor != 0 && depth < MaxThreadDepth; depth++ {
			if ancestor == root {
				ids = append(ids, id)
				break
			}
			ancestor = items[ancestor].ParentID
		}
	}
	slices.Sort(ids)
	return ids
}

func TestDeleteCommentTreePreservesOtherBranches(t *testing.T) {
	for _, shape := range []string{"wide", "levels", "leaf"} {
		for _, root := range []int64{1, 3, 32, 63} {
			t.Run(fmt.Sprintf("%s/root-%d", shape, root), func(t *testing.T) {
				original := deletionForest(64, shape)
				want := deletionExpected(original, root)
				items := cloneItemMap(original)
				got := deleteCommentTree(items, root)
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Fatalf("deleted IDs %v; want %v", got, want)
				}
				for _, id := range want {
					delete(original, id)
				}
				if !reflect.DeepEqual(items, original) {
					t.Fatal("unrelated comment data changed")
				}
			})
		}
	}
}

func TestFileStoreDeleteLargeTreePersistence(t *testing.T) {
	for _, shape := range []string{"wide", "levels", "leaf"} {
		t.Run(shape, func(t *testing.T) {
			items := deletionForest(4096, shape)
			store, err := NewFileStore(filepath.Join(t.TempDir(), "comments.json"), false)
			if err != nil {
				t.Fatal(err)
			}
			store.items, store.nextID = items, 4097
			for id := range items {
				store.revisions[id] = []Revision{{CommentID: id, Version: 1, AuthorName: "Fixture", AuthorEmail: "fixture@example.test", Status: StatusApproved, ContentSource: "Previous", ContentHTML: "<p>Previous</p>", Actor: "fixture", CreatedAt: items[id].CreatedAt}}
				item := store.items[id]
				item.Version = 2
				store.items[id] = item
			}
			store.updatedAt = items[1].UpdatedAt
			if err := store.persistLocked(items, store.revisions, store.nextID, store.updatedAt, nil); err != nil {
				t.Fatal(err)
			}
			reloaded, err := NewFileStore(store.path, false)
			if err != nil {
				t.Fatal("fixture document is not valid", err)
			}
			before, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			want := deletionExpected(items, 1)
			if err := reloaded.Delete(t.Context(), 1, Mutation{ExpectedVersion: 1, Actor: "moderator"}); !errors.Is(err, ErrVersionConflict) {
				t.Fatal("stale deletion", err)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if err := reloaded.Delete(canceled, 1, Mutation{ExpectedVersion: 2, Actor: "moderator"}); !errors.Is(err, context.Canceled) {
				t.Fatal("canceled deletion", err)
			}
			unchanged, err := os.ReadFile(store.path)
			if err != nil || !slices.Equal(before, unchanged) {
				t.Fatal("rejected deletion changed file", err)
			}
			if err := reloaded.Delete(t.Context(), 1, Mutation{ExpectedVersion: 2, Actor: "moderator"}); err != nil {
				t.Fatal(err)
			}
			reloaded, err = NewFileStore(store.path, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range want {
				delete(items, id)
				delete(store.revisions, id)
			}
			if !reflect.DeepEqual(reloaded.items, items) || !reflect.DeepEqual(reloaded.revisions, store.revisions) || reloaded.nextID != store.nextID {
				t.Fatal("persisted cascade changed unrelated comments, revisions or next ID")
			}
			var doc fileDocument
			if err := json.Unmarshal(before, &doc); err != nil || validateFileDocument(doc) != nil || len(before) >= maxFileBytes {
				t.Fatal("baseline fixture exceeds supported document boundary", err, len(before))
			}
			t.Logf("valid fixture: %d comments, %d bytes, %d deleted", len(doc.Items), len(before), len(want))
		})
	}
}

func BenchmarkDeleteCommentTree(b *testing.B) {
	for _, shape := range []string{"wide", "levels", "leaf"} {
		for _, size := range []int{1000, 4000, 12000} {
			b.Run(fmt.Sprintf("%s/%d", shape, size), func(b *testing.B) {
				original := deletionForest(size, shape)
				want := len(deletionExpected(original, 1))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					b.StopTimer()
					items := cloneItemMap(original)
					b.StartTimer()
					deleted := deleteCommentTree(items, 1)
					b.StopTimer()
					if len(deleted) != want || len(items) != size-want {
						b.Fatal("incorrect cascade size")
					}
					b.StartTimer()
				}
			})
		}
	}
}

func BenchmarkFileStoreDeleteWideTree(b *testing.B) {
	for _, size := range []int{1000, 4000, 12000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			original := deletionForest(size, "wide")
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				store, err := NewFileStore("", false)
				if err != nil {
					b.Fatal(err)
				}
				store.items, store.nextID = cloneItemMap(original), int64(size+1)
				b.StartTimer()
				err = store.Delete(b.Context(), 1, Mutation{ExpectedVersion: 1, Actor: "moderator"})
				b.StopTimer()
				if err != nil || len(store.items) != size/2 {
					b.Fatal("incorrect deletion", err, len(store.items))
				}
				b.StartTimer()
			}
		})
	}
}
