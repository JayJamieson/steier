// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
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

// StackOutputs returns the outputs as of the last converged apply, or nil
// when nothing is deployed.
func (s *State) StackOutputs() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Outputs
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
