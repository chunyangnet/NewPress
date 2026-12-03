package content

import "context"

func (r *FileRepository) ListSeries(ctx context.Context, q SeriesQuery) (SeriesList, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return SeriesList{}, err
	}
	defer r.mu.RUnlock()
	return r.state.ListSeries(ctx, q)
}
func (r *FileRepository) GetSeries(ctx context.Context, id int64) (Series, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return Series{}, err
	}
	defer r.mu.RUnlock()
	return r.state.GetSeries(ctx, id)
}
func (r *FileRepository) PublishedSeries(ctx context.Context, slug string) (Series, []Post, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return Series{}, nil, err
	}
	defer r.mu.RUnlock()
	return r.state.PublishedSeries(ctx, slug)
}
func (r *FileRepository) SaveSeries(ctx context.Context, id int64, m Mutation, input SeriesInput) (Series, error) {
	ctx = seriesRedirectCommitContext(ctx)
	return fileContentChangeWithClone(ctx, r, nil, cloneSeriesContentState, func(state *MemoryRepository) (Series, error) { return state.SaveSeries(ctx, id, m, input) })
}
func (r *FileRepository) DeleteSeries(ctx context.Context, id int64, m Mutation) error {
	ctx = seriesRedirectCommitContext(ctx)
	_, err := fileContentChangeWithClone(ctx, r, nil, cloneSeriesContentState, func(state *MemoryRepository) (struct{}, error) { return struct{}{}, state.DeleteSeries(ctx, id, m) })
	return err
}
