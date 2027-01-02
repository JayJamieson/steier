// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/JayJamieson/steier/internal/provider"
)

// StackRead is another stack a stage's program reads with steier.outputs,
// and the names of the outputs it uses.
type StackRead struct {
	// Path is the other project's directory as the program wrote it, from
	// this project's directory. "." is this project.
	Path    string   `json:"path"`
	Stage   string   `json:"stage"`
	Project string   `json:"project"`
	Outputs []string `json:"outputs"`
}

// Key names the stack and stage read, as "<path>@<stage>".
func (r StackRead) Key() string { return r.Path + "@" + r.Stage }

// Consumer is a stack that reads this one: its project's name, and the
// outputs it uses. Its key in State.Consumers is ConsumerKey.
type Consumer struct {
	Project string   `json:"project"`
	Outputs []string `json:"outputs"`
}

// ConsumerKey names a consumer in the producer's state: its directory from
// the producer's, and its stage, as "<path>@<stage>".
func ConsumerKey(path, stage string) string { return path + "@" + stage }

// ConsumerNames lists consumers as "<project>@<stage> (<path>)", sorted.
func ConsumerNames(consumers map[string]Consumer) []string {
	var out []string
	for key, c := range consumers {
		path, stage := SplitKey(key)
		out = append(out, fmt.Sprintf("%s@%s (%s)", c.Project, stage, path))
	}
	sort.Strings(out)
	return out
}

// SplitKey splits a stack's key, "<path>@<stage>", into its path and
// stage.
func SplitKey(key string) (path, stage string) {
	i := strings.LastIndex(key, "@")
	if i < 0 {
		return key, ""
	}
	return key[:i], key[i+1:]
}

func sameJSON(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return false
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

// StackOutputs returns the outputs as of the last converged apply, as
// compact JSON, or nil when nothing is deployed.
func (s *State) StackOutputs() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Outputs == nil {
		return nil
	}
	var c bytes.Buffer
	if json.Compact(&c, s.Outputs) != nil {
		return s.Outputs
	}
	return c.Bytes()
}

// StackReads returns a copy of the other stacks this stage may hold a
// consumer record in.
func (s *State) StackReads() []StackRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Reads)
}

// StackConsumers returns a copy of the stacks that read this one.
func (s *State) StackConsumers() map[string]Consumer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.Consumers)
}

// AddReads adds reads to the recorded ones, joining the outputs of a stack
// already there. It saves only when that changes them.
func (s *State) AddReads(ctx context.Context, reads []StackRead) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := mergeReads(s.Reads, reads)
	if slices.EqualFunc(next, s.Reads, sameRead) {
		return nil
	}
	s.Reads = next
	return s.saveLocked(ctx)
}

// SetStack records what a converged apply leaves: the program's outputs
// and the stacks it read. It saves only when that changes them.
func (s *State) SetStack(ctx context.Context, outputs json.RawMessage, reads []StackRead) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	reads = mergeReads(nil, reads)
	if sameJSON(outputs, s.Outputs) && slices.EqualFunc(reads, s.Reads, sameRead) {
		return nil
	}
	s.Outputs, s.Reads = outputs, reads
	return s.saveLocked(ctx)
}

// ClearStack forgets the outputs and reads, as a destroy leaves the stage:
// nothing deployed, and no record in another stack.
func (s *State) ClearStack(ctx context.Context) error {
	return s.SetStack(ctx, nil, nil)
}

func sameRead(a, b StackRead) bool {
	return a.Path == b.Path && a.Stage == b.Stage && a.Project == b.Project && slices.Equal(a.Outputs, b.Outputs)
}

// mergeReads joins reads into have, one entry per stack and stage, sorted
// by key, with sorted outputs. It changes neither.
func mergeReads(have, reads []StackRead) []StackRead {
	by := map[string]StackRead{}
	for _, list := range [][]StackRead{have, reads} {
		for _, r := range list {
			k := r.Key()
			prior, ok := by[k]
			if !ok {
				prior = StackRead{Path: r.Path, Stage: r.Stage, Project: r.Project}
			}
			if r.Project != "" {
				prior.Project = r.Project
			}
			prior.Outputs = joinNames(prior.Outputs, r.Outputs)
			by[k] = prior
		}
	}
	out := make([]StackRead, 0, len(by))
	for _, r := range by {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	if len(out) == 0 {
		return nil
	}
	return out
}

func joinNames(a, b []string) []string {
	out := slices.Concat(a, b)
	sort.Strings(out)
	out = slices.Compact(out)
	if out == nil {
		return []string{}
	}
	return out
}

// ErrNotDeployed reports a stage whose state holds no outputs: never
// applied, or destroyed.
var ErrNotDeployed = errors.New("nothing is deployed in it")

// UpdateConsumers changes the consumers of this stage's state, in one
// compare-and-swap write through its store, with no stage lock: fn changes
// the map it is given and reports whether it did. The write changes
// nothing else in the document, and keeps the fields this steier does not
// know, so the stage's run, and the lease it holds, see only a foreign
// write (merge.go). A write that loses to another is tried again from a
// fresh read. With deployed set, a stage with nothing deployed is
// ErrNotDeployed. Without it, fn runs on whatever the state holds, and a
// stage with no state is left alone.
func (s *Stage) UpdateConsumers(ctx context.Context, deployed bool, fn func(map[string]Consumer) bool) error {
	store, err := s.store()
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	for try := 1; ; try++ {
		st, err := loadState(ctx, store)
		if err != nil {
			return err
		}
		if deployed && st.Outputs == nil {
			return ErrNotDeployed
		}
		if st.last == nil {
			return nil
		}
		if st.Consumers == nil {
			st.Consumers = map[string]Consumer{}
		}
		if !fn(st.Consumers) {
			return nil
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(st.last, &doc); err != nil {
			return fmt.Errorf("reading the state of %s/%s: %w", s.Project, s.Name, err)
		}
		if len(st.Consumers) == 0 {
			delete(doc, "consumers")
		} else {
			doc["consumers"], _ = json.Marshal(st.Consumers)
		}
		b, _ := json.MarshalIndent(doc, "", "  ")
		_, err = store.Write(ctx, b, st.stored)
		if err == nil || !errors.Is(err, ErrConflict) || try == maxWrites {
			if err != nil {
				return fmt.Errorf("recording a consumer in %s/%s: %w", s.Project, s.Name, err)
			}
			return nil
		}
	}
}

// Stacks reads other stacks for one stage of this project: their outputs,
// each through its own project's store, and the reads they recorded.
type Stacks struct {
	ws    *Workspace
	stage string
}

// Stacks returns the reader of other stacks for the stage named.
func (w *Workspace) Stacks(stage string) *Stacks { return &Stacks{ws: w, stage: stage} }

// Label names this stack and stage, as "<project>@<stage>".
func (s *Stacks) Label() string { return s.ws.Project.Name + "@" + s.stage }

// Open opens the stage of the project at path, from this project's
// directory. A path with no project, or a project without that stage, is
// E_STACK_GONE.
func (s *Stacks) Open(path, stage string) (*Stage, error) {
	dir := filepath.Join(s.ws.Dir, filepath.FromSlash(path))
	ws := s.ws
	if dir != s.ws.Dir {
		other, err := Open(dir)
		if err != nil {
			return nil, provider.Errorf("E_STACK_GONE", "%s@%s: %v", path, stage, err)
		}
		other.LoadStore = s.ws.LoadStore
		ws = other
	}
	st, err := ws.Stage(stage)
	if err != nil {
		return nil, provider.Errorf("E_STACK_GONE", "%s@%s: %v", path, stage, err)
	}
	return st, nil
}

// self reports whether dir and stage are this stack.
func (s *Stacks) self(dir, stage string) bool {
	return filepath.Clean(dir) == s.ws.Dir && stage == s.stage
}

// Outputs returns the project's name and the outputs of the stack at path
// as of its last apply. One with nothing deployed is E_STACK_GONE, and one
// whose recorded reads lead back to this stack is E_STACK_CYCLE. What it
// returns has every secret value the other stage can resolve replaced
// with ***, though its state holds only handles.
func (s *Stacks) Outputs(ctx context.Context, path, stage string) (string, json.RawMessage, error) {
	dir := filepath.Join(s.ws.Dir, filepath.FromSlash(path))
	if s.self(dir, stage) {
		return "", nil, provider.Errorf("E_STACK_CYCLE", "%s reads its own outputs. Read another stage, or move what it needs into another stack", s.Label())
	}
	st, err := s.Open(path, stage)
	if err != nil {
		return "", nil, err
	}
	other, err := st.Load(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("%s@%s: %w", path, stage, err)
	}
	out := other.StackOutputs()
	if out == nil {
		return "", nil, provider.Errorf("E_STACK_GONE", "%s@%s: nothing is deployed in stage %s of %s. Apply it first", path, stage, stage, st.Project)
	}
	label := st.Project + "@" + stage
	if chain := s.reaches(ctx, dir, other.StackReads(), map[string]bool{}); chain != nil {
		return "", nil, provider.Errorf("E_STACK_CYCLE", "%s reads %s, which reads %s. Two stacks cannot read each other: move what they share into a third", s.Label(), label, strings.Join(chain, ", which reads "))
	}
	return st.Project, json.RawMessage(st.Secrets().Redact(string(out))), nil
}

// reaches follows the reads recorded by the stack in dir, and those of the
// stacks they name, and returns the chain of stacks that leads back to
// this one, ending with it. A stack it cannot open cannot be part of a
// cycle, and is passed over.
func (s *Stacks) reaches(ctx context.Context, dir string, reads []StackRead, seen map[string]bool) []string {
	for _, r := range reads {
		next := filepath.Join(dir, filepath.FromSlash(r.Path))
		if s.self(next, r.Stage) {
			return []string{s.Label()}
		}
		if seen[next+"@"+r.Stage] {
			continue
		}
		seen[next+"@"+r.Stage] = true
		ws, err := Open(next)
		if err != nil {
			continue
		}
		ws.LoadStore = s.ws.LoadStore
		st, err := ws.Stage(r.Stage)
		if err != nil {
			continue
		}
		state, err := st.Load(ctx)
		if err != nil {
			continue
		}
		if chain := s.reaches(ctx, next, state.StackReads(), seen); chain != nil {
			return append([]string{st.Project + "@" + r.Stage}, chain...)
		}
	}
	return nil
}

// consumerKey is this stage's key among the consumers of st.
func (s *Stacks) consumerKey(st *Stage) string {
	rel, err := filepath.Rel(st.ws.Dir, s.ws.Dir)
	if err != nil {
		rel = s.ws.Dir
	}
	return ConsumerKey(filepath.ToSlash(rel), s.stage)
}

// Claim records in the stack at path that this stage uses the outputs
// named: those alone with exact set, or joined to what the record already
// names. One with nothing deployed is E_STACK_GONE.
func (s *Stacks) Claim(ctx context.Context, path, stage string, names []string, exact bool) error {
	st, err := s.Open(path, stage)
	if err != nil {
		return err
	}
	key := s.consumerKey(st)
	err = st.UpdateConsumers(ctx, true, func(m map[string]Consumer) bool {
		prior, had := m[key]
		next := joinNames(nil, names)
		if !exact {
			next = joinNames(prior.Outputs, names)
		}
		if had && prior.Project == s.ws.Project.Name && slices.Equal(prior.Outputs, next) {
			return false
		}
		m[key] = Consumer{Project: s.ws.Project.Name, Outputs: next}
		return true
	})
	if errors.Is(err, ErrNotDeployed) {
		return provider.Errorf("E_STACK_GONE", "%s@%s: nothing is deployed in stage %s of %s", path, stage, stage, st.Project)
	}
	return err
}

// Release removes this stage's record from the stack at path. A stack
// that is gone holds no record, and is left alone.
func (s *Stacks) Release(ctx context.Context, path, stage string) error {
	st, err := s.Open(path, stage)
	if provider.Code(err) == "E_STACK_GONE" {
		return nil
	}
	if err != nil {
		return err
	}
	key := s.consumerKey(st)
	return st.UpdateConsumers(ctx, false, func(m map[string]Consumer) bool {
		_, had := m[key]
		delete(m, key)
		return had
	})
}
