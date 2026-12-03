package theme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestThemeSnapshotExportSurvivesManagerUpdate(t *testing.T) {
	m, _, _ := persistentThemeFixture(t)
	before := m.SettingsSnapshot()
	after, fields, err := m.SaveSettings(map[string]any{"headline": "Changed after capture"})
	if err != nil || len(fields) != 0 {
		t.Fatal(fields, err)
	}
	var exported bytes.Buffer
	if err := before.Export(&exported); err != nil {
		t.Fatal(err)
	}
	var doc settingsDocument
	if err := json.Unmarshal(exported.Bytes(), &doc); err != nil || doc.Theme != before.Theme || doc.ThemeVersion != before.ThemeVersion || doc.Values["headline"] != before.Values["headline"] {
		t.Fatal("snapshot export changed", err)
	}
	imported, fields, err := m.ImportSettingsRevision(&exported, after.Revision)
	if err != nil || len(fields) != 0 || imported.Revision != before.Revision {
		t.Fatal("snapshot cannot be restored", fields, err)
	}
}

func TestThemeSettingsReadCancellationWhileWriterHoldsLock(t *testing.T) {
	m, _, _ := persistentThemeFixture(t)
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.SettingsSnapshotContext(ctx); done <- err }()
	select {
	case <-done:
		t.Fatal("read passed held lock")
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled snapshot waits for lock holder")
	}
}
