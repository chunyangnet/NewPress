package content

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"newpress.local/newpress/internal/contenthtml"
)

// Serial file commits run alongside four readers. Every response must equal a
// complete committed version lying between the before/after atomic loads.
func TestSnippetImpactSnapshotMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SNIPPET_IMPACT_SNAPSHOT_LOAD") != "1" {
		t.Skip("opt-in snippet impact and durable edit measurements")
	}
	for _, shape := range []struct{ posts, body int }{{1000, 1024}, {10000, 1024}, {1000, 16384}} {
		t.Run(fmt.Sprintf("%d-%d", shape.posts, shape.body), func(t *testing.T) {
			for round := range 3 {
				t.Run(fmt.Sprint(round), func(t *testing.T) {
					r := snippetImpactFixture(t, shape.posts, 3)
					for i := range r.posts {
						post := &r.posts[i]
						post.ContentSource = fmt.Sprintf("<p>row %d %s</p>", i, strings.Repeat("x", shape.body)) + post.ContentSource
						post.ContentHTML = contenthtml.Sanitize(post.ContentSource)
					}
					file := snippetImpactFile(t, r)
					file.state.now = r.now
					fixture := autosaveMixedDigest(t, file.state)
					const writeCount, readers, readsPerWorker = 12, 4, 192
					queries := []struct {
						a             SnippetAccess
						limit, offset int
					}{{snippetManager(), 24, 0}, {snippetOwn(7), 24, 0}, {snippetManager(), 24, shape.posts / 2}}
					inputs := make([]PostInput, writeCount)
					// Build canonical expected pages before timing. The changed post
					// stays on the first page, encoding its version and references.
					model := cloneContentState(file.state)
					post, err := model.GetByID(t.Context(), 4)
					if err != nil {
						t.Fatal(err)
					}
					initialVersion := post.Version
					now, frequency, timerName := newSnippetImpactTimer(t)
					milliseconds := func(start int64) float64 { return float64(now()-start) * 1000 / frequency }
					expected := make([][]SnippetImpacts, writeCount+1)
					for step := range writeCount + 1 {
						if step > 0 {
							input := PostInput{Title: fmt.Sprintf("changed %d", step), Slug: post.Slug, AuthorID: post.AuthorID, Status: post.Status,
								ContentSource: fmt.Sprintf("<p>edit %d %s</p>", step, strings.Repeat("y", shape.body)) +
									strings.Repeat(contenthtml.SnippetShell(contenthtml.SnippetKey{ID: 1, Version: int64(1 + step%3)}), 1+step%5)}
							inputs[step-1] = input
							post, err = model.Update(t.Context(), post.ID, Mutation{ExpectedVersion: post.Version}, input)
							if err != nil {
								t.Fatal(err)
							}
						}
						for _, query := range queries {
							page, err := referenceSnippetImpacts(model, t.Context(), 1, query.a, query.limit, query.offset)
							if err != nil {
								t.Fatal(err)
							}
							expected[step] = append(expected[step], page)
						}
					}
					finalDigest := autosaveMixedDigest(t, model)
					resultBytes, err := json.Marshal(expected)
					if err != nil {
						t.Fatal(err)
					}
					model = nil
					version := func(state *MemoryRepository) int {
						return int(state.posts[3].Version - initialVersion)
					}
					type sample struct {
						Operation string  `json:"operation"`
						Worker    int     `json:"worker"`
						Sequence  int     `json:"sequence"`
						Query     int     `json:"query"`
						Before    int     `json:"before"`
						After     int     `json:"after"`
						Matched   int     `json:"matched"`
						Millis    float64 `json:"milliseconds"`
					}
					// Each real write shares a start signal with a bounded read burst.
					// This exercises all commits even when snapshot queries are fast.
					starts := make([]chan struct{}, writeCount)
					stages := make([]sync.WaitGroup, writeCount)
					for step := range starts {
						starts[step] = make(chan struct{})
						stages[step].Add(readers + 1)
					}
					results := make(chan sample, readers*readsPerWorker+writeCount)
					var group sync.WaitGroup
					for worker := range readers {
						group.Go(func() {
							for step := range writeCount {
								<-starts[step]
								for within := range readsPerWorker / writeCount {
									sequence := step*(readsPerWorker/writeCount) + within
									index := sequence % len(queries)
									query := queries[index]
									before := version(file.searchState.Load())
									began := now()
									page, err := file.SnippetImpacts(t.Context(), 1, query.a, query.limit, query.offset)
									elapsed := milliseconds(began)
									after := version(file.searchState.Load())
									matched := -1
									if err == nil && before >= step && after <= step+1 && before <= after {
										for v := before; v <= after; v++ {
											if reflect.DeepEqual(page, expected[v][index]) {
												matched = v
												break
											}
										}
									}
									if matched < 0 {
										t.Error("mixed or uncommitted page", before, after, index, err)
									}
									results <- sample{"query", worker, sequence, index, before, after, matched, elapsed}
								}
								stages[step].Done()
							}
						})
					}
					group.Go(func() {
						for step, input := range inputs {
							<-starts[step]
							began := now()
							_, err := file.Update(t.Context(), 4, Mutation{ExpectedVersion: initialVersion + int64(step)}, input)
							elapsed := milliseconds(began)
							if err != nil {
								t.Error("mixed edit", err)
							}
							results <- sample{"write", readers, step, -1, step, step + 1, step + 1, elapsed}
							stages[step].Done()
						}
					})
					runtime.GC()
					runtime.GC()
					var before, after, retained runtime.MemStats
					runtime.ReadMemStats(&before)
					began := now()
					for step := range starts {
						close(starts[step])
						stages[step].Wait()
					}
					group.Wait()
					elapsed := milliseconds(began)
					runtime.ReadMemStats(&after)
					runtime.GC()
					runtime.GC()
					runtime.ReadMemStats(&retained)
					close(results)
					samples := make([]sample, 0, readers*readsPerWorker+writeCount)
					for result := range results {
						samples = append(samples, result)
					}
					if len(samples) != readers*readsPerWorker+writeCount || autosaveMixedDigest(t, file.state) != finalDigest {
						t.Fatal("missing operations or final content differs from serial model")
					}
					reopened, err := NewFileRepository(file.path, false)
					if err != nil || autosaveMixedDigest(t, reopened.state) != finalDigest {
						t.Fatal("reopened final state differs", err)
					}
					report := map[string]any{"posts": shape.posts, "body_bytes": shape.body, "round": round, "seconds": elapsed / 1000,
						"timer": timerName, "timer_frequency": frequency,
						"samples": samples, "allocated_bytes": after.TotalAlloc - before.TotalAlloc, "allocations": after.Mallocs - before.Mallocs,
						"gc_cycles": after.NumGC - before.NumGC, "heap_before": before.HeapAlloc, "heap_after": after.HeapAlloc,
						"heap_after_second_gc": retained.HeapAlloc, "fixture_sha256": fmt.Sprintf("%x", fixture),
						"final_sha256": fmt.Sprintf("%x", finalDigest), "results_sha256": fmt.Sprintf("%x", sha256.Sum256(resultBytes))}
					data, err := json.Marshal(report)
					if err != nil {
						t.Fatal(err)
					}
					t.Log("SNIPPET_IMPACT_SNAPSHOT " + string(data))
					runtime.KeepAlive(file)
					runtime.KeepAlive(expected)
				})
			}
		})
	}
}
