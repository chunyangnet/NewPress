package feedback

import "context"

// VersionReader checks prepared responses without copying items, replies and
// receipts. Every mutation commits the version together with the board data.
// Missing boards are omitted. Callers must not modify slugs during the call.
type VersionReader interface {
	ReadVersions(context.Context, []string) (map[string]int64, error)
}

// CheckReadVersions rejects a prepared projection if any input board changed.
// Adapters without the optional fast path use their header-only List method.
func CheckReadVersions(ctx context.Context, store Store, expected map[string]int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(expected) > MaxBoards {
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
		boards, err := store.List(ctx)
		if err != nil {
			return err
		}
		versions = make(map[string]int64, len(expected))
		for _, b := range boards {
			if _, needed := expected[b.Slug]; needed {
				versions[b.Slug] = b.Version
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(slugs) > MaxBoards {
		return nil, ErrCapacity
	}
	versions := make(map[string]int64, len(slugs))
	if len(slugs) == 0 {
		return versions, nil
	}
	if err := s.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	for _, slug := range slugs {
		if b, ok := s.boards[slug]; ok {
			versions[slug] = b.Version
		}
	}
	return versions, ctx.Err()
}
