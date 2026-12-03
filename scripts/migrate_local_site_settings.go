package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"newpress.local/newpress/internal/packagefs"
	"newpress.local/newpress/internal/site"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: migrate_local_site_settings INPUT_JSON OUTPUT_DIRECTORY")
		os.Exit(2)
	}
	if err := migrate(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func migrate(input, out string) error {
	f, _, err := packagefs.OpenRegularNoSymlink(input)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(f, site.MaxDocumentBytes+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	doc, err := packagefs.DecodeJSONBytesWithNumbers[map[string]json.RawMessage](raw, site.MaxDocumentBytes, "original site settings")
	if err != nil {
		return err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, doc["settings"]); err != nil {
		return err
	}
	digest := sha256.Sum256(compact.Bytes())
	var revision string
	if err := json.Unmarshal(doc["revision"], &revision); err != nil {
		return err
	}
	if revision != hex.EncodeToString(digest[:8]) {
		return fmt.Errorf("original revision mismatch")
	}
	settings, err := packagefs.DecodeJSONBytesWithNumbers[site.Settings](doc["settings"], site.MaxDocumentBytes, "settings")
	if err != nil {
		return err
	}
	normalized, fields := site.Validate(settings)
	if len(fields) > 0 {
		return fmt.Errorf("invalid settings: %v", fields)
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	before, err := packagefs.DecodeJSONBytesWithNumbers[map[string]any](doc["settings"], site.MaxDocumentBytes, "original settings")
	if err != nil {
		return err
	}
	after, err := packagefs.DecodeJSONBytesWithNumbers[map[string]any](encoded, site.MaxDocumentBytes, "normalized settings")
	if err != nil {
		return err
	}
	if err := check(before, after, ""); err != nil {
		return err
	}
	digest = sha256.Sum256(encoded)
	doc["revision"], _ = json.Marshal(hex.EncodeToString(digest[:8]))
	doc["settings"] = encoded
	result, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	result = append(result, '\n')
	if _, _, err := site.DecodeStoredDocument(result); err != nil {
		return fmt.Errorf("invalid candidate: %w", err)
	}
	if err := packagefs.MkdirAllNoSymlink(out, 0700); err != nil {
		return err
	}
	backup := filepath.Join(out, "site-settings.original-"+time.Now().Format("20060102-150405")+".json")
	if err := writeNew(backup, raw); err != nil {
		return err
	}
	candidate := filepath.Join(out, "site-settings.migrated.json")
	if err := writeNew(candidate, result); err != nil {
		return err
	}
	fmt.Println("Prepared candidate:", candidate, "Backup:", backup)
	return nil
}

func writeNew(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func check(before, after map[string]any, path string) error {
	for k, v := range before {
		n, ok := after[k]
		if !ok {
			return fmt.Errorf("removed field %s%s", path, k)
		}
		if m, ok := v.(map[string]any); ok {
			nm, ok := n.(map[string]any)
			if !ok {
				return fmt.Errorf("changed type of %s%s", path, k)
			}
			if err := check(m, nm, path+k+"."); err != nil {
				return err
			}
		} else {
			a, _ := json.Marshal(v)
			b, _ := json.Marshal(n)
			if !bytes.Equal(a, b) {
				return fmt.Errorf("changed existing field %s%s", path, k)
			}
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			fmt.Println("Added field:", path+k)
		}
	}
	return nil
}
