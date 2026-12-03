package content

import "context"

type snippetDraftAccessKey struct{}
type contentCommitCheckKey struct{}

// WithSnippetDraftAccess binds an interactive draft request to its original
// session. Resolvers must not read this content store or write a response:
// they can run under its lock or with a database transaction bound to ctx.
func WithSnippetDraftAccess(ctx context.Context, resolve func(context.Context) (SnippetAccess, error)) context.Context {
	return context.WithValue(ctx, snippetDraftAccessKey{}, resolve)
}

func ResolveSnippetDraftAccess(ctx context.Context, original SnippetAccess) (SnippetAccess, error) {
	if err := ctx.Err(); err != nil {
		return SnippetAccess{}, err
	}
	current := original
	if resolve, _ := ctx.Value(snippetDraftAccessKey{}).(func(context.Context) (SnippetAccess, error)); resolve != nil {
		var err error
		current, err = resolve(ctx)
		if err != nil {
			return SnippetAccess{}, err
		}
		if current.UserID != original.UserID || current.Identity != original.Identity || current.Actor != original.Actor {
			return SnippetAccess{}, ErrSnippetPermission
		}
		current.Read = current.Read && original.Read
		// Manage includes writing one's own posts even when a role does not
		// explicitly carry WriteOwn. Preserve that subset after a downgrade.
		current.WriteOwn = (current.WriteOwn || current.Manage) && (original.WriteOwn || original.Manage)
		current.Manage = current.Manage && original.Manage
	}
	if err := CheckSnippetAccess(current, true); err != nil {
		return SnippetAccess{}, err
	}
	return current, ctx.Err()
}

func authorizeSnippetDraft(ctx context.Context, request Submission) (Submission, error) {
	if g := request.SnippetDraft; g != nil {
		current, err := ResolveSnippetDraftAccess(ctx, g.Access)
		if err != nil {
			return Submission{}, err
		}
		request.SnippetDraft = &SnippetDraftGuard{Request: g.Request, Access: current}
	}
	return request, ctx.Err()
}

// CheckSnippetDraftPreviewState validates a previously prepared plan against
// one current metadata snapshot. Bodies were validated while constructing the
// plan and revisions are immutable; unchanged generations need no re-expansion.
func CheckSnippetDraftPreviewState(plan SnippetDraftPlan, a SnippetAccess, post PostState, snippets map[int64]Snippet) error {
	if err := CheckSnippetAccess(a, true); err != nil {
		return err
	}
	if plan.Source.ID <= 0 || post.ID != plan.Source.ID || !SnippetPostWritable(Post{AuthorID: post.AuthorID}, a) {
		return ErrNotFound
	}
	if post.Version != plan.Source.Version || post.Type != plan.Type {
		return ErrVersionConflict
	}
	if len(plan.References) == 0 || len(plan.References) > MaxSnippetResolve {
		return ErrSnippetCorrupt
	}
	for _, ref := range plan.References {
		s, ok := snippets[ref.ID]
		if !ok || !SnippetVersionShared(s, ref.Version) {
			return ErrNotFound
		}
		if err := ValidateSnippetMetadata(s); err != nil {
			return err
		}
		if s.ID != ref.ID || s.Version != ref.SnippetVersion {
			return ErrVersionConflict
		}
	}
	return nil
}

func (r *MemoryRepository) CheckSnippetDraftPreview(ctx context.Context, plan SnippetDraftPlan, a SnippetAccess) error {
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	i := r.postIndexLocked(plan.Source.ID)
	if i < 0 {
		return ErrNotFound
	}
	if len(plan.References) > MaxSnippetResolve {
		return ErrSnippetCorrupt
	}
	items := make(map[int64]Snippet, len(plan.References))
	for _, ref := range plan.References {
		s, _, err := r.snippetLocked(ref.ID)
		if err != nil {
			return err
		}
		items[ref.ID] = s.Snippet
	}
	var err error
	a, err = ResolveSnippetDraftAccess(ctx, a)
	if err != nil {
		return err
	}
	if err := CheckSnippetDraftPreviewState(plan, a, postState(r.posts[i]), items); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *MemoryRepository) checkSnippetDraftCreation(request Submission, receipt SubmissionReceipt, a SnippetAccess) error {
	i := r.postIndexLocked(request.SnippetDraft.Request.PostID)
	if i < 0 || !SnippetPostWritable(r.posts[i], a) {
		return ErrNotFound
	}
	return r.checkSnippetDraftReplay(receipt, a)
}

func (r *FileRepository) CheckSnippetDraftPreview(ctx context.Context, plan SnippetDraftPlan, a SnippetAccess) error {
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	return r.state.CheckSnippetDraftPreview(ctx, plan, a)
}

// Receipt output reads only the existing result's authority. A successful
// copy no longer depends on the source or its former snippet sharing period.
func (r *MemoryRepository) CheckSnippetDraftReceipt(ctx context.Context, id int64, a SnippetAccess) error {
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	a, err := ResolveSnippetDraftAccess(ctx, a)
	if err != nil {
		return err
	}
	return r.checkSnippetDraftReplay(SubmissionReceipt{PostID: id}, a)
}

func (r *FileRepository) CheckSnippetDraftReceipt(ctx context.Context, id int64, a SnippetAccess) error {
	if err := r.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer r.mu.RUnlock()
	return r.state.CheckSnippetDraftReceipt(ctx, id, a)
}

func checkContentCommit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(contentCommitCheckKey{}).(func(context.Context) error); check != nil {
		return check(ctx)
	}
	return nil
}
