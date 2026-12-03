package content

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
)

func (r *MemoryRepository) ListSeries(ctx context.Context, query SeriesQuery) (SeriesList, error) {
	if err := ctx.Err(); err != nil {
		return SeriesList{}, err
	}
	q, err := NormalizeSeriesQuery(query)
	if err != nil {
		return SeriesList{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return SeriesList{}, err
	}
	defer r.mu.RUnlock()
	now := r.now()
	if q.PublicOnly && q.PostID > 0 {
		index, err := r.postIndexLockedContext(ctx, q.PostID)
		if err != nil {
			return SeriesList{}, err
		}
		if index < 0 || r.posts[index].Type != TypePost || !PublicAt(r.posts[index], now) {
			return SeriesList{Items: []Series{}}, ctx.Err()
		}
	}
	page := newIndexPage(len(r.series), q.Limit, q.Offset, func(a, b int) bool { return r.series[a].ID > r.series[b].ID })
	needle := strings.ToLower(q.Search)
	for index, item := range r.series {
		if err := ctx.Err(); err != nil {
			return SeriesList{}, err
		}
		if q.PublicOnly && item.Status != StatusPublish || q.Kind != "" && item.Kind != q.Kind ||
			needle != "" && !strings.Contains(strings.ToLower(item.Title+"\n"+item.Description), needle) ||
			q.PostID > 0 && !slices.Contains(item.PostIDs, q.PostID) {
			continue
		}
		page.add(index)
	}
	indexes := page.indices()
	items := make([]Series, len(indexes))
	for i, index := range indexes {
		items[i] = r.series[index]
		if !q.PublicOnly {
			items[i] = cloneSeries(items[i])
		}
	}
	if q.PublicOnly {
		if err := r.filterSeriesPageChapters(ctx, items, now); err != nil {
			return SeriesList{}, err
		}
	}
	return SeriesList{Items: items, Total: page.total}, ctx.Err()
}

// Only chapter membership of returned series is needed after page selection.
// Preserve editorial order and detach the chapter lists before releasing the lock.
func (r *MemoryRepository) filterSeriesPageChapters(ctx context.Context, items []Series, now time.Time) error {
	visible := make(map[int64]bool)
	for _, item := range items {
		for _, id := range item.PostIDs {
			visible[id] = false
		}
	}
	remaining := len(visible)
	for _, post := range r.posts {
		if remaining == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, wanted := visible[post.ID]; wanted {
			visible[post.ID] = post.Type == TypePost && PublicAt(post, now)
			remaining--
		}
	}
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids := make([]int64, 0, len(item.PostIDs))
		for _, id := range item.PostIDs {
			if visible[id] {
				ids = append(ids, id)
			}
		}
		items[i].PostIDs = ids
	}
	return ctx.Err()
}

func (r *MemoryRepository) GetSeries(ctx context.Context, id int64) (Series, error) {
	if err := ctx.Err(); err != nil {
		return Series{}, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return Series{}, err
	}
	defer r.mu.RUnlock()
	for _, s := range r.series {
		if s.ID == id {
			return cloneSeries(s), ctx.Err()
		}
	}
	return Series{}, ErrNotFound
}

func (r *MemoryRepository) SaveSeries(ctx context.Context, id int64, mutation Mutation, input SeriesInput) (Series, error) {
	if err := ctx.Err(); err != nil {
		return Series{}, err
	}
	input, fields := NormalizeSeriesInput(input)
	if len(fields) > 0 {
		return Series{}, &ValidationError{Fields: fields}
	}
	if err := r.mu.LockContext(ctx); err != nil {
		return Series{}, err
	}
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Series{}, err
	}
	if err := CheckSeriesRedirectWrite(ctx); err != nil {
		return Series{}, err
	}
	index := -1
	for i, s := range r.series {
		if err := ctx.Err(); err != nil {
			return Series{}, err
		}
		if s.ID == id {
			index = i
		}
	}
	if id < 0 || id > 0 && index < 0 {
		return Series{}, ErrNotFound
	}
	if id == 0 && mutation.ExpectedVersion != 0 || id > 0 && r.series[index].Version != mutation.ExpectedVersion {
		return Series{}, ErrVersionConflict
	}
	if id > 0 && r.series[index].Version >= math.MaxInt64-1 {
		return Series{}, ErrVersionConflict
	}
	for _, s := range r.series {
		if err := ctx.Err(); err != nil {
			return Series{}, err
		}
		if s.ID != id && s.Slug == input.Slug {
			return Series{}, ErrSlugConflict
		}
	}
	posts := make(map[int64]Post, len(input.PostIDs))
	for _, postID := range input.PostIDs {
		posts[postID] = Post{}
	}
	remaining := len(posts)
	for _, p := range r.posts {
		if remaining == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return Series{}, err
		}
		if _, wanted := posts[p.ID]; !wanted {
			continue
		}
		if posts[p.ID].ID == 0 {
			posts[p.ID] = p
			remaining--
		}
		if remaining == 0 {
			break
		}
	}
	for _, postID := range input.PostIDs {
		if err := ctx.Err(); err != nil {
			return Series{}, err
		}
		if posts[postID].ID == 0 || posts[postID].Type != TypePost {
			return Series{}, &ValidationError{Fields: map[string]string{"post_ids": "收录的文章已不存在或不再是文章类型，请重新选择"}}
		}
	}
	now := r.now().UTC()
	if id == 0 {
		if len(r.series) >= MaxSeries || r.nextSeriesID >= math.MaxInt64-1 {
			return Series{}, &ValidationError{Fields: map[string]string{"title": "专题与系列已达到数量上限"}}
		}
		item := Series{SeriesInput: input, ID: r.nextSeriesID, Version: 1, CreatedAt: now, UpdatedAt: now}
		r.nextSeriesID++
		r.series = append(r.series, item)
		return cloneSeries(item), nil
	}
	item := r.series[index]
	if EqualSeriesInput(item.SeriesInput, input) {
		return cloneSeries(item), nil
	}
	item.SeriesInput, item.Version, item.UpdatedAt = input, item.Version+1, now
	r.series[index] = item
	return cloneSeries(item), nil
}

func (r *MemoryRepository) DeleteSeries(ctx context.Context, id int64, m Mutation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.mu.LockContext(ctx); err != nil {
		return err
	}
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckSeriesRedirectWrite(ctx); err != nil {
		return err
	}
	for i, s := range r.series {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.ID != id {
			continue
		}
		if m.ExpectedVersion != s.Version {
			return ErrVersionConflict
		}
		r.series = append(r.series[:i], r.series[i+1:]...)
		return nil
	}
	return ErrNotFound
}

func (r *MemoryRepository) publicSeriesLocked(ctx context.Context, item Series, now time.Time) (Series, []Post, error) {
	wanted := make(map[int64]struct{}, len(item.PostIDs))
	for _, id := range item.PostIDs {
		if err := ctx.Err(); err != nil {
			return Series{}, nil, err
		}
		wanted[id] = struct{}{}
	}
	visible := map[int64]Post{}
	for _, p := range r.posts {
		if err := ctx.Err(); err != nil {
			return Series{}, nil, err
		}
		if _, ok := wanted[p.ID]; ok && p.Type == TypePost && PublicAt(p, now) {
			visible[p.ID] = p
		}
	}
	ids := []int64{}
	posts := []Post{}
	for _, id := range item.PostIDs {
		if err := ctx.Err(); err != nil {
			return Series{}, nil, err
		}
		if p, ok := visible[id]; ok {
			ids = append(ids, id)
			posts = append(posts, clonePost(p))
		}
	}
	item.PostIDs = ids
	return item, posts, nil
}

func (r *MemoryRepository) PublishedSeries(ctx context.Context, slug string) (Series, []Post, error) {
	if err := ctx.Err(); err != nil {
		return Series{}, nil, err
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return Series{}, nil, err
	}
	defer r.mu.RUnlock()
	for _, s := range r.series {
		if err := ctx.Err(); err != nil {
			return Series{}, nil, err
		}
		if s.Slug == slug && s.Status == StatusPublish {
			item, posts, err := r.publicSeriesLocked(ctx, s, r.now())
			return item, posts, err
		}
	}
	return Series{}, nil, ErrNotFound
}
