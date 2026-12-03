package database

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"newpress.local/newpress/internal/content"
)

func (r *PostRepository) checkSnippetDraftAuthority(ctx context.Context, tx pgx.Tx, request content.Submission, receipt content.SubmissionReceipt, replay bool) error {
	if g := request.SnippetDraft; g != nil {
		bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: r.pool, tx: tx})
		a, err := content.ResolveSnippetDraftAccess(bound, g.Access)
		if err != nil {
			return err
		}
		if !replay {
			var source content.Post
			if err := tx.QueryRow(ctx, `SELECT id,coalesce(author_id,0) FROM np_posts WHERE id=$1`, g.Request.PostID).Scan(&source.ID, &source.AuthorID); err != nil {
				return err
			}
			if !content.SnippetPostWritable(source, a) {
				return content.ErrNotFound
			}
		}
		return checkSnippetDraftReplay(ctx, tx, receipt, a)
	}
	return ctx.Err()
}

func (r *PostRepository) CheckSnippetDraftPreview(ctx context.Context, plan content.SnippetDraftPlan, a content.SnippetAccess) error {
	if err := content.CheckSnippetAccess(a, true); err != nil {
		return err
	}
	if len(plan.References) == 0 || len(plan.References) > content.MaxSnippetResolve {
		return content.ErrSnippetCorrupt
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := snippetMaintenanceGate(ctx, tx); err != nil {
		return err
	}
	var post content.PostState
	err = tx.QueryRow(ctx, `SELECT id,coalesce(author_id,0),version,type FROM np_posts WHERE id=$1`, plan.Source.ID).Scan(&post.ID, &post.AuthorID, &post.Version, &post.Type)
	if errors.Is(err, pgx.ErrNoRows) {
		return content.ErrNotFound
	}
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(plan.References))
	seen := map[int64]bool{}
	for _, ref := range plan.References {
		if !seen[ref.ID] {
			ids = append(ids, ref.ID)
			seen[ref.ID] = true
		}
	}
	rows, err := tx.Query(ctx, `SELECT id,version,visibility,data FROM np_snippets WHERE id=ANY($1::bigint[])`, ids)
	if err != nil {
		return err
	}
	items := make(map[int64]content.Snippet, len(ids))
	for rows.Next() {
		s, e := decodeSnippet(rows)
		if e != nil {
			rows.Close()
			return e
		}
		items[s.ID] = s
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Session resolution may touch its row. Release this read-only snapshot
	// before refreshing it, including when both stores share a one-slot pool.
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	a, err = content.ResolveSnippetDraftAccess(ctx, a)
	if err != nil {
		return err
	}
	if err := content.CheckSnippetDraftPreviewState(plan, a, post, items); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *PostRepository) CheckSnippetDraftReceipt(ctx context.Context, id int64, a content.SnippetAccess) error {
	post, readErr := r.GetPostState(ctx, id)
	a, err := content.ResolveSnippetDraftAccess(ctx, a)
	if err != nil {
		return err
	}
	if errors.Is(readErr, content.ErrNotFound) {
		return content.ErrSubmissionResultUnavailable
	}
	if readErr != nil {
		return readErr
	}
	if !content.SnippetPostWritable(content.Post{AuthorID: post.AuthorID}, a) {
		return content.ErrSnippetPermission
	}
	return ctx.Err()
}
