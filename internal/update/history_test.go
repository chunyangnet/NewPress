package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func historyFixture(t *testing.T) (*Manager, []Release) {
	t.Helper()
	m, err := New(t.TempDir(), "1.0.0", "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	releases := []Release{}
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("%032x", i)
		r := Release{ID: id, Version: fmt.Sprintf("1.0.%d", i), BinaryHash: strings.Repeat("a", 64)}
		releases = append(releases, r)
		path := filepath.Join(m.root, "releases", id)
		if err := writeJSON(filepath.Join(path, "release.json"), r); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "newpress"), []byte("release"), 0600); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(m.root, "backup-"+id+".zip")
		if err := os.WriteFile(archive, []byte("backup"), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-10) * time.Hour)
		os.Chtimes(path, at, at)
		os.Chtimes(archive, at, at)
	}
	if err := writeJSON(filepath.Join(m.root, "active.json"), releases[5]); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(m.root, "previous.json"), releases[0]); err != nil {
		t.Fatal(err)
	}
	return m, releases
}
func TestHistoryRotationProtectsCurrentRollbackAndLatestBackup(t *testing.T) {
	m, r := historyFixture(t)
	h, err := m.History()
	if err != nil || len(h.Items) != 12 || h.Bytes <= 0 {
		t.Fatalf("history: %+v %v", h, err)
	}
	if _, err = m.Cleanup("release:" + r[5].ID); err == nil {
		t.Fatal("deleted active release")
	}
	if _, err = m.Cleanup("release:" + r[0].ID); err == nil {
		t.Fatal("deleted rollback release")
	}
	if _, err = m.Cleanup("backup:" + r[5].ID); err == nil {
		t.Fatal("deleted latest backup")
	}
	if _, err = m.ConfigureRetention(h.Revision, Retention{1, 1}); err != nil {
		t.Fatal(err)
	}
	h, err = m.Cleanup("")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range h.Items {
		if item.Kind == "backup" && item.ID != "backup:"+r[5].ID {
			t.Fatal("extra backup retained")
		}
	}
	for _, release := range []Release{r[0], r[4], r[5]} {
		if _, err := os.Stat(filepath.Join(m.root, "releases", release.ID)); err != nil {
			t.Fatal("protected/recent release removed", err)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "releases", r[1].ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old release remains")
	}
}
func TestHistoryRejectsBusyMalformedAndEscapingDeletes(t *testing.T) {
	m, r := historyFixture(t)
	if _, err := m.Cleanup("release:../../outside"); err == nil {
		t.Fatal("accepted unlisted path")
	}
	if err := m.save(State{Phase: "downloading"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cleanup("backup:" + r[0].ID); !errors.Is(err, ErrBusy) {
		t.Fatal("cleanup while updating", err)
	}
	m.save(State{Phase: "idle"})
	if err := os.WriteFile(filepath.Join(m.root, "active.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cleanup(""); err == nil {
		t.Fatal("cleanup with broken active pointer")
	}
	for _, release := range r {
		if _, err := os.Stat(filepath.Join(m.root, "releases", release.ID)); err != nil {
			t.Fatal("deleted despite corrupt reference")
		}
	}
}
func TestHistoryRejectsSymlinkAndRetainsForeignFiles(t *testing.T) {
	m, r := historyFixture(t)
	foreign := filepath.Join(m.root, "operator-backup.zip")
	os.WriteFile(foreign, []byte("keep"), 0600)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "keep"), []byte("external"), 0600)
	link := filepath.Join(m.root, "releases", r[1].ID, "link")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run() != nil {
			t.Skip("symlinks and directory junctions unavailable", err)
		}
	}
	if _, err := m.Cleanup(""); err == nil {
		t.Fatal("accepted linked history tree")
	}
	if body, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(body) != "external" {
		t.Fatal("outside data changed")
	}
	os.Remove(link)
	if _, err := m.Cleanup(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("unmanaged backup removed")
	}
}

func TestHistoryPinsServingReleaseWhenPointerIsMissing(t *testing.T) {
	m, releases := historyFixture(t)
	active := releases[5]
	if err := os.Remove(filepath.Join(m.root, "active.json")); err != nil {
		t.Fatal(err)
	}
	m.themes = filepath.Join(m.root, "releases", active.ID, "themes")
	if _, err := m.Cleanup("release:" + active.ID); err == nil {
		t.Fatal("serving child lost its theme tree")
	}
	m.themes = ""
	m.runningID = active.ID
	if _, err := m.Cleanup("release:" + active.ID); err == nil {
		t.Fatal("supervisor deleted running release")
	}
	if err := writeJSON(filepath.Join(m.root, "active.json"), Release{ID: "invalid", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cleanup(""); err == nil {
		t.Fatal("malformed reference allowed cleanup")
	}
}
