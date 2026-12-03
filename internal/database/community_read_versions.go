package database

import (
	"context"

	"newpress.local/newpress/internal/community"
)

var _ community.VersionReader = (*CommunityRepository)(nil)

// The version column is committed together with the circle document. Reading
// only these scalars keeps response checks independent of document size.
func (r *CommunityRepository) ReadVersions(ctx context.Context, slugs []string) (map[string]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(slugs) > community.MaxCircles {
		return nil, community.ErrCapacity
	}
	versions := make(map[string]int64, len(slugs))
	if len(slugs) == 0 {
		return versions, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT slug,version FROM np_community_circles WHERE slug=ANY($1::text[])`, slugs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		var version int64
		if err := rows.Scan(&slug, &version); err != nil {
			return nil, err
		}
		versions[slug] = version
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return versions, nil
}
