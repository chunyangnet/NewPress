package site

// TryAdminContentAPIEnabled avoids waiting behind settings persistence while
// a caller holds a content lock or a database connection needed by that writer.
func (manager *Manager) TryAdminContentAPIEnabled() (enabled, available bool) {
	if !manager.mu.TryRLock() {
		return false, false
	}
	defer manager.mu.RUnlock()
	return manager.settings.API.AdminContentEnabled, true
}
