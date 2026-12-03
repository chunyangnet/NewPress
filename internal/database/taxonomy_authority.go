package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"newpress.local/newpress/internal/content"
)

// A cycle can span distinct subtrees, so locking only the term being moved
// cannot protect ancestry validation. Lock the taxonomy row before any term
// locks, then validate using the next Read Committed statement's snapshot.
// NO KEY UPDATE still permits foreign-key KEY SHARE locks from post imports.
func lockTermTaxonomy(ctx context.Context, tx pgx.Tx, taxonomy string, termID int64) error {
	var id int64
	err := tx.QueryRow(ctx, `SELECT taxonomy.id FROM np_taxonomies taxonomy
		WHERE ($1<>'' AND taxonomy.slug=$1) OR ($1='' AND taxonomy.id=(SELECT taxonomy_id FROM np_terms WHERE id=$2))
		FOR NO KEY UPDATE`, taxonomy, termID).Scan(&id)
	if err == pgx.ErrNoRows {
		return content.ErrTermNotFound
	}
	return err
}

func (r *PostRepository) commitTaxonomy(ctx context.Context, tx pgx.Tx) error {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: r.pool, tx: tx})
	if err := content.CheckTaxonomyWrite(bound); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
