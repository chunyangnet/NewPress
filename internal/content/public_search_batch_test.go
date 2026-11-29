package content

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func readPublicSearchBatch(t *testing.T, cache *publicSearchBodyCache, sources, projections []string) {
	t.Helper()
	for start := 0; start < len(sources); {
		n, err := cache.fillBodies(t.Context(), sources[start:], projections[start:])
		if err != nil {
			t.Fatal(err)
		}
		start += n
		if start < len(sources) {
			projections[start] = cache.body(sources[start])
			start++
		}
	}
}

func TestPublicSearchBatchMatchesSerialPolicy(t *testing.T) {
	serial := &publicSearchBodyCache{maxEntries: 7, maxBytes: 256}
	batched := &publicSearchBodyCache{maxEntries: 7, maxBytes: 256}
	var sources, got [publicSearchBodyBatchSize]string
	state := func(cache *publicSearchBodyCache) []publicSearchBodyEntry {
		var result []publicSearchBodyEntry
		for entry := cache.recent.Front(); entry != nil; entry = entry.Next() {
			result = append(result, entry.Value.(publicSearchBodyEntry))
		}
		return result
	}
	for round := range 160 {
		for i := range sources {
			sources[i] = fmt.Sprintf("<p>正文 %d &amp; É</p>", (round*11+i)%23)
			switch (round + i) % 13 {
			case 0:
				sources[i] = ""
			case 1:
				sources[i] = "<!--empty-->"
			case 2:
				sources[i] = "<p>" + strings.Repeat("large", 80) + "</p>"
			case 3:
				sources[i] = "<p>long source</p><!--" + strings.Repeat("x", maxPublicSearchSourceSize) + "-->"
			}
		}
		readPublicSearchBatch(t, batched, sources[:], got[:])
		for i, source := range sources {
			if want := serial.body(source); got[i] != want || got[i] != referencePublicSearchBody(source) {
				t.Fatal("batched projection differs from serial and independent reference", round, i)
			}
		}
		if !reflect.DeepEqual(state(serial), state(batched)) || !reflect.DeepEqual(serial.admission, batched.admission) ||
			!reflect.DeepEqual(serial.waiting, batched.waiting) || serial.newMisses != batched.newMisses ||
			serial.bytes != batched.bytes || serial.sourceBytes != batched.sourceBytes {
			t.Fatal("batch changed serial recency, admission, or budgets", round)
		}
		checkPublicSearchSourceBounds(t, batched)
	}
}

func TestPublicSearchBatchDisabledAndEmptyProjection(t *testing.T) {
	sources := []string{"<!--empty-->", "<p>hello 中文</p>", ""}
	for _, cache := range []*publicSearchBodyCache{nil, {}, {maxEntries: 1}, newPublicSearchBodyCache()} {
		for range 2 {
			got := make([]string, len(sources))
			readPublicSearchBatch(t, cache, sources, got)
			if !reflect.DeepEqual(got, []string{"", "hello 中文", ""}) {
				t.Fatal("disabled or empty batch changed projection", got)
			}
		}
	}
}

func TestPublicSearchBatchStopsBeforeMissAndBoundsPrefix(t *testing.T) {
	cache := newPublicSearchBodyCache()
	cache.body("<p>hot</p>")
	cache.body("<!--empty-->")
	for _, miss := range []string{"<p>cold</p>", "<p>" + strings.Repeat("large", MaxContentBytes/5) + "</p>"} {
		got := []string{"untouched", "untouched", "untouched", "untouched"}
		n, err := cache.fillBodies(t.Context(), []string{"<p>hot</p>", "<!--empty-->", miss, "<p>hot</p>"}, got)
		if err != nil || n != 2 || !reflect.DeepEqual(got, []string{"hot", "", "untouched", "untouched"}) || len(cache.entries) != 2 {
			t.Fatal("resident batch parsed a miss or read beyond it", n, err, got)
		}
		if !cache.mu.TryLock() {
			t.Fatal("miss retained the cache lock")
		}
		cache.mu.Unlock()
	}
	sources := make([]string, 2*publicSearchBodyBatchSize)
	got := make([]string, len(sources))
	for i := range sources {
		sources[i], got[i] = "<p>hot</p>", "untouched"
	}
	if n, err := cache.fillBodies(t.Context(), sources, got); err != nil || n != publicSearchBodyBatchSize {
		t.Fatal("resident prefix exceeded its operation bound", n, err)
	}
	for i, projection := range got {
		want := "untouched"
		if i < publicSearchBodyBatchSize {
			want = "hot"
		}
		if projection != want {
			t.Fatal("batch crossed its bounded prefix", i)
		}
	}
}

type publicSearchBatchCancelContext struct {
	context.Context
	remaining int
}

func (ctx *publicSearchBatchCancelContext) Err() error {
	ctx.remaining--
	if ctx.remaining <= 0 {
		return context.Canceled
	}
	return nil
}

func TestPublicSearchBatchCancellationReleasesLock(t *testing.T) {
	cache := newPublicSearchBodyCache()
	cache.body("<p>hot</p>")
	ctx := &publicSearchBatchCancelContext{Context: t.Context(), remaining: 2}
	got := []string{"untouched", "untouched", "untouched"}
	n, err := cache.fillBodies(ctx, []string{"<p>hot</p>", "<p>hot</p>", "<p>hot</p>"}, got)
	if !errors.Is(err, context.Canceled) || n != 1 || !reflect.DeepEqual(got, []string{"hot", "untouched", "untouched"}) {
		t.Fatal("cancellation failed to stop a partially read batch", err, got)
	}
	if !cache.mu.TryLock() {
		t.Fatal("canceled batch retained the cache lock")
	}
	cache.mu.Unlock()
}

func TestPublicSearchBatchConcurrentChurn(t *testing.T) {
	cache := &publicSearchBodyCache{maxEntries: 17, maxBytes: 1024}
	var workers sync.WaitGroup
	for worker := range 16 {
		workers.Go(func() {
			var sources, projections [publicSearchBodyBatchSize]string
			for round := range 50 {
				for i := range sources {
					sources[i] = fmt.Sprintf("<p>%d %d 中文</p>", worker%4, (round+i)%23)
					if i%7 == 0 {
						sources[i] = "<!--shared empty-->"
					}
				}
				readPublicSearchBatch(t, cache, sources[:], projections[:])
				for i, source := range sources {
					if projections[i] != referencePublicSearchBody(source) {
						t.Error("concurrent batch returned a stale projection")
						return
					}
				}
			}
		})
	}
	workers.Wait()
	checkPublicSearchSourceBounds(t, cache)
}
