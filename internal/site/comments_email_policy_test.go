package site

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCommentAccountEmailPolicyPersistence(t *testing.T) {
	defaults := DefaultSettings("Comments", "")
	if defaults.Discussion.AllowAccountWithoutEmail {
		t.Fatal("email exemption must be opt-in")
	}
	path := filepath.Join(t.TempDir(), "site.json")
	manager, err := NewManager(path, defaults)
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		values := formValues(manager.Snapshot().Settings)
		values.Del("comments_allow_account_without_email")
		if enabled {
			values.Set("comments_allow_account_without_email", "true")
		}
		parsed, fields, err := ParseForm(values)
		if err != nil || len(fields) != 0 || parsed.Discussion.AllowAccountWithoutEmail != enabled {
			t.Fatal("parse policy", fields, err)
		}
		saved, fields, err := manager.Save(manager.Snapshot().Revision, parsed)
		if err != nil || len(fields) != 0 {
			t.Fatal(fields, err)
		}
		manager, err = NewManager(path, defaults)
		if err != nil {
			t.Fatal(err)
		}
		if manager.Snapshot().Revision != saved.Revision || manager.Snapshot().Settings.Discussion.AllowAccountWithoutEmail != enabled {
			t.Fatal("saved policy did not survive reload")
		}
		var exported bytes.Buffer
		if err = manager.Export(&exported); err != nil {
			t.Fatal(err)
		}
		target, err := NewManager("", defaults)
		if err != nil {
			t.Fatal(err)
		}
		imported, fields, err := target.Import(&exported, target.Snapshot().Revision)
		if err != nil || len(fields) != 0 || imported.Settings.Discussion.AllowAccountWithoutEmail != enabled {
			t.Fatal("policy import", fields, err)
		}
	}
}

func TestCommentAccountEmailPolicyLoadsExistingSettings(t *testing.T) {
	defaults := DefaultSettings("Existing site", "")
	payload, err := json.Marshal(defaults)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the original settings encoding and its checksum before this
	// optional field existed; a new default must not invalidate saved sites.
	payload = bytes.ReplaceAll(payload, []byte(`,"allow_account_without_email":false`), nil)
	digest := sha256.Sum256(payload)
	legacyRevision := hex.EncodeToString(digest[:8])
	doc, err := json.Marshal(map[string]any{"schema": documentSchema, "kind": documentKind, "revision": legacyRevision, "updated_at": time.Now().UTC(), "settings": json.RawMessage(payload)})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "site.json")
	if err = os.WriteFile(path, doc, 0600); err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(path, defaults)
	if err != nil {
		t.Fatal("existing settings could not be loaded", err)
	}
	if manager.Snapshot().Settings.Discussion.AllowAccountWithoutEmail || manager.Snapshot().Revision != legacyRevision {
		t.Fatal("existing policy or revision changed")
	}
}
