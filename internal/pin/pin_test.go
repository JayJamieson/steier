// SPDX-License-Identifier: MIT

package pin

import (
	"archive/tar"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/pintest"
	"github.com/JayJamieson/steier/internal/provider"
)

var notes = map[string]string{
	"schema.json": `{"name":"notes","types":{"note.Note":{"props":{"title":{"type":"string"}}}}}`,
	"driver.js":   "export async function apply() { return { physical: \"n\", outputs: {} } }\n",
	"lib/util.js": "export const x = 1\n",
}

func with(files map[string]string, name, body string) map[string]string {
	out := map[string]string{}
	for k, v := range files {
		out[k] = v
	}
	out[name] = body
	return out
}

func under(prefix string, files map[string]string) map[string]string {
	out := map[string]string{"README.md": "the repository\n"}
	for k, v := range files {
		out[prefix+k] = v
	}
	return out
}

func newFetcher(t *testing.T, gh *pintest.GitHub) *Fetcher {
	f := &Fetcher{Cache: t.TempDir(), Token: "gh-token", Limits: DefaultLimits, Client: NewClient()}
	if gh != nil {
		f.GitHubAPI = gh.URL
	}
	return f
}

func parse(t *testing.T, raw string) provider.Source {
	t.Helper()
	src, err := provider.ParseSource(raw, "steier.js")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestLockPinsAndUpdatesABranch(t *testing.T) {
	ctx := context.Background()
	gh := pintest.NewGitHub(t)
	first := gh.Push("acme/infra", "main", under("providers/notes/", notes))
	f := newFetcher(t, gh)
	src := parse(t, "github.com/acme/infra/providers/notes@main")

	lock, changes, err := f.Lock(ctx, &Lock{Providers: map[string]Entry{}}, []provider.Source{src, src, parse(t, "./local")}, false)
	if err != nil {
		t.Fatal(err)
	}
	pin := lock.Providers[src.String()]
	if len(lock.Providers) != 1 || pin.Commit != first || pin.Name != "notes" || len(changes) != 1 || changes[0].Action != "pinned" {
		t.Fatalf("lock = %+v, changes %+v", lock, changes)
	}
	dir, err := f.Folder(ctx, src, pin)
	if err != nil {
		t.Fatal(err)
	}
	if sum, _ := Digest(dir); sum != pin.SHA256 || dir != filepath.Join(f.Cache, "providers", pin.SHA256) {
		t.Errorf("cached at %s with digest %s, pin %+v", dir, sum, pin)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
		t.Error("the folder holds files of the repository outside the provider's path")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "lib", "util.js")); string(b) != notes["lib/util.js"] {
		t.Errorf("lib/util.js = %q", b)
	}
	if gh.Auth()[0] != "Bearer gh-token" {
		t.Errorf("the GitHub API got Authorization %q", gh.Auth()[0])
	}

	// The branch moves. lock keeps the pin, and lock --update follows it.
	second := gh.Push("acme/infra", "main", under("providers/notes/", with(notes, "driver.js", "// v2\n")))
	again, changes, err := f.Lock(ctx, lock, []provider.Source{src}, false)
	if err != nil || again.Providers[src.String()] != pin || changes[0].Action != "kept" {
		t.Fatalf("lock = %+v, %+v, %v", again, changes, err)
	}
	updated, changes, err := f.Lock(ctx, lock, []provider.Source{src}, true)
	if err != nil {
		t.Fatal(err)
	}
	now := updated.Providers[src.String()]
	if now.Commit != second || now.SHA256 == pin.SHA256 || changes[0].Action != "updated" || *changes[0].Was != pin {
		t.Errorf("after --update: %+v, %+v", now, changes)
	}

	// A source the program no longer names loses its pin.
	dropped, changes, err := f.Lock(ctx, updated, nil, false)
	if err != nil || len(dropped.Providers) != 0 || len(changes) != 1 || changes[0].Action != "dropped" {
		t.Errorf("dropping = %+v, %+v, %v", dropped, changes, err)
	}
}

func TestDefaultBranchAndMissingPath(t *testing.T) {
	ctx := context.Background()
	gh := pintest.NewGitHub(t)
	head := gh.Push("acme/notes", "main", notes)
	f := newFetcher(t, gh)
	e, _, err := f.Resolve(ctx, parse(t, "github.com/acme/notes"))
	if err != nil || e.Commit != head {
		t.Fatalf("the repository root at its default branch = %+v, %v", e, err)
	}
	if _, _, err := f.Resolve(ctx, parse(t, "github.com/acme/notes/nope@main")); provider.Code(err) != "E_PROVIDER_LOAD" {
		t.Errorf("a path with no provider = %v", err)
	}
	if _, _, err := f.Resolve(ctx, parse(t, "github.com/acme/notes@nope")); provider.Code(err) != "E_PROVIDER_FETCH" || !strings.Contains(err.Error(), "422") {
		t.Errorf("a ref GitHub does not have = %v", err)
	}
}

func TestDigestCatchesATamperedCacheAndAChangedSource(t *testing.T) {
	ctx := context.Background()
	gh := pintest.NewGitHub(t)
	commit := gh.Push("acme/notes", "v1", notes)
	f := newFetcher(t, gh)
	src := parse(t, "github.com/acme/notes@v1")
	pin, dir, err := f.Resolve(ctx, src)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "driver.js"), []byte("// not what was pinned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Folder(ctx, src, pin); provider.Code(err) != "E_LOCK_MISMATCH" || !strings.Contains(err.Error(), dir) {
		t.Errorf("a tampered cache = %v", err)
	}

	// With the cache gone, the pinned commit is fetched again, and it must
	// hold what was pinned.
	_ = os.RemoveAll(dir)
	before := gh.Tarballs()
	if got, err := f.Folder(ctx, src, pin); err != nil || got != dir || gh.Tarballs() != before+1 {
		t.Fatalf("a fetch of the pinned commit = %s, %v", got, err)
	}
	_ = os.RemoveAll(dir)
	gh.Change(commit, with(notes, "driver.js", "// force-pushed\n"))
	if _, err := f.Folder(ctx, src, pin); provider.Code(err) != "E_LOCK_MISMATCH" {
		t.Errorf("a commit that changed = %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a fetch that failed its digest was cached")
	}
}

func TestArchiveSource(t *testing.T) {
	ctx := context.Background()
	archive := pintest.Tarball("notes-1.0/", notes)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/notes.tgz":
			_, _ = w.Write(archive)
		case "/flat.tgz":
			_, _ = w.Write(pintest.Tarball("", notes))
		case "/moved.tgz":
			http.Redirect(w, r, "http://"+r.Host+"/notes.tgz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := newFetcher(t, nil)
	f.Client = srv.Client()
	f.Client.CheckRedirect = noDowngrade

	src := parse(t, srv.URL+"/notes.tgz")
	pin, dir, err := f.Resolve(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if pin.Commit != "" || pin.Name != "notes" {
		t.Errorf("pin = %+v", pin)
	}
	if _, err := os.Stat(filepath.Join(dir, "schema.json")); err != nil {
		t.Errorf("the folder wrapping the archive was kept: %v", err)
	}
	flat, _, err := f.Resolve(ctx, parse(t, srv.URL+"/flat.tgz"))
	if err != nil || flat.SHA256 != pin.SHA256 {
		t.Errorf("an archive with no wrapping folder = %+v, %v; want the digest %s", flat, err, pin.SHA256)
	}
	if _, _, err := f.Resolve(ctx, parse(t, srv.URL+"/moved.tgz")); err == nil || !strings.Contains(err.Error(), "refused a redirect") {
		t.Errorf("a redirect from https to http = %v", err)
	}

	_ = os.RemoveAll(dir)
	archive = pintest.Tarball("notes-1.0/", with(notes, "driver.js", "// 1.0, rebuilt\n"))
	if _, err := f.Folder(ctx, src, pin); provider.Code(err) != "E_LOCK_MISMATCH" {
		t.Errorf("an archive that changed under its URL = %v", err)
	}
}

func TestExtractRefusesUnsafeArchives(t *testing.T) {
	schema := pintest.File("schema.json", notes["schema.json"])
	for name, c := range map[string]struct {
		entries []pintest.Entry
		limits  Limits
		want    string
	}{
		"absolute":            {entries: []pintest.Entry{schema, pintest.File("/etc/evil", "x")}, want: "absolute"},
		"dot dot":             {entries: []pintest.Entry{schema, pintest.File("../evil", "x")}, want: ".. part"},
		"dot dot inside":      {entries: []pintest.Entry{schema, pintest.File("lib/../../evil", "x")}, want: ".. part"},
		"link out":            {entries: []pintest.Entry{schema, pintest.Symlink("lib", "../../etc")}, want: "outside the provider folder"},
		"absolute link":       {entries: []pintest.Entry{schema, pintest.Symlink("lib", "/etc")}, want: "outside the provider folder"},
		"link through a link": {entries: []pintest.Entry{schema, pintest.Symlink("d", "."), pintest.Symlink("d/up", "..")}, want: "leads outside the provider folder"},
		"dangling link":       {entries: []pintest.Entry{schema, pintest.Symlink("gone", "nothing")}, want: "leads nowhere"},
		"hard link":           {entries: []pintest.Entry{schema, {Header: tar.Header{Typeflag: tar.TypeLink, Name: "h", Linkname: "schema.json"}}}, want: "hard link"},
		"device":              {entries: []pintest.Entry{schema, {Header: tar.Header{Typeflag: tar.TypeChar, Name: "tty"}}}, want: "device"},
		"big folder":          {entries: []pintest.Entry{schema, pintest.File("big", strings.Repeat("x", 4096))}, limits: Limits{Download: 1 << 20, Unpacked: 1 << 20, Folder: 1024}, want: "provider folder in the archive is larger"},
		"big download":        {entries: []pintest.Entry{schema, pintest.File("noise", randomish(8192))}, limits: Limits{Download: 1024, Unpacked: 1 << 20, Folder: 1 << 20}, want: "download is larger"},
		"unzips too far":      {entries: []pintest.Entry{schema, pintest.File("zeros", strings.Repeat("\x00", 1<<20))}, limits: Limits{Download: 1 << 20, Unpacked: 64 << 10, Folder: 2 << 20}, want: "unzipped archive is larger"},
	} {
		t.Run(name, func(t *testing.T) {
			archive := pintest.Pack(c.entries...)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) }))
			defer srv.Close()
			f := newFetcher(t, nil)
			f.Client = srv.Client()
			if c.limits != (Limits{}) {
				f.Limits = c.limits
			}
			_, _, err := f.Resolve(context.Background(), parse(t, srv.URL+"/p.tgz"))
			if provider.Code(err) != "E_PROVIDER_FETCH" || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want E_PROVIDER_FETCH %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(f.Cache), "evil")); err == nil {
				t.Error("a file landed outside the cache")
			}
			ents, _ := os.ReadDir(filepath.Join(f.Cache, "providers"))
			if len(ents) != 0 {
				t.Errorf("the cache holds %v after a refused archive", ents)
			}
		})
	}

	// A symlink that stays in the folder is kept as a symlink.
	archive := pintest.Pack(schema, pintest.File("lib/a.js", "export const a = 1\n"), pintest.Symlink("b.js", "lib/a.js"))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) }))
	defer srv.Close()
	f := newFetcher(t, nil)
	f.Client = srv.Client()
	_, dir, err := f.Resolve(context.Background(), parse(t, srv.URL+"/p.tgz"))
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "b.js")); err != nil || target != "lib/a.js" {
		t.Errorf("b.js links to %q, %v", target, err)
	}
}

// randomish is text gzip cannot shrink much.
func randomish(n int) string {
	var b bytes.Buffer
	x := uint32(2463534242)
	for b.Len() < n {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b.WriteByte(byte(x))
	}
	return b.String()
}

func TestLockFile(t *testing.T) {
	dir := t.TempDir()
	l, err := ReadLock(dir)
	if err != nil || len(l.Providers) != 0 {
		t.Fatalf("no lock file = %+v, %v", l, err)
	}
	l.Providers["github.com/acme/notes@v1"] = Entry{Name: "notes", Commit: strings.Repeat("a", 40), SHA256: strings.Repeat("b", 64)}
	l.Providers["https://example.com/n.tgz?x=1&y=2"] = Entry{Name: "n", SHA256: strings.Repeat("c", 64)}
	if err := l.Write(dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, LockFile))
	if !strings.Contains(string(b), `"https://example.com/n.tgz?x=1&y=2"`) {
		t.Errorf("steier.lock =\n%s", b)
	}
	again, err := ReadLock(dir)
	if err != nil || len(again.Providers) != 2 || again.Providers["github.com/acme/notes@v1"] != l.Providers["github.com/acme/notes@v1"] {
		t.Errorf("read back = %+v, %v", again, err)
	}
	for _, bad := range []string{
		`{"version":2,"providers":{}}`,
		`{"version":1,"providers":{"./local":{"name":"x","sha256":"` + strings.Repeat("b", 64) + `"}}}`,
		`{"version":1,"providers":{"github.com/a/b":{"name":"x","sha256":"` + strings.Repeat("b", 64) + `"}}}`,
		`{"version":1,"providers":{"https://h/x.tgz":{"name":"x","sha256":"short"}}}`,
	} {
		_ = os.WriteFile(filepath.Join(dir, LockFile), []byte(bad), 0o644)
		if _, err := ReadLock(dir); err == nil {
			t.Errorf("ReadLock accepted %s", bad)
		}
	}
}
