package content

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The diagnostic build supplies these slices from go tool cover's atomic
// counters through an overlay. Ordinary builds do not instrument production.
var publicSearchPathCounters []uint32
var publicSearchPathPositions []uint32

type publicSearchPathAnchor struct {
	name, text string
	occurrence int
	nextLine   bool
}

func publicSearchPathBindings(t *testing.T) map[string]int {
	t.Helper()
	if len(publicSearchPathCounters) == 0 {
		t.Fatal("diagnostic requires the generated atomic coverage overlay")
	}
	data, err := os.ReadFile("public_search_cache.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	anchors := []publicSearchPathAnchor{
		{"calls", "if cache == nil ||", 0, false},
		{"disabled", "return PublicSearchBody(contentHTML)", 0, false},
		{"source_hits", "if entry := cache.sources[contentHTML]; entry != nil {", 0, true},
		{"digest_hits", "if entry := cache.entries[digest]; entry != nil {", 0, true},
		{"extractions", "text := PublicSearchBody(contentHTML)", 0, false},
		{"oversized", "if len(text) > cache.maxBytes {", 0, true},
		{"post_parse_hits", "if entry := cache.entries[digest]; entry != nil {", 1, true},
		{"pressure", "if !cache.admit(digest) {", 0, false},
		{"rejected", "if !cache.admit(digest) {", 0, true},
		{"evictions", "oldest := cache.recent.Back()", 0, false},
		{"stored", "text = strings.Clone(text)", 0, false},
		{"admitted_repeat", "if candidate := cache.admission[digest]; candidate != 0 {", 1, true},
		{"admitted_periodic", "if cache.newMisses == publicSearchAdmissionInterval {", 0, true},
		{"admission_evictions", "oldest := cache.waiting.oldest", 0, false},
		{"new_candidates", "cache.admission[digest] = cache.waiting.pushFront", 0, false},
		{"batched_source_hits", "projections[index] = entry.Value.(publicSearchBodyEntry).text", 0, false},
	}
	bindings := make(map[string]int, len(anchors))
	for _, anchor := range anchors {
		seen, line, column := 0, 0, 0
		for i, text := range lines {
			if at := strings.Index(text, anchor.text); at >= 0 {
				if seen == anchor.occurrence {
					line, column = i+1, at+1
					if anchor.nextLine {
						line++
						column = len(lines[i+1]) - len(strings.TrimLeft(lines[i+1], "\t ")) + 1
					}
					break
				}
				seen++
			}
		}
		if line == 0 {
			t.Fatal("counter anchor disappeared", anchor.name)
		}
		found := -1
		for i := range publicSearchPathCounters {
			start, end, columns := publicSearchPathPositions[3*i], publicSearchPathPositions[3*i+1], publicSearchPathPositions[3*i+2]
			startColumn, endColumn := columns&0xffff, columns>>16
			afterStart := uint32(line) > start || uint32(line) == start && uint32(column) >= startColumn
			beforeEnd := uint32(line) < end || uint32(line) == end && uint32(column) < endColumn
			if afterStart && beforeEnd {
				if found != -1 {
					t.Fatal("ambiguous coverage block", anchor.name)
				}
				found = i
			}
		}
		if found == -1 {
			t.Fatal("counter anchor outside all coverage blocks", anchor.name, line, column)
		}
		for name, index := range bindings {
			if index == found {
				t.Fatal("different events share a counter", name, anchor.name)
			}
		}
		bindings[anchor.name] = found
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_BINDINGS", map[string]any{"source_sha256": fmt.Sprintf("%x", sha256.Sum256(data)), "bindings": bindings,
		"positions": publicSearchPathPositions, "counter_count": len(publicSearchPathCounters)})
	return bindings
}

// Called only when all measured goroutines have stopped. Counts describe this
// instrumented run; the atomic increments can change its concurrent schedule.
func publicSearchPathReset() {
	for i := range publicSearchPathCounters {
		atomic.StoreUint32(&publicSearchPathCounters[i], 0)
	}
}

func publicSearchPathRead(t *testing.T, bindings map[string]int) map[string]uint64 {
	t.Helper()
	counts := make(map[string]uint64, len(bindings))
	for name, index := range bindings {
		counts[name] = uint64(atomic.LoadUint32(&publicSearchPathCounters[index]))
	}
	// Batched resident accesses bypass body, but are logical body accesses and
	// source hits. The separate subset counter makes this derivation explicit.
	counts["calls"] += counts["batched_source_hits"]
	counts["source_hits"] += counts["batched_source_hits"]
	if counts["calls"] != counts["disabled"]+counts["source_hits"]+counts["digest_hits"]+counts["extractions"] ||
		counts["extractions"] != counts["oversized"]+counts["post_parse_hits"]+counts["rejected"]+counts["stored"] ||
		counts["pressure"] != counts["admitted_repeat"]+counts["admitted_periodic"]+counts["rejected"] ||
		counts["new_candidates"] != counts["rejected"] {
		t.Fatal("path count conservation failed", counts)
	}
	return counts
}

func TestPublicSearchPathCountCalibration(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_PATH_COUNTS") != "1" {
		t.Skip("opt-in atomic coverage path-count calibration")
	}
	bindings := publicSearchPathBindings(t)
	cache := &publicSearchBodyCache{maxEntries: 1, maxBytes: 64}
	publicSearchPathReset()
	for _, source := range []string{"<p>a</p>", "<p>a</p>", "<p>b</p>", "<p>b</p>"} {
		cache.body(source)
	}
	counts := publicSearchPathRead(t, bindings)
	wants := map[string]uint64{"calls": 4, "source_hits": 1, "extractions": 3, "pressure": 2, "rejected": 1,
		"stored": 2, "evictions": 1, "new_candidates": 1, "admitted_repeat": 1}
	for name, got := range counts {
		if got != wants[name] {
			t.Fatal("known serial trace differs", name, got, wants[name])
		}
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_CALIBRATION", map[string]any{"case": "serial-pressure", "counts": counts})
	// Filling the independent source budget forces the second body's next hit
	// to take the digest path, even though its projection is resident.
	cache = &publicSearchBodyCache{maxEntries: 2, maxBytes: 8}
	publicSearchPathReset()
	cache.body("<p>x</p>")
	cache.body("<p>y</p>")
	cache.body("<p>y</p>")
	cache.body("<p>oversized</p>")
	var disabled *publicSearchBodyCache
	disabled.body("<p>disabled</p>")
	counts = publicSearchPathRead(t, bindings)
	wants = map[string]uint64{"calls": 5, "disabled": 1, "digest_hits": 1, "extractions": 3, "oversized": 1, "stored": 2}
	for name, got := range counts {
		if got != wants[name] {
			t.Fatal("known fallback trace differs", name, got, wants[name])
		}
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_CALIBRATION", map[string]any{"case": "fallback", "counts": counts})
	cache = &publicSearchBodyCache{maxEntries: 1, maxBytes: 64}
	cache.body("<p>resident</p>")
	publicSearchPathReset()
	for i := range 64 {
		cache.body(fmt.Sprintf("<p>new %d</p>", i))
	}
	counts = publicSearchPathRead(t, bindings)
	wants = map[string]uint64{"calls": 64, "extractions": 64, "pressure": 64, "rejected": 63, "admitted_periodic": 1,
		"stored": 1, "evictions": 1, "new_candidates": 63, "admission_evictions": 62}
	for name, got := range counts {
		if got != wants[name] {
			t.Fatal("known periodic-admission trace differs", name, got, wants[name])
		}
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_CALIBRATION", map[string]any{"case": "periodic-admission", "counts": counts})
	cache = newPublicSearchBodyCache()
	cache.body("<p>hot</p>")
	publicSearchPathReset()
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			for range 1000 {
				if cache.body("<p>hot</p>") != "hot" {
					t.Error("concurrent hot output changed")
				}
			}
		})
	}
	workers.Wait()
	counts = publicSearchPathRead(t, bindings)
	wants = map[string]uint64{"calls": 16000, "source_hits": 16000}
	for name, got := range counts {
		if got != wants[name] {
			t.Fatal("atomic counter lost concurrent hits", name, got, wants[name])
		}
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_CALIBRATION", map[string]any{"case": "concurrent-hot", "counts": counts})
	cache = newPublicSearchBodyCache()
	cache.body("<p>hot</p>")
	cache.body("<!--empty-->")
	publicSearchPathReset()
	sources := []string{"<p>hot</p>", "<!--empty-->", "<p>cold</p>", "<p>cold</p>"}
	projections := make([]string, len(sources))
	readPublicSearchBatch(t, cache, sources, projections)
	counts = publicSearchPathRead(t, bindings)
	wants = map[string]uint64{"calls": 4, "source_hits": 3, "batched_source_hits": 3, "extractions": 1, "stored": 1}
	for name, got := range counts {
		if got != wants[name] {
			t.Fatal("batch bypass counter disagrees with known logical accesses", name, got, wants[name])
		}
	}
	publicSearchConcurrentLog(t, "SEARCH_PATH_CALIBRATION", map[string]any{"case": "batched-hot-and-cold", "counts": counts})
}

func TestPublicSearchPathCounts(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_PATH_COUNTS") != "1" {
		t.Skip("opt-in atomic coverage counts for complete search queries")
	}
	bindings := publicSearchPathBindings(t)
	workers, backends := []int{1, 4, 16}, []string{"memory", "file"}
	if os.Getenv("NEWPRESS_SEARCH_REVERSE") == "1" {
		slices.Reverse(workers)
		slices.Reverse(backends)
	}
	for _, shape := range []struct {
		name        string
		posts, size int
	}{{"small", 1000, 1024}, {"entries", 12000, 1024}, {"bytes", 2000, 12288}} {
		t.Run(shape.name, func(t *testing.T) {
			path, fixture := publicSearchConcurrentWriteFixture(t, shape.posts, shape.size)
			for _, backend := range backends {
				t.Run(backend, func(t *testing.T) {
					for _, count := range workers {
						t.Run(fmt.Sprintf("workers-%d", count), func(t *testing.T) {
							var state *MemoryRepository
							var search func(context.Context, PublishedQuery) (PublishedPage, error)
							if backend == "memory" {
								data, err := os.ReadFile(path)
								if err != nil {
									t.Fatal(err)
								}
								state, err = decodeContentDocument(data)
								if err != nil {
									t.Fatal(err)
								}
								search = state.SearchPublished
							} else {
								file, err := NewFileRepository(path, false)
								if err != nil {
									t.Fatal(err)
								}
								state, search = file.state, file.SearchPublished
							}
							stamp := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
							state.now = func() time.Time { return stamp }
							queries := []PublishedQuery{{Search: "needle", Limit: 20}, {Search: "absent-phrase", Limit: 20},
								{Search: "needle", Limit: 20, Offset: 40}, {Search: "needle", Sort: "title", Limit: 20}}
							wants := make([]PublishedPage, len(queries))
							state.searchBodies = nil
							for i, query := range queries {
								var err error
								wants[i], err = referencePublishedSearch(state, t.Context(), query)
								if err != nil {
									t.Fatal(err)
								}
							}
							state.searchBodies = newPublicSearchBodyCache()
							publicSearchConcurrentRead(t, search, queries, wants, 1, 4)
							publicPosts := 0
							for _, post := range state.posts {
								if PublicAt(post, stamp) {
									publicPosts++
								}
							}
							encoded, err := json.Marshal(wants)
							if err != nil {
								t.Fatal(err)
							}
							for batch := range 4 {
								before := publicSearchConcurrentCache(state.searchBodies)
								publicSearchPathReset()
								rows, _ := publicSearchConcurrentRead(t, search, queries, wants, count, 96)
								counts := publicSearchPathRead(t, bindings)
								after := publicSearchConcurrentCache(state.searchBodies)
								if counts["calls"] != uint64(publicPosts*len(rows)) || counts["disabled"] != 0 ||
									int64(before["body_entries"])+int64(counts["stored"])-int64(counts["evictions"]) != int64(after["body_entries"]) {
									t.Fatal("complete query path counts diverged", before, after, counts)
								}
								if shape.name == "small" && counts["extractions"] != 0 {
									t.Fatal("resident working set unexpectedly extracted again")
								}
								if count == 1 && counts["post_parse_hits"] != 0 {
									t.Fatal("single reader encountered another concurrent insertion")
								}
								publicSearchConcurrentLog(t, "SEARCH_PATH_COUNTS", map[string]any{
									"shape": shape.name, "backend": backend, "workers": count, "batch": batch,
									"operations": len(rows), "public_posts": publicPosts, "counts": counts,
									"before": before, "after": after, "fixture_sha256": fmt.Sprintf("%x", fixture),
									"result_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded))})
							}
							if autosaveMixedDigest(t, state) != fixture {
								t.Fatal("counted queries changed persistence")
							}
							checkPublicSearchSourceBounds(t, state.searchBodies)
							if state.searchBodies.maxEntries != maxPublicSearchBodies {
								t.Fatal("cache capacity changed")
							}
							runtime.KeepAlive(search)
						})
					}
				})
			}
		})
	}
}
