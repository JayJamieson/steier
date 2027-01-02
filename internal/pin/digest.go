// SPDX-License-Identifier: MIT

// Package pin fetches remote provider sources and pins them in steier.lock.
//
// steier lock resolves each remote source once: a GitHub ref to its commit,
// through the GitHub API, and an https archive to what the URL serves. It
// extracts the provider folder into a cache keyed by the folder's digest,
// and writes the commit and digest to steier.lock. Every other command
// loads a remote provider by its pin: from the cache when the cached folder
// still has the pinned digest, or by fetching the pinned commit again and
// checking the digest. Only steier lock moves a ref.
package pin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Digest is the SHA-256 of a provider folder's files: each regular file's
// path from the folder, size and bytes, and each symlink's path and
// target, in lexical order. Directories count only through what they hold.
// A folder of the project and a fetched copy of the same files have one
// digest.
func Digest(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00link\x00%s\x00", rel, filepath.ToSlash(target))
		case d.Type().IsRegular():
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00%d\x00", rel, len(b))
			h.Write(b)
		default:
			return fmt.Errorf("%s is neither a file, a folder nor a symlink", path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
