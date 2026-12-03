// Command updatesign signs an explicit core release manifest on the publishing host.
package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"newpress.local/newpress/internal/packagefs"
	"newpress.local/newpress/internal/releasesign"
	"newpress.local/newpress/internal/update"
)

func main() {
	key := flag.String("key", "", "private Ed25519 key file")
	payload := flag.String("manifest", "", "reviewed release manifest file")
	flag.Parse()
	if err := sign(*key, *payload, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func sign(keyPath, manifestPath string, out io.Writer) error {
	key, err := releasesign.ReadPrivateKey(keyPath)
	if err != nil {
		return err
	}
	mf, _, err := packagefs.OpenRegularNoSymlink(manifestPath)
	if err != nil {
		return err
	}
	defer mf.Close()
	payload, err := io.ReadAll(io.LimitReader(mf, (64<<10)+1))
	if err != nil {
		return err
	}
	m, err := packagefs.DecodeJSON[update.Manifest](bytes.NewReader(payload), 64<<10, "core manifest")
	if err != nil || m.Product != update.CoreProduct || m.Sequence < 1 || !m.Expires.After(time.Now()) {
		return errors.New("invalid or expired core manifest")
	}
	if err := m.ValidateContents(); err != nil {
		return fmt.Errorf("invalid core manifest: %w", err)
	}
	return json.NewEncoder(out).Encode(update.SignedManifest{Payload: payload, Signature: ed25519.Sign(key, payload)})
}
