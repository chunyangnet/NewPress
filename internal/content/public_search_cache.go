package content

import (
	"container/list"
	"context"
	"crypto/sha256"
	"strings"
	"sync"
)

const (
	maxPublicSearchBodies         = 10000
	maxPublicSearchBodyBytes      = 16 << 20
	maxPublicSearchAdmission      = 1024
	publicSearchAdmissionInterval = 64
	maxPublicSearchSourceBytes    = 4 << 20
	maxPublicSearchSourceSize     = 64 << 10
	publicSearchBodyBatchSize     = 32
)

// Cache only a pure projection of sanitized HTML. Visibility, metadata, scores
// and query results always come from the current repository snapshot. Content
// addressing also allows file transaction clones to share the cache safely.
type publicSearchBodyCache struct {
	mu          sync.Mutex
	entries     map[[sha256.Size]byte]*list.Element
	recent      list.List
	bytes       int
	maxEntries  int
	maxBytes    int
	admission   map[[sha256.Size]byte]uint16
	waiting     publicSearchAdmissionQueue
	newMisses   int
	sources     map[string]*list.Element
	sourceBytes int
}

type publicSearchBodyEntry struct {
	digest [sha256.Size]byte
	text   string
	source string
}

func newPublicSearchBodyCache() *publicSearchBodyCache {
	return &publicSearchBodyCache{maxEntries: maxPublicSearchBodies, maxBytes: maxPublicSearchBodyBytes}
}

func (cache *publicSearchBodyCache) body(contentHTML string) string {
	if cache == nil || cache.maxEntries <= 0 || cache.maxBytes <= 0 {
		return PublicSearchBody(contentHTML)
	}
	// Exact source equality is a fast path for resident projections. Retained
	// source bytes have a separate budget and disappear with the body entry.
	// An unindexed source still uses the original content-addressed path.
	if len(contentHTML) <= maxPublicSearchSourceSize {
		cache.mu.Lock()
		if entry := cache.sources[contentHTML]; entry != nil {
			cache.recent.MoveToFront(entry)
			text := entry.Value.(publicSearchBodyEntry).text
			cache.mu.Unlock()
			return text
		}
		cache.mu.Unlock()
	}
	digest := publicSearchBodyDigest(contentHTML)
	cache.mu.Lock()
	if entry := cache.entries[digest]; entry != nil {
		cache.recent.MoveToFront(entry)
		cache.rememberSource(entry, contentHTML)
		text := entry.Value.(publicSearchBodyEntry).text
		cache.mu.Unlock()
		return text
	}
	cache.mu.Unlock()

	// Parsing happens outside the cache lock. Concurrent misses may duplicate
	// this work, but they cannot block hits for unrelated bodies while parsing.
	text := PublicSearchBody(contentHTML)
	if len(text) > cache.maxBytes {
		return text
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if entry := cache.entries[digest]; entry != nil {
		cache.recent.MoveToFront(entry)
		cache.rememberSource(entry, contentHTML)
		return entry.Value.(publicSearchBodyEntry).text
	}
	// A sequential scan larger than the cache otherwise evicts every body
	// before the next query reaches it. Under pressure, remember only a bounded
	// digest and require another miss before displacing cached projections.
	if len(cache.entries) >= cache.maxEntries || cache.bytes+len(text) > cache.maxBytes {
		if !cache.admit(digest) {
			return text
		}
	} else if candidate := cache.admission[digest]; candidate != 0 {
		cache.waiting.remove(candidate)
		delete(cache.admission, digest)
	}
	for len(cache.entries) >= cache.maxEntries || cache.bytes+len(text) > cache.maxBytes {
		oldest := cache.recent.Back()
		entry := oldest.Value.(publicSearchBodyEntry)
		delete(cache.entries, entry.digest)
		if entry.source != "" {
			delete(cache.sources, entry.source)
			cache.sourceBytes -= len(entry.source)
		}
		cache.bytes -= len(entry.text)
		cache.recent.Remove(oldest)
	}
	if cache.entries == nil {
		cache.entries = make(map[[sha256.Size]byte]*list.Element)
	}
	// The extractor's builder can reserve the whole HTML even for a short or
	// empty projection. Retain only the text bytes charged to the cache budget.
	text = strings.Clone(text)
	entry := cache.recent.PushFront(publicSearchBodyEntry{digest: digest, text: text})
	cache.entries[digest] = entry
	cache.rememberSource(entry, contentHTML)
	cache.bytes += len(text)
	return text
}

// Read only a bounded resident prefix. Stop before the first miss so the
// caller can extract and score it individually without retaining a batch of
// large uncached projections. Every resident hit still updates recency.
func (cache *publicSearchBodyCache) fillBodies(ctx context.Context, sources, projections []string) (int, error) {
	if cache == nil || cache.maxEntries <= 0 || cache.maxBytes <= 0 || len(sources) == 0 {
		return 0, ctx.Err()
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	count := min(len(sources), publicSearchBodyBatchSize)
	for index, source := range sources[:count] {
		if err := ctx.Err(); err != nil {
			return index, err
		}
		if len(source) > maxPublicSearchSourceSize {
			return index, nil
		}
		entry := cache.sources[source]
		if entry == nil {
			return index, nil
		}
		cache.recent.MoveToFront(entry)
		projections[index] = entry.Value.(publicSearchBodyEntry).text
	}
	return count, nil
}

// Caller holds mu. Clone only sources that fit, so a short slice cannot retain
// an arbitrarily large backing string. Do not displace cached bodies just to
// make room in this optional lookup table.
func (cache *publicSearchBodyCache) rememberSource(element *list.Element, source string) {
	entry := element.Value.(publicSearchBodyEntry)
	if entry.source != "" || source == "" || len(source) > maxPublicSearchSourceSize ||
		cache.sourceBytes+len(source) > min(cache.maxBytes, maxPublicSearchSourceBytes) {
		return
	}
	if cache.sources == nil {
		cache.sources = make(map[string]*list.Element)
	}
	entry.source = strings.Clone(source)
	cache.sources[entry.source] = element
	cache.sourceBytes += len(entry.source)
	element.Value = entry
}

// Caller holds mu. Admission remembers digests only, in first-miss order. A
// changed working set can replace entries after repeated misses. Periodically
// admit a new digest too, so a workload larger than this history can replace an
// obsolete resident set. This metadata has its own fixed bound.
func (cache *publicSearchBodyCache) admit(digest [sha256.Size]byte) bool {
	if candidate := cache.admission[digest]; candidate != 0 {
		cache.waiting.remove(candidate)
		delete(cache.admission, digest)
		return true
	}
	cache.newMisses++
	if cache.newMisses == publicSearchAdmissionInterval {
		cache.newMisses = 0
		return true
	}
	limit := min(cache.maxEntries, maxPublicSearchAdmission)
	for len(cache.admission) >= limit {
		oldest := cache.waiting.oldest
		delete(cache.admission, cache.waiting.slots[oldest].digest)
		cache.waiting.remove(oldest)
	}
	if cache.admission == nil {
		cache.admission = make(map[[sha256.Size]byte]uint16)
	}
	cache.admission[digest] = cache.waiting.pushFront(digest, limit)
	return false
}

func publicSearchBodyDigest(body string) [sha256.Size]byte {
	// Converting a large string to []byte for Sum256 copies the whole body on
	// every hit. A fixed scratch buffer keeps hashing allocation independent
	// of article length without retaining or using unsafe views of its bytes.
	hash := sha256.New()
	var scratch [4096]byte
	for len(body) > 0 {
		n := copy(scratch[:], body)
		hash.Write(scratch[:n])
		body = body[n:]
	}
	var digest [sha256.Size]byte
	hash.Sum(digest[:0])
	return digest
}
