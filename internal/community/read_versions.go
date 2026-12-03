package community

import "context"

// VersionReader avoids copying membership and content for a prepared response's
// final checks. Missing circles are omitted; versions include every visible
// content or permission mutation. Callers must not modify slugs during a read.
type VersionReader interface {
	ReadVersions(context.Context, []string) (map[string]int64, error)
}

// CheckReadVersions invalidates a projection if any of its input snapshots has
// changed. Store adapters without the optional fast path use header snapshots.
func CheckReadVersions(ctx context.Context, store Store, expected map[string]int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(expected) > MaxCircles {
		return ErrCapacity
	}
	if len(expected) == 0 {
		return nil
	}
	slugs := make([]string, 0, len(expected))
	for slug, version := range expected {
		if !ValidSlug(slug) || version <= 0 {
			return ErrInvalid
		}
		slugs = append(slugs, slug)
	}
	var versions map[string]int64
	if reader, ok := store.(VersionReader); ok {
		var err error
		versions, err = reader.ReadVersions(ctx, slugs)
		if err != nil {
			return err
		}
	} else {
		items, err := store.List(ctx)
		if err != nil {
			return err
		}
		versions = make(map[string]int64, len(expected))
		for _, c := range items {
			if _, wanted := expected[c.Slug]; wanted {
				versions[c.Slug] = c.Version
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for slug, version := range expected {
		if versions[slug] != version {
			return ErrConflict
		}
	}
	return nil
}

func (s *FileStore) ReadVersions(ctx context.Context, slugs []string) (map[string]int64, error) {
	if len(slugs) > MaxCircles {
		return nil, ErrCapacity
	}
	if err := s.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	versions := make(map[string]int64, len(slugs))
	for _, slug := range slugs {
		if c, ok := s.circles[slug]; ok {
			versions[slug] = c.Version
		}
	}
	return versions, nil
}
