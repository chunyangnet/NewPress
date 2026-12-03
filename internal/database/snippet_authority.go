package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"newpress.local/newpress/internal/content"
)

func (r *PostRepository) resolveSnippetAuthority(ctx context.Context, tx pgx.Tx, a content.SnippetAccess, manage bool) (content.SnippetAccess, error) {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: r.pool, tx: tx})
	a, err := content.ResolveSnippetAccess(bound, a, true)
	if err != nil {
		return a, err
	}
	if manage && !a.Manage {
		return a, content.ErrSnippetPermission
	}
	return a, ctx.Err()
}

func (r *PostRepository) CheckSnippetRead(ctx context.Context, g content.SnippetReadGuard, a content.SnippetAccess) error {
	if len(g.Snippets) > content.MaxSnippets || len(g.Posts) > content.MaxBulkMutations {
		return content.ErrSnippetCapacity
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = snippetMaintenanceGate(ctx, tx); err != nil {
		return err
	}
	snippets := make(map[int64]content.Snippet, len(g.Snippets))
	if len(g.Snippets) > 0 {
		ids := make([]int64, len(g.Snippets))
		for i, s := range g.Snippets {
			ids[i] = s.ID
		}
		rows, err := tx.Query(ctx, `SELECT id,version,visibility,data FROM np_snippets WHERE id=ANY($1::bigint[])`, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			s, err := decodeSnippet(rows)
			if err != nil {
				rows.Close()
				return err
			}
			snippets[s.ID] = s
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
	}
	posts := make(map[int64]content.PostState, len(g.Posts))
	if len(g.Posts) > 0 {
		ids := make([]int64, len(g.Posts))
		for i, p := range g.Posts {
			ids[i] = p.ID
		}
		rows, err := tx.Query(ctx, `SELECT id,coalesce(author_id,0),version FROM np_posts WHERE id=ANY($1::bigint[])`, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p content.PostState
			if err = rows.Scan(&p.ID, &p.AuthorID, &p.Version); err != nil {
				rows.Close()
				return err
			}
			posts[p.ID] = p
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
	}
	// Release the read-only transaction before session resolution: Touch can
	// write, and the auth and content stores can share a one-connection pool.
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	a, err = content.ResolveSnippetAccess(ctx, a, g.Write)
	if err != nil {
		return err
	}
	if err = content.CheckSnippetReadState(g, a, snippets, posts); err != nil {
		return err
	}
	return ctx.Err()
}
