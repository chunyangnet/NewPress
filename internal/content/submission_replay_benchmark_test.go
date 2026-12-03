package content

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/idempotency"
)

// Both versions use valid snapshots with two revisions and one receipt per
// post. Replay and conflict target the last receipt. Fixture creation and
// restart are outside timings; the file backend still verifies every byte.
func BenchmarkSubmissionReplayWork(b *testing.B) {
	for _, rows := range []int{100, 1000} {
		for _, backend := range []string{"memory", "file"} {
			for _, operation := range []string{"replay", "conflict", "fresh"} {
				b.Run(fmt.Sprintf("%d/%s/%s", rows, backend, operation), func(b *testing.B) {
					state := NewMemoryRepository(false)
					stamp := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
					state.now = func() time.Time { return stamp }
					for i := range state.terms {
						state.terms[i].CreatedAt, state.terms[i].UpdatedAt = stamp, stamp
					}
					base, err := state.Create(b.Context(), PostInput{Title: "Benchmark content", Slug: "bench", ContentSource: "<p>" + strings.Repeat("editor text ", 370) + "</p>", Status: StatusDraft})
					if err != nil {
						b.Fatal(err)
					}
					state.posts, state.submissions, state.activities = nil, nil, nil
					state.revisions = make(map[int64][]Revision)
					var request Submission
					for i := 1; i <= rows; i++ {
						p := clonePost(base)
						p.ID, p.Version, p.Slug = int64(i), 2, fmt.Sprintf("bench-%d", i)
						p.CreatedAt, p.UpdatedAt = stamp, stamp
						state.posts = append(state.posts, p)
						previous := clonePost(p)
						previous.Version = 1
						state.revisions[p.ID] = []Revision{
							{ID: int64(2*i - 1), PostID: p.ID, Version: 1, Snapshot: previous, CreatedAt: stamp},
							{ID: int64(2 * i), PostID: p.ID, Version: 2, Snapshot: clonePost(p), CreatedAt: stamp},
						}
						request = Submission{Key: submissionDigest(p.Slug), Fingerprint: submissionDigest("original " + p.Slug), Action: "create", Input: PostInput{Title: p.Title}}
						state.submissions = append(state.submissions, SubmissionReceipt{Key: request.Key, Fingerprint: request.Fingerprint, PostID: p.ID, Version: 1, Action: "create", CreatedAt: stamp})
					}
					state.nextID, state.nextRevisionID = int64(rows+1), int64(rows*2+1)
					path := filepath.Join(b.TempDir(), "content.json")
					digest, err := writeContentState(b.Context(), path, state)
					if err != nil {
						b.Fatal(err)
					}
					info, err := os.Stat(path)
					if err != nil {
						b.Fatal(err)
					}
					b.Logf("fixture rows=%d bytes=%d sha256=%x", rows, info.Size(), digest)
					// Reopening validates the same generated fixture for both backends.
					file, err := NewFileRepository(path, false)
					if err != nil {
						b.Fatal(err)
					}
					file.state.now = func() time.Time { return stamp }
					var repo Repository = file.state
					if backend == "file" {
						repo = file
					}
					if operation == "conflict" {
						request.Fingerprint = submissionDigest("different payload")
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if operation == "fresh" {
							request.Key = submissionDigest(fmt.Sprintf("fresh-%d", i))
							request.Action, request.PostID, request.Version = "save", int64(rows), int64(i+2)
						}
						result, err := repo.Submit(context.Background(), request)
						if operation == "conflict" {
							if !errors.Is(err, idempotency.ErrConflict) {
								b.Fatal(err)
							}
						} else if err != nil || result.Replayed != (operation == "replay") || result.Receipt.PostID != int64(rows) {
							b.Fatal(result, err)
						}
					}
				})
			}
		}
	}
}

// A tiny read exposes the lock's fixed cost, including existing APIs that
// retain their background lock wrappers. It is not an HTTP throughput test.
func BenchmarkContentReadLockCost(b *testing.B) {
	for _, backend := range []string{"memory", "file"} {
		for _, parallel := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/parallel=%v", backend, parallel), func(b *testing.B) {
				memory := NewMemoryRepository(false)
				var repo Repository = memory
				if backend == "file" {
					file, err := NewFileRepository(filepath.Join(b.TempDir(), "content.json"), false)
					if err != nil {
						b.Fatal(err)
					}
					repo = file
				}
				post, err := repo.Create(b.Context(), PostInput{Title: "Read lock cost"})
				if err != nil {
					b.Fatal(err)
				}
				read := func() {
					state, err := ReadPostState(context.Background(), repo, post.ID)
					if err != nil || state.ID != post.ID || state.Version != post.Version {
						b.Error(state, err)
					}
				}
				b.ReportAllocs()
				b.ResetTimer()
				if parallel {
					b.RunParallel(func(pb *testing.PB) {
						for pb.Next() {
							read()
						}
					})
				} else {
					for i := 0; i < b.N; i++ {
						read()
					}
				}
			})
		}
	}
}
