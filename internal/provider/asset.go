// SPDX-License-Identifier: MIT

package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
)

// AssetFile is one file of a folder asset: its slash-separated path from
// the folder and its size.
type AssetFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// AssetHash is the content hash of the file or folder rel names inside
// root, as steier.asset gives it, in hex. A file's is the SHA-256 of its
// bytes. A folder's is the SHA-256 of one line per file in it, at any
// depth, in the byte order of their paths: the path from the folder, a NUL,
// the file's own hash and a newline. Folders add nothing of their own, so
// an empty one changes nothing. A symlink counts as the file it points to,
// which root keeps inside the project. One inside the folder that points
// to a folder is refused, so no walk loops, and so is anything that is
// neither a file, a folder nor a link to a file.
//
// A path that is not there, or not inside root, is E_ASSET_MISSING. What
// steier refuses inside a folder is E_ASSET.
func AssetHash(root *os.Root, rel string) (string, error) {
	st, err := root.Stat(rel)
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return "", Errorf("E_ASSET_MISSING", "%s: %v", rel, pe.Err)
	} else if err != nil {
		return "", Errorf("E_ASSET_MISSING", "%s: %v", rel, err)
	}
	if !st.IsDir() {
		if !st.Mode().IsRegular() {
			return "", Errorf("E_ASSET", "%s is neither a file nor a folder", rel)
		}
		return fileHash(root, rel)
	}
	files, err := AssetFiles(root, rel)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, f := range files {
		sum, err := fileHash(root, path.Join(path.Clean(rel), f.Path))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\n", f.Path, sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// AssetFiles lists the files of the folder dir names inside root, as
// AssetHash covers them, in the byte order of their paths from dir.
func AssetFiles(root *os.Root, dir string) ([]AssetFile, error) {
	dir = path.Clean(dir)
	var files []AssetFile
	err := fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return Errorf("E_ASSET", "%s: %v", dir, err)
		}
		if d.IsDir() {
			return nil
		}
		rel := p[len(dir)+1:]
		if dir == "." {
			rel = p
		}
		// Stat follows a symlink, and root keeps it inside the project.
		st, err := root.Stat(p)
		switch {
		case err != nil && d.Type()&fs.ModeSymlink != 0:
			return Errorf("E_ASSET", "%s: %s is a symlink that leads out of the project or nowhere", dir, rel)
		case err != nil:
			return Errorf("E_ASSET", "%s: %v", dir, err)
		case st.IsDir():
			return Errorf("E_ASSET", "%s: %s is a symlink to a folder, which steier does not follow", dir, rel)
		case !st.Mode().IsRegular():
			return Errorf("E_ASSET", "%s: %s is neither a file, a folder nor a symlink to a file", dir, rel)
		}
		files = append(files, AssetFile{Path: rel, Size: st.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func fileHash(root *os.Root, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", Errorf("E_ASSET", "%s: %v", rel, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", Errorf("E_ASSET", "%s: %v", rel, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
