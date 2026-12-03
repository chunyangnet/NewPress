// Package releasesign reads the private key used by the offline release commands.
package releasesign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"newpress.local/newpress/internal/packagefs"
)

const maxSigningKeyFileBytes = 256

func ReadPrivateKey(keyPath string) (ed25519.PrivateKey, error) {
	f, _, err := packagefs.OpenRegularNoSymlink(keyPath)
	if err != nil {
		return nil, errors.New("cannot open signing key")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSigningKeyFileBytes+1))
	if err != nil {
		return nil, errors.New("cannot read signing key")
	}
	if len(raw) > maxSigningKeyFileBytes {
		return nil, fmt.Errorf("signing key file exceeds %d bytes", maxSigningKeyFileBytes)
	}
	key, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(raw)))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	derived := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	if !bytes.Equal(derived, key) {
		return nil, errors.New("inconsistent Ed25519 key")
	}
	return derived, nil
}
