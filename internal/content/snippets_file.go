package content

import (
	"context"
	"newpress.local/newpress/internal/contenthtml"
)

func (r *FileRepository) ListSnippets(ctx context.Context, a SnippetAccess, limit, offset int) (SnippetList, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetList{}, err
	}
	defer r.mu.RUnlock()
	return r.state.ListSnippets(ctx, a, limit, offset)
}
func (r *FileRepository) GetSnippet(ctx context.Context, id int64, a SnippetAccess) (SnippetRecord, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetRecord{}, err
	}
	defer r.mu.RUnlock()
	return r.state.GetSnippet(ctx, id, a)
}
func (r *FileRepository) ResolveSnippets(ctx context.Context, keys []contenthtml.SnippetKey) (map[contenthtml.SnippetKey]string, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer r.mu.RUnlock()
	return r.state.ResolveSnippets(ctx, keys)
}
func (r *FileRepository) SnippetImpacts(ctx context.Context, id int64, a SnippetAccess, limit, offset int) (SnippetImpacts, error) {
	state := r.searchState.Load()
	if err := ctx.Err(); err != nil {
		// Published file snapshots are immutable. Preserve the existing
		// permission/not-found precedence without waiting on a cancelled lock.
		if accessErr := CheckSnippetAccess(a, true); accessErr != nil {
			return SnippetImpacts{}, accessErr
		}
		s, _, readErr := state.snippetLocked(id)
		if readErr != nil || !SnippetReadable(s.Snippet, a) {
			return SnippetImpacts{}, ErrNotFound
		}
		return SnippetImpacts{}, err
	}
	return state.SnippetImpacts(ctx, id, a, limit, offset)
}
func (r *FileRepository) PreviewSnippetUpdate(ctx context.Context, u SnippetUpdate, a SnippetAccess) (SnippetPlan, error) {
	if err := r.mu.RLockContext(ctx); err != nil {
		return SnippetPlan{}, err
	}
	defer r.mu.RUnlock()
	return r.state.PreviewSnippetUpdate(ctx, u, a)
}
func (r *FileRepository) SaveSnippet(ctx context.Context, id int64, m Mutation, input SnippetInput, a SnippetAccess) (Snippet, error) {
	ctx = context.WithValue(ctx, contentCommitCheckKey{}, func(bound context.Context) error { return checkSnippetManager(bound, a) })
	return fileContentChange(ctx, r, func(state *MemoryRepository) (Snippet, error) { return state.SaveSnippet(ctx, id, m, input, a) })
}
func (r *FileRepository) WithdrawSnippet(ctx context.Context, id int64, m Mutation, a SnippetAccess) (Snippet, error) {
	ctx = context.WithValue(ctx, contentCommitCheckKey{}, func(bound context.Context) error { return checkSnippetManager(bound, a) })
	return fileContentChangeWithConfirmation(ctx, r,
		func(state *MemoryRepository) (Snippet, bool, error) {
			if err := checkSnippetManager(ctx, a); err != nil {
				return Snippet{}, false, err
			}
			v, ok, err := state.confirmSnippetWithdrawal(ctx, id, m, a)
			if err == nil {
				err = checkSnippetManager(ctx, a)
			}
			return v, ok, err
		},
		func(state *MemoryRepository) (Snippet, error) { return state.WithdrawSnippet(ctx, id, m, a) })
}
func (r *FileRepository) ApplySnippetUpdate(ctx context.Context, u SnippetUpdate, a SnippetAccess) (SnippetResult, error) {
	var result SnippetResult
	ctx = context.WithValue(ctx, contentCommitCheckKey{}, func(bound context.Context) error {
		if result.Replayed {
			_, err := ResolveSnippetAccess(bound, a, true)
			return err
		}
		return r.state.checkSnippetUpdateAccess(bound, u, a)
	})
	return fileContentChangeWithConfirmation(ctx, r,
		func(state *MemoryRepository) (SnippetResult, bool, error) {
			current, err := ResolveSnippetAccess(ctx, a, true)
			if err != nil {
				return SnippetResult{}, false, err
			}
			v, ok, err := state.confirmSnippetUpdate(ctx, u, current)
			if err == nil {
				_, err = ResolveSnippetAccess(ctx, current, true)
			}
			return v, ok, err
		},
		func(state *MemoryRepository) (SnippetResult, error) {
			var err error
			result, err = state.ApplySnippetUpdate(ctx, u, a)
			return result, err
		})
}
