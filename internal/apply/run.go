// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JayJamieson/steier/internal/engine"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// MaxRounds bounds the apply loop. A program that needs more rounds than
// this has a chain of dependencies longer than any real project.
const MaxRounds = 50

// Runner applies, destroys and refreshes one stage.
type Runner struct {
	Engine *engine.Engine
	State  *state.State
	// Providers resolves each row's provider by name: the program's, and
	// those the state recorded for rows the program no longer declares.
	Providers *provider.Registry
	// Lock, when set, is the stage lock the run holds. The runner stops
	// dispatching once steier abort asks it to.
	Lock *state.Lock
	// Progress, when set, hears about each step as it happens.
	Progress func(Event)
}

// EventKind names a step of a run.
type EventKind string

const (
	EventRound  EventKind = "round"  // a round starts: Ready changes run, Waiting wait
	EventDone   EventKind = "done"   // a change finished
	EventFailed EventKind = "failed" // a change failed, with Err
)

// Event is one step of a run.
type Event struct {
	Kind    EventKind     `json:"kind"`
	Round   int           `json:"round,omitempty"`
	Ready   int           `json:"ready,omitempty"`
	Waiting int           `json:"waiting,omitempty"`
	Key     string        `json:"key,omitempty"`
	Action  engine.Action `json:"action,omitempty"`
	Err     string        `json:"error,omitempty"`
}

func (r *Runner) emit(e Event) {
	if r.Progress != nil {
		r.Progress(e)
	}
}

// Status is how a run ended.
type Status string

const (
	Converged  Status = "converged"  // everything declared exists as declared
	Incomplete Status = "incomplete" // the next step went past the approved plan
	Aborted    Status = "aborted"    // steier abort stopped the run
	Failed     Status = "failed"     // a change failed, or the program could not be applied
)

// Result is how a run ended. Code is set for failures with a stable code,
// such as E_PLAN_STALE. Next is the plan from where an incomplete run
// stopped.
type Result struct {
	Status  Status          `json:"status"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Rounds  int             `json:"rounds,omitempty"`
	Elapsed time.Duration   `json:"elapsedNs"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
	Events  []Event         `json:"events"`
	Next    *View           `json:"next,omitempty"`
}

func (r *Runner) aborted() bool { return r.Lock != nil && r.Lock.AbortRequested() }

// Plan plans proj against the runner's state.
func (r *Runner) Plan(ctx context.Context, proj *engine.Project) *View {
	return NewView(r.Engine.Plan(ctx, proj, r.State.JSON(), engine.NewLookups(), nil), r.State)
}

// Apply runs the program in rounds, applying each round's ready changes in
// parallel, until a pass finds nothing left to change. Then it deletes rows
// the program no longer declares. With approved set, it stops before any
// change that no branch of the saved plan allows.
func (r *Runner) Apply(ctx context.Context, proj *engine.Project, approved *Saved) Result {
	start := time.Now()
	var res Result
	progress := r.Progress
	r.Progress = func(e Event) {
		res.Events = append(res.Events, e)
		if progress != nil {
			progress(e)
		}
	}
	defer func() { r.Progress = progress }()
	end := func(s Status, code, format string, args ...any) Result {
		res.Status, res.Code, res.Message = s, code, fmt.Sprintf(format, args...)
		res.Elapsed = time.Since(start)
		return res
	}
	if approved != nil {
		if approved.Stage != proj.Stage {
			return end(Failed, "E_PLAN_STALE", "the plan is for stage %s, not %s", approved.Stage, proj.Stage)
		}
		if approved.Fingerprint != Fingerprint(proj, r.State) {
			return end(Failed, "E_PLAN_STALE", "the program, a provider or the state changed since the plan. Plan again")
		}
	}
	applied := map[string]engine.Action{}
	incomplete := func(miss string) Result {
		res.Next = r.Plan(ctx, proj)
		return end(Incomplete, "", "%s was not in the approved plan", miss)
	}
	lk := engine.NewLookups()
	for round := 1; round <= MaxRounds; round++ {
		res.Rounds = round
		if r.aborted() {
			return end(Aborted, "", "stopped by steier abort before round %d", round)
		}
		p := r.Engine.Pass(ctx, proj, nil, r.State.JSON(), lk)
		if p.Err != nil {
			msg, _, _ := strings.Cut(p.Err.Error(), "\n")
			return end(Failed, "", "%s", msg)
		}
		if p.Stop != nil && p.Stop.Kind == engine.StopError {
			return end(Failed, p.Stop.Code, "%s at %s: %s", p.Stop.Code, p.Stop.At, p.Stop.Message)
		}
		rows := r.State.Snapshot()
		markStale(p.Decls, rows)
		byKey := map[string]engine.Decl{}
		for _, d := range p.Decls {
			byKey[d.Key] = d
		}
		var ready, waiting []engine.Decl
		for _, d := range p.Decls {
			if d.Action == engine.Same {
				continue
			}
			settled := d.Resolved()
			for _, dep := range d.Deps {
				if dd, ok := byKey[dep]; ok && dd.Action != engine.Same {
					settled = false
				}
			}
			if settled {
				ready = append(ready, d)
			} else {
				waiting = append(waiting, d)
			}
		}
		if len(ready) == 0 {
			if len(waiting) > 0 {
				return end(Failed, "", "stuck: %d change(s) wait on values nothing will produce", len(waiting))
			}
			if p.Stop != nil {
				return end(Failed, "", "stuck at %s: %s %s", p.Stop.At, p.Stop.Why, p.Stop.Key)
			}
			declared := map[string]bool{}
			for k := range byKey {
				declared[k] = true
			}
			dels := orphans(rows, declared)
			if approved != nil {
				next := map[string]engine.Action{}
				for _, k := range dels {
					next[k] = engine.Delete
				}
				if ok, miss := approved.allows(applied, next); !ok {
					return incomplete(miss)
				}
			}
			for _, k := range dels {
				if r.aborted() {
					return end(Aborted, "", "stopped by steier abort before deleting %s", k)
				}
				if err := r.delete(ctx, k, rows[k]); err != nil {
					r.emit(Event{Kind: EventFailed, Key: k, Action: engine.Delete, Err: firstLine(err)})
					return end(Failed, provider.Code(err), "delete %s: %s", k, firstLine(err))
				}
				r.emit(Event{Kind: EventDone, Key: k, Action: engine.Delete})
			}
			var out struct {
				Outputs json.RawMessage `json:"outputs"`
			}
			_ = json.Unmarshal(p.Outputs, &out)
			res.Outputs = out.Outputs
			return end(Converged, "", "")
		}
		if approved != nil {
			next := map[string]engine.Action{}
			for _, d := range ready {
				next[d.Key] = d.Action
			}
			if ok, miss := approved.allows(applied, next); !ok {
				return incomplete(miss)
			}
			for k, a := range next {
				applied[k] = a
			}
		}
		r.emit(Event{Kind: EventRound, Round: round, Ready: len(ready), Waiting: len(waiting)})
		type outcome struct {
			d   engine.Decl
			err error
		}
		results := make(chan outcome, len(ready))
		var wg sync.WaitGroup
		for _, d := range ready {
			wg.Go(func() { results <- outcome{d, r.applyOne(ctx, d)} })
		}
		wg.Wait()
		close(results)
		var firstErr error
		for o := range results {
			if o.err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s %s: %s", o.d.Action, o.d.Key, firstLine(o.err))
				}
				r.emit(Event{Kind: EventFailed, Round: round, Key: o.d.Key, Action: o.d.Action, Err: firstLine(o.err)})
			} else {
				r.emit(Event{Kind: EventDone, Round: round, Key: o.d.Key, Action: o.d.Action})
			}
		}
		if firstErr != nil {
			return end(Failed, provider.Code(firstErr), "%s", firstErr.Error())
		}
	}
	return end(Failed, "", "gave up after %d rounds", MaxRounds)
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return s
}

func (r *Runner) providerFor(name string) (provider.Provider, error) {
	p, ok := r.Providers.Lookup(name)
	if !ok {
		return nil, provider.Errorf("E_UNKNOWN_PROVIDER", "no provider %s is loaded: the program does not name it and the state records no folder for it", name)
	}
	return p, nil
}

func priorOf(row *state.Row) provider.Prior {
	return provider.Prior{Physical: row.Physical, Config: row.Config, Props: row.Props, Outputs: row.Outputs}
}

func (r *Runner) delete(ctx context.Context, key string, row *state.Row) error {
	p, err := r.providerFor(row.Provider)
	if err != nil {
		return err
	}
	if err := p.Delete(ctx, provider.DeleteRequest{Env: r.Engine.Env, Type: row.Type, Key: key, Prior: priorOf(row)}); err != nil {
		return err
	}
	return r.State.Drop(ctx, key)
}

func (r *Runner) applyOne(ctx context.Context, d engine.Decl) error {
	p, err := r.providerFor(d.Provider)
	if err != nil {
		return err
	}
	prior := r.State.Get(d.Key)
	if d.Action == engine.Replace && prior != nil {
		if err := r.delete(ctx, d.Key, prior); err != nil {
			return fmt.Errorf("delete before replace: %w", err)
		}
		prior = nil
	}
	req := provider.ApplyRequest{Env: r.Engine.Env, Op: provider.Create, Type: d.Type, Key: d.Key, Config: d.Config, Props: d.Props}
	if prior != nil {
		pr := priorOf(prior)
		req.Op, req.Prior = provider.Update, &pr
	}
	out, err := p.Apply(ctx, req)
	if err != nil {
		return err
	}
	dir := r.Providers.Dir(d.Provider)
	if rel, err := filepath.Rel(r.Engine.Env.Dir, dir); err == nil {
		dir = filepath.ToSlash(rel)
	}
	return r.State.Record(ctx, d.Key, &state.Row{Type: d.Type, Provider: d.Provider, Config: d.Config, Props: d.Props, Outputs: out.Outputs, Deps: d.Deps, Physical: out.Physical}, dir)
}

// Destroy deletes every row, dependents first.
func (r *Runner) Destroy(ctx context.Context) Result {
	start := time.Now()
	var res Result
	for _, k := range orphans(r.State.Snapshot(), nil) {
		if r.aborted() {
			res.Status, res.Message = Aborted, "stopped by steier abort before deleting "+k
			break
		}
		if err := r.delete(ctx, k, r.State.Get(k)); err != nil {
			e := Event{Kind: EventFailed, Key: k, Action: engine.Delete, Err: firstLine(err)}
			res.Events = append(res.Events, e)
			r.emit(e)
			res.Status, res.Code, res.Message = Failed, provider.Code(err), fmt.Sprintf("delete %s: %s", k, firstLine(err))
			break
		}
		e := Event{Kind: EventDone, Key: k, Action: engine.Delete}
		res.Events = append(res.Events, e)
		r.emit(e)
	}
	if res.Status == "" {
		res.Status = Converged
	}
	res.Elapsed = time.Since(start)
	return res
}

// Health is what refresh found for one row.
type Health string

const (
	Clean      Health = "clean"
	Drifted    Health = "drifted"
	Gone       Health = "gone"
	ReadFailed Health = "failed"
)

// RowHealth is refresh's finding for one row.
type RowHealth struct {
	Key    string   `json:"key"`
	Health Health   `json:"health"`
	Drift  []string `json:"drift,omitempty"`
	Err    string   `json:"error,omitempty"`
}

// Refresh asks each row's provider how it compares with what is live. With
// write set, it drops rows that are gone and marks drifted rows so the next
// apply repairs them.
func (r *Runner) Refresh(ctx context.Context, write bool) ([]RowHealth, error) {
	var out []RowHealth
	for _, k := range r.State.Keys() {
		row := r.State.Get(k)
		h := RowHealth{Key: k}
		p, err := r.providerFor(row.Provider)
		var rr provider.RefreshResult
		if err == nil {
			rr, err = p.Refresh(ctx, provider.RefreshRequest{Env: r.Engine.Env, Type: row.Type, Key: k, Prior: priorOf(row)})
		}
		switch {
		case err != nil:
			h.Health, h.Err = ReadFailed, firstLine(err)
		case !rr.Exists:
			h.Health = Gone
			if write {
				if err := r.State.Drop(ctx, k); err != nil {
					return out, err
				}
			}
		case len(rr.Drift) > 0:
			h.Health, h.Drift = Drifted, rr.Drift
			if write {
				next := *row
				next.Drifted = true
				if len(rr.Outputs) > 0 && string(rr.Outputs) != "null" {
					next.Outputs = rr.Outputs
				}
				if err := r.State.Put(ctx, k, &next); err != nil {
					return out, err
				}
			}
		default:
			h.Health = Clean
		}
		out = append(out, h)
	}
	return out, nil
}
