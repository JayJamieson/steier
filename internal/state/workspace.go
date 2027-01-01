// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
	Name   string   `json:"name"`
	Stages []string `json:"stages"`
}

// Workspace is an opened project directory.
type Workspace struct {
	Dir     string // absolute
	Project Project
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
		return nil, fmt.Errorf("%s is not a steier project (no %s): run steier init", abs, ProjectFile)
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
	return w, nil
}

func (w *Workspace) save() error {
	b, _ := json.MarshalIndent(w.Project, "", "  ")
	return writeFileAtomic(filepath.Join(w.Dir, ProjectFile), append(b, '\n'), 0o644)
}

// Stage opens a stage the project has.
func (w *Workspace) Stage(name string) (*Stage, error) {
	if !slices.Contains(w.Project.Stages, name) {
		return nil, fmt.Errorf("project %s has no stage %s (it has %s). steier stage new %s creates it",
			w.Project.Name, name, strings.Join(w.Project.Stages, ", "), name)
	}
	return &Stage{Name: name, Project: w.Project.Name, dir: filepath.Join(w.Dir, Dir, "stages", name)}, nil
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
// and secrets. It refuses a stage whose state holds resources unless force
// is set, and then forgets them without deleting anything live.
func (w *Workspace) RemoveStage(name string, force bool) (forgotten int, err error) {
	st, err := w.Stage(name)
	if err != nil {
		return 0, err
	}
	lock, err := st.Lock()
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	s, err := st.Load()
	if err != nil {
		return 0, err
	}
	if n := s.Len(); n > 0 && !force {
		return 0, fmt.Errorf("stage %s holds %d resource(s). steier destroy --stage %s deletes them first, or --force forgets them and deletes nothing", name, n, name)
	}
	w.Project.Stages = slices.DeleteFunc(w.Project.Stages, func(s string) bool { return s == name })
	if err := w.save(); err != nil {
		return 0, err
	}
	return s.Len(), os.RemoveAll(st.dir)
}

// Stage is one stage's local files.
type Stage struct {
	Name    string
	Project string
	dir     string
}

// Load reads the stage's state.
func (s *Stage) Load() (*State, error) { return loadState(filepath.Join(s.dir, "state.json")) }

// StateFile is the path of the stage's state file.
func (s *Stage) StateFile() string { return filepath.Join(s.dir, "state.json") }
