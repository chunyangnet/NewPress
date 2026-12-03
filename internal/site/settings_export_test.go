package site

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestSiteSnapshotExportSurvivesManagerUpdate(t *testing.T) {
	m, err := NewManager("", DefaultSettings("Before", "Before"))
	if err != nil {
		t.Fatal(err)
	}
	before := m.Snapshot()
	candidate := m.Snapshot().Settings
	candidate.Identity.Title = "After"
	after, fields, err := m.Save(before.Revision, candidate)
	if err != nil || len(fields) != 0 {
		t.Fatal(fields, err)
	}
	var exported bytes.Buffer
	if err := before.Export(&exported); err != nil {
		t.Fatal(err)
	}
	var doc document
	if err := json.Unmarshal(exported.Bytes(), &doc); err != nil || doc.Revision != before.Revision || doc.Settings.Identity.Title != "Before" {
		t.Fatal("snapshot export changed", err)
	}
	imported, fields, err := m.Import(&exported, after.Revision)
	if err != nil || len(fields) != 0 || imported.Revision != before.Revision {
		t.Fatal("snapshot cannot be restored", fields, err)
	}
}

func TestSiteSettingsReadCancellationWhileWriterHoldsLock(t *testing.T) {
	for _, operation := range []string{"snapshot", "module"} {
		t.Run(operation, func(t *testing.T) {
			m, err := NewManager("", DefaultSettings("Read", "Read"))
			if err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				if operation == "snapshot" {
					_, err = m.SnapshotContext(ctx)
				} else {
					_, err = m.ModuleEnabledContext(ctx, "analytics")
				}
				done <- err
			}()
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
				t.Fatal("cancelled read waits for lock holder")
			}
		})
	}
}
