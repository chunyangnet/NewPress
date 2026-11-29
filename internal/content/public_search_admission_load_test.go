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
	"testing"
	"time"
)

func TestPublicSearchAdmissionMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_ADMISSION_LOAD") != "1" {
		t.Skip("opt-in cold and repeated queries beyond cache entry and byte budgets")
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
			wants := make(map[string]PublishedPage)
			queries := map[string]PublishedQuery{"hit": {Search: "needle", Limit: 20}, "miss": {Search: "absent-phrase", Limit: 20}}
			for name, query := range queries {
				page, err := referencePublishedSearch(oracle, t.Context(), query)
				if err != nil {
					t.Fatal(err)
				}
				wants[name] = page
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
			for _, operation := range []string{"hit", "miss"} {
				want, query := wants[operation], queries[operation]
				encoded, err := json.Marshal(want)
				if err != nil {
					t.Fatal(err)
				}
				var page PublishedPage
				run := func() {
					page, err = file.SearchPublished(t.Context(), query)
					if err != nil || page.Total != want.Total || len(page.Items) != len(want.Items) {
						t.Fatal("query changed", err)
					}
					for i, post := range page.Items {
						if post.ID != want.Items[i].ID || post.Title != want.Items[i].Title || post.ContentHTML != want.Items[i].ContentHTML {
							t.Fatal("query order or content changed")
						}
					}
				}
				for _, phase := range []string{"cold", "warm"} {
					file.state.searchBodies = newPublicSearchBodyCache()
					if phase == "warm" {
						run()
					}
					runtime.GC()
					runtime.GC()
					var before, after, first, second runtime.MemStats
					runtime.ReadMemStats(&before)
					var milliseconds [6]float64
					for i := range milliseconds {
						if phase == "cold" {
							file.state.searchBodies = newPublicSearchBodyCache()
						}
						started := time.Now()
						run()
						milliseconds[i] = float64(time.Since(started).Nanoseconds()) / 1e6
					}
					runtime.ReadMemStats(&after)
					runtime.GC()
					runtime.ReadMemStats(&first)
					runtime.GC()
					runtime.ReadMemStats(&second)
					if !reflect.DeepEqual(page, want) || fmt.Sprintf("%x", autosaveMixedDigest(t, file.state)) != fixture {
						t.Fatal("query changed complete result or persistent state")
					}
					cache := file.state.searchBodies
					candidates := reflect.ValueOf(cache).Elem().FieldByName("admission")
					candidateCount := 0
					if candidates.IsValid() {
						candidateCount = candidates.Len()
					}
					report, err := json.Marshal(map[string]any{"shape": shape.name, "operation": phase + "-" + operation,
						"milliseconds": milliseconds, "operations": len(milliseconds), "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
						"heap_before": before.HeapAlloc, "heap_after": after.HeapAlloc, "heap_after_gc": first.HeapAlloc,
						"heap_after_second_gc": second.HeapAlloc, "gc_cycles": after.NumGC - before.NumGC,
						"fixture_sha256": fixture, "result_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded)),
						"cache_entries": len(cache.entries), "cache_bytes": cache.bytes, "admission_entries": candidateCount})
					if err != nil {
						t.Fatal(err)
					}
					t.Log("SEARCH_ADMISSION_LOAD " + string(report))
					runtime.KeepAlive(file)
				}
			}
			cache := newPublicSearchBodyCache()
			var hits [4]int
			for pass := range hits {
				for _, post := range file.state.posts {
					digest := publicSearchBodyDigest(post.ContentHTML)
					if cache.entries[digest] != nil {
						hits[pass]++
					}
					if cache.body(post.ContentHTML) != referencePublicSearchBody(post.ContentHTML) {
						t.Fatal("scan projection differs from reference")
					}
				}
				if len(cache.entries) > cache.maxEntries || cache.bytes > cache.maxBytes {
					t.Fatal("scan exceeded cache bound")
				}
			}
			report, err := json.Marshal(map[string]any{"shape": shape.name, "posts": shape.posts, "hits": hits})
			if err != nil {
				t.Fatal(err)
			}
			t.Log("SEARCH_ADMISSION_SCAN " + string(report))
		})
	}
}
