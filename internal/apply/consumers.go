// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/JayJamieson/steier/internal/engine"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// Consumers records this stage in the stacks it reads, so that each knows
// which of its outputs another stack uses.
type Consumers interface {
	// Claim records that this stage uses the outputs named of the stack
	// at path: those alone with exact set, or joined to what it recorded.
	Claim(ctx context.Context, path, stage string, names []string, exact bool) error
	// Release removes this stage's record from the stack at path.
	Release(ctx context.Context, path, stage string) error
}

// readsOf groups uses by stack, keeping the names the stack has.
func readsOf(uses []engine.Use, lk *engine.Lookups) []state.StackRead {
	by := map[string]*state.StackRead{}
	var keys []string
	for _, u := range uses {
		res := lk.Stacks[u.Stack]
		if res.Error != nil || outputDigest(res.Outputs, u.Output) == "absent" {
			continue
		}
		r := by[u.Stack]
		if r == nil {
			path, stage := state.SplitKey(u.Stack)
			r = &state.StackRead{Path: path, Stage: stage, Project: res.Project, Outputs: []string{}}
			by[u.Stack] = r
			keys = append(keys, u.Stack)
		}
		r.Outputs = append(r.Outputs, u.Output)
	}
	sort.Strings(keys)
	out := make([]state.StackRead, 0, len(keys))
	for _, k := range keys {
		r := by[k]
		sort.Strings(r.Outputs)
		r.Outputs = slices.Compact(r.Outputs)
		out = append(out, *r)
	}
	return out
}

func sameRead(a, b state.StackRead) bool {
	return a.Key() == b.Key() && slices.Equal(a.Outputs, b.Outputs)
}

// claim records this stage in each stack reads names, first in its own
// state, so a run that stops after the claim still knows to release it.
func (r *Runner) claim(ctx context.Context, reads []state.StackRead) error {
	if r.Stacks == nil || len(reads) == 0 {
		return nil
	}
	if err := r.State.AddReads(ctx, reads); err != nil {
		return err
	}
	for _, rd := range reads {
		if err := r.Stacks.Claim(ctx, rd.Path, rd.Stage, rd.Outputs, false); err != nil {
			return provider.WithCode(provider.Code(err), fmt.Errorf("recording this stage as a consumer of %s: %w", rd.Key(), err))
		}
	}
	return nil
}

// settle records what a converged apply leaves: each stack the program
// read names exactly what it uses, the stacks it no longer reads forget
// it, and the state holds the outputs and the reads.
func (r *Runner) settle(ctx context.Context, outputs json.RawMessage, reads []state.StackRead) error {
	if r.Stacks != nil {
		if err := r.State.AddReads(ctx, reads); err != nil {
			return err
		}
		reading := map[string]bool{}
		for _, rd := range reads {
			reading[rd.Key()] = true
			if err := r.Stacks.Claim(ctx, rd.Path, rd.Stage, rd.Outputs, true); err != nil {
				return provider.WithCode(provider.Code(err), fmt.Errorf("recording this stage as a consumer of %s: %w", rd.Key(), err))
			}
		}
		for _, rd := range r.State.StackReads() {
			if reading[rd.Key()] {
				continue
			}
			if err := r.Stacks.Release(ctx, rd.Path, rd.Stage); err != nil {
				return fmt.Errorf("removing this stage from the consumers of %s: %w", rd.Key(), err)
			}
		}
	}
	return r.State.SetStack(ctx, outputs, reads)
}

// releaseAll removes this stage from every stack it read, then forgets
// the outputs and reads, as a destroy leaves it.
func (r *Runner) releaseAll(ctx context.Context) error {
	if r.Stacks != nil {
		for _, rd := range r.State.StackReads() {
			if err := r.Stacks.Release(ctx, rd.Path, rd.Stage); err != nil {
				return fmt.Errorf("removing this stage from the consumers of %s: %w", rd.Key(), err)
			}
		}
	}
	return r.State.ClearStack(ctx)
}

// dropsUsed fails with E_HAS_CONSUMERS when the outputs a complete pass
// leaves lack one that another stack uses.
func dropsUsed(consumers map[string]state.Consumer, pass json.RawMessage) error {
	var out struct {
		Outputs map[string]json.RawMessage `json:"outputs"`
	}
	_ = json.Unmarshal(pass, &out)
	var lines []string
	for key, c := range consumers {
		var gone []string
		for _, name := range c.Outputs {
			if _, ok := out.Outputs[name]; !ok {
				gone = append(gone, name)
			}
		}
		if len(gone) > 0 {
			path, stage := state.SplitKey(key)
			lines = append(lines, fmt.Sprintf("%s@%s (%s) uses %s", c.Project, stage, path, strings.Join(gone, ", ")))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	sort.Strings(lines)
	return provider.Errorf("E_HAS_CONSUMERS", "the program no longer exports an output another stack reads: %s. Change that stack to stop reading it and apply it first", strings.Join(lines, "; "))
}

// destroyBlocked fails with E_HAS_CONSUMERS while another stack reads this
// one.
func destroyBlocked(consumers map[string]state.Consumer) error {
	if len(consumers) == 0 {
		return nil
	}
	return provider.Errorf("E_HAS_CONSUMERS", "%s read this stack's outputs. Destroy them, or change them to stop reading it, first", strings.Join(state.ConsumerNames(consumers), ", "))
}
