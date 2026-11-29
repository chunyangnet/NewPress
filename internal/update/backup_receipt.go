package update

import "time"

func AutomaticDatabaseBackup(databaseURL string) func(*Manager) {
	return func(m *Manager) { m.databaseBackup = databaseURL != ""; m.databaseURL = databaseURL }
}

type backupReceipt struct {
	Schema   int       `json:"schema"`
	Site     string    `json:"site"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Captured time.Time `json:"captured_at"`
	Verified time.Time `json:"restore_verified_at"`
	Database string    `json:"database_snapshot"`
	Files    string    `json:"site_files_snapshot"`
}
