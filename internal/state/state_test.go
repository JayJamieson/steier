// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	if strings.Contains(string(entry), "SPDX") || !strings.Contains(string(entry), `steier.provider("slicer"`) {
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

	prod, _ := w2.Stage("prod")
	s, _ := prod.Load()
	if err := s.Record("a", &Row{Type: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.RemoveStage("prod", false); err == nil {
		t.Error("RemoveStage removed a stage holding resources without --force")
	}
	if n, err := w2.RemoveStage("prod", true); err != nil || n != 1 {
		t.Errorf("RemoveStage(force) = %d, %v", n, err)
	}
	if _, err := os.Stat(prod.StateFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("RemoveStage left the stage's state behind")
	}
}

func TestGenerations(t *testing.T) {
	w := initProject(t)
	st, _ := w.Stage("dev")
	s, _ := st.Load()
	_ = s.Record("vm", &Row{})
	_ = s.Record("file", &Row{Deps: []string{"vm"}})
	_ = s.Record("vm", &Row{})
	if s.Get("vm").Gen != 1 || s.Get("file").DepGens["vm"] != 1 {
		t.Errorf("an update changed the generation: vm %+v file %+v", s.Get("vm"), s.Get("file"))
	}
	_ = s.Drop("vm")
	_ = s.Record("vm", &Row{})
	if s.Get("vm").Gen == s.Get("file").DepGens["vm"] {
		t.Error("a recreated row kept its generation")
	}
	again, _ := st.Load()
	if again.Get("vm").Gen != s.Get("vm").Gen || again.LastGen != 3 {
		t.Errorf("state did not survive a reload: %+v", again)
	}
}

func TestLockAndAbort(t *testing.T) {
	w := initProject(t)
	st, _ := w.Stage("dev")
	if ok, _ := st.RequestAbort(); ok {
		t.Error("RequestAbort reported a run when none holds the lock")
	}
	l, err := st.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Lock(); !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "steier abort") {
		t.Errorf("a second Lock = %v", err)
	}
	if l.AbortRequested() {
		t.Error("abort requested before anyone asked")
	}
	if ok, err := st.RequestAbort(); !ok || err != nil {
		t.Errorf("RequestAbort = %v, %v", ok, err)
	}
	if !l.AbortRequested() {
		t.Error("the holder did not see the abort")
	}
	l.Close()
	l2, err := st.Lock()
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

func TestHelloExampleIsTheInitTemplate(t *testing.T) {
	hello, err := os.ReadFile("../../examples/hello/steier.js")
	if err != nil {
		t.Fatal(err)
	}
	if string(hello) != string(template) {
		t.Error("examples/hello/steier.js and the init template differ; keep them the same")
	}
}
