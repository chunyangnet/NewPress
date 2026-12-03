package content

import (
	"context"
	"math"
	"slices"

	"newpress.local/newpress/internal/contenthtml"
)

func snippetPage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 24
	}
	return min(limit, 100), max(0, offset)
}

func (r *MemoryRepository) snippetLocked(id int64) (SnippetRecord, int, error) {
	for i, s := range r.snippets {
		if s.ID == id {
			return s, i, nil
		}
	}
	return SnippetRecord{}, -1, ErrNotFound
}

func (r *MemoryRepository) ListSnippets(ctx context.Context, a SnippetAccess, limit, offset int) (SnippetList, error) {
	if err := CheckSnippetAccess(a, false); err != nil {
		return SnippetList{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetList{}, err
	}
	defer r.mu.RUnlock()
	var err error
	a, err = ResolveSnippetAccess(ctx, a, false)
	if err != nil {
		return SnippetList{}, err
	}
	limit, offset = snippetPage(limit, offset)
	page := SnippetList{Items: []Snippet{}}
	for i := len(r.snippets) - 1; i >= 0; i-- {
		snippet := &r.snippets[i].Snippet
		if !SnippetReadable(*snippet, a) {
			continue
		}
		if page.Total >= offset && len(page.Items) < limit {
			if len(page.Items) == 0 {
				page.Items = make([]Snippet, 0, min(limit, i+1))
			}
			page.Items = append(page.Items, *snippet)
		}
		page.Total++
	}
	return page, ctx.Err()
}

func (r *MemoryRepository) GetSnippet(ctx context.Context, id int64, a SnippetAccess) (SnippetRecord, error) {
	if err := CheckSnippetAccess(a, false); err != nil {
		return SnippetRecord{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetRecord{}, err
	}
	defer r.mu.RUnlock()
	var err error
	a, err = ResolveSnippetAccess(ctx, a, false)
	if err != nil {
		return SnippetRecord{}, err
	}
	s, _, err := r.snippetLocked(id)
	if err != nil || !SnippetReadable(s.Snippet, a) {
		return SnippetRecord{}, ErrNotFound
	}
	return SnippetRecordForAccess(s, a), ctx.Err()
}

func (r *MemoryRepository) SaveSnippet(ctx context.Context, id int64, m Mutation, input SnippetInput, a SnippetAccess) (Snippet, error) {
	if CheckSnippetAccess(a, true) != nil || !a.Manage {
		return Snippet{}, ErrSnippetPermission
	}
	if err := r.mu.LockContext(ctx); err != nil {
		return Snippet{}, err
	}
	defer r.mu.Unlock()
	if err := checkSnippetManager(ctx, a); err != nil {
		return Snippet{}, err
	}
	var current SnippetRecord
	index := -1
	if id != 0 {
		var err error
		current, index, err = r.snippetLocked(id)
		if err != nil {
			return Snippet{}, err
		}
	}
	if id == 0 {
		if len(r.snippets) >= MaxSnippets || r.nextSnippetID >= math.MaxInt64-1 {
			return Snippet{}, ErrSnippetCapacity
		}
		id = r.nextSnippetID
	}
	next, err := NextSnippetRecord(current, id, m, input, a, r.now().UTC())
	if err != nil {
		return Snippet{}, err
	}
	size, revisions := SnippetStorageSize(next), len(next.Revisions)
	for i, s := range r.snippets {
		if i != index {
			size += SnippetStorageSize(s)
			revisions += len(s.Revisions)
		}
	}
	if size > MaxSnippetStorageBytes || revisions > MaxSnippetRevisions {
		return Snippet{}, ErrSnippetCapacity
	}
	if err := checkSnippetManager(ctx, a); err != nil {
		return Snippet{}, err
	}
	if index < 0 {
		r.snippets = append(r.snippets, next)
		r.nextSnippetID++
	} else {
		r.snippets[index] = next
	}
	r.contentSchema = max(r.contentSchema, 2)
	return next.Snippet, nil
}

func (r *MemoryRepository) WithdrawSnippet(ctx context.Context, id int64, m Mutation, a SnippetAccess) (Snippet, error) {
	if CheckSnippetAccess(a, true) != nil || !a.Manage {
		return Snippet{}, ErrSnippetPermission
	}
	if err := r.mu.LockContext(ctx); err != nil {
		return Snippet{}, err
	}
	defer r.mu.Unlock()
	if err := checkSnippetManager(ctx, a); err != nil {
		return Snippet{}, err
	}
	s, index, err := r.snippetLocked(id)
	if err != nil {
		return Snippet{}, err
	}
	s, err = WithdrawSnippetRecord(s, m, a, r.now().UTC())
	if err != nil {
		return Snippet{}, err
	}
	if err := checkSnippetManager(ctx, a); err != nil {
		return Snippet{}, err
	}
	r.snippets[index] = s
	r.contentSchema = max(r.contentSchema, 2)
	return s.Snippet, nil
}

func (r *MemoryRepository) ResolveSnippets(ctx context.Context, keys []contenthtml.SnippetKey) (map[contenthtml.SnippetKey]string, error) {
	if len(keys) > MaxSnippetResolve {
		return nil, ErrSnippetCapacity
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer r.mu.RUnlock()
	result := map[contenthtml.SnippetKey]string{}
	for _, key := range keys {
		s, _, err := r.snippetLocked(key.ID)
		if err != nil || !SnippetVersionShared(s.Snippet, key.Version) {
			continue
		}
		if index, found := slices.BinarySearchFunc(s.Revisions, key.Version, func(rev SnippetRevision, version int64) int {
			if rev.Version < version {
				return -1
			}
			if rev.Version > version {
				return 1
			}
			return 0
		}); found {
			result[key] = s.Revisions[index].ContentHTML
		}
	}
	return result, ctx.Err()
}

func (r *MemoryRepository) SnippetImpacts(ctx context.Context, id int64, a SnippetAccess, limit, offset int) (SnippetImpacts, error) {
	if err := CheckSnippetAccess(a, true); err != nil {
		return SnippetImpacts{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetImpacts{}, err
	}
	defer r.mu.RUnlock()
	var err error
	a, err = ResolveSnippetAccess(ctx, a, true)
	if err != nil {
		return SnippetImpacts{}, err
	}
	s, _, err := r.snippetLocked(id)
	if err != nil || !SnippetReadable(s.Snippet, a) {
		return SnippetImpacts{}, ErrNotFound
	}
	limit, offset = snippetPage(limit, offset)
	// Clamp before addition: an unbounded offset must not overflow or reserve
	// an unbounded array. Continue counting even when the page is out of range.
	prefix := 0
	if offset < len(r.posts) {
		prefix = offset + min(limit, len(r.posts)-offset)
	}
	window := snippetImpactWindow{posts: r.posts, limit: prefix}
	total := 0
	for index, p := range r.posts {
		if err := ctx.Err(); err != nil {
			return SnippetImpacts{}, err
		}
		if SnippetPostWritable(p, a) {
			references := 0
			for _, ref := range r.snippetPostCounts[p.ID] {
				if ref.ID == id {
					references += ref.Count
				}
			}
			if references > 0 {
				total++
				window.add(index)
			}
		}
	}
	window.order()
	start := min(offset, len(window.indexes))
	items := make([]SnippetImpact, 0, len(window.indexes)-start)
	for _, index := range window.indexes[start:] {
		post := r.posts[index]
		items = append(items, indexedSnippetImpact(post, id, s.CurrentVersion, r.snippetPostCounts[post.ID]))
	}
	return SnippetImpacts{s.Snippet, items, total}, ctx.Err()
}

func (r *MemoryRepository) snippetPlanLocked(u SnippetUpdate, a SnippetAccess) (SnippetPlan, error) {
	s, _, err := r.snippetLocked(u.SnippetID)
	if err != nil {
		return SnippetPlan{}, err
	}
	posts := make([]Post, 0, len(u.Items))
	for _, item := range u.Items {
		for _, p := range r.posts {
			if p.ID == item.ID {
				posts = append(posts, p)
				break
			}
		}
	}
	return BuildSnippetPlan(s.Snippet, posts, u, a)
}

func (r *MemoryRepository) PreviewSnippetUpdate(ctx context.Context, u SnippetUpdate, a SnippetAccess) (SnippetPlan, error) {
	if err := CheckSnippetAccess(a, true); err != nil {
		return SnippetPlan{}, err
	}
	u, err := NormalizeSnippetUpdate(u, false)
	if err != nil {
		return SnippetPlan{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetPlan{}, err
	}
	defer r.mu.RUnlock()
	a, err = ResolveSnippetAccess(ctx, a, true)
	if err != nil {
		return SnippetPlan{}, err
	}
	return r.snippetPlanLocked(u, a)
}

func (r *MemoryRepository) ApplySnippetUpdate(ctx context.Context, u SnippetUpdate, a SnippetAccess) (SnippetResult, error) {
	if err := CheckSnippetAccess(a, true); err != nil {
		return SnippetResult{}, err
	}
	u, err := NormalizeSnippetUpdate(u, true)
	if err != nil {
		return SnippetResult{}, err
	}
	if err := r.mu.LockContext(ctx); err != nil {
		return SnippetResult{}, err
	}
	defer r.mu.Unlock()
	a, err = ResolveSnippetAccess(ctx, a, true)
	if err != nil {
		return SnippetResult{}, err
	}
	fingerprint := SnippetUpdateFingerprint(u, a)
	for _, receipt := range r.snippetReceipts {
		if receipt.Identity == a.Identity && receipt.RequestKey == u.RequestKey {
			if receipt.Fingerprint != fingerprint {
				return SnippetResult{}, ErrSnippetReplay
			}
			if _, err := ResolveSnippetAccess(ctx, a, true); err != nil {
				return SnippetResult{}, err
			}
			receipt.Items = slices.Clone(receipt.Items)
			return SnippetResult{Receipt: receipt, Replayed: true}, nil
		}
	}
	plan, err := r.snippetPlanLocked(u, a)
	if err != nil {
		return SnippetResult{}, err
	}
	if plan.Digest != u.Digest {
		return SnippetResult{}, ErrVersionConflict
	}
	now := r.now().UTC()
	receipt := NewSnippetReceipt(u, plan, a, now)
	size, added := r.snippetReceiptSizeLocked(), SnippetReceiptSize(receipt)
	if len(r.snippetReceipts) >= MaxSnippetReceipts || added > MaxSnippetReceiptBytes-size || r.nextRevisionID > math.MaxInt64-int64(len(plan.Items))-1 {
		return SnippetResult{}, ErrSnippetCapacity
	}
	// Prepare expensive normalization before the final authority check. Nothing
	// in the published state changes until every selected post is ready.
	prepared := make([]Post, 0, len(plan.Items))
	for _, item := range plan.Items {
		for _, p := range r.posts {
			if p.ID == item.ID {
				if err := ctx.Err(); err != nil {
					return SnippetResult{}, err
				}
				p.ContentSource, _ = contenthtml.UpdateSnippetReferences(p.ContentSource, u.SnippetID, plan.Snippet.CurrentVersion)
				p.ContentHTML = contenthtml.Sanitize(p.ContentSource)
				p.Version++
				p.UpdatedAt = now
				prepared = append(prepared, p)
				break
			}
		}
	}
	if err := r.checkSnippetUpdateAccess(ctx, u, a); err != nil {
		return SnippetResult{}, err
	}
	for _, p := range prepared {
		r.posts[r.postIndexLocked(p.ID)] = p
		r.recordRevisionLocked(p, a.Actor)
		delete(r.autosaves, p.ID)
	}
	// Receipt metadata and Items are immutable after storage; file candidates
	// may share the selection arrays with earlier committed snapshots.
	r.snippetReceipts = append(r.snippetReceipts, receipt)
	r.snippetReceiptBytes, r.snippetReceiptCount = size+added, len(r.snippetReceipts)
	r.contentSchema = max(r.contentSchema, 2)
	receipt.Items = slices.Clone(receipt.Items)
	return SnippetResult{Receipt: receipt}, nil
}

// Stored receipts are immutable and only appended through ApplySnippetUpdate.
// Full file validation seeds this derived total; successful appends advance it.
// Detached/assembled states without a matching count are counted without
// publishing a cache change, so a rejected operation leaves their state alone.
// Any future replacement/removal of old receipts must invalidate this total.
func (r *MemoryRepository) snippetReceiptSizeLocked() int {
	if r.snippetReceiptCount == len(r.snippetReceipts) {
		return r.snippetReceiptBytes
	}
	size := 0
	for _, receipt := range r.snippetReceipts {
		added := SnippetReceiptSize(receipt)
		if added > MaxSnippetReceiptBytes-size {
			return MaxSnippetReceiptBytes + 1
		}
		size += added
	}
	return size
}
