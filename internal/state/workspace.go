// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/JayJamieson/steier/internal/provider"
)

// ProjectFile is the name of the committed project file.
const ProjectFile = "steier.json"

// Dir is the git-ignored directory under the project that holds local state.
const Dir = ".steier"

// DefaultStage is the stage init creates and commands use by default.
const DefaultStage = "dev"

//go:embed template/steier.js
var template []byte

// Project is what steier.json holds.
type Project struct {
	Name   string       `json:"name"`
	Stages []string     `json:"stages"`
	State  *StateConfig `json:"state,omitempty"`
}

// StateConfig names the store that keeps every stage's state. Without one,
// each stage keeps it in .steier/stages/<stage>/state.json.
type StateConfig struct {
	// Store is the store folder's path relative to the project, starting
	// with ./ or ../.
	Store string `json:"store"`
	// Config reaches the store with secret handles in place.
	Config json.RawMessage `json:"config,omitempty"`
}

// StoreLoader opens the store folder dir for one stage. env names the
// project, stage and directory, and resolves the secret handles in config.
type StoreLoader func(dir string, config json.RawMessage, env provider.Env) (Store, error)

// Workspace is an opened project directory.
type Workspace struct {
	Dir     string // absolute
	Project Project
	// LoadStore opens the store steier.json names. A project that names
	// one cannot load a stage's state without it.
	LoadStore StoreLoader
	// LeaseTimes is how a run keeps the stage lock of a state store. Tests
	// shorten it.
	LeaseTimes LeaseTimes
}

var validStage = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Init makes dir a project: a steier.js that plans as it is, steier.json
// with the directory's name and the stage dev, and a .gitignore. It refuses
// a directory that already has steier.json, and leaves an existing
// steier.js alone.
func Init(dir string) (*Workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(abs, ProjectFile)); err == nil {
		return nil, fmt.Errorf("%s is already a steier project", abs)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	entry := filepath.Join(abs, "steier.js")
	if _, err := os.Stat(entry); errors.Is(err, os.ErrNotExist) {
		// The SPDX header licenses steier's copy of the template, not the
		// user's program.
		body := bytes.TrimPrefix(template, []byte("// SPDX-License-Identifier: MIT\n\n"))
		if err := os.WriteFile(entry, body, 0o644); err != nil {
			return nil, err
		}
	}
	if err := ensureIgnored(filepath.Join(abs, ".gitignore"), Dir+"/", "out/"); err != nil {
		return nil, err
	}
	w := &Workspace{Dir: abs, Project: Project{Name: filepath.Base(abs), Stages: []string{DefaultStage}}}
	return w, w.save()
}

func ensureIgnored(path string, lines ...string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := strings.Split(string(b), "\n")
	out := string(b)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	for _, l := range lines {
		if !slices.Contains(have, l) {
			out += l + "\n"
		}
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

// Open reads the project in dir.
func Open(dir string) (*Workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(abs, ProjectFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, provider.Errorf("E_NO_PROJECT", "%s is not a steier project (no %s): run steier init", abs, ProjectFile)
	}
	if err != nil {
		return nil, err
	}
	w := &Workspace{Dir: abs}
	if err := json.Unmarshal(b, &w.Project); err != nil {
		return nil, fmt.Errorf("%s: %w", ProjectFile, err)
	}
	if w.Project.Name == "" {
		return nil, fmt.Errorf("%s has no name", ProjectFile)
	}
	if c := w.Project.State; c != nil && !strings.HasPrefix(c.Store, "./") && !strings.HasPrefix(c.Store, "../") {
		return nil, fmt.Errorf("%s: the state store path %q must start with ./ or ../", ProjectFile, c.Store)
	}
	return w, nil
}

func (w *Workspace) save() error {
	b, _ := json.MarshalIndent(w.Project, "", "  ")
	return writeFileAtomic(filepath.Join(w.Dir, ProjectFile), append(b, '\n'), 0o644)
}

// Stage opens a stage the project has.
func (w *Workspace) Stage(name string) (*Stage, error) {
	if !slices.Contains(w.Project.Stages, name) {
		return nil, provider.Errorf("E_STAGE_UNKNOWN", "project %s has no stage %s (it has %s). steier stage new %s creates it",
			w.Project.Name, name, strings.Join(w.Project.Stages, ", "), name)
	}
	return &Stage{Name: name, Project: w.Project.Name, ws: w, dir: filepath.Join(w.Dir, Dir, "stages", name)}, nil
}

// AddStage adds a stage to steier.json.
func (w *Workspace) AddStage(name string) error {
	if !validStage.MatchString(name) {
		return fmt.Errorf("stage name %q must be lowercase letters, digits and dashes", name)
	}
	if slices.Contains(w.Project.Stages, name) {
		return fmt.Errorf("stage %s already exists", name)
	}
	w.Project.Stages = append(w.Project.Stages, name)
	return w.save()
}

// RemoveStage removes a stage from steier.json and deletes its local state
// and secrets. It refuses a stage whose state holds resources, or that
// another stack reads, unless force is set, and then forgets them without
// deleting anything live, emptying the state in its store. Either way, the
// stacks the stage reads forget it.
func (w *Workspace) RemoveStage(ctx context.Context, name string, force bool) (forgotten int, err error) {
	st, err := w.Stage(name)
	if err != nil {
		return 0, err
	}
	s, err := st.Load(ctx)
	if err != nil {
		return 0, err
	}
	lock, err := st.Lock(ctx, s)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	if c := s.StackConsumers(); len(c) > 0 && !force {
		return 0, provider.Errorf("E_HAS_CONSUMERS", "%s read stage %s. Destroy them, or change them to stop reading it, first, or --force removes it anyway", strings.Join(ConsumerNames(c), ", "), name)
	}
	if n := s.Len(); n > 0 && !force {
		var protected []string
		for _, k := range s.Keys() {
			if s.Get(k).Protect {
				protected = append(protected, k)
			}
		}
		if len(protected) > 0 {
			return 0, provider.Errorf("E_PROTECTED", "stage %s holds %d resource(s), and %s is protected, so steier destroy refuses it. --force forgets them all and deletes nothing", name, n, strings.Join(protected, ", "))
		}
		return 0, provider.Errorf("E_STAGE_NOT_EMPTY", "stage %s holds %d resource(s). steier destroy --stage %s deletes them first, or --force forgets them and deletes nothing", name, n, name)
	}
	for _, r := range s.StackReads() {
		if err := w.Stacks(name).Release(ctx, r.Path, r.Stage); err != nil {
			return 0, fmt.Errorf("removing stage %s from the consumers of %s: %w", name, r.Key(), err)
		}
	}
	n := s.Len()
	if n > 0 || s.StackOutputs() != nil {
		// A store outside .steier outlives the directory removed below, and
		// a stage added again by the same name would find the rows.
		if err := s.clear(ctx); err != nil {
			return 0, err
		}
	}
	w.Project.Stages = slices.DeleteFunc(w.Project.Stages, func(s string) bool { return s == name })
	if err := w.save(); err != nil {
		return 0, err
	}
	return n, os.RemoveAll(st.dir)
}

// Stage is one stage: its state, through the project's store, and its
// local files.
type Stage struct {
	Name    string
	Project string
	ws      *Workspace
	dir     string
}

// Load reads the stage's state from the project's store.
func (s *Stage) Load(ctx context.Context) (*State, error) {
	store, err := s.store()
	if err != nil {
		return nil, err
	}
	return loadState(ctx, store)
}

func (s *Stage) store() (Store, error) {
	c := s.ws.Project.State
	if c == nil {
		return fileStore{filepath.Join(s.dir, "state.json")}, nil
	}
	if s.ws.LoadStore == nil {
		return nil, fmt.Errorf("%s names the state store %s, and nothing can load it here", ProjectFile, c.Store)
	}
	env := provider.Env{Project: s.Project, Stage: s.Name, Dir: s.ws.Dir, Secrets: s.Secrets()}
	store, err := s.ws.LoadStore(filepath.Join(s.ws.Dir, filepath.FromSlash(c.Store)), c.Config, env)
	if err != nil {
		return nil, fmt.Errorf("the state store %s in %s: %w", c.Store, ProjectFile, err)
	}
	return store, nil
}
