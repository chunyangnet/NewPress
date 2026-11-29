package content

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func checkPublicSearchSourceBounds(t *testing.T, cache *publicSearchBodyCache) {
	t.Helper()
	bytes := 0
	for source, element := range cache.sources {
		entry := element.Value.(publicSearchBodyEntry)
		if source == "" || source != entry.source || cache.entries[publicSearchBodyDigest(source)] != element ||
			entry.text != referencePublicSearchBody(source) || len(source) > maxPublicSearchSourceSize {
			t.Fatal("source lookup does not identify a resident projection")
		}
		bytes += len(source)
	}
	for _, element := range cache.entries {
		entry := element.Value.(publicSearchBodyEntry)
		if entry.source != "" && cache.sources[entry.source] != element {
			t.Fatal("resident source missing from lookup")
		}
	}
	if bytes != cache.sourceBytes || bytes > min(cache.maxBytes, maxPublicSearchSourceBytes) || len(cache.sources) > len(cache.entries) {
		t.Fatal("source lookup exceeded its independent budget")
	}
	checkPublicSearchAdmissionBounds(t, cache)
}

func TestPublicSearchSourceBoundsAndExactIdentity(t *testing.T) {
	cache := newPublicSearchBodyCache()
	for i := range 160 {
		source := fmt.Sprintf("<!-- %d %s --><p>same projection</p>", i, strings.Repeat("x", 40000))
		if cache.body(source) != "same projection" {
			t.Fatal("source changed projection")
		}
	}
	if len(cache.sources) == 0 || len(cache.sources) == len(cache.entries) || cache.sourceBytes > maxPublicSearchSourceBytes {
		t.Fatal("fixture did not exercise source-budget fallback")
	}
	for _, source := range []string{"", "<p>alpha</p>", "<p>bravo</p>", "<p>" + strings.Repeat("z", maxPublicSearchSourceSize) + "</p>"} {
		for range 3 {
			if cache.body(source) != referencePublicSearchBody(source) {
				t.Fatal("exact source lookup returned stale projection")
			}
		}
	}
	checkPublicSearchSourceBounds(t, cache)
}

func TestPublicSearchSourceEviction(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 7, maxBytes: 1024}
	for i := range 200 {
		source := fmt.Sprintf("<p>source %d</p>", i)
		for range 2 {
			if cache.body(source) != referencePublicSearchBody(source) {
				t.Fatal("source changed during churn")
			}
		}
		checkPublicSearchSourceBounds(t, cache)
	}
	if cache.sources["<p>source 0</p>"] != nil {
		t.Fatal("source retained after its body was evicted")
	}
}

func TestPublicSearchSourceSizeAndRefill(t *testing.T) {
	for _, size := range []int{maxPublicSearchSourceSize - 1, maxPublicSearchSourceSize, maxPublicSearchSourceSize + 1} {
		t.Run(fmt.Sprintf("bytes-%d", size), func(t *testing.T) {
			cache := newPublicSearchBodyCache()
			prefix, suffix := "<p>x</p><!--", "-->"
			source := prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
			for range 2 {
				if cache.body(source) != "x" {
					t.Fatal("source-size fallback changed projection")
				}
			}
			if (cache.sources[source] != nil) != (size <= maxPublicSearchSourceSize) {
				t.Fatal("source-size limit was not applied exactly")
			}
			checkPublicSearchSourceBounds(t, cache)
		})
	}
	t.Run("budget-refill", func(t *testing.T) {
		// The first key exactly fills the source budget. Other projections fit
		// the body budget and become indexable when the oldest body is evicted.
		source := "<!--" + strings.Repeat("x", 57) + "-->"
		cache := &publicSearchBodyCache{maxEntries: 2, maxBytes: len(source)}
		cache.body(source)
		cache.body("<p>a</p>")
		if cache.sourceBytes != cache.maxBytes || cache.sources["<p>a</p>"] != nil {
			t.Fatal("fixture did not fill the independent source budget")
		}
		for range 2 {
			cache.body("<p>b</p>")
		}
		if cache.sources[source] != nil || cache.sources["<p>a</p>"] != nil {
			t.Fatal("eviction did not release the source key as expected")
		}
		if cache.body("<p>a</p>") != "a" || cache.sources["<p>a</p>"] == nil {
			t.Fatal("resident digest hit did not refill the source lookup")
		}
		checkPublicSearchSourceBounds(t, cache)
	})
}

func TestPublicSearchSourceConcurrentChurn(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 17, maxBytes: 1024}
	var workers sync.WaitGroup
	for worker := range 8 {
		workers.Go(func() {
			for i := range 100 {
				source := fmt.Sprintf("<p>%d %d 中文</p>", worker, i%23)
				if cache.body(source) != referencePublicSearchBody(source) {
					t.Error("concurrent source lookup changed output")
				}
			}
		})
	}
	workers.Wait()
	checkPublicSearchSourceBounds(t, cache)
}
