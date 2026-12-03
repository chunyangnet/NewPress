package theme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
)

// PageSnapshot keeps the page's theme identity, settings and derived styles
// together, even if an activation or settings save publishes during rendering.
type PageSnapshot struct {
	Manifest Manifest
	Settings SettingsSnapshot
	Classes  string
	CSS      CSSSnapshot
}

func (m *Manager) PageSnapshotContext(ctx context.Context) (PageSnapshot, error) {
	if err := m.mu.RLockContext(ctx); err != nil {
		return PageSnapshot{}, err
	}
	defer m.mu.RUnlock()
	values := cloneSettings(m.settings)
	settings := m.settingsSnapshot(values)
	settings.UpdatedAt = m.settingsUpdatedAt
	css := settingsCSS(m.settingsSchema, values)
	digest := sha256.Sum256([]byte(css))
	return PageSnapshot{
		Manifest: cloneManifest(m.info), Settings: settings,
		Classes: settingsBodyClasses(m.settingsSchema, values),
		CSS:     CSSSnapshot{CSS: css, Revision: hex.EncodeToString(digest[:16])},
	}, ctx.Err()
}
