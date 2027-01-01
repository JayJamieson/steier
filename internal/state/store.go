// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/JayJamieson/steier/internal/provider"
)

// ErrConflict reports that the stored state changed since this run read it.
var ErrConflict = provider.Errorf("E_STATE_CONFLICT", "another run wrote this stage's state since this run read it")

// Store holds one stage's state document. Writes are compare-and-swap on
// the version Read or the last Write returned, so two runs on different
// machines cannot silently overwrite each other's state.
type Store interface {
	// Read returns the stored document and its version. data is nil when
	// the stage has no state yet.
	Read(ctx context.Context) (data []byte, version string, err error)
	// Write stores data if the stored version still equals ifVersion, where
	// "" means that nothing may be stored yet, and returns the new version.
	// A mismatch returns an error wrapping ErrConflict.
	Write(ctx context.Context, data []byte, ifVersion string) (version string, err error)
}

// fileStore keeps the state in one local file, written atomically. Its
// version is the SHA-256 of the file's bytes.
type fileStore struct{ path string }

func (f fileStore) Read(ctx context.Context) ([]byte, string, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return b, digest(b), nil
}

// Write compares and writes without a file lock: the stage lock already
// keeps two local runs from writing at once, so a mismatch here means the
// file was changed by something other than a steier run holding the lock.
func (f fileStore) Write(ctx context.Context, data []byte, ifVersion string) (string, error) {
	_, have, err := f.Read(ctx)
	if err != nil {
		return "", err
	}
	if have != ifVersion {
		return "", fmt.Errorf("%s: %w", f.path, ErrConflict)
	}
	if err := writeFileAtomic(f.path, data, 0o644); err != nil {
		return "", err
	}
	return digest(data), nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
