package content

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestPublicSearchConcurrencyMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_CONCURRENCY") != "1" {
		t.Skip("opt-in Windows complete-query concurrency, CPU and lock-wait measurements")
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
	if path := os.Getenv("NEWPRESS_SEARCH_MUTEX_PROFILE"); path != "" {
		old := runtime.SetMutexProfileFraction(1)
		defer runtime.SetMutexProfileFraction(old)
		defer func() {
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := pprof.Lookup("mutex").WriteTo(file, 0); err != nil {
				t.Fatal(err)
			}
		}()
	}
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
								page, err := referencePublishedSearch(state, t.Context(), query)
								if err != nil {
									t.Fatal(err)
								}
								wants[i] = page
							}
							state.searchBodies = newPublicSearchBodyCache()
							publicSearchConcurrentRead(t, search, queries, wants, 1, 4)
							runtime.GC()
							runtime.GC()
							var before, after, first, second runtime.MemStats
							runtime.ReadMemStats(&before)
							waitBefore, cpuBefore := publicSearchConcurrentMutexSeconds(), cpu()
							rows, elapsed := publicSearchConcurrentRead(t, search, queries, wants, count, 96)
							cpuTicks, waitSeconds := cpu()-cpuBefore, publicSearchConcurrentMutexSeconds()-waitBefore
							runtime.ReadMemStats(&after)
							runtime.GC()
							runtime.ReadMemStats(&first)
							runtime.GC()
							runtime.ReadMemStats(&second)
							if autosaveMixedDigest(t, state) != fixture {
								t.Fatal("concurrent queries changed persistent state")
							}
							checkPublicSearchSourceBounds(t, state.searchBodies)
							encoded, err := json.Marshal(wants)
							if err != nil {
								t.Fatal(err)
							}
							publicSearchConcurrentLog(t, "SEARCH_CONCURRENCY", map[string]any{
								"shape": shape.name, "backend": backend, "workers": count, "operations": len(rows), "samples": rows,
								"elapsed_ms": float64(elapsed.Nanoseconds()) / 1e6, "cpu_ms": float64(cpuTicks) / 10000,
								"mutex_wait_seconds": waitSeconds, "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
								"heap_before": before.HeapAlloc, "heap_after": after.HeapAlloc, "heap_after_gc": first.HeapAlloc,
								"heap_after_second_gc": second.HeapAlloc, "gc_cycles": after.NumGC - before.NumGC,
								"cache": publicSearchConcurrentCache(state.searchBodies), "fixture_sha256": fmt.Sprintf("%x", fixture),
								"result_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded))})
							runtime.KeepAlive(search)
						})
					}
				})
			}
		})
	}
}
