package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/navigation"
)

func TestBackupRestoredNavigationBranchesRejectStaleRegistryRevision(t *testing.T) {
	fixture := fixtureSite(t, false)
	open := func(dataDir string) *navigation.FileStore {
		t.Helper()
		ledger, err := audit.Open(filepath.Join(dataDir, audit.FileName))
		if err != nil {
			t.Fatal(err)
		}
		store, err := navigation.NewFileStore(filepath.Join(dataDir, "navigation.json"), false, ledger)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	base := open(fixture.cfg.DataDir)
	menu, err := base.Create(t.Context(), navigation.MenuInput{Name: "Restore", Slug: "restore", Locations: []string{navigation.LocationPrimary}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	menu, err = base.ReplaceItems(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, []navigation.ItemInput{{ID: -1, Label: "Home", URL: "/", Badge: navigation.Badge{Text: "New"}}})
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(fixture.parent, "navigation-base.zip")
	if _, err := Create(t.Context(), fixture.cfg, archive); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"badge", "metadata"} {
		t.Run(kind, func(t *testing.T) {
			var branches [2]navigation.Snapshot
			var current *navigation.FileStore
			var dataDir string
			for i := range branches {
				report, err := Restore(t.Context(), archive, filepath.Join(fixture.parent, fmt.Sprintf("restored-%s-%d", kind, i)))
				if err != nil || !report.ApplicationValidated {
					t.Fatal(report, err)
				}
				dataDir = report.Environment["NEWPRESS_DATA_DIR"]
				store := open(dataDir)
				if kind == "metadata" {
					_, err = store.Update(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, navigation.MenuInput{
						Name: fmt.Sprintf("Branch %d", i), Slug: menu.Slug, Locations: menu.Locations,
					})
				} else {
					_, err = store.ReplaceItems(t.Context(), menu.ID, navigation.Mutation{ExpectedVersion: menu.Version}, []navigation.ItemInput{{
						ID: menu.Items[0].ID, Label: "Home", URL: "/", Badge: navigation.Badge{Text: "New", Color: []string{"#123456", "#ABCDEF"}[i]},
					}})
				}
				if err != nil {
					t.Fatal(err)
				}
				current = open(dataDir)
				branches[i], err = current.Snapshot(t.Context())
				if err != nil {
					t.Fatal(err)
				}
			}
			a, b := branches[0].Menus[0], branches[1].Menus[0]
			if a.ID != b.ID || a.Version != b.Version || a.Items[0].ID != b.Items[0].ID {
				t.Fatal("backup did not preserve the original identities and versions")
			}
			before := make(map[string][]byte)
			for _, name := range []string{"navigation.json", audit.FileName} {
				before[name], err = os.ReadFile(filepath.Join(dataDir, name))
				if err != nil {
					t.Fatal(err)
				}
			}
			if navigation.SnapshotRevision(branches[0]) == navigation.SnapshotRevision(branches[1]) {
				t.Error("different restored content has the same registry revision")
			}
			_, err = current.ReplaceAll(t.Context(), navigation.RegistryMutation{ExpectedRevision: navigation.SnapshotRevision(branches[0])}, nil)
			if !errors.Is(err, navigation.ErrSnapshotConflict) {
				t.Errorf("stale registry replacement accepted after restore: %v", err)
			}
			for name, original := range before {
				after, err := os.ReadFile(filepath.Join(dataDir, name))
				if err != nil || !bytes.Equal(after, original) {
					t.Errorf("stale replacement changed %s: %v", name, err)
				}
			}
			after, err := current.Snapshot(t.Context())
			left, _ := json.Marshal(branches[1])
			right, _ := json.Marshal(after)
			if err != nil || !bytes.Equal(left, right) {
				t.Fatal("stale replacement changed in-memory state", err)
			}
			if _, err := current.ReplaceAll(t.Context(), navigation.RegistryMutation{ExpectedRevision: navigation.SnapshotRevision(after)}, nil); err != nil {
				t.Fatal("fresh registry revision rejected", err)
			}
		})
	}
}
