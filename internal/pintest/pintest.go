// SPDX-License-Identifier: MIT

// Package pintest fakes what steier lock fetches from: the two GitHub API
// endpoints it calls, and a host of archives. Tests point steier at it
// through pin.GitHubAPIEnv or a source's URL, so none reaches the network.
package pintest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// GitHub fakes GET /repos/{owner}/{repo}/commits/{ref} with the
// application/vnd.github.sha media type, and GET
// /repos/{owner}/{repo}/tarball/{sha}. HEAD is the default branch, main.
type GitHub struct {
	*httptest.Server
	mu       sync.Mutex
	refs     map[string]string            // owner/repo@ref → commit
	commits  map[string]map[string]string // commit → files
	seq      int
	auth     []string
	tarballs int
}

// Auth returns each request's Authorization header, in order.
func (g *GitHub) Auth() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.auth...)
}

// Tarballs counts archive downloads.
func (g *GitHub) Tarballs() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tarballs
}

// NewGitHub starts the fake. It closes when the test ends.
func NewGitHub(t *testing.T) *GitHub {
	g := &GitHub{refs: map[string]string{}, commits: map[string]map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{repo}/commits/{ref...}", g.commit)
	mux.HandleFunc("GET /repos/{owner}/{repo}/tarball/{sha}", g.tarball)
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

// Push commits files to branch of repo, "owner/name", and returns the
// commit. A push to main moves HEAD too.
func (g *GitHub) Push(repo, branch string, files map[string]string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seq++
	sum := sha1.Sum(fmt.Appendf(nil, "%s %s %d", repo, branch, g.seq))
	commit := hex.EncodeToString(sum[:])
	g.commits[commit] = files
	g.refs[repo+"@"+branch] = commit
	g.refs[repo+"@"+commit] = commit
	if branch == "main" {
		g.refs[repo+"@HEAD"] = commit
	}
	return commit
}

// Change replaces the files of a commit already pushed, as a host that
// serves something else under the same name would.
func (g *GitHub) Change(commit string, files map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.commits[commit] = files
}

func (g *GitHub) commit(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auth = append(g.auth, r.Header.Get("Authorization"))
	if r.Header.Get("Accept") != "application/vnd.github.sha" {
		http.Error(w, "want the sha media type", http.StatusNotAcceptable)
		return
	}
	commit, ok := g.refs[r.PathValue("owner")+"/"+r.PathValue("repo")+"@"+r.PathValue("ref")]
	if !ok {
		http.Error(w, `{"message":"No commit found for SHA"}`, http.StatusUnprocessableEntity)
		return
	}
	fmt.Fprint(w, commit)
}

func (g *GitHub) tarball(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auth = append(g.auth, r.Header.Get("Authorization"))
	sha := r.PathValue("sha")
	files, ok := g.commits[sha]
	if !ok {
		http.NotFound(w, r)
		return
	}
	g.tarballs++
	prefix := r.PathValue("owner") + "-" + r.PathValue("repo") + "-" + sha[:7] + "/"
	w.Header().Set("Content-Type", "application/x-gzip")
	_, _ = w.Write(Tarball(prefix, files))
}

// Tarball packs files, by slash-separated path, as a gzipped tar with
// every name under prefix, in the order GitHub gives: a global header,
// then folders before what they hold.
func Tarball(prefix string, files map[string]string) []byte {
	var entries []Entry
	entries = append(entries, Entry{Header: tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "fake"}}})
	if prefix != "" {
		entries = append(entries, Entry{Header: tar.Header{Typeflag: tar.TypeDir, Name: prefix, Mode: 0o755}})
	}
	dirs := map[string]bool{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		parts := strings.Split(n, "/")
		for i := 1; i < len(parts); i++ {
			d := strings.Join(parts[:i], "/") + "/"
			if !dirs[d] {
				dirs[d] = true
				entries = append(entries, Entry{Header: tar.Header{Typeflag: tar.TypeDir, Name: prefix + d, Mode: 0o755}})
			}
		}
		entries = append(entries, File(prefix+n, files[n]))
	}
	return Pack(entries...)
}

// Entry is one tar entry and, for a file, its content.
type Entry struct {
	Header tar.Header
	Body   string
}

// File is a regular file entry.
func File(name, body string) Entry {
	return Entry{Header: tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(body))}, Body: body}
}

// Symlink is a symlink entry.
func Symlink(name, target string) Entry {
	return Entry{Header: tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target}}
}

// Pack writes entries as a gzipped tar, as they are, for archives no
// honest host would serve.
func Pack(entries ...Entry) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := e.Header
		if h.Format == tar.FormatUnknown && h.Typeflag == tar.TypeXGlobalHeader {
			h.Format = tar.FormatPAX
		}
		if err := tw.WriteHeader(&h); err != nil {
			panic(err)
		}
		if _, err := tw.Write([]byte(e.Body)); err != nil {
			panic(err)
		}
	}
	if err := tw.Close(); err != nil {
		panic(err)
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// ReadDir returns every regular file under dir, by slash-separated path,
// for packing a provider folder of the repository.
func ReadDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
