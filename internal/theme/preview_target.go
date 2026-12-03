package theme

import (
	"context"
	"errors"
)

// PreviewTarget identifies the installed theme generation used to interpret a
// candidate. Settings saves do not invalidate it; activation, reload and OTA do.
// Keep its identity opaque so callers cannot accidentally rebuild an ABA token
// from the public slug or settings revision.
type PreviewTarget struct {
	manager    *Manager
	slug       string
	generation uint64
}

var ErrPreviewChanged = errors.New("theme changed during preview")

// CapturePreviewContext reads the saved values and their theme generation under
// one lock. The caller must check the target again before publishing output.
func (m *Manager) CapturePreviewContext(ctx context.Context) (SettingsSnapshot, PreviewTarget, error) {
	if err := m.mu.RLockContext(ctx); err != nil {
		return SettingsSnapshot{}, PreviewTarget{}, err
	}
	defer m.mu.RUnlock()
	snapshot := m.settingsSnapshot(cloneSettings(m.settings))
	snapshot.UpdatedAt = m.settingsUpdatedAt
	target := PreviewTarget{manager: m, slug: m.active, generation: m.generation[m.active]}
	return snapshot, target, ctx.Err()
}

func (m *Manager) CheckPreviewContext(ctx context.Context, target PreviewTarget) error {
	if err := m.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer m.mu.RUnlock()
	if target.manager != m || target.slug != m.active || target.generation != m.generation[m.active] {
		return ErrPreviewChanged
	}
	return ctx.Err()
}
