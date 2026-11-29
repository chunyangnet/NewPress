package content

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"newpress.local/newpress/internal/systeminfo"
)

type publicSearchReplacementFixture struct {
	file      *FileRepository
	target    Post
	filler    string
	queries   []PublishedQuery
	templates [2][]PublishedPage
	digest    [32]byte
}

func publicSearchReplacementBody(version int64, filler string) string {
	return fmt.Sprintf("<p>needle replacement-%s version-%08d %s</p>", []string{"even", "odd"}[version%2], version, filler)
}

func publicSearchReplacementInput(post Post, body string) PostInput {
	input := PostInput{Type: post.Type, Status: post.Status, Slug: post.Slug, Title: post.Title,
		Excerpt: post.Excerpt, ContentSource: body, CoverURL: post.CoverURL, AuthorName: post.AuthorName,
		CommentStatus: post.CommentStatus, PublishedAt: post.PublishedAt, Actor: "replacement-test"}
	for _, term := range post.Categories {
		input.CategoryIDs = append(input.CategoryIDs, term.ID)
	}
	for _, term := range post.Tags {
		input.TagNames = append(input.TagNames, term.Name)
	}
	return input
}

func newPublicSearchReplacementFixture(t *testing.T, posts, size, replacementSize int) *publicSearchReplacementFixture {
	t.Helper()
	state := publicSearchConcurrentFixture(t, posts, size)
	stamp := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	state.now = func() time.Time { return stamp }
	filler := strings.Repeat("plain 中文 ", replacementSize/13)
	target := state.posts[len(state.posts)-1]
	body := publicSearchReplacementBody(target.Version+1, filler)
	if _, err := state.Update(t.Context(), target.ID, Mutation{ExpectedVersion: target.Version}, publicSearchReplacementInput(target, body)); err != nil {
		t.Fatal(err)
	}
	payload := contentCandidateBytes(t, state)
	path := filepath.Join(t.TempDir(), "content.json")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := NewFileRepository(path, false)
	if err != nil {
		t.Fatal(err)
	}
	file.state.now = func() time.Time { return stamp }
	target = file.state.posts[len(file.state.posts)-1]
	if target.ContentHTML != body || target.ContentSource != body || target.Version != 2 {
		t.Fatal("replacement fixture normalization changed its deterministic body")
	}
	fixture := &publicSearchReplacementFixture{file: file, target: target, filler: filler, digest: sha256.Sum256(payload),
		queries: []PublishedQuery{{Search: "needle", Limit: 20}, {Search: "replacement-even", Limit: 20},
			{Search: "replacement-odd", Limit: 20}, {Search: "needle", Sort: "title", Limit: 20},
			{Search: "needle", Offset: 40, Limit: 20}, {Search: "missing-replacement", Limit: 20}}}
	// Build the two membership/order templates with the frozen full-collection
	// oracle and no body cache. Later versions only change this one body and
	// version number; expected pages do not retain an ever-growing oracle repo.
	oracle := cloneContentState(file.state)
	oracle.searchBodies = nil
	for version := int64(2); version <= 3; version++ {
		if version == 3 {
			post, err := oracle.Update(t.Context(), target.ID, Mutation{ExpectedVersion: 2},
				publicSearchReplacementInput(target, publicSearchReplacementBody(version, filler)))
			if err != nil || !reflect.DeepEqual(post, fixture.post(version)) {
				t.Fatal("replacement model differs from a normalized update", err)
			}
		}
		for _, query := range fixture.queries {
			page, err := referencePublishedSearch(oracle, t.Context(), query)
			if err != nil {
				t.Fatal(err)
			}
			fixture.templates[version%2] = append(fixture.templates[version%2], page)
		}
	}
	if fixture.templates[0][1].Total != 1 || fixture.templates[0][2].Total != 0 ||
		fixture.templates[1][1].Total != 0 || fixture.templates[1][2].Total != 1 {
		t.Fatal("body replacement does not move the two keyword memberships")
	}
	return fixture
}

func (fixture *publicSearchReplacementFixture) post(version int64) Post {
	post := fixture.target
	post.Version = version
	post.ContentHTML = publicSearchReplacementBody(version, fixture.filler)
	post.ContentSource = post.ContentHTML
	return post
}

func (fixture *publicSearchReplacementFixture) pages(post Post) []PublishedPage {
	pages := make([]PublishedPage, len(fixture.queries))
	for q, template := range fixture.templates[post.Version%2] {
		page := PublishedPage{Total: template.Total, Items: append([]Post{}, template.Items...)}
		for i := range page.Items {
			if page.Items[i].ID == post.ID {
				page.Items[i] = post
			}
		}
		pages[q] = page
	}
	return pages
}

type publicSearchReplacementSample struct {
	Operation  string  `json:"operation"`
	Worker     int     `json:"worker"`
	Index      int     `json:"index"`
	Query      int     `json:"query"`
	StartMS    float64 `json:"start_ms"`
	Millis     float64 `json:"milliseconds"`
	Matches    uint8   `json:"matching_states"`
	Version    int64   `json:"version"`
	ReadBefore int64   `json:"version_before_read"`
	ReadAfter  int64   `json:"version_after_read"`
}

type publicSearchReplacementHeld struct {
	state   *MemoryRepository
	version int64
}

func publicSearchReplacementMemory(collector *systeminfo.Collector) map[string]any {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	return map[string]any{"heap_bytes": memory.HeapAlloc, "heap_objects": memory.HeapObjects,
		"heap_inuse": memory.HeapInuse, "heap_sys": memory.HeapSys, "heap_released": memory.HeapReleased,
		"total_allocated_bytes": memory.TotalAlloc, "gc_cycles": memory.NumGC, "forced_gc_cycles": memory.NumForcedGC,
		"process_rss_bytes": collector.Collect("").ProcessRSSBytes}
}

func publicSearchReplacementRun(t *testing.T, posts, size, replacementSize, workers, queriesPerWorker, minimumEpochs int,
	duration time.Duration, report func(map[string]any)) publicSearchLifetimeRoots {
	t.Helper()
	fixture := newPublicSearchReplacementFixture(t, posts, size, replacementSize)
	file := fixture.file
	version := fixture.target.Version
	check := func(state *MemoryRepository, at int64) {
		for q, want := range fixture.pages(fixture.post(at)) {
			got, err := state.SearchPublished(t.Context(), fixture.queries[q])
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("body replacement returned a stale or partial page", at, q, err)
			}
		}
	}
	check(file.state, version)
	roots := publicSearchLifetimeRoots{states: []weak.Pointer[MemoryRepository]{weak.Make(file.state)}, cache: weak.Make(file.state.searchBodies)}
	held := []publicSearchReplacementHeld{{file.state, version}}
	collector := &systeminfo.Collector{}
	// Establish a collected starting point. No forced collection is allowed
	// between this checkpoint and the end of the measured replacement window.
	runtime.GC()
	runtime.GC()
	before := publicSearchReplacementMemory(collector)
	forced := before["forced_gc_cycles"].(uint32)
	report(map[string]any{"phase": "begin", "posts": posts, "size": size, "replacement_size": replacementSize,
		"workers": workers, "queries_per_worker": queriesPerWorker, "minimum_seconds": duration.Seconds(),
		"fixture_sha256": fmt.Sprintf("%x", fixture.digest), "memory": before, "initial_version": version})
	started := time.Now()
	writes, epochs := 0, 0
	for epochs < minimumEpochs || time.Since(started) < duration {
		if err := t.Context().Err(); err != nil {
			t.Fatal(err)
		}
		if epochs == 8192 {
			t.Fatal("replacement run exhausted its bounded epoch history")
		}
		baseVersion := version
		var changed [5]Post
		var wants [5][]PublishedPage
		for i := range changed {
			changed[i] = fixture.post(baseVersion + int64(i))
			wants[i] = fixture.pages(changed[i])
		}
		rows := make([]publicSearchReplacementSample, workers*queriesPerWorker+4)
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
					q := (worker + i) % len(fixture.queries)
					lower := file.searchState.Load().posts[posts-1].Version
					tick := time.Now()
					page, err := file.SearchPublished(t.Context(), fixture.queries[q])
					elapsed := time.Since(tick)
					upper := file.searchState.Load().posts[posts-1].Version
					var matches uint8
					for state := range wants {
						if reflect.DeepEqual(page, wants[state][q]) {
							matches |= 1 << state
						}
					}
					rows[worker*queriesPerWorker+i] = publicSearchReplacementSample{Operation: "query", Worker: worker, Index: i, Query: q,
						StartMS: float64(tick.Sub(began).Nanoseconds()) / 1e6, Millis: float64(elapsed.Nanoseconds()) / 1e6,
						Matches: matches, ReadBefore: lower, ReadAfter: upper}
					if err != nil || matches == 0 {
						failures <- fmt.Errorf("replacement reader %d query %d changed complete result: %v", worker, q, err)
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
				post, err := file.Update(t.Context(), fixture.target.ID, Mutation{ExpectedVersion: baseVersion + int64(i)},
					publicSearchReplacementInput(fixture.target, changed[i+1].ContentSource))
				rows[workers*queriesPerWorker+i] = publicSearchReplacementSample{Operation: "write", Worker: workers, Index: i, Query: -1,
					StartMS: float64(tick.Sub(began).Nanoseconds()) / 1e6, Millis: float64(time.Since(tick).Nanoseconds()) / 1e6, Version: post.Version}
				if err != nil || !reflect.DeepEqual(post, changed[i+1]) {
					failures <- fmt.Errorf("replacement commit %d changed the normalized post: %v", i, err)
					return
				}
				roots.states = append(roots.states, weak.Make(file.searchState.Load()))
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
		// Bound the query with atomic publication observations. Short Windows
		// clock intervals can be zero and cannot establish this ordering.
		for _, row := range rows[:workers*queriesPerWorker] {
			possible := false
			for state := range 5 {
				if row.Matches&(1<<state) == 0 {
					continue
				}
				observed := baseVersion + int64(state)
				possible = possible || row.ReadBefore <= observed && observed <= row.ReadAfter
			}
			if !possible || row.ReadBefore < baseVersion || row.ReadAfter > baseVersion+4 {
				report(map[string]any{"phase": "invalid-read-window", "posts": posts, "base_version": baseVersion, "sample": row})
				t.Fatal("query matched only states outside its atomic version window", row)
			}
		}
		writes += 4
		epochs++
		version += 4
		check(file.state, version)
		for _, old := range held {
			check(old.state, old.version)
		}
		held = append(held, publicSearchReplacementHeld{file.state, version})
		if len(held) > 4 {
			copy(held, held[1:])
			clear(held[4:])
			held = held[:4]
		}
		cache := file.state.searchBodies
		if roots.cache.Value() != cache {
			t.Fatal("body replacement changed the shared cache identity")
		}
		checkPublicSearchSourceBounds(t, cache)
		var revisionBytes int64
		for _, revisions := range file.state.revisions {
			for _, revision := range revisions {
				revisionBytes += int64(len(revision.Snapshot.ContentSource) + len(revision.Snapshot.ContentHTML))
			}
		}
		info, err := os.Stat(file.path)
		if err != nil {
			t.Fatal(err)
		}
		memory := publicSearchReplacementMemory(collector)
		if memory["forced_gc_cycles"].(uint32) != forced {
			t.Fatal("forced collection contaminated the natural-GC window")
		}
		report(map[string]any{"phase": "epoch", "posts": posts, "epoch": epochs, "writes": writes, "base_version": baseVersion,
			"elapsed_seconds": time.Since(started).Seconds(), "samples": rows, "memory": memory,
			"cache": publicSearchConcurrentCache(cache), "roots_alive": autosaveMixedRootCount(roots.states), "held_snapshots": len(held),
			"revision_count": autosaveMixedRevisionCount(file.state), "revision_body_bytes": revisionBytes,
			"activity_count": len(file.state.activities), "file_bytes": info.Size()})
	}
	natural := publicSearchReplacementMemory(collector)
	if natural["forced_gc_cycles"].(uint32) != forced || duration > 0 && natural["gc_cycles"].(uint32) <= before["gc_cycles"].(uint32) {
		t.Fatal("natural collection window did not observe the required GC behavior")
	}
	report(map[string]any{"phase": "natural-finished", "posts": posts, "epochs": epochs, "writes": writes,
		"elapsed_seconds": time.Since(started).Seconds(), "memory": natural, "cache": publicSearchConcurrentCache(file.state.searchBodies)})
	// Explicit collection below is only a separate reachability check.
	runtime.GC()
	runtime.GC()
	pinned := autosaveMixedRootCount(roots.states)
	runtime.KeepAlive(held)
	if pinned != 4 {
		t.Fatal("unexpected roots with four deliberately retained snapshots", pinned)
	}
	held = nil
	runtime.GC()
	runtime.GC()
	released := autosaveMixedRootCount(roots.states)
	if released != 1 || roots.cache.Value() == nil {
		t.Fatal("old states remain rooted after releasing the held snapshots", released)
	}
	digest := autosaveMixedDigest(t, file.state)
	reopened, err := NewFileRepository(file.path, false)
	if err != nil {
		t.Fatal(err)
	}
	reopened.state.now = file.state.now
	if reopened.state.searchBodies == file.state.searchBodies || len(reopened.state.searchBodies.sources) != 0 || autosaveMixedDigest(t, reopened.state) != digest {
		t.Fatal("body replacement did not survive a clean reopen")
	}
	check(reopened.state, version)
	report(map[string]any{"phase": "checked-after-gc", "posts": posts, "writes": writes, "final_version": version,
		"pinned_roots_alive": pinned, "released_roots_alive": released, "tracked_roots": len(roots.states),
		"final_sha256": fmt.Sprintf("%x", digest), "memory": publicSearchReplacementMemory(collector)})
	runtime.KeepAlive(file)
	return roots
}

func publicSearchReplacementCollect(t *testing.T, roots publicSearchLifetimeRoots, report func(map[string]any)) {
	t.Helper()
	runtime.GC()
	runtime.GC()
	alive, cacheAlive := autosaveMixedRootCount(roots.states), roots.cache.Value() != nil
	if alive != 0 || cacheAlive {
		t.Fatal("released replacement repository retained tracked roots", alive, cacheAlive)
	}
	report(map[string]any{"phase": "repository-released", "tracked_roots": len(roots.states), "roots_alive": alive,
		"cache_alive": cacheAlive, "memory": publicSearchReplacementMemory(&systeminfo.Collector{})})
}

func TestPublicSearchBodyReplacementSnapshotIsolation(t *testing.T) {
	for _, size := range []int{1024, 128 << 10} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			report := func(row map[string]any) {
				delete(row, "samples")
				publicSearchConcurrentLog(t, "SEARCH_REPLACEMENT_BOUNDARY", row)
			}
			roots := publicSearchReplacementRun(t, 64, 1024, size, 4, 12, 4, 0, report)
			publicSearchReplacementCollect(t, roots, report)
		})
	}
}

func TestPublicSearchBodyReplacementMeasurements(t *testing.T) {
	if os.Getenv("NEWPRESS_SEARCH_REPLACEMENT") != "1" {
		t.Skip("opt-in natural-GC queries, unique body replacements, revision growth and process memory")
	}
	seconds := 180
	if value := os.Getenv("NEWPRESS_SEARCH_REPLACEMENT_SECONDS"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 1800 {
			t.Fatal("replacement duration must be between 1 and 1800 seconds")
		}
		seconds = parsed
	}
	path := os.Getenv("NEWPRESS_SEARCH_REPLACEMENT_LOG")
	if path == "" {
		t.Fatal("replacement measurements require an exclusive raw-record output path")
	}
	stream, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	encoder := json.NewEncoder(stream)
	for _, shape := range []struct {
		name                         string
		posts, size, replacementSize int
	}{{"small", 1000, 1024, 1024}, {"bytes", 2000, 12288, 128 << 10}} {
		t.Run(shape.name, func(t *testing.T) {
			report := func(row map[string]any) {
				row["shape"], row["pid"] = shape.name, os.Getpid()
				if err := encoder.Encode(row); err != nil {
					t.Fatal(err)
				}
			}
			roots := publicSearchReplacementRun(t, shape.posts, shape.size, shape.replacementSize, 16, 24, 4, time.Duration(seconds)*time.Second, report)
			publicSearchReplacementCollect(t, roots, report)
		})
	}
	if err := stream.Sync(); err != nil {
		t.Fatal(err)
	}
}
