package content

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestPublicSearchAdmissionMetadataReference(t *testing.T) {
	for _, capacity := range []int{1, 2, 17, 1024, 2048} {
		t.Run(fmt.Sprint(capacity), func(t *testing.T) {
			cache := &publicSearchBodyCache{maxEntries: capacity, maxBytes: 1}
			// An intentionally simple ordered slice is independent of either
			// production queue representation, including arbitrary removals.
			var pending [][sha256.Size]byte
			misses := 0
			reference := func(digest [sha256.Size]byte) bool {
				if index := slices.Index(pending, digest); index >= 0 {
					pending = slices.Delete(pending, index, index+1)
					return true
				}
				misses++
				if misses == 64 {
					misses = 0
					return true
				}
				if len(pending) >= min(capacity, 1024) {
					pending = slices.Delete(pending, 0, 1)
				}
				pending = append(pending, digest)
				return false
			}
			random := rand.New(rand.NewPCG(uint64(capacity), 20261128))
			for step := range 100000 {
				var digest [sha256.Size]byte
				value := uint64(step)
				if step%3 != 0 {
					value = uint64(random.IntN(4 * capacity))
				}
				binary.LittleEndian.PutUint64(digest[:8], value)
				if got, want := cache.admit(digest), reference(digest); got != want {
					t.Fatalf("step %d decision %v, want %v", step, got, want)
				}
				if cache.newMisses != misses || len(cache.admission) != len(pending) || cache.waiting.Len() != len(pending) {
					t.Fatal("admission state diverged", step)
				}
				if step%127 == 0 || step == 99999 {
					checkPublicSearchAdmissionBounds(t, cache)
					for _, candidate := range pending {
						if _, ok := cache.admission[candidate]; !ok {
							t.Fatal("candidate set diverged", step)
						}
					}
				}
			}
		})
	}
}

func TestPublicSearchAdmissionMetadataFreeCapacity(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 4, maxBytes: 9}
	cache.body("<p>aaaa</p>")
	cache.body("<p>bbbb</p>")
	candidate := "<p>cc</p>"
	cache.body(candidate)
	if len(cache.admission) != 1 {
		t.Fatal("expected a pressure candidate")
	}
	cache.body("<p>dd</p>")
	cache.body("<p>dd</p>") // Evicts four bytes and retains only two in their place.
	if cache.bytes != 6 || len(cache.admission) != 1 {
		t.Fatal("fixture did not free enough capacity")
	}
	if got := cache.body(candidate); got != "cc" || cache.bytes != 8 || len(cache.admission) != 0 {
		t.Fatal("admitting with free capacity did not remove the old candidate")
	}
	checkPublicSearchAdmissionBounds(t, cache)
}

func BenchmarkPublicSearchAdmissionMetadata(b *testing.B) {
	for _, capacity := range []int{17, 1024} {
		for _, shape := range []string{"scan", "repeat"} {
			b.Run(fmt.Sprintf("%d-%s", capacity, shape), func(b *testing.B) {
				cache := &publicSearchBodyCache{maxEntries: capacity, maxBytes: 1}
				digests := make([][sha256.Size]byte, 4*capacity)
				for i := range digests {
					binary.LittleEndian.PutUint64(digests[i][:8], uint64(i))
					cache.admit(digests[i])
				}
				i := 0
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					cache.admit(digests[i])
					if shape == "repeat" {
						cache.admit(digests[i])
					}
					i++
					if i == len(digests) {
						i = 0
					}
				}
			})
		}
	}
}
