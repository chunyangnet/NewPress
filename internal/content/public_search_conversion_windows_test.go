package content

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestPublicSearchConversionCPU(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_CONVERSION_CPU") != "1" {
		t.Skip("opt-in Windows process CPU and wall-time search comparison")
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
	for _, changed := range []bool{false, true} {
		name := "ready"
		if changed {
			name = "changed"
		}
		t.Run(name, func(t *testing.T) {
			state := contentHistoryLoadingFixture(t, 1000, 0, 0)
			for i := range state.posts {
				post := &state.posts[i]
				post.Title, post.Excerpt, post.AuthorName = fmt.Sprintf("ordinary title %d", i), "plain summary 中文", "editor"
				if changed {
					post.Title, post.Excerpt, post.AuthorName = fmt.Sprintf("ARTICLE %d ÉCLAIR", i), "Summary  UPPER \u3000 text", "EDITOR"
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
			payload, state = nil, nil
			for _, operation := range []string{"hit", "miss", "title"} {
				query := PublishedQuery{Search: "needle", Limit: 20}
				if operation == "miss" {
					query.Search = "absent-phrase"
				} else if operation == "title" {
					query.Search, query.Sort = "", "title"
				}
				want, err := referencePublishedSearch(file.state, t.Context(), query)
				if err != nil {
					t.Fatal(err)
				}
				result, err := json.Marshal(want)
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
				run()
				runtime.GC()
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				startCPU := cpu()
				start := time.Now()
				const operations = 1024
				for range operations {
					run()
				}
				elapsed := time.Since(start)
				cpuTicks := cpu() - startCPU
				runtime.ReadMemStats(&after)
				if !reflect.DeepEqual(page, want) || fmt.Sprintf("%x", autosaveMixedDigest(t, file.state)) != fixture {
					t.Fatal("query modified output or state")
				}
				report, err := json.Marshal(map[string]any{"shape": name, "operation": operation, "operations": operations,
					"elapsed_ms": float64(elapsed.Nanoseconds()) / 1e6, "cpu_ms": float64(cpuTicks) / 10000,
					"fixture_sha256": fixture, "result_sha256": fmt.Sprintf("%x", sha256.Sum256(result)),
					"allocated_bytes": after.TotalAlloc - before.TotalAlloc, "gc_cycles": after.NumGC - before.NumGC})
				if err != nil {
					t.Fatal(err)
				}
				t.Log("SEARCH_CONVERSION_CPU " + string(report))
				runtime.KeepAlive(file)
			}
		})
	}
}
