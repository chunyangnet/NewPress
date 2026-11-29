package content

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"
)

type publicSearchConcurrentSample struct {
	Operation string  `json:"operation"`
	Worker    int     `json:"worker"`
	Index     int     `json:"index"`
	StartMS   float64 `json:"start_ms"`
	Millis    float64 `json:"milliseconds"`
}

func publicSearchConcurrentFixture(t *testing.T, posts, size int) *MemoryRepository {
	t.Helper()
	state := contentHistoryLoadingFixture(t, posts, 0, 0)
	for i := range state.posts {
		post := &state.posts[i]
		post.Title, post.Excerpt, post.AuthorName = "ordinary title", "summary", "editor"
		body := fmt.Sprintf("<p>article %d needle %s</p>", i, strings.Repeat("plain 中文 ", size/13))
		post.ContentHTML, post.ContentSource = body, body
		if i%10 == 0 && i != posts-1 {
			post.Status = StatusPrivate
		}
	}
	return state
}

func publicSearchConcurrentWriteFixture(t *testing.T, posts, size int) (string, [32]byte) {
	t.Helper()
	state := publicSearchConcurrentFixture(t, posts, size)
	payload := contentCandidateBytes(t, state)
	path := filepath.Join(t.TempDir(), "content.json")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	return path, sha256.Sum256(payload)
}

func publicSearchConcurrentLog(t *testing.T, marker string, report map[string]any) {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(marker + " " + string(data))
}

func publicSearchConcurrentMutexSeconds() float64 {
	samples := []metrics.Sample{{Name: "/sync/mutex/wait/total:seconds"}}
	metrics.Read(samples)
	return samples[0].Value.Float64()
}

func publicSearchConcurrentCache(cache *publicSearchBodyCache) map[string]int {
	return map[string]int{"body_entries": len(cache.entries), "body_bytes": cache.bytes,
		"source_entries": len(cache.sources), "source_bytes": cache.sourceBytes, "admission_entries": len(cache.admission)}
}

// Each worker has a fixed share of the same total operation count. The clock
// covers only SearchPublished; complete-result checks still affect throughput.
func publicSearchConcurrentRead(t *testing.T, search func(context.Context, PublishedQuery) (PublishedPage, error),
	queries []PublishedQuery, wants []PublishedPage, workers, operations int) ([]publicSearchConcurrentSample, time.Duration) {
	t.Helper()
	if operations%workers != 0 {
		t.Fatal("operations must divide equally among workers")
	}
	rows := make([]publicSearchConcurrentSample, operations)
	start := make(chan struct{})
	failures := make(chan error, workers)
	var running, ready sync.WaitGroup
	ready.Add(workers)
	var began time.Time
	for worker := range workers {
		running.Go(func() {
			ready.Done()
			<-start
			for step := range operations / workers {
				index := step*workers + worker
				kind := index % len(queries)
				tick := time.Now()
				page, err := search(t.Context(), queries[kind])
				elapsed := time.Since(tick)
				rows[index] = publicSearchConcurrentSample{fmt.Sprintf("query-%d", kind), worker, step,
					float64(tick.Sub(began).Nanoseconds()) / 1e6, float64(elapsed.Nanoseconds()) / 1e6}
				if err != nil || !reflect.DeepEqual(page, wants[kind]) {
					failures <- fmt.Errorf("worker %d query %d changed complete result: %v", worker, kind, err)
					return
				}
			}
		})
	}
	ready.Wait()
	began = time.Now()
	close(start)
	running.Wait()
	elapsed := time.Since(began)
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if t.Failed() {
		t.FailNow()
	}
	return rows, elapsed
}

type publicSearchLifetimeRoots struct {
	states []weak.Pointer[MemoryRepository]
	cache  weak.Pointer[publicSearchBodyCache]
}

type publicSearchLifetimeHeld struct {
	state *MemoryRepository
	page  PublishedPage
}

// Allow either complete committed page while a single last-ID article changes
// visibility. All other returned fields must match the independent reference.
func publicSearchLifetimePage(page, visible, hidden PublishedPage, id, initialVersion int64) bool {
	if page.Total == hidden.Total {
		return reflect.DeepEqual(page, hidden)
	}
	if page.Total != visible.Total || len(page.Items) != len(visible.Items) {
		return false
	}
	for i, post := range page.Items {
		want := visible.Items[i]
		if post.ID == id {
			if post.Version < initialVersion || (post.Version-initialVersion)%2 != 0 {
				return false
			}
			want.Version = post.Version
		}
		if !reflect.DeepEqual(post, want) {
			return false
		}
	}
	return true
}

func publicSearchLifetimeRun(t *testing.T, posts, size, workers, queriesPerWorker, minimumEpochs int, duration time.Duration) publicSearchLifetimeRoots {
	t.Helper()
	path, fixture := publicSearchConcurrentWriteFixture(t, posts, size)
	file, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	file.state.now = func() time.Time { return stamp }
	query := PublishedQuery{Search: "needle", Limit: 20}
	file.state.searchBodies = nil
	visible, err := referencePublishedSearch(file.state, t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := decodeContentDocument(data)
	if err != nil {
		t.Fatal(err)
	}
	oracle.now = file.state.now
	oracle.searchBodies = nil
	target := file.state.posts[len(file.state.posts)-1]
	if _, err := oracle.ChangeStatus(t.Context(), target.ID, Mutation{ExpectedVersion: target.Version}, StatusPrivate); err != nil {
		t.Fatal(err)
	}
	hidden, err := referencePublishedSearch(oracle, t.Context(), query)
	if err != nil || hidden.Total != visible.Total-1 || visible.Items[0].ID != target.ID {
		t.Fatal("lifetime fixture does not expose the changed article", err)
	}
	data, oracle = nil, nil
	file.state.searchBodies = newPublicSearchBodyCache()
	if page, err := file.SearchPublished(t.Context(), query); err != nil || !reflect.DeepEqual(page, visible) {
		t.Fatal("lifetime warmup mismatch", err)
	}
	roots := publicSearchLifetimeRoots{cache: weak.Make(file.state.searchBodies)}
	roots.states = append(roots.states, weak.Make(file.state))
	held := []publicSearchLifetimeHeld{{file.state, visible}}
	var before runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	started := time.Now()
	writes, epochs := 0, 0
	version := target.Version
	for epochs < minimumEpochs || time.Since(started) < duration {
		// Bound the harness itself even when a host is unexpectedly fast.
		if epochs == 2048 {
			t.Fatal("lifetime run exhausted its epoch budget before its duration")
		}
		rows := make([]publicSearchConcurrentSample, workers*queriesPerWorker+4)
		start := make(chan struct{})
		failures := make(chan error, workers+1)
		var running, ready sync.WaitGroup
		ready.Add(workers + 1)
		var began time.Time
		for worker := range workers {
			running.Go(func() {
				ready.Done()
				<-start
				for i := range queriesPerWorker {
					tick := time.Now()
					page, err := file.SearchPublished(t.Context(), query)
					rows[worker*queriesPerWorker+i] = publicSearchConcurrentSample{"query", worker, i,
						float64(tick.Sub(began).Nanoseconds()) / 1e6, float64(time.Since(tick).Nanoseconds()) / 1e6}
					if err != nil || !publicSearchLifetimePage(page, visible, hidden, target.ID, target.Version) {
						failures <- fmt.Errorf("mixed search returned a partial or stale page: %v", err)
						return
					}
				}
			})
		}
		running.Go(func() {
			ready.Done()
			<-start
			for i := range 4 {
				tick := time.Now()
				post, err := file.ChangeStatus(t.Context(), target.ID, Mutation{ExpectedVersion: version}, []string{StatusPrivate, StatusPublish}[i%2])
				rows[workers*queriesPerWorker+i] = publicSearchConcurrentSample{"write", workers, i,
					float64(tick.Sub(began).Nanoseconds()) / 1e6, float64(time.Since(tick).Nanoseconds()) / 1e6}
				if err != nil {
					failures <- err
					return
				}
				version = post.Version
				writes++
				roots.states = append(roots.states, weak.Make(file.state))
			}
		})
		ready.Wait()
		began = time.Now()
		close(start)
		running.Wait()
		close(failures)
		for err := range failures {
			t.Error(err)
		}
		if t.Failed() {
			t.FailNow()
		}
		epochs++
		for _, old := range held {
			page, err := old.state.SearchPublished(t.Context(), query)
			if err != nil || !reflect.DeepEqual(page, old.page) {
				t.Fatal("later commit changed a retained search snapshot", err)
			}
		}
		page, err := file.SearchPublished(t.Context(), query)
		if err != nil || !publicSearchLifetimePage(page, visible, hidden, target.ID, target.Version) {
			t.Fatal("committed page mismatch", err)
		}
		if page.Total != visible.Total || page.Items[0].ID != target.ID || page.Items[0].Version != version {
			t.Fatal("new search did not observe the final committed version")
		}
		held = append(held, publicSearchLifetimeHeld{file.state, page})
		if len(held) > 4 {
			copy(held, held[1:])
			clear(held[4:])
			held = held[:4]
		}
		cache := file.state.searchBodies
		checkPublicSearchSourceBounds(t, cache)
		runtime.GC()
		runtime.GC()
		publicSearchConcurrentLog(t, "SEARCH_CONCURRENT_LIFETIME", map[string]any{
			"phase": "epoch", "posts": posts, "size": size, "workers": workers, "epoch": epochs, "writes": writes,
			"elapsed_seconds": time.Since(started).Seconds(), "samples": rows, "memory": autosaveMixedMemory(),
			"roots_alive": autosaveMixedRootCount(roots.states), "held_snapshots": len(held), "cache": publicSearchConcurrentCache(cache)})
	}
	for _, old := range held {
		if old.state.searchBodies != file.state.searchBodies {
			t.Fatal("file commits replaced the shared body cache")
		}
	}
	runtime.GC()
	runtime.GC()
	pinned := autosaveMixedRootCount(roots.states)
	runtime.KeepAlive(held)
	if pinned != len(held) {
		t.Fatal("unexpected rooted state after collection", pinned, len(held))
	}
	held = nil
	runtime.GC()
	runtime.GC()
	released := autosaveMixedRootCount(roots.states)
	if released != 1 || roots.cache.Value() == nil {
		t.Fatal("current state or old snapshot lifetime changed", released)
	}
	finalDigest := autosaveMixedDigest(t, file.state)
	reopened, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	reopened.state.now = file.state.now
	if reopened.state.searchBodies == file.state.searchBodies || len(reopened.state.searchBodies.sources) != 0 ||
		autosaveMixedDigest(t, reopened.state) != finalDigest {
		t.Fatal("reopen retained transient cache or changed persistent state")
	}
	finalPage, err := reopened.SearchPublished(t.Context(), query)
	if err != nil || !publicSearchLifetimePage(finalPage, visible, hidden, target.ID, target.Version) {
		t.Fatal("reopened page mismatch", err)
	}
	if finalPage.Total != visible.Total || finalPage.Items[0].ID != target.ID || finalPage.Items[0].Version != version {
		t.Fatal("reopened search did not observe the final committed version")
	}
	publicSearchConcurrentLog(t, "SEARCH_CONCURRENT_LIFETIME", map[string]any{"phase": "finished", "posts": posts, "size": size,
		"workers": workers, "epochs": epochs, "writes": writes, "elapsed_seconds": time.Since(started).Seconds(),
		"tracked_roots": len(roots.states), "pinned_roots_alive": pinned, "released_roots_alive": released,
		"fixture_sha256": fmt.Sprintf("%x", fixture), "final_sha256": fmt.Sprintf("%x", finalDigest),
		"memory": autosaveMixedMemory(), "heap_before": before.HeapAlloc, "cache": publicSearchConcurrentCache(file.state.searchBodies)})
	runtime.KeepAlive(file)
	return roots
}

func publicSearchLifetimeCollect(t *testing.T, roots publicSearchLifetimeRoots) {
	t.Helper()
	runtime.GC()
	runtime.GC()
	alive := autosaveMixedRootCount(roots.states)
	cacheAlive := roots.cache.Value() != nil
	publicSearchConcurrentLog(t, "SEARCH_CONCURRENT_LIFETIME", map[string]any{"phase": "repository-released",
		"tracked_roots": len(roots.states), "roots_alive": alive, "cache_alive": cacheAlive, "memory": autosaveMixedMemory()})
	if alive != 0 || cacheAlive {
		t.Fatal("discarded repository retained search snapshots or source cache")
	}
}

func TestPublicSearchConcurrentSnapshotLifetime(t *testing.T) {
	roots := publicSearchLifetimeRun(t, 32, 1024, 4, 8, 4, 0)
	publicSearchLifetimeCollect(t, roots)
}

func TestPublicSearchLifetimeMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_LIFETIME") != "1" {
		t.Skip("opt-in sustained search, file commits and weak-root lifetime measurements")
	}
	for _, shape := range []struct{ posts, size int }{{1000, 1024}, {2000, 12288}} {
		t.Run(fmt.Sprintf("%d-%d", shape.posts, shape.size), func(t *testing.T) {
			roots := publicSearchLifetimeRun(t, shape.posts, shape.size, 16, 16, 4, 60*time.Second)
			publicSearchLifetimeCollect(t, roots)
		})
	}
}
