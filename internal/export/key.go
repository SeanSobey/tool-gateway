package export

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/SeanSobey/tool-gateway/internal/credential"
)

// The HMAC key (D110): 32 random bytes, made the first time export is
// enabled and never rotated, kept as hex in the state folder's secrets
// folder through the volume store's guarded file handling (0600 files in
// 0700 folders, written through a temporary file and a rename, links
// refused, removal only through internal/state), made with an exclusive
// create (Volume.Create): secrets/export/HMAC_KEY.
// It is never logged, never in an answer, never in the database.

// KeyName is the key's name in the volume store; its file is
// <state>/secrets/export/HMAC_KEY. "export" is not a credential reference
// id (those are 26-character sortable ids), so it never meets one.
const KeyName = credential.TargetPrefix + "export/HMAC_KEY"

// KeyBytes is the key's length.
const KeyBytes = 32

// KeyPath is the key's file in a state folder.
func KeyPath(stateDir string) string {
	return filepath.Join(stateDir, credential.SecretsDir, "export", "HMAC_KEY")
}

// loadKey returns the installation's key, making it when there is none.
func loadKey(stateDir string) ([]byte, error) {
	store := &credential.Volume{Root: filepath.Join(stateDir, credential.SecretsDir)}
	text, err := store.Get(KeyName)
	if errors.Is(err, credential.ErrNotFound) {
		b := make([]byte, KeyBytes)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		// An exclusive create: of two cores starting together on a fresh
		// state folder exactly one writes the key, and the other finds it
		// (ErrExists) and reads it back below, so both use the same one. A
		// file system with no hard links falls back to a plain write, where
		// the last writer would win (threat model C25).
		err := store.Create(KeyName, hex.EncodeToString(b))
		if errors.Is(err, errors.ErrUnsupported) {
			err = store.Set(KeyName, hex.EncodeToString(b))
		}
		if err != nil && !errors.Is(err, credential.ErrExists) {
			return nil, fmt.Errorf("keeping the export's HMAC key: %w", err)
		}
		if text, err = store.Get(KeyName); err != nil {
			return nil, fmt.Errorf("reading the export's HMAC key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("reading the export's HMAC key: %w", err)
	}
	key, err := hex.DecodeString(text)
	if err != nil || len(key) != KeyBytes {
		return nil, fmt.Errorf("the export's HMAC key (%s) is not %d bytes in hex; it is never replaced by the gateway (D110): restore it from a backup, or remove it to start a new one, which makes earlier records unmatchable", KeyPath(stateDir), KeyBytes)
	}
	return key, nil
}
