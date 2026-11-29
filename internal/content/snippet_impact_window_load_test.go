package content

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestSnippetImpactWindowMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SNIPPET_IMPACT_LOAD") != "1" {
		t.Skip("opt-in complete impact pagination wall time and allocation measurements")
	}
	for _, shape := range []struct{ posts, versions int }{{1000, 2}, {10000, 2}, {10000, 12}} {
		t.Run(fmt.Sprintf("%d-%d", shape.posts, shape.versions), func(t *testing.T) {
			r := snippetImpactFixture(t, shape.posts, shape.versions)
			random := rand.New(rand.NewPCG(3154, 20261129))
			random.Shuffle(len(r.posts), func(i, j int) { r.posts[i], r.posts[j] = r.posts[j], r.posts[i] })
			file := snippetImpactFile(t, r)
			fixture := autosaveMixedDigest(t, r)
			if autosaveMixedDigest(t, file.state) != fixture {
				t.Fatal("file fixture changed at reopen")
			}
			for _, store := range []struct {
				name string
				repo SnippetRepository
			}{{"memory", r}, {"file", file}} {
				for _, query := range []struct {
					name          string
					id            int64
					access        SnippetAccess
					limit, offset int
				}{{"first", 1, snippetManager(), 24, 0}, {"deep", 1, snippetManager(), 24, shape.posts / 2},
					{"own", 1, snippetOwn(7), 24, 0}, {"maximum-page", 1, snippetManager(), 100, 0},
					{"empty", 3, snippetManager(), 24, 0}, {"beyond", 1, snippetManager(), 24, math.MaxInt}} {
					t.Run(store.name+"/"+query.name, func(t *testing.T) {
						want, err := referenceSnippetImpacts(r, t.Context(), query.id, query.access, query.limit, query.offset)
						if err != nil {
							t.Fatal(err)
						}
						run := func() SnippetImpacts {
							page, err := store.repo.SnippetImpacts(t.Context(), query.id, query.access, query.limit, query.offset)
							if err != nil || page.Total != want.Total || len(page.Items) != len(want.Items) {
								t.Fatal("page changed", err)
							}
							return page
						}
						if !reflect.DeepEqual(run(), want) {
							t.Fatal("initial complete result changed")
						}
						runtime.GC()
						runtime.GC()
						var before, after, retained runtime.MemStats
						runtime.ReadMemStats(&before)
						var times [6]float64
						var page SnippetImpacts
						// Keep even the cheapest scan above coarse Windows clock ticks.
						// The fixed counts are identical on both sides of the comparison.
						operations := 128
						if shape.posts == 1000 {
							operations = 2048
						}
						for batch := range times {
							start := time.Now()
							for range operations {
								page = run()
							}
							times[batch] = float64(time.Since(start).Nanoseconds()) / 1e6
							if !reflect.DeepEqual(page, want) {
								t.Fatal("complete batch result changed")
							}
						}
						runtime.ReadMemStats(&after)
						runtime.GC()
						runtime.GC()
						runtime.ReadMemStats(&retained)
						if autosaveMixedDigest(t, r) != fixture || autosaveMixedDigest(t, file.state) != fixture {
							t.Fatal("pagination modified persistent state")
						}
						result, err := json.Marshal(want)
						if err != nil {
							t.Fatal(err)
						}
						data, err := json.Marshal(map[string]any{"posts": shape.posts, "versions": shape.versions,
							"backend": store.name, "query": query.name, "operations_per_batch": operations,
							"batches_ms": times, "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
							"allocations": after.Mallocs - before.Mallocs, "gc_cycles": after.NumGC - before.NumGC,
							"heap_after_second_gc": retained.HeapAlloc, "total": want.Total, "returned": len(want.Items),
							"fixture_sha256": fmt.Sprintf("%x", fixture), "result_sha256": fmt.Sprintf("%x", sha256.Sum256(result))})
						if err != nil {
							t.Fatal(err)
						}
						t.Log("SNIPPET_IMPACT_LOAD " + string(data))
						runtime.KeepAlive(page)
						runtime.KeepAlive(store.repo)
					})
				}
			}
		})
	}
}
