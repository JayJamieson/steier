// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

func initProject(t *testing.T) *Workspace {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "lab")
	w, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestInitAndStages(t *testing.T) {
	w := initProject(t)
	if w.Project.Name != "lab" || len(w.Project.Stages) != 1 || w.Project.Stages[0] != "dev" {
		t.Errorf("project = %+v", w.Project)
	}
	ignore, _ := os.ReadFile(filepath.Join(w.Dir, ".gitignore"))
	if string(ignore) != ".steier/\nout/\n" {
		t.Errorf(".gitignore = %q", ignore)
	}
	entry, _ := os.ReadFile(filepath.Join(w.Dir, "steier.js"))
	if strings.Contains(string(entry), "SPDX") || !strings.Contains(string(entry), `steier.provider("`) {
		t.Errorf("steier.js = %s", entry)
	}
	if _, err := Init(w.Dir); err == nil {
		t.Error("Init of a project succeeded twice")
	}
	if _, err := w.Stage("prod"); err == nil || !strings.Contains(err.Error(), "steier stage new prod") {
		t.Errorf("Stage(prod) = %v", err)
	}
	if err := w.AddStage("prod"); err != nil {
		t.Fatal(err)
	}
	if err := w.AddStage("Bad Name"); err == nil {
		t.Error("AddStage accepted an invalid name")
	}
	w2, err := Open(w.Dir)
	if err != nil || strings.Join(w2.Project.Stages, ",") != "dev,prod" {
		t.Fatalf("Open = %+v, %v", w2, err)
	}

	ctx := context.Background()
	prod, _ := w2.Stage("prod")
	s, _ := prod.Load(ctx)
	if err := s.Record(ctx, "a", &Row{Type: "t"}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.RemoveStage(ctx, "prod", false); provider.Code(err) != "E_STAGE_NOT_EMPTY" {
		t.Errorf("RemoveStage without --force of a stage holding resources = %v", err)
	}
	if err := s.Put(ctx, "a", &Row{Type: "t", Protect: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.RemoveStage(ctx, "prod", false); provider.Code(err) != "E_PROTECTED" {
		t.Errorf("RemoveStage without --force of a stage holding a protected resource = %v", err)
	}
	if n, err := w2.RemoveStage(ctx, "prod", true); err != nil || n != 1 {
		t.Errorf("RemoveStage(force) = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, ".steier", "stages", "prod")); !errors.Is(err, os.ErrNotExist) {
		t.Error("RemoveStage left the stage's state behind")
	}
}

func TestGenerations(t *testing.T) {
	w := initProject(t)
	ctx := context.Background()
	st, _ := w.Stage("dev")
	s, _ := st.Load(ctx)
	_ = s.Record(ctx, "vm", &Row{}, provider.LocalOrigin("providers/x"))
	_ = s.Record(ctx, "file", &Row{Deps: []string{"vm"}}, provider.LocalOrigin("providers/x"))
	_ = s.Record(ctx, "vm", &Row{}, provider.LocalOrigin("providers/x"))
	if s.Get("vm").Gen != 1 || s.Get("file").DepGens["vm"] != 1 {
		t.Errorf("an update changed the generation: vm %+v file %+v", s.Get("vm"), s.Get("file"))
	}
	_ = s.Drop(ctx, "vm")
	_ = s.Record(ctx, "vm", &Row{}, provider.LocalOrigin("providers/x"))
	if s.Get("vm").Gen == s.Get("file").DepGens["vm"] {
		t.Error("a recreated row kept its generation")
	}
	again, _ := st.Load(ctx)
	if again.Get("vm").Gen != s.Get("vm").Gen || again.LastGen != 3 || again.ProviderOrigins()[""].Dir != "providers/x" {
		t.Errorf("state did not survive a reload: %+v", again)
	}
}

func TestFileStore(t *testing.T) {
	ctx := context.Background()
	f := fileStore{filepath.Join(t.TempDir(), "state.json")}
	if b, v, err := f.Read(ctx); b != nil || v != "" || err != nil {
		t.Fatalf("an empty store read %q, %q, %v", b, v, err)
	}
	if _, err := f.Write(ctx, []byte("a"), "nonsense"); !errors.Is(err, ErrConflict) {
		t.Errorf("a write over nothing with a version = %v", err)
	}
	v1, err := f.Write(ctx, []byte("a"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(ctx, []byte("b"), ""); !errors.Is(err, ErrConflict) || provider.Code(err) != "E_STATE_CONFLICT" {
		t.Errorf("a create over existing state = %v", err)
	}
	v2, err := f.Write(ctx, []byte("b"), v1)
	if err != nil || v2 == v1 {
		t.Fatalf("write = %q, %v", v2, err)
	}
	if b, v, _ := f.Read(ctx); string(b) != "b" || v != v2 {
		t.Errorf("read %q, %q, want b, %q", b, v, v2)
	}
}

func TestConflict(t *testing.T) {
	ctx := context.Background()
	store := fileStore{filepath.Join(t.TempDir(), "state.json")}
	first, err := loadState(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := loadState(ctx, store)
	if err := first.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatal(err)
	}
	err = second.Record(ctx, "b", &Row{}, provider.LocalOrigin("providers/x"))
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "another run wrote this stage's state") {
		t.Fatalf("the second writer = %v", err)
	}
	again, _ := loadState(ctx, store)
	if again.Get("a") == nil || again.Get("b") != nil {
		t.Errorf("the conflicting write reached the store: %v", again.Keys())
	}
	if err := again.Drop(ctx, "a"); err != nil {
		t.Errorf("a State that read the latest version could not write: %v", err)
	}
}

// memStore is a Store in memory, with a counter for a version. Every call
// fails with fail when it is set.
type memStore struct {
	mu      sync.Mutex
	data    []byte
	version string
	fail    error
}

func (m *memStore) Read(context.Context) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data, m.version, m.fail
}

func (m *memStore) Write(_ context.Context, data []byte, ifVersion string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return "", m.fail
	}
	if ifVersion != m.version {
		return "", ErrConflict
	}
	m.data, m.version = data, m.version+"+"
	return m.version, nil
}

// edit changes the stored document as another client would.
func (m *memStore) edit(f func(doc map[string]any)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var doc map[string]any
	_ = json.Unmarshal(m.data, &doc)
	f(doc)
	m.data, _ = json.Marshal(doc)
	m.version += "+"
}

func (m *memStore) setFail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = err
}

func TestConfiguredStore(t *testing.T) {
	w := initProject(t)
	ctx := context.Background()
	w.Project.State = &StateConfig{Store: "./stores/mem", Config: json.RawMessage(`{"bucket":"b"}`)}
	if err := w.save(); err != nil {
		t.Fatal(err)
	}
	compact := func(b []byte) string {
		var out bytes.Buffer
		_ = json.Compact(&out, b)
		return out.String()
	}
	w, err := Open(w.Dir)
	if err != nil || w.Project.State == nil || compact(w.Project.State.Config) != `{"bucket":"b"}` {
		t.Fatalf("Open = %+v, %v", w, err)
	}
	dev, _ := w.Stage("dev")
	if _, err := dev.Load(ctx); err == nil || !strings.Contains(err.Error(), "nothing can load it") {
		t.Errorf("Load with no StoreLoader = %v", err)
	}
	stores := map[string]*memStore{}
	w.LoadStore = func(dir string, config json.RawMessage, env provider.Env) (Store, error) {
		if dir != filepath.Join(w.Dir, "stores", "mem") || compact(config) != `{"bucket":"b"}` || env.Project != "lab" || env.Dir != w.Dir || env.Secrets == nil {
			t.Errorf("LoadStore(%s, %s, %+v)", dir, config, env)
		}
		if stores[env.Stage] == nil {
			stores[env.Stage] = &memStore{}
		}
		return stores[env.Stage], nil
	}
	_ = w.AddStage("prod")
	prod, _ := w.Stage("prod")
	s, err := prod.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stores["prod"].data), `"a"`) {
		t.Errorf("the store holds %s", stores["prod"].data)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, ".steier", "stages", "prod", "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a project with a store wrote state.json")
	}
	if n, err := w.RemoveStage(ctx, "prod", true); err != nil || n != 1 {
		t.Fatalf("RemoveStage(force) = %d, %v", n, err)
	}
	var left State
	if err := json.Unmarshal(stores["prod"].data, &left); err != nil || len(left.Rows) != 0 {
		t.Errorf("RemoveStage left rows in the store: %s", stores["prod"].data)
	}

	_ = os.WriteFile(filepath.Join(w.Dir, ProjectFile), []byte(`{"name":"lab","stages":["dev"],"state":{"store":"stores/mem"}}`), 0o644)
	if _, err := Open(w.Dir); err == nil || !strings.Contains(err.Error(), "must start with ./ or ../") {
		t.Errorf("a store path without ./ = %v", err)
	}
}

func TestLockAndAbort(t *testing.T) {
	w := initProject(t)
	ctx := context.Background()
	st, _ := w.Stage("dev")
	state, _ := st.Load(ctx)
	if ok, _ := st.RequestAbort(ctx); ok {
		t.Error("RequestAbort reported a run when none holds the lock")
	}
	l, err := st.Lock(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Lock(ctx, state); !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "steier abort") {
		t.Errorf("a second Lock = %v", err)
	}
	if l.AbortRequested() {
		t.Error("abort requested before anyone asked")
	}
	if ok, err := st.RequestAbort(ctx); !ok || err != nil {
		t.Errorf("RequestAbort = %v, %v", ok, err)
	}
	if !l.AbortRequested() {
		t.Error("the holder did not see the abort")
	}
	l.Close()
	l2, err := st.Lock(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if l2.AbortRequested() {
		t.Error("an abort aimed at an earlier run reached the next one")
	}
}

func TestSecrets(t *testing.T) {
	w := initProject(t)
	st, _ := w.Stage("dev")
	r := st.Secrets()
	if _, err := r.Resolve("api_token"); provider.Code(err) != "E_SECRET_MISSING" || !strings.Contains(err.Error(), "STEIER_SECRET_API_TOKEN") {
		t.Errorf("missing secret = %v", err)
	}
	if err := st.SetSecret("api_token", "from-store"); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Join(w.Dir, ".steier", "stages", "dev", "secrets.json"))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("secrets.json mode = %v", fi.Mode().Perm())
	}
	r = st.Secrets()
	if v, _ := r.Resolve("api_token"); v != "from-store" {
		t.Errorf("Resolve = %q", v)
	}
	t.Setenv("STEIER_SECRET_API_TOKEN", "from-env")
	if v, _ := st.Secrets().Resolve("api_token"); v != "from-env" {
		t.Errorf("the environment should win over the store, got %q", v)
	}
	if got := r.Redact("a from-store b from-env c"); got != "a *** b *** c" {
		t.Errorf("Redact = %q", got)
	}
}

func TestMoveKeepsGenerationsAndDependents(t *testing.T) {
	w := initProject(t)
	ctx := context.Background()
	st, _ := w.Stage("dev")
	s, _ := st.Load(ctx)
	_ = s.Record(ctx, "old", &Row{}, provider.LocalOrigin("providers/x"))
	_ = s.Record(ctx, "file", &Row{Deps: []string{"old"}}, provider.LocalOrigin("providers/x"))
	before := s.Get("file")
	if err := s.Move(ctx, "old", "new"); err != nil {
		t.Fatal(err)
	}
	file := s.Get("file")
	if s.Get("old") != nil || s.Get("new").Gen != 1 {
		t.Errorf("after the move: old %+v, new %+v", s.Get("old"), s.Get("new"))
	}
	if strings.Join(file.Deps, ",") != "new" || file.DepGens["new"] != 1 || len(file.DepGens) != 1 {
		t.Errorf("the dependent is %+v", file)
	}
	if strings.Join(before.Deps, ",") != "old" {
		t.Error("the move changed a stored row in place")
	}
	if err := s.Move(ctx, "old", "new"); err == nil {
		t.Error("a second move of a row that is gone succeeded")
	}
	again, _ := st.Load(ctx)
	if again.Get("new") == nil || again.Get("old") != nil {
		t.Error("the move was not saved")
	}
}

func TestProvidersRecordedAsFoldersStillLoad(t *testing.T) {
	ctx := context.Background()
	store := fileStore{filepath.Join(t.TempDir(), "state.json")}
	old := `{"version":1,"lastGen":1,"rows":{"a":{"type":"x.t.T","provider":"x","gen":1}},"providers":{"x":"providers/x"}}`
	if _, err := store.Write(ctx, []byte(old), ""); err != nil {
		t.Fatal(err)
	}
	s, err := loadState(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ProviderOrigins()["x"]; got != provider.LocalOrigin("providers/x") {
		t.Fatalf("origin = %+v", got)
	}
	remote := provider.Origin{Source: "github.com/acme/infra/y@v1", Commit: "c0ffee", SHA256: "5eed"}
	if err := s.Record(ctx, "b", &Row{Type: "y.t.T", Provider: "y"}, remote); err != nil {
		t.Fatal(err)
	}
	again, err := loadState(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if o := again.ProviderOrigins(); o["x"].Dir != "providers/x" || o["y"] != remote {
		t.Errorf("origins after a save = %+v", o)
	}
}
