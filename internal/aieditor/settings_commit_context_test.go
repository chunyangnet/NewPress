package aieditor

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAISettingsSaveChecksAuthorityAtReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai-settings.json")
	store, err := NewSettingsStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(testSettings(store.Snapshot().Revision)); err != nil {
		t.Fatal(err)
	}
	before := store.Snapshot()
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	input := store.Snapshot()
	input.Providers[0].APIKey = "must-not-replace-the-key"
	denied, reached := errors.New("authority changed during persistence"), false
	_, err = store.SaveChecked(input, func() error {
		files, globErr := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		if len(files) > 0 {
			reached = true
			return denied
		}
		return nil
	})
	after, readErr := os.ReadFile(path)
	if !reached || !errors.Is(err, denied) || readErr != nil || !bytes.Equal(disk, after) || store.Snapshot().Revision != before.Revision {
		t.Fatal("persistence did not recheck before replacement", reached, err, readErr)
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
	if err != nil || len(files) != 0 {
		t.Fatal("rejected write leaked temporary credential file", files, err)
	}
}
