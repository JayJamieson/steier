// SPDX-License-Identifier: MIT

package jsdriver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

const schema = `{"name":"echo","config":{"url":{"type":"string"},"token":{"type":"string","secret":true}},
"types":{"echo.Thing":{"props":{"value":{"type":"string","secretOk":true}},"outputs":{"echo":{"type":"string"}}}},
"reads":{"echo.get":{"args":{"what":{"type":"string"}}}}}`

const driverJS = `import { request } from "steier:http";
import * as fs from "steier:fs";

const auth = (config) => ({ Authorization: { $join: ["Bearer ", config.token] } });

export async function apply({ config, props, tag, prior }) {
  const r = await request({ method: "POST", url: config.url + "/things", headers: auth(config),
    query: { tag, v: [props.value, "two"] }, body: { value: props.value, n: 1 } });
  if (r.status !== 200) throw new Error("status " + r.status);
  return { physical: tag, outputs: { echo: r.body.echoed, hadPrior: prior !== null, type: r.headers["content-type"] } };
}
export async function refresh({ prior }) {
  const r = await request({ url: prior.config.url + "/missing", headers: auth(prior.config) });
  return { exists: r.status !== 404, drift: [] };
}
export async function destroy() {}
export async function read({ config, args }) {
  if (args.what === "download") {
    const r = await request({ url: config.url + "/file", headers: auth(config), response: { file: "out/got.txt" } });
    return { ...r.body, hash: await fs.sha256("out/got.txt"), stat: await fs.stat("out/got.txt"), none: await fs.stat("nope") };
  }
  if (args.what === "upload") {
    const r = await request({ method: "PUT", url: config.url + "/file", headers: auth(config), body: { file: "in.txt" }, response: "text" });
    return r.body;
  }
  if (args.what === "escape") return await fs.sha256("../outside");
  if (args.what === "folder") return { hash: await fs.sha256("site"), files: await fs.list("./site"), file: await fs.list("in.txt").catch((e) => e.code) };
  if (args.what === "linked") {
    const code = (e) => e.code ?? String(e);
    return {
      stat: await fs.stat("link").catch(code),
      upload: await request({ method: "PUT", url: config.url + "/file", headers: auth(config), body: { file: "link" }, response: "text" }).then(() => "sent", code),
      download: await request({ url: config.url + "/file", headers: auth(config), response: { file: "linkdir/got.txt" } }).then(() => "written", code),
    };
  }
  if (args.what === "tar") {
    const send = (body) => request({ method: "POST", url: config.url + "/tar", headers: auth(config), body, response: "text" }).then((r) => r.headers["content-type"] ?? r.body);
    return {
      tar: (await request({ method: "POST", url: config.url + "/tar", headers: auth(config), body: { tar: "site" }, response: "text" })).body,
      gzip: (await request({ method: "POST", url: config.url + "/tar", headers: auth(config), body: { tar: "./site", gzip: true }, response: "text" })).body,
      escape: await send({ tar: "../outside" }).catch((e) => e.code ?? String(e)),
    };
  }
  if (args.what === "named") return await fs.list("named");
  if (args.what === "down") return await request({ url: "http://127.0.0.1:1/" });
  return (await request({ url: config.url + "/text", headers: auth(config), body: { $join: ["k=", config.token] } })).body;
}
`

type server struct {
	mu    sync.Mutex
	seen  []string
	files map[string]string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.seen = append(s.seen, r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization")+" "+string(body))
	s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer hunter2" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/things":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"echoed": "got " + r.URL.Query()["v"][0] + " and " + string(body)})
	case "/file":
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Method == http.MethodPut {
			s.files["f"] = string(body)
			io.WriteString(w, "stored "+string(body))
			return
		}
		io.WriteString(w, "file body\n")
	case "/tar":
		// The entries of a tar body, gzipped or not, one per line.
		var rd io.Reader = bytes.NewReader(body)
		if r.Header.Get("Content-Type") == "application/gzip" {
			gz, err := gzip.NewReader(rd)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rd = gz
		}
		tr := tar.NewReader(rd)
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(tr)
			fmt.Fprintf(w, "%s %o %q\n", h.Name, h.Mode, b)
		}
	case "/text":
		io.WriteString(w, "you sent "+string(body))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeProvider(t *testing.T, dir string) {
	t.Helper()
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, SchemaFile), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DriverFile), []byte(driverJS), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFolderProviderOverHTTP(t *testing.T) {
	leakcheck.Check(t)
	journals := t.TempDir()
	t.Setenv(JournalEnv, journals)
	srv := &server{files: map[string]string{}}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)

	project := t.TempDir()
	writeProvider(t, filepath.Join(project, "providers", "echo"))
	p, err := Load(filepath.Join(project, "providers", "echo"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Schema().Name != "echo" {
		t.Fatalf("schema name = %q", p.Schema().Name)
	}
	ctx := context.Background()
	env := provider.Env{Project: "p", Stage: "dev", Dir: project, Secrets: provider.StaticSecrets{"tok": "hunter2", "pw": "s3cr3t"}}
	config := json.RawMessage(`{"url":"` + hs.URL + `","token":{"$secret":"secret:tok"}}`)
	props := json.RawMessage(`{"value":{"$join":["pw=",{"$secret":"secret:pw"}]}}`)

	res, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "echo.echo.Thing", Key: "echo.echo.Thing:a", Config: config, Props: props})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"echo":"got pw=*** and {\"n\":1,\"value\":\"pw=***\"}","hadPrior":false,"type":"application/json"}`
	if string(res.Outputs) != want {
		t.Errorf("outputs = %s\nwant      %s", res.Outputs, want)
	}
	seen := srv.seen[0]
	if !strings.Contains(seen, "v=pw%3Ds3cr3t&v=two") || !strings.Contains(seen, "Bearer hunter2") || !strings.Contains(seen, `"value":"pw=s3cr3t"`) ||
		!strings.Contains(seen, "tag=steier%3Dp%2Fdev%2Fecho.echo.Thing%3Aa") {
		t.Errorf("the server saw %s", seen)
	}

	prior := provider.Prior{Physical: res.Physical, Config: config}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Prior: prior}); err != nil || r.Exists {
		t.Errorf("a 404 should be returned, not thrown: %+v, %v", r, err)
	}

	read := func(what string) (string, error) {
		v, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "echo.echo.get", Config: config, Args: json.RawMessage(`{"what":"` + what + `"}`)})
		return string(v), err
	}
	if v, err := read("text"); err != nil || v != `"you sent k=***"` {
		t.Errorf("text read = %s, %v", v, err)
	}
	wantDL := `{"bytes":10,"file":"out/got.txt","sha256":"94dda0ed4b1c44a08e3ef62b978ddd97258b6e3016696ea645e176730091e885",` +
		`"hash":"94dda0ed4b1c44a08e3ef62b978ddd97258b6e3016696ea645e176730091e885","stat":{"exists":true,"size":10,"isDir":false},"none":{"exists":false,"size":0,"isDir":false}}`
	if v, err := read("download"); err != nil || v != wantDL {
		t.Errorf("download = %s, %v\nwant       %s", v, err, wantDL)
	}
	if b, _ := os.ReadFile(filepath.Join(project, "out", "got.txt")); string(b) != "file body\n" {
		t.Errorf("out/got.txt = %q", b)
	}
	_ = os.WriteFile(filepath.Join(project, "in.txt"), []byte("uploaded"), 0o644)
	if v, err := read("upload"); err != nil || v != `"stored uploaded"` || srv.files["f"] != "uploaded" {
		t.Errorf("upload = %s, %v, server has %q", v, err, srv.files["f"])
	}
	if _, err := read("escape"); err == nil || !strings.Contains(err.Error(), "not a path inside the project") {
		t.Errorf("a path outside the project = %v", err)
	}
	// A folder asset: fs.sha256 gives the hash steier.asset does, and
	// fs.list the files it covers.
	_ = os.MkdirAll(filepath.Join(project, "site", "css"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "site", "index.html"), []byte("<p>hi</p>"), 0o644)
	_ = os.WriteFile(filepath.Join(project, "site", "css", "a.css"), []byte("p{}"), 0o644)
	root, _ := os.OpenRoot(project)
	hash, err := provider.AssetHash(root, "site")
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	wantFolder := `{"hash":"` + hash + `","files":[{"path":"css/a.css","size":3},{"path":"index.html","size":9}],"file":"E_FS"}`
	if v, err := read("folder"); err != nil || v != wantFolder {
		t.Errorf("folder = %s, %v\nwant     %s", v, err, wantFolder)
	}
	// A folder sent as a tar stream holds the files fs.list names, with
	// their folders, and nothing of their times or owners.
	_ = os.Chmod(filepath.Join(project, "site", "index.html"), 0o755)
	wantTar := "css/ 755 \"\"\ncss/a.css 644 \"p{}\"\nindex.html 755 \"<p>hi</p>\"\n"
	if v, err := read("tar"); err != nil || v != `{"tar":`+strconv.Quote(wantTar)+`,"gzip":`+strconv.Quote(wantTar)+`,"escape":"E_HTTP"}` {
		t.Errorf("tar = %s, %v", v, err)
	}
	// A symlink cannot lead steier:fs or steier:http out of the project.
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("not yours"), 0o644)
	_ = os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(project, "link"))
	_ = os.Symlink(outside, filepath.Join(project, "linkdir"))
	if v, err := read("linked"); err != nil || strings.Contains(v, "sent") || strings.Contains(v, "written") || strings.Contains(v, "exists") {
		t.Errorf("through symlinks out of the project = %s, %v", v, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "got.txt")); err == nil {
		t.Error("a download was written outside the project")
	}
	// What steier:fs returns is redacted, a file's name included.
	_ = os.MkdirAll(filepath.Join(project, "named"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "named", "hunter2.txt"), []byte("x"), 0o644)
	if v, err := read("named"); err != nil || v != `[{"path":"***.txt","size":1}]` {
		t.Errorf("a listed name holding a secret = %s, %v", v, err)
	}
	if _, err := read("down"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("a network error should reject: %v", err)
	}

	files, _ := filepath.Glob(filepath.Join(journals, "*.jsonl"))
	if len(files) < 7 {
		t.Errorf("%d journals, want one per call", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "s3cr3t") {
			t.Errorf("%s holds a secret's value", filepath.Base(f))
		}
	}
}

func TestUnixSocket(t *testing.T) {
	leakcheck.Check(t)
	sock := filepath.Join(t.TempDir(), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(&server{files: map[string]string{}})
	hs.Listener = ln
	hs.Start()
	t.Cleanup(hs.Close)

	project := t.TempDir()
	writeProvider(t, filepath.Join(project, "p"))
	p, err := Load(filepath.Join(project, "p"))
	if err != nil {
		t.Fatal(err)
	}
	// The driver joins config.url with a path; over a socket the host part
	// of the URL is ignored.
	src, _ := os.ReadFile(filepath.Join(project, "p", DriverFile))
	patched := strings.Replace(string(src), `url: config.url + "/text"`, `url: "http://ignored/text", socket: config.url`, 1)
	_ = os.WriteFile(filepath.Join(project, "p", DriverFile), []byte(patched), 0o644)
	env := provider.Env{Dir: project, Secrets: provider.StaticSecrets{"tok": "hunter2"}}
	v, err := p.Read(context.Background(), provider.ReadRequest{Env: env, Config: json.RawMessage(`{"url":"` + sock + `","token":{"$secret":"secret:tok"}}`), Args: json.RawMessage(`{"what":"text"}`)})
	if err != nil || string(v) != `"you sent k=***"` {
		t.Errorf("a read over a unix socket = %s, %v", v, err)
	}
}

func TestLoadChecksTheFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir); err == nil {
		t.Error("a folder with no schema.json loaded")
	}
	_ = os.WriteFile(filepath.Join(dir, SchemaFile), []byte(`{"name":"x","types":{"a.B":{"props":{"p":{}},"outputs":{}}}}`), 0o644)
	if _, err := Load(dir); err == nil {
		t.Error("a field with no type passed")
	}
	_ = os.WriteFile(filepath.Join(dir, SchemaFile), []byte(schema), 0o644)
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "driver.js") {
		t.Errorf("a missing driver.js = %v", err)
	}
	// A provider with no types and no reads offers only components, and
	// needs no driver.
	_ = os.WriteFile(filepath.Join(dir, SchemaFile), []byte(`{"name":"site"}`), 0o644)
	if p, err := Load(dir); err != nil || !p.Schema().ComponentsOnly() {
		t.Errorf("a components-only provider = %v, %v", p, err)
	}
}

// TestCallHonoursTheDeadline shows that a deadline on the call's context
// ends a driver that is still waiting, with E_TIMEOUT, and that nothing the
// call started outlives it.
func TestCallHonoursTheDeadline(t *testing.T) {
	leakcheck.Check(t)
	dir := filepath.Join(t.TempDir(), "p")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, SchemaFile), []byte(schema), 0o644)
	_ = os.WriteFile(filepath.Join(dir, DriverFile), []byte(`import { request } from "steier:http";
export async function apply({ config }) {
  if (config.url) await request({ url: config.url });
  await new Promise((resolve) => setTimeout(resolve, 60_000));
  return { physical: "x", outputs: {} };
}
`), 0o644)
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A server that never answers, so the request is in flight at the
	// deadline too.
	hung := make(chan struct{})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-hung }))
	t.Cleanup(hs.Close)
	t.Cleanup(func() { close(hung) })
	for _, url := range []string{"", hs.URL} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		start := time.Now()
		_, err = p.Apply(ctx, provider.ApplyRequest{Env: provider.Env{Dir: t.TempDir()}, Op: provider.Create, Type: "echo.echo.Thing", Key: "k", Config: json.RawMessage(`{"url":"` + url + `"}`), Props: json.RawMessage(`{}`)})
		cancel()
		if provider.Code(err) != "E_TIMEOUT" || time.Since(start) > 5*time.Second {
			t.Errorf("a call past its deadline (url %q) = %v after %v", url, err, time.Since(start))
		}
	}
}

func TestImport(t *testing.T) {
	leakcheck.Check(t)
	dir := filepath.Join(t.TempDir(), "p")
	writeProvider(t, dir)
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	req := provider.ImportRequest{Env: provider.Env{Project: "lab", Stage: "dev", Dir: t.TempDir()}, Type: "echo.echo.Thing", Key: "echo.echo.Thing:a", Config: json.RawMessage(`{}`), Physical: "thing-7"}
	if _, err := p.Import(context.Background(), req); provider.Code(err) != "E_NO_IMPORT" {
		t.Errorf("Import from a driver with no import = %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, DriverFile), []byte(driverJS+`
async function importThing({ type, key, tag, physical }) {
  if (physical === "gone") throw Object.assign(new Error("no thing gone"), { name: "E_NOT_FOUND" });
  if (physical === "theirs") throw Object.assign(new Error("thing theirs is another stack's\nfix: adopt a thing of your own"), { name: "E_OWNED" });
  return { props: { value: physical + " " + key + " " + tag }, outputs: { echo: type } };
}
export { importThing as import };
`), 0o644)
	got, err := p.Import(context.Background(), req)
	if err != nil || got.Physical != "thing-7" || string(got.Props) != `{"value":"thing-7 echo.echo.Thing:a steier=lab/dev/echo.echo.Thing:a"}` || string(got.Outputs) != `{"echo":"echo.echo.Thing"}` {
		t.Errorf("Import = %+v, %v", got, err)
	}
	req.Physical = "gone"
	if _, err := p.Import(context.Background(), req); provider.Code(err) != "E_NOT_FOUND" || provider.Fix(err) != "" {
		t.Errorf("Import of nothing = %v", err)
	}
	// A coded error's last line, fix: ..., is its fix.
	req.Physical = "theirs"
	if _, err := p.Import(context.Background(), req); provider.Code(err) != "E_OWNED" || provider.Fix(err) != "adopt a thing of your own" || strings.Contains(err.Error(), "fix:") {
		t.Errorf("Import of another stack's thing = %v, fix %q", err, provider.Fix(err))
	}
}
