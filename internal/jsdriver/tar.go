// SPDX-License-Identifier: MIT

package jsdriver

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/JayJamieson/steier/internal/provider"
)

// tarBody is a request body of the files of the project folder dir, as a
// tar stream, gzipped when zip is set. It holds the files fs.list names,
// at their paths from dir, with the folders above them, so what a server
// unpacks is what the folder's asset hash covers. Headers carry each
// file's permission bits and no times or owners, so one folder always
// makes the same stream. A goroutine writes the stream while the request
// reads it, and the returned close stops and waits for that goroutine.
func tarBody(env provider.Env, dir string, zip bool) (io.Reader, string, func(), error) {
	root, rel, err := projectRoot(env, dir)
	if err != nil {
		return nil, "", nil, err
	}
	files, err := provider.AssetFiles(root, rel)
	if err != nil {
		root.Close()
		return nil, "", nil, provider.Errorf("E_FS", "%s", env.Secrets.Redact(err.Error()))
	}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer root.Close()
		pw.CloseWithError(writeTar(pw, root, path.Clean(rel), files, zip))
	}()
	contentType := "application/x-tar"
	if zip {
		contentType = "application/gzip"
	}
	return pr, contentType, func() { pr.Close(); <-done }, nil
}

func writeTar(w io.Writer, root *os.Root, dir string, files []provider.AssetFile, zip bool) error {
	var gz *gzip.Writer
	if zip {
		gz = gzip.NewWriter(w)
		w = gz
	}
	tw := tar.NewWriter(w)
	epoch := time.Unix(0, 0)
	folders := map[string]bool{}
	for _, f := range files {
		// The folders above the file, outermost first, each once.
		parts := strings.Split(f.Path, "/")
		for i := 1; i < len(parts); i++ {
			d := strings.Join(parts[:i], "/") + "/"
			if folders[d] {
				continue
			}
			folders[d] = true
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d, Mode: 0o755, ModTime: epoch, Format: tar.FormatPAX}); err != nil {
				return err
			}
		}
		if err := tarFile(tw, root, path.Join(dir, f.Path), f.Path, epoch); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if gz != nil {
		return gz.Close()
	}
	return nil
}

func tarFile(tw *tar.Writer, root *os.Root, rel, name string, epoch time.Time) error {
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: st.Size(), Mode: int64(st.Mode().Perm()), ModTime: epoch, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
