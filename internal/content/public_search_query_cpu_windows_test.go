package content

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Accumulated process CPU complements short wall-time samples. Both code
// versions use the same files, uncached full-sort oracle and query sequence.
func TestPublicSearchQueryCapacityCPU(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_QUERY_CPU") != "1" {
		t.Skip("opt-in Windows complete-query CPU and latency samples across cache budgets")
	}
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	cpu := func() uint64 {
		var created, exited, kernel, user syscall.Filetime
		if err := syscall.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
			t.Fatal(err)
		}
		return (uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)) +
			(uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime))
	}
	for _, shape := range []struct {
		name        string
		posts, size int
	}{{"small", 1000, 1024}, {"entries", 12000, 1024}, {"bytes", 2000, 12288}, {"far-entries", 24000, 1024}} {
		t.Run(shape.name, func(t *testing.T) {
			state := contentHistoryLoadingFixture(t, shape.posts, 0, 0)
			for i := range state.posts {
				post := &state.posts[i]
				post.Title, post.Excerpt, post.AuthorName = "ordinary title", "summary", "editor"
				body := fmt.Sprintf("<p>article %d %s</p>", i, strings.Repeat("plain 中文 ", shape.size/13))
				if i%5 == 0 {
					body += "<p>needle 深度正文</p>"
				}
				post.ContentHTML, post.ContentSource = body, body
			}
			oracle := NewMemoryRepository(false)
			oracle.posts, oracle.now, oracle.searchBodies = state.posts, state.now, nil
			queries := []PublishedQuery{{Search: "needle", Limit: 20}, {Search: "absent-phrase", Limit: 20}}
			wants := make([]PublishedPage, len(queries))
			for i, query := range queries {
				wants[i], err = referencePublishedSearch(oracle, t.Context(), query)
				if err != nil {
					t.Fatal(err)
				}
			}
			payload := contentCandidateBytes(t, state)
			fixture := fmt.Sprintf("%x", sha256.Sum256(payload))
			path := filepath.Join(t.TempDir(), "content.json")
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := NewFileRepository(path, false)
			if err != nil {
				t.Fatal(err)
			}
			file.state.now = state.now
			state, oracle, payload = nil, nil, nil
			for i, query := range queries {
				want := wants[i]
				encoded, err := json.Marshal(want)
				if err != nil {
					t.Fatal(err)
				}
				var page PublishedPage
				run := func() {
					page, err = file.SearchPublished(t.Context(), query)
					if err != nil || page.Total != want.Total || len(page.Items) != len(want.Items) {
						t.Fatal("query total changed", err)
					}
					for i, post := range page.Items {
						if post.ID != want.Items[i].ID || post.Title != want.Items[i].Title || post.ContentHTML != want.Items[i].ContentHTML {
							t.Fatal("query order or content changed")
						}
					}
				}
				file.state.searchBodies = newPublicSearchBodyCache()
				run()
				runtime.GC()
				runtime.GC()
				var before, after, first, second runtime.MemStats
				runtime.ReadMemStats(&before)
				var milliseconds [64]float64
				startCPU := cpu()
				started := time.Now()
				for sample := range milliseconds {
					start := time.Now()
					run()
					milliseconds[sample] = float64(time.Since(start).Nanoseconds()) / 1e6
				}
				elapsed := time.Since(started)
				cpuTicks := cpu() - startCPU
				runtime.ReadMemStats(&after)
				runtime.GC()
				runtime.ReadMemStats(&first)
				runtime.GC()
				runtime.ReadMemStats(&second)
				if !reflect.DeepEqual(page, want) || fmt.Sprintf("%x", autosaveMixedDigest(t, file.state)) != fixture {
					t.Fatal("query changed complete result or persistent state")
				}
				checkPublicSearchAdmissionBounds(t, file.state.searchBodies)
				report, err := json.Marshal(map[string]any{"shape": shape.name, "operation": []string{"hit", "miss"}[i],
					"operations": len(milliseconds), "milliseconds": milliseconds,
					"elapsed_ms": float64(elapsed.Nanoseconds()) / 1e6, "cpu_ms": float64(cpuTicks) / 10000,
					"allocated_bytes": after.TotalAlloc - before.TotalAlloc, "gc_cycles": after.NumGC - before.NumGC,
					"heap_before": before.HeapAlloc, "heap_after": after.HeapAlloc,
					"heap_after_gc": first.HeapAlloc, "heap_after_second_gc": second.HeapAlloc,
					"cache_entries": len(file.state.searchBodies.entries), "cache_bytes": file.state.searchBodies.bytes,
					"admission_entries": len(file.state.searchBodies.admission),
					"fixture_sha256":    fixture, "result_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded))})
				if err != nil {
					t.Fatal(err)
				}
				t.Log("SEARCH_QUERY_CAPACITY_CPU " + string(report))
				runtime.KeepAlive(file)
			}
		})
	}
}
