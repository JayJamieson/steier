// SPDX-License-Identifier: MIT

package pin

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/JayJamieson/steier/internal/provider"
)

// Limits bound what one fetch reads.
type Limits struct {
	// Download is the most bytes of the archive, as sent.
	Download int64
	// Unpacked is the most bytes of the archive once unzipped, the entries
	// steier skips included, so a small archive cannot unzip forever.
	Unpacked int64
	// Folder is the most bytes of the provider folder's files.
	Folder int64
}

// DefaultLimits fit a provider folder, and a repository archive that holds
// one, with room to spare.
var DefaultLimits = Limits{Download: 100 << 20, Unpacked: 1 << 30, Folder: 64 << 20}

func fetchError(format string, args ...any) error {
	return provider.Errorf("E_PROVIDER_FETCH", format, args...)
}

// capped fails a read past limit bytes.
type capped struct {
	r     io.Reader
	n     int64
	limit int64
	what  string
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.limit {
		return n, fetchError("the %s is larger than %d bytes", c.what, c.limit)
	}
	return n, err
}

// extract unpacks the gzipped tar r into dst, an empty folder. keep maps
// an entry's name to its path in dst, slash-separated, or reports false to
// skip the entry. Every write goes through an os.Root on dst, so nothing
// lands outside it. An absolute name, a .. part, a link or device, and a
// symlink whose target leaves dst are refused.
func extract(r io.Reader, dst string, keep func(name string) (string, bool), lim Limits) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fetchError("the archive is not a gzipped tar: %v", err)
	}
	defer zr.Close()
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(&capped{r: zr, limit: lim.Unpacked, what: "unzipped archive"})
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if provider.Code(err) != "" {
				return err
			}
			return fetchError("reading the archive: %v", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name, err := entryName(h.Name)
		if err != nil {
			return err
		}
		rel, ok := keep(name)
		if !ok || rel == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(rel, 0o755)
		case tar.TypeReg:
			total += h.Size
			if total > lim.Folder {
				return fetchError("the provider folder in the archive is larger than %d bytes", lim.Folder)
			}
			err = writeFile(root, rel, tr, h.Mode)
		case tar.TypeSymlink:
			err = symlink(root, rel, h.Linkname)
		default:
			return fetchError("the archive entry %s is a %s, and a provider folder holds only files, folders and symlinks", h.Name, typeName(h.Typeflag))
		}
		if err != nil {
			if provider.Code(err) != "" {
				return err
			}
			return fetchError("the archive entry %s: %v", h.Name, err)
		}
	}
}

// entryName cleans an archive entry's name, refusing one that is absolute
// or has a .. part. The archive's root is "".
func entryName(name string) (string, error) {
	if strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) {
		return "", fetchError("the archive entry %q is absolute or holds a backslash", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", fetchError("the archive entry %q has a .. part", name)
		}
	}
	clean := path.Clean(name)
	if clean == "." {
		return "", nil
	}
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", fetchError("the archive entry %q is not a local path", name)
	}
	return clean, nil
}

func writeFile(root *os.Root, rel string, r io.Reader, mode int64) error {
	if dir := path.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	perm := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

func symlink(root *os.Root, rel, target string) error {
	if target == "" || path.IsAbs(target) || strings.ContainsAny(target, "\\\x00") ||
		!filepath.IsLocal(filepath.FromSlash(path.Join(path.Dir(rel), target))) {
		return fetchError("the symlink %s points to %q, outside the provider folder", rel, target)
	}
	if dir := path.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return root.Symlink(target, rel)
}

func typeName(t byte) string {
	switch t {
	case tar.TypeLink:
		return "hard link"
	case tar.TypeChar, tar.TypeBlock:
		return "device"
	case tar.TypeFifo:
		return "fifo"
	}
	return fmt.Sprintf("entry of type %q", t)
}

// checkLinks fails when a symlink in dir, followed to the end, is dangling
// or lands outside dir. extract checks each target by its text. This
// catches a chain of links, or a link under a linked folder, that does.
func checkLinks(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		to, err := filepath.EvalSymlinks(p)
		if err != nil {
			return fetchError("the symlink %s leads nowhere", filepath.ToSlash(rel))
		}
		if in, _ := filepath.Rel(real, to); in != "." && !filepath.IsLocal(in) {
			return fetchError("the symlink %s leads outside the provider folder", filepath.ToSlash(rel))
		}
		return nil
	})
}

// providerRoot finds the provider folder in an unpacked archive: dir
// itself when it has schema.json, or the one folder that wraps everything,
// as a release archive has.
func providerRoot(dir string) (string, error) {
	if _, err := os.Lstat(filepath.Join(dir, schemaFile)); err == nil {
		return dir, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(ents) == 1 && ents[0].IsDir() {
		sub := filepath.Join(dir, ents[0].Name())
		if _, err := os.Lstat(filepath.Join(sub, schemaFile)); err == nil {
			return sub, nil
		}
	}
	return "", provider.Errorf("E_PROVIDER_LOAD", "the archive holds no provider: no %s at its root, or in the one folder at its root", schemaFile)
}
