package content

import "context"

type snippetAccessKey struct{}

// WithSnippetAccess binds interactive operations to their original authority.
// The resolver must not enter this content store or write an HTTP response.
// Database writes bind their existing transaction to the callback context.
func WithSnippetAccess(ctx context.Context, resolve func(context.Context) (SnippetAccess, error)) context.Context {
	return context.WithValue(ctx, snippetAccessKey{}, resolve)
}

func ResolveSnippetAccess(ctx context.Context, original SnippetAccess, write bool) (SnippetAccess, error) {
	if err := ctx.Err(); err != nil {
		return SnippetAccess{}, err
	}
	current := original
	if resolve, _ := ctx.Value(snippetAccessKey{}).(func(context.Context) (SnippetAccess, error)); resolve != nil {
		var err error
		current, err = resolve(ctx)
		if err != nil {
			return SnippetAccess{}, err
		}
		if current.UserID != original.UserID || current.Identity != original.Identity || current.Actor != original.Actor {
			return SnippetAccess{}, ErrSnippetPermission
		}
		current.Read = current.Read && original.Read
		current.WriteOwn = (current.WriteOwn || current.Manage) && (original.WriteOwn || original.Manage)
		current.Manage = current.Manage && original.Manage
	}
	if err := CheckSnippetAccess(current, write); err != nil {
		return SnippetAccess{}, err
	}
	return current, ctx.Err()
}

func checkSnippetManager(ctx context.Context, original SnippetAccess) error {
	a, err := ResolveSnippetAccess(ctx, original, true)
	if err != nil {
		return err
	}
	if !a.Manage {
		return ErrSnippetPermission
	}
	return nil
}

// SnippetReadGuard describes a prepared representation, including its query
// scope. Counts and history prepared as a manager need that scope at output.
// Revision bodies are immutable; checking their object's version suffices.
type SnippetReadGuard struct {
	Snippets      []Snippet
	Posts         []SnippetSelection
	Manage, Write bool
}

func CheckSnippetReadState(g SnippetReadGuard, a SnippetAccess, snippets map[int64]Snippet, posts map[int64]PostState) error {
	if err := CheckSnippetAccess(a, g.Write); err != nil {
		return err
	}
	if g.Manage && !a.Manage {
		return ErrSnippetPermission
	}
	for _, expected := range g.Snippets {
		current, ok := snippets[expected.ID]
		if !ok || !SnippetReadable(current, a) {
			return ErrNotFound
		}
		if current.Version != expected.Version {
			return ErrVersionConflict
		}
	}
	for _, expected := range g.Posts {
		current, ok := posts[expected.ID]
		if !ok {
			return ErrNotFound
		}
		if !SnippetPostWritable(Post{AuthorID: current.AuthorID}, a) {
			return ErrSnippetPermission
		}
		if current.Version != expected.Version {
			return ErrVersionConflict
		}
	}
	return nil
}

func (r *MemoryRepository) CheckSnippetRead(ctx context.Context, g SnippetReadGuard, a SnippetAccess) error {
	if len(g.Snippets) > MaxSnippets || len(g.Posts) > MaxBulkMutations {
		return ErrSnippetCapacity
	}
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	snippets := make(map[int64]Snippet, len(g.Snippets))
	for _, expected := range g.Snippets {
		if s, _, err := r.snippetLocked(expected.ID); err == nil {
			snippets[s.ID] = s.Snippet
		}
	}
	posts := make(map[int64]PostState, len(g.Posts))
	for _, expected := range g.Posts {
		if i := r.postIndexLocked(expected.ID); i >= 0 {
			posts[expected.ID] = postState(r.posts[i])
		}
	}
	current, err := ResolveSnippetAccess(ctx, a, g.Write)
	if err != nil {
		return err
	}
	if err = CheckSnippetReadState(g, current, snippets, posts); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *FileRepository) CheckSnippetRead(ctx context.Context, g SnippetReadGuard, a SnippetAccess) error {
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	return r.state.CheckSnippetRead(ctx, g, a)
}

func (r *MemoryRepository) checkSnippetUpdateAccess(ctx context.Context, u SnippetUpdate, original SnippetAccess) error {
	a, err := ResolveSnippetAccess(ctx, original, true)
	if err != nil {
		return err
	}
	for _, item := range u.Items {
		i := r.postIndexLocked(item.ID)
		if i < 0 {
			return ErrNotFound
		}
		if !SnippetPostWritable(r.posts[i], a) {
			return ErrSnippetPermission
		}
	}
	return nil
}
