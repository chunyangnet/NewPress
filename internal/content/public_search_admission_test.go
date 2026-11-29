package content

import (
	"fmt"
	"strings"
	"testing"
)

func TestPublicSearchAdmissionPreservesScanWorkingSet(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 4, maxBytes: 100}
	bodies := []string{"<p>one</p>", "<p>two</p>", "<p>three</p>", "<p>four</p>", "<p>five</p>"}
	for pass := range 6 {
		hits := 0
		for _, body := range bodies {
			if cache.entries[publicSearchBodyDigest(body)] != nil {
				hits++
			}
			if got := cache.body(body); got != referencePublicSearchBody(body) {
				t.Fatal("projection changed", got)
			}
		}
		if pass > 0 && hits < 3 {
			t.Fatal("repeated scan discarded the reusable working set", pass, hits)
		}
		checkPublicSearchAdmissionBounds(t, cache)
	}
}

func TestPublicSearchAdmissionAdaptsToRepeatedBody(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 2, maxBytes: 16}
	cache.body("<p>one</p>")
	cache.body("<p>two</p>")
	cache.body("<p>one</p>")
	third := "<p>three</p>"
	digest := publicSearchBodyDigest(third)
	if got := cache.body(third); got != "three" || cache.entries[digest] != nil || len(cache.admission) != 1 {
		t.Fatal("first pressure miss changed output or displaced working set")
	}
	if got := cache.body(third); got != "three" || cache.entries[digest] == nil || len(cache.admission) != 0 {
		t.Fatal("repeated body was not admitted")
	}
	if cache.entries[publicSearchBodyDigest("<p>one</p>")] == nil || cache.entries[publicSearchBodyDigest("<p>two</p>")] != nil {
		t.Fatal("admitted body did not respect resident recency")
	}
	checkPublicSearchAdmissionBounds(t, cache)
}

func TestPublicSearchAdmissionBoundsAndOversizedBodies(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 2, maxBytes: 8}
	cache.body("<p>ABCD</p>")
	cache.body("<p>EFGH</p>")
	for i := range 100 {
		body := fmt.Sprintf("<p>%d</p>", i)
		cache.body(body)
		checkPublicSearchAdmissionBounds(t, cache)
	}
	if len(cache.admission) != 2 || cache.admission[publicSearchBodyDigest("<p>0</p>")] != 0 {
		t.Fatal("admission remembered unbounded old misses")
	}
	before := len(cache.admission)
	oversized := "<p>" + strings.Repeat("large ", 100) + "</p>"
	for range 2 {
		if got := cache.body(oversized); got != referencePublicSearchBody(oversized) || len(cache.admission) != before {
			t.Fatal("oversized body changed admission or projection")
		}
	}
	checkPublicSearchAdmissionBounds(t, cache)
	defaultCache := newPublicSearchBodyCache()
	for i := range maxPublicSearchBodies + maxPublicSearchAdmission + 100 {
		defaultCache.body(fmt.Sprintf("<p>%d</p>", i))
	}
	if len(defaultCache.admission) != maxPublicSearchAdmission {
		t.Fatal("default candidate metadata is not bounded")
	}
	checkPublicSearchAdmissionBounds(t, defaultCache)
}

func TestPublicSearchAdmissionMovesPastObsoleteWorkingSet(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 4, maxBytes: 128}
	for i := range 4 {
		cache.body(fmt.Sprintf("<p>old %d</p>", i))
	}
	// All new digests differ, so none can use the repeated-miss admission path.
	// The periodic admission must still eventually replace the old residents.
	for i := range 4 * publicSearchAdmissionInterval {
		cache.body(fmt.Sprintf("<p>new %d</p>", i))
		checkPublicSearchAdmissionBounds(t, cache)
	}
	for i := range 4 {
		if cache.entries[publicSearchBodyDigest(fmt.Sprintf("<p>old %d</p>", i))] != nil {
			t.Fatal("cache permanently retained an obsolete working set")
		}
	}
}

func checkPublicSearchAdmissionBounds(t *testing.T, cache *publicSearchBodyCache) {
	t.Helper()
	total := 0
	for digest, element := range cache.entries {
		entry := element.Value.(publicSearchBodyEntry)
		if entry.digest != digest || cache.admission[digest] != 0 {
			t.Fatal("inconsistent or duplicate cache identity")
		}
		total += len(entry.text)
	}
	for digest, index := range cache.admission {
		if index == 0 || int(index) >= len(cache.waiting.slots) || cache.waiting.slots[index].digest != digest {
			t.Fatal("inconsistent admission identity")
		}
	}
	if cache.bytes != total || total > cache.maxBytes || len(cache.entries) > cache.maxEntries || cache.recent.Len() != len(cache.entries) ||
		len(cache.admission) > min(cache.maxEntries, maxPublicSearchAdmission) || cache.waiting.Len() != len(cache.admission) {
		t.Fatal("cache or admission exceeded its bound")
	}
	seen := make(map[uint16]bool)
	var previous uint16
	for index := cache.waiting.oldest; index != 0; index = cache.waiting.slots[index].newer {
		if int(index) >= len(cache.waiting.slots) || seen[index] {
			t.Fatal("candidate queue cycle or invalid slot")
		}
		seen[index] = true
		slot := cache.waiting.slots[index]
		if slot.older != previous || cache.admission[slot.digest] != index {
			t.Fatal("candidate queue link or map mismatch")
		}
		previous = index
	}
	if previous != cache.waiting.newest || len(seen) != len(cache.admission) {
		t.Fatal("candidate queue omitted active slots")
	}
	for index := cache.waiting.free; index != 0; index = cache.waiting.slots[index].newer {
		if int(index) >= len(cache.waiting.slots) || seen[index] {
			t.Fatal("free candidate slot is invalid or still active")
		}
		seen[index] = true
	}
	if len(cache.waiting.slots) > 0 && len(seen)+1 != len(cache.waiting.slots) || cap(cache.waiting.slots) > min(cache.maxEntries, maxPublicSearchAdmission)+1 {
		t.Fatal("candidate slot storage is unbounded or lost a free slot")
	}
}
