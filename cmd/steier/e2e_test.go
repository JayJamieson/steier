// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/jsdriver"
	"github.com/JayJamieson/steier/internal/slicertest"
	"github.com/JayJamieson/steier/internal/state"
	"github.com/JayJamieson/steier/internal/storetest"
)

const slicerToken = "e2e-slicer-token"

// e2e drives the built steier binary in a project directory, with the real
// Slicer provider folder talking to a fake daemon on a unix socket.
type e2e struct {
	t        *testing.T
	bin      string
	dir      string
	journals string
	env      []string
	seen     bytes.Buffer // every byte any command printed
}

type result struct {
	code   int
	stdout string
	stderr string
}

func buildSteier(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "steier")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func (e *e2e) run(stdin string, args ...string) result {
	e.t.Helper()
	cmd := exec.Command(e.bin, append(args, "--dir", e.dir)...)
	cmd.Env = append(os.Environ(), "STEIER_JOURNAL_DIR="+e.journals)
	cmd.Env = append(cmd.Env, e.env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	e.seen.Write(out.Bytes())
	e.seen.Write(errb.Bytes())
	return result{code, out.String(), errb.String()}
}

// want runs a command and checks its exit code and that its output holds
// every fragment.
func (e *e2e) want(code int, args []string, fragments ...string) result {
	e.t.Helper()
	r := e.run("", args...)
	if r.code != code {
		e.t.Fatalf("steier %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.code, code, r.stdout, r.stderr)
	}
	for _, f := range fragments {
		if !strings.Contains(r.stdout+r.stderr, f) {
			e.t.Fatalf("steier %s: output lacks %q\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), f, r.stdout, r.stderr)
		}
	}
	return r
}

func (e *e2e) write(name, content string) {
	e.t.Helper()
	p := filepath.Join(e.dir, name)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *e2e) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(e.dir, name))
	return string(b)
}

func fixture(t *testing.T, name string) string {
	b, err := os.ReadFile(filepath.Join("testdata", "e2e", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// copySlicer puts the Slicer provider folder in the project at dest.
func copySlicer(t *testing.T, dest string) {
	t.Helper()
	if err := os.CopyFS(dest, os.DirFS(filepath.Join("..", "..", "providers", "slicer"))); err != nil {
		t.Fatal(err)
	}
}

func (e *e2e) rows() map[string]json.RawMessage {
	var st struct {
		Rows map[string]json.RawMessage `json:"rows"`
	}
	_ = json.Unmarshal([]byte(e.read(".steier/stages/dev/state.json")), &st)
	return st.Rows
}

func TestEndToEnd(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "web"), journals: t.TempDir()}

	e.want(0, []string{"init"}, "initialized project web", "stage dev")
	if !strings.Contains(e.read(".gitignore"), ".steier/") || !strings.Contains(e.read("steier.json"), `"name": "web"`) {
		t.Fatal("init did not write .gitignore and steier.json")
	}
	e.want(0, []string{"plan"}, "0 change(s)")
	e.want(1, []string{"init"}, "already a steier project")

	copySlicer(t, filepath.Join(e.dir, "providers", "slicer"))
	if r := e.run(slicerToken+"\n", "secret", "set", "slicer_token"); r.code != 0 {
		t.Fatalf("secret set slicer_token: %+v", r)
	}
	program := strings.ReplaceAll(fixture(t, "steier.js"), "__SOCKET__", fake.Socket)
	e.write("steier.js", program)
	e.want(0, []string{"schema"}, "slicer  ./providers/slicer, sha256 ", "type  slicer.vm.VM", "read  slicer.groups.getGroup")
	e.want(0, []string{"schema", "slicer.vm.File"}, `"secretOk": true`)
	e.want(1, []string{"schema", "nope"}, "names no provider nope")
	e.write("files/index.html", fixture(t, "files/index.html"))
	e.write("steier.js", program+"slicer.groups.getGroup({ name: \"gpu\" })\n")
	e.want(1, []string{"plan"}, "E_NOT_FOUND", "no host group gpu; there are vm")
	e.write("steier.js", program)

	r := e.want(0, []string{"apply", "--yes"}, "converged", "+   slicer.vm.VM:web  done", "+   slicer.vm.Download:copy  done")
	if n := len(e.rows()); n != 4 {
		t.Fatalf("state has %d rows after the first apply, want 4:\n%s", n, r.stdout)
	}
	if got := e.read("out/index.html"); got != "<h1>v1</h1>\n" {
		t.Fatalf("out/index.html = %q", got)
	}

	r = e.want(0, []string{"apply"}, "converged in 1 round(s)")
	if strings.Contains(r.stdout, "done") {
		t.Fatalf("a second apply changed something:\n%s", r.stdout)
	}

	e.write("files/index.html", "<h1>v2</h1>\n")
	e.want(0, []string{"plan"}, "~   slicer.vm.File:page")
	e.want(0, []string{"apply"}, "~   slicer.vm.File:page  done", "~   slicer.vm.Download:copy  done")
	if got := e.read("out/index.html"); got != "<h1>v2</h1>\n" {
		t.Fatalf("the edited asset did not propagate: out/index.html = %q", got)
	}

	e.want(0, []string{"refresh", "--check"}, "clean")
	if fake.VMs()["vm-1"].Files["/etc/web.env"] != "IP=192.168.137.2\n" {
		t.Fatalf("the daemon holds %+v", fake.VMs())
	}
	fake.SetFile("vm-1", "/etc/web.env", "tampered")
	e.want(2, []string{"refresh", "--check"}, "~   slicer.vm.File:env  drift")
	e.want(0, []string{"refresh", "--write"}, "recorded in the state")
	e.want(0, []string{"status"}, "drifted", "steier apply repairs the 1 drifted")
	e.want(0, []string{"apply"}, "~   slicer.vm.File:env  done")
	e.want(0, []string{"refresh", "--check"}, "clean")

	// A saved plan applies exactly what it showed.
	planFile := filepath.Join(e.dir, "plan.json")
	e.write("steier.js", program+fixture(t, "cut.js"))
	e.want(0, []string{"plan", "--out", planFile}, "+   slicer.vm.VM:other", "cut at steier.js:", "saved to")
	e.write("steier.js", program)
	e.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE")
	e.write("steier.js", program+fixture(t, "cut.js"))
	driver := e.read("providers/slicer/driver.js")
	e.write("providers/slicer/driver.js", driver+"\n// edited\n")
	e.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE")
	e.write("providers/slicer/driver.js", driver)
	e.want(3, []string{"apply", "--plan", planFile}, "+   slicer.vm.VM:other  done", "incomplete: create slicer.vm.File:octet was not in the approved plan", "+   slicer.vm.File:octet")
	e.want(0, []string{"plan", "--out", planFile}, "+   slicer.vm.File:octet", "1 change(s)")
	e.want(0, []string{"apply", "--plan", planFile}, "+   slicer.vm.File:octet  done", "converged")

	// A secret reaches the VM and nothing else.
	const secret = "e2e-s3cret-value"
	if r := e.run(secret+"\n", "secret", "set", "api_token"); r.code != 0 {
		t.Fatalf("secret set: %+v", r)
	}
	e.write("steier.js", program+fixture(t, "cut.js")+fixture(t, "secret.js"))
	e.want(0, []string{"apply"}, "+   slicer.vm.File:token  done", `"echoed":"TOKEN=***\n"`)
	found := false
	for _, vm := range fake.VMs() {
		found = found || vm.Files["/etc/token"] == "TOKEN="+secret+"\n"
	}
	if !found {
		t.Fatal("the secret did not reach the VM")
	}
	journals, _ := filepath.Glob(filepath.Join(e.journals, "*.jsonl"))
	if len(journals) == 0 {
		t.Fatal("STEIER_JOURNAL_DIR got no journals")
	}
	places := map[string]string{"state": e.read(".steier/stages/dev/state.json"), "output": e.seen.String()}
	for _, j := range journals {
		b, _ := os.ReadFile(j)
		places[filepath.Base(j)] = string(b)
	}
	for where, text := range places {
		for _, v := range []string{secret, slicerToken} {
			if strings.Contains(text, v) {
				t.Errorf("the value of a secret is in %s", where)
			}
		}
	}

	e.want(0, []string{"stage", "new", "prod"}, "created stage prod")
	e.want(0, []string{"stage", "ls"}, "dev\nprod\n")
	e.want(0, []string{"status", "--stage", "prod"}, "0 resource(s)")
	e.want(1, []string{"plan", "--stage", "nope"}, "has no stage nope")
	e.want(1, []string{"stage", "rm", "dev"}, "holds 8 resource(s)")
	e.want(0, []string{"stage", "rm", "prod"}, "removed stage prod")

	ws, err := state.Open(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := ws.Stage("dev")
	devState, _ := dev.Load(context.Background())
	lock, err := dev.Lock(context.Background(), devState)
	if err != nil {
		t.Fatal(err)
	}
	e.want(1, []string{"apply", "--yes"}, "stage dev is in use by process")
	e.want(1, []string{"destroy", "--yes"}, "in use")
	e.want(0, []string{"status"}, fmt.Sprintf("locked by process %d on ", os.Getpid()))
	e.want(0, []string{"abort"}, "asked the run on stage dev to stop")
	if !lock.AbortRequested() {
		t.Error("abort did not reach the lock holder")
	}
	lock.Close()
	e.want(1, []string{"abort"}, "nothing to abort")

	var js struct {
		Plan struct {
			Changes []any `json:"changes"`
		} `json:"plan"`
	}
	if r := e.want(0, []string{"plan", "--json"}); json.Unmarshal([]byte(r.stdout), &js) != nil || js.Plan.Changes == nil {
		t.Errorf("plan --json printed:\n%s", r.stdout)
	}

	e.want(0, []string{"destroy", "--yes"}, "-   slicer.vm.VM:web  done", "destroyed")
	if n := len(e.rows()); n != 0 {
		t.Errorf("state holds %d rows after destroy", n)
	}
	if n := len(fake.VMs()); n != 0 {
		t.Errorf("%d VMs live after destroy", n)
	}
}

func TestCommandLine(t *testing.T) {
	e := &e2e{t: t, bin: buildSteier(t), dir: t.TempDir(), journals: t.TempDir()}
	e.want(0, []string{"--help"}, "usage: steier <command>", "refresh [--check] [--write]")
	e.want(0, []string{"--version"}, "steier ")
	e.want(2, []string{"frobnicate"}, "unknown command")
	e.want(1, []string{"plan"}, "not a steier project", "steier init")
	e.want(0, []string{"reference"}, "steier.provider")

	// Flags may come before the command.
	e.want(0, []string{"init"}, "initialized project")
	out, err := exec.Command(e.bin, "--dir", e.dir, "--stage", "prod", "status").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "steier stage new prod") {
		t.Fatalf("steier --dir <project> --stage prod status = %v:\n%s", err, out)
	}
}

func TestExamples(t *testing.T) {
	bin := buildSteier(t)
	fake := slicertest.Start(t, slicerToken)
	root := t.TempDir()
	copySlicer(t, filepath.Join(root, "providers", "slicer"))
	for _, name := range []string{"hello", "lab", "decide"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, "examples", name)
			if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "examples", name))); err != nil {
				t.Fatal(err)
			}
			e := &e2e{t: t, bin: bin, dir: dir, journals: t.TempDir(),
				env: []string{"STEIER_SECRET_API_TOKEN=example-token", "STEIER_SECRET_SLICER_TOKEN=" + slicerToken}}
			src := e.read("steier.js")
			if !strings.Contains(src, exampleSocket) {
				t.Fatalf("the example does not name %s", exampleSocket)
			}
			e.write("steier.js", strings.ReplaceAll(src, exampleSocket, fake.Socket))
			e.want(0, []string{"plan"}, "+   slicer.vm.VM:")
			e.want(0, []string{"apply", "--yes"}, "converged")
			e.want(0, []string{"apply"}, "converged in 1 round(s)")
			e.want(0, []string{"destroy", "--yes"}, "destroyed")
		})
	}
}

// exampleSocket is the daemon socket the examples name.
const exampleSocket = "/home/jay/vm/slicer.sock"

// notesAPI is the small HTTP API the example provider in
// docs/example-provider/notes manages.
type notesAPI struct {
	mu    sync.Mutex
	next  int
	notes map[string]map[string]string
}

func (n *notesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer notes-secret" {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/notes/")
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	switch {
	case r.Method == "GET" && r.URL.Path == "/notes":
		out := []map[string]string{}
		for _, note := range n.notes {
			if tag := r.URL.Query().Get("tag"); tag == "" || note["tag"] == tag {
				out = append(out, note)
			}
		}
		reply(200, out)
	case r.Method == "POST" && r.URL.Path == "/notes":
		n.next++
		in["id"] = fmt.Sprintf("n%d", n.next)
		n.notes[in["id"]] = in
		reply(201, in)
	case r.Method == "PUT" && n.notes[id] != nil:
		in["id"] = id
		n.notes[id] = in
		reply(200, in)
	case r.Method == "DELETE" && n.notes[id] != nil:
		delete(n.notes, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		reply(404, map[string]string{"error": "no such note"})
	}
}

// held returns a copy of the notes.
func (n *notesAPI) held() map[string]map[string]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]map[string]string{}
	for id, note := range n.notes {
		out[id] = maps.Clone(note)
	}
	return out
}

func (n *notesAPI) edit(id, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notes[id]["body"] = body
}

func TestExampleProvider(t *testing.T) {
	api := &notesAPI{notes: map[string]map[string]string{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "notes"), journals: t.TempDir()}
	e.want(0, []string{"init"}, "initialized project notes")
	if err := os.CopyFS(filepath.Join(e.dir, "providers", "notes"), os.DirFS(filepath.Join("..", "..", "docs", "example-provider", "notes"))); err != nil {
		t.Fatal(err)
	}
	if r := e.run("notes-secret\n", "secret", "set", "notes_token"); r.code != 0 {
		t.Fatalf("secret set: %+v", r)
	}
	program := `const notes = steier.provider("./providers/notes", { url: "` + srv.URL + `", token: steier.secret("notes_token") })
const welcome = notes.note.Note("welcome", { title: "Welcome", body: "hello" })
notes.note.Note("next", { title: "Next", body: "after " + welcome.id })
export const count = notes.note.count()
`
	e.write("steier.js", program)
	e.want(0, []string{"plan"}, "+   notes.note.Note:welcome", "+   notes.note.Note:next", "2 change(s)")
	e.want(0, []string{"apply", "--yes"}, "converged")
	if n := api.held()["n2"]; n["body"] != "after n1" || n["tag"] != "steier=notes/dev/notes.note.Note:next" {
		t.Fatalf("the API holds %v", api.held())
	}
	e.want(0, []string{"apply"}, "converged in 1 round(s)")
	e.write("steier.js", strings.Replace(program, `body: "hello"`, `body: "hi"`, 1))
	e.want(0, []string{"apply"}, "~   notes.note.Note:welcome  done")
	api.edit("n1", "edited by hand")
	e.want(2, []string{"refresh", "--check"}, "body changed outside steier")
	e.want(0, []string{"destroy", "--yes"}, "destroyed")
	if held := api.held(); len(held) != 0 {
		t.Fatalf("destroy left %v", held)
	}
	if strings.Contains(e.seen.String(), "notes-secret") {
		t.Fatal("the token reached the output")
	}
}

func TestExampleStore(t *testing.T) {
	api := &notesAPI{notes: map[string]map[string]string{}}
	notes := httptest.NewServer(api)
	t.Cleanup(notes.Close)
	store := storetest.New("state-secret")
	stateSrv := httptest.NewServer(store)
	t.Cleanup(stateSrv.Close)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "shared"), journals: t.TempDir()}
	e.want(0, []string{"init"}, "initialized project shared")
	for dest, src := range map[string]string{"providers/notes": "example-provider/notes", "stores/http": "example-store/http"} {
		if err := os.CopyFS(filepath.Join(e.dir, dest), os.DirFS(filepath.Join("..", "..", "docs", src))); err != nil {
			t.Fatal(err)
		}
	}
	e.write("steier.json", `{"name": "shared", "stages": ["dev"],
  "state": {"store": "./stores/http", "config": {"url": "`+stateSrv.URL+`", "token": {"$secret": "secret:state_token"}}}}
`)
	for name, value := range map[string]string{"notes_token": "notes-secret", "state_token": "state-secret"} {
		if r := e.run(value+"\n", "secret", "set", name); r.code != 0 {
			t.Fatalf("secret set %s: %+v", name, r)
		}
	}
	e.write("steier.js", `const notes = steier.provider("./providers/notes", { url: "`+notes.URL+`", token: steier.secret("notes_token") })
notes.note.Note("welcome", { title: "Welcome", body: "hello" })
`)
	e.want(0, []string{"apply", "--yes"}, "converged")
	doc, ok := store.Doc("/shared/dev")
	if !ok || !strings.Contains(doc, `"notes.note.Note:welcome"`) {
		t.Fatalf("the state server holds %q", doc)
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".steier", "stages", "dev", "state.json")); !os.IsNotExist(err) {
		t.Errorf("state.json was written: %v", err)
	}
	e.want(0, []string{"apply"}, "converged in 1 round(s)")
	if again, _ := store.Doc("/shared/dev"); again != doc {
		t.Errorf("a second apply changed the state:\n%s\nthen\n%s", doc, again)
	}
	e.want(0, []string{"status"}, "1 resource(s)", "notes.note.Note:welcome")

	// A run in another checkout holds the stage's lease.
	ctx := context.Background()
	ws, err := state.Open(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	ws.LoadStore = jsdriver.LoadStore
	dev, _ := ws.Stage("dev")
	held, err := dev.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := dev.Lock(ctx, held)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	h, _ := dev.Holder(ctx)
	e.want(1, []string{"apply", "--yes"}, "stage dev is in use by "+h.String(), "whose lease runs until")
	e.want(0, []string{"status"}, "locked by "+h.String(), "lease until", "a run holds the stage lock")
	e.want(0, []string{"abort"}, "asked the run on stage dev to stop")
	lock.Check(ctx)
	if !lock.AbortRequested() {
		t.Error("abort did not reach the lease holder")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	e.want(1, []string{"abort"}, "nothing to abort")

	// A run that crashed left its lease to expire. The next apply takes it.
	var d map[string]any
	doc, _ = store.Doc("/shared/dev")
	_ = json.Unmarshal([]byte(doc), &d)
	d["lease"] = state.Lease{Holder: "crashed", PID: 1, Host: "elsewhere", Acquired: time.Now().Add(-time.Hour), Expires: time.Now().Add(-time.Minute)}
	b, _ := json.Marshal(d)
	store.Set("/shared/dev", string(b))
	e.want(0, []string{"status"}, "not locked: the lease of process 1 on elsewhere (run crashed) expired")
	e.want(0, []string{"apply", "--yes"}, "took over the stage lock of process 1 on elsewhere", "converged")
	if d, _ := store.Doc("/shared/dev"); strings.Contains(d, `"lease"`) {
		t.Errorf("apply left its lease: %s", d)
	}

	e.want(0, []string{"destroy", "--yes"}, "destroyed")
	if d, _ := store.Doc("/shared/dev"); len(api.held()) != 0 || strings.Contains(d, "welcome") {
		t.Fatalf("destroy left notes %v and the state %s", api.held(), d)
	}
	if strings.Contains(e.seen.String(), "state-secret") {
		t.Fatal("the state token reached the output")
	}
	if writes, _ := filepath.Glob(filepath.Join(e.journals, "http-write-*.jsonl")); len(writes) == 0 {
		t.Error("no journal of a store write")
	}
	files, _ := filepath.Glob(filepath.Join(e.journals, "*.jsonl"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "state-secret") {
			t.Errorf("%s holds the state token's value", filepath.Base(f))
		}
	}
}

// TestResourceOptions runs protect, retain and renamedFrom through the CLI:
// the plan's new actions, destroy and stage rm refusing a protected VM.
func TestResourceOptions(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "web"), journals: t.TempDir(),
		env: []string{"STEIER_SECRET_SLICER_TOKEN=" + slicerToken}}
	e.want(0, []string{"init"}, "initialized project web")
	copySlicer(t, filepath.Join(e.dir, "providers", "slicer"))
	head := `const slicer = steier.provider("./providers/slicer", { url: "` + fake.Socket + `", token: steier.secret("slicer_token") })
`
	e.write("steier.js", head+`slicer.vm.VM("db", { cpus: 1, ramGb: 1 }, { protect: true })
slicer.vm.VM("cache", { cpus: 1, ramGb: 1 }, { retain: true })
`)
	e.want(0, []string{"apply", "--yes"}, "converged")

	e.want(1, []string{"destroy", "--yes"}, "E_PROTECTED: slicer.vm.VM:db is protected")
	e.want(1, []string{"stage", "rm", "dev"}, "E_PROTECTED: stage dev holds 2 resource(s)")
	e.write("steier.js", head+`slicer.vm.VM("cache", { cpus: 1, ramGb: 1 }, { retain: true })
`)
	e.want(1, []string{"plan"}, "E_PROTECTED: slicer.vm.VM:db is protected, and the program no longer declares it")

	e.write("steier.js", head+`slicer.vm.VM("db", { cpus: 1, ramGb: 1 })
slicer.vm.VM("store", { cpus: 1, ramGb: 1 }, { retain: true, renamedFrom: "slicer.vm.VM:cache" })
`)
	e.want(0, []string{"plan"}, "*   slicer.vm.VM:db", "protect false, retain false", ">   slicer.vm.VM:cache", "moves to slicer.vm.VM:store")
	e.want(0, []string{"apply", "--yes"}, "*   slicer.vm.VM:db  done", ">   slicer.vm.VM:cache  moved to slicer.vm.VM:store")
	e.want(0, []string{"apply", "--yes"}, "converged in 1 round(s)")

	var store struct{ Physical string }
	_ = json.Unmarshal(e.rows()["slicer.vm.VM:store"], &store)
	r := e.want(0, []string{"destroy", "--yes"}, "-   slicer.vm.VM:db  done", "/   slicer.vm.VM:store  forgotten, left live as "+store.Physical, "destroyed")
	if store.Physical == "" || len(e.rows()) != 0 {
		t.Errorf("destroy left rows %v, or the store VM has no physical ID:\n%s", e.rows(), r.stdout)
	}
}

// TestAdopt forgets a retained VM, takes it back by the physical ID the
// plan printed, and applies a saved plan of the adoption.
func TestAdopt(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "web"), journals: t.TempDir(),
		env: []string{"STEIER_SECRET_SLICER_TOKEN=" + slicerToken}}
	e.want(0, []string{"init"}, "initialized project web")
	copySlicer(t, filepath.Join(e.dir, "providers", "slicer"))
	head := `const slicer = steier.provider("./providers/slicer", { url: "` + fake.Socket + `", token: steier.secret("slicer_token") })
`
	e.write("steier.js", head+`slicer.vm.VM("cache", { cpus: 1, ramGb: 1 }, { retain: true })
`)
	e.want(0, []string{"apply", "--yes"}, "converged")
	e.write("steier.js", head)
	e.want(0, []string{"apply", "--yes"}, "/   slicer.vm.VM:cache  forgotten, left live as vm-1")

	e.write("steier.js", head+`const cache = slicer.vm.VM("cache", { cpus: 1, ramGb: 1 }, { adopt: "vm-1" })
export const ip = cache.ip
`)
	planFile := filepath.Join(t.TempDir(), "plan.json")
	e.want(0, []string{"plan", "--out", planFile}, "<   slicer.vm.VM:cache", "takes over vm-1, changing nothing", "uncompared, taken from the program: cpus, ramGb", `"ip":"192.168.137.2"`)
	e.want(0, []string{"apply", "--plan", planFile}, "<   slicer.vm.VM:cache  adopted vm-1", "converged")
	e.want(0, []string{"apply", "--yes"}, "converged in 1 round(s)")
	e.want(0, []string{"refresh", "--check"})
	if len(fake.VMs()) != 1 {
		t.Errorf("VMs = %v, want only vm-1", fake.VMs())
	}

	e.want(0, []string{"schema", "slicer.vm.VM"}, `"writeOnly": true`)
	e.write("steier.js", head+`slicer.vm.File("hosts", { vm: "vm-1", path: "/etc/hosts", content: "" }, { adopt: "vm-1:/etc/hosts" })
`)
	e.want(1, []string{"plan"}, "E_NO_IMPORT", "Only slicer.vm.VM can, by its hostname")
	e.write("steier.js", head+`slicer.vm.VM("cache", { cpus: 1, ramGb: 1 })
`)
	e.want(0, []string{"destroy", "--yes"}, "-   slicer.vm.VM:cache  done")
	if len(fake.VMs()) != 0 {
		t.Errorf("destroy left %v", fake.VMs())
	}
}
