// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JayJamieson/steier/internal/diag"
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
	// Stacks, when set, records this stage in the stacks its program
	// reads. Without it, a run reads other stacks and records nothing.
	Stacks Consumers
	// Lock, when set, is the stage lock the run holds. The runner stops
	// dispatching once steier abort asks it to, or once it loses the lock.
	Lock *state.Lock
	// Progress, when set, hears about each step as it happens.
	Progress func(Event)
	// Sleep, when set, is the wait between the tries of a retry, in place
	// of a timer, so a test need not wait. It returns ctx's error if ctx
	// ends first.
	Sleep func(ctx context.Context, d time.Duration) error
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
	// Physical names what a forget left live, and To where a move took
	// the row.
	Physical string `json:"physical,omitempty"`
	To       string `json:"to,omitempty"`
	Err      string `json:"error,omitempty"`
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
	Status Status `json:"status"`
	Code   string `json:"code,omitempty"`
	// At is where in the program a failure is, and Fix the next step.
	At      string          `json:"at,omitempty"`
	Fix     string          `json:"fix,omitempty"`
	Message string          `json:"message,omitempty"`
	Rounds  int             `json:"rounds,omitempty"`
	Elapsed time.Duration   `json:"elapsedNs"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
	Events  []Event         `json:"events"`
	Next    *View           `json:"next,omitempty"`
	// Diagnostics are the failures of a failed run, each with its fix:
	// one for each change that failed, or the run's own.
	Diagnostics []diag.Diagnostic `json:"diagnostics"`
}

// errAborted is why a run halts when steier abort asks it to.
var errAborted = errors.New("steier abort")

// halted reports why the run must stop dispatching: it lost the stage lock,
// or steier abort asked it to stop. With check set, a lock on a shared
// store first reads the store for either, so a run about to dispatch hears
// them at once rather than at its next renewal.
func (r *Runner) halted(ctx context.Context, check bool) error {
	if r.Lock == nil {
		return nil
	}
	if check {
		r.Lock.Check(ctx)
	}
	if err := r.Lock.Lost(); err != nil {
		return err
	}
	if r.Lock.AbortRequested() {
		return errAborted
	}
	return nil
}

// stop is how a run that halted before the step named before ends.
func stop(why error, before string) (Status, string, string) {
	if why == errAborted {
		return Aborted, "", "stopped by steier abort before " + before
	}
	return Failed, provider.Code(why), fmt.Sprintf("%v. The run stopped before %s", why, before)
}

// Plan plans proj against the runner's state.
func (r *Runner) Plan(ctx context.Context, proj *engine.Project) *View {
	lk := engine.NewLookups()
	pl := r.Engine.Plan(ctx, proj, r.State.JSON(), lk)
	v := NewView(pl, r.State, rotatedRows(r.State.Snapshot(), r.Engine.Env.Secrets))
	v.Pins = pinsOf(pl, lk)
	v.secrets = provider.PinSecrets(r.pinScope(), planSecrets(pl), r.Engine.Env.Secrets, nil)
	fillFixes(v, diag.Context{Stage: proj.Stage})
	return v
}

// pinScope is the project and stage whose secrets this run pins.
func (r *Runner) pinScope() string { return r.Engine.Env.Project + "/" + r.Engine.Env.Stage }

// rotatedSince names a secret of pins whose value no longer matches its
// pin. One r cannot resolve now is left to the call that uses it, which
// fails with E_SECRET_MISSING.
func rotatedSince(pins map[string]string, r provider.SecretResolver) string {
	names := make([]string, 0, len(pins))
	for n := range pins {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if r == nil {
			break
		}
		if v, err := r.Resolve(n); err == nil && !provider.PinMatches(pins[n], v) {
			return n
		}
	}
	return ""
}

// repin reads again each stack approved pins, into lk, and pins the same
// outputs to what they hold now. It names the first pin that moved.
func (r *Runner) repin(ctx context.Context, approved Pins, lk *engine.Lookups) (Pins, string) {
	if len(approved) == 0 {
		return nil, ""
	}
	now := Pins{}
	var moved []string
	for key, names := range approved {
		path, stage := state.SplitKey(key)
		res := r.Engine.ReadStack(ctx, path, stage)
		lk.Stacks[key] = res
		now[key] = map[string]string{}
		for name, pin := range names {
			now[key][name] = outputDigest(res.Outputs, name)
			switch {
			case res.Error != nil:
				moved = append(moved, fmt.Sprintf("%s: %s", key, res.Error.Message))
			case now[key][name] != pin:
				moved = append(moved, fmt.Sprintf("output %s of %s changed since the plan", name, key))
			}
		}
	}
	sort.Strings(moved)
	if len(moved) > 0 {
		return now, moved[0]
	}
	return now, ""
}

// Apply runs the program in rounds, applying each round's ready changes in
// parallel, until a pass finds nothing left to change. Then it deletes rows
// the program no longer declares. With approved set, it stops before any
// change that no branch of the saved plan allows.
func (r *Runner) Apply(ctx context.Context, proj *engine.Project, approved *Saved) Result {
	start := time.Now()
	res := Result{Diagnostics: []diag.Diagnostic{}}
	progress := r.Progress
	r.Progress = func(e Event) {
		res.Events = append(res.Events, e)
		if progress != nil {
			progress(e)
		}
	}
	defer func() { r.Progress = progress }()
	dc := diag.Context{Stage: proj.Stage}
	end := func(s Status, code, format string, args ...any) Result {
		res.Status, res.Code, res.Message = s, code, fmt.Sprintf(format, args...)
		res.Elapsed = time.Since(start)
		if s == Failed && len(res.Diagnostics) == 0 {
			res.Diagnostics = []diag.Diagnostic{diag.New(code, res.At, res.Message, res.Fix, dc)}
		}
		return res
	}
	// endErr fails the run with err, and the fix it carries. A change
	// that failed names its key and what it blocked.
	endErr := func(err error) Result {
		res.Fix = provider.Fix(err)
		out := end(Failed, provider.Code(err), "%s", err.Error())
		if f := (*failure)(nil); errors.As(err, &f) && len(out.Diagnostics) == 1 {
			out.Diagnostics[0].Key, out.Diagnostics[0].Blocked = f.key, f.blocked
		}
		return out
	}
	// endStop fails the run where the program broke a rule.
	endStop := func(st *engine.Stop) Result {
		res.At, res.Fix = st.At, st.Fix
		res.Diagnostics = []diag.Diagnostic{diag.New(st.Code, st.At, st.Message, st.Fix, dc)}
		return end(Failed, st.Code, "%s at %s: %s", st.Code, st.At, st.Message)
	}
	// The run reads other stacks once, and an approved plan's pins are
	// checked against what it reads.
	lk := engine.NewLookups()
	if approved != nil {
		if approved.Stage != proj.Stage {
			return end(Failed, "E_PLAN_STALE", "the plan is for stage %s, not %s", approved.Stage, proj.Stage)
		}
		if name := rotatedSince(approved.Secrets, r.Engine.Env.Secrets); name != "" {
			return end(Failed, "E_SECRET_ROTATED", "secret %s changed since the plan. Plan again, and the plan shows what takes it as an update", name)
		}
		pins, moved := r.repin(ctx, approved.Pins, lk)
		if moved != "" {
			return end(Failed, "E_PLAN_STALE", "%s. Plan again", moved)
		}
		if approved.Fingerprint != Fingerprint(proj, r.State, pins) {
			return end(Failed, "E_PLAN_STALE", "the program, a provider or the state changed since the plan. Plan again")
		}
	}
	applied := map[string]engine.Action{}
	incomplete := func(miss string) Result {
		res.Next = r.Plan(ctx, proj)
		return end(Incomplete, "", "%s was not in the approved plan", miss)
	}
	// used is every output of another stack a pass of this run used, and
	// claimed what the run last recorded from it.
	var used []engine.Use
	var claimed []state.StackRead
	for round := 1; round <= MaxRounds; round++ {
		res.Rounds = round
		if why := r.halted(ctx, true); why != nil {
			status, code, msg := stop(why, fmt.Sprintf("round %d", round))
			return end(status, code, "%s", msg)
		}
		p := r.Engine.Pass(ctx, proj, nil, r.State.JSON(), lk)
		if p.Err != nil {
			msg, _, _ := strings.Cut(p.Err.Error(), "\n")
			return end(Failed, "", "%s", msg)
		}
		if p.Stop != nil && p.Stop.Kind == engine.StopError {
			return endStop(p.Stop)
		}
		used = append(used, p.Uses...)
		rows := r.State.Snapshot()
		markStale(p.Decls, rows, rotatedRows(rows, r.Engine.Env.Secrets))
		byKey := map[string]engine.Decl{}
		declared := map[string]bool{}
		var moves []engine.Decl
		for _, d := range p.Decls {
			byKey[d.Key] = d
			declared[d.Key] = true
			if d.MoveFrom != "" {
				declared[d.MoveFrom] = true
				moves = append(moves, d)
			}
		}
		// What leaves the program is known once a pass is complete. A
		// protected row among it stops the run before anything changes.
		var leave []Change
		if p.Stop == nil {
			var err error
			if leave, err = leaving(rows, declared); err != nil {
				return endErr(err)
			}
			if err := dropsUsed(r.State.StackConsumers(), p.Outputs); err != nil {
				return endErr(err)
			}
			if s := recreated(p.Decls, leave, rows); s != nil {
				return endStop(s)
			}
		}
		// Moves take a round of their own, so the next pass plans each
		// declaration against its row under its new key.
		if len(moves) > 0 {
			if approved != nil {
				next := map[string]engine.Action{}
				for _, d := range moves {
					next[d.MoveFrom] = engine.Move
				}
				if ok, miss := approved.allows(applied, next); !ok {
					return incomplete(miss)
				}
				for k, a := range next {
					applied[k] = a
				}
			}
			r.emit(Event{Kind: EventRound, Round: round, Ready: len(moves)})
			for _, d := range moves {
				if err := r.State.Move(ctx, d.MoveFrom, d.Key); err != nil {
					r.emit(Event{Kind: EventFailed, Round: round, Key: d.MoveFrom, Action: engine.Move, To: d.Key, Err: firstLine(err)})
					return end(Failed, "", "move %s: %s", d.MoveFrom, firstLine(err))
				}
				r.emit(Event{Kind: EventDone, Round: round, Key: d.MoveFrom, Action: engine.Move, To: d.Key})
			}
			continue
		}
		var ready, waiting []engine.Decl
		for _, d := range p.Decls {
			if d.Action == engine.Same && d.Adopt == nil {
				continue
			}
			// What depends on an adoption waits for its row, so it
			// records the adopted row's generation.
			settled := d.Resolved()
			for _, dep := range d.Deps {
				if dd, ok := byKey[dep]; ok && (!quiet(dd.Action) || dd.Adopt != nil) {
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
			if approved != nil {
				next := map[string]engine.Action{}
				for _, c := range leave {
					next[c.Key] = c.Action
				}
				if ok, miss := approved.allows(applied, next); !ok {
					return incomplete(miss)
				}
			}
			if stopped, err := r.leave(ctx, leave, rows); err != nil {
				return endErr(err)
			} else if stopped != "" {
				status, code, msg := stop(r.halted(ctx, false), stopped)
				return end(status, code, "%s", msg)
			}
			var out struct {
				Outputs json.RawMessage `json:"outputs"`
			}
			_ = json.Unmarshal(p.Outputs, &out)
			res.Outputs = out.Outputs
			// Other stacks read the outputs from the state, and each stack
			// this one read records what it uses.
			if err := r.settle(ctx, out.Outputs, readsOf(p.Uses, lk)); err != nil {
				return endErr(err)
			}
			return end(Converged, "", "")
		}
		if approved != nil {
			next := map[string]engine.Action{}
			for _, d := range ready {
				if d.Adopt != nil {
					next[adoptionKey(d.Key, d.Adopt.Physical)] = engine.Adopt
				}
				if d.Action != engine.Same {
					next[d.Key] = d.Action
				}
			}
			if ok, miss := approved.allows(applied, next); !ok {
				return incomplete(miss)
			}
			for k, a := range next {
				applied[k] = a
			}
		}
		// A stack this one reads learns of it before anything it read is
		// applied.
		if reads := readsOf(used, lk); !slices.EqualFunc(reads, claimed, sameRead) {
			if err := r.claim(ctx, reads); err != nil {
				return endErr(err)
			}
			claimed = reads
		}
		r.emit(Event{Kind: EventRound, Round: round, Ready: len(ready), Waiting: len(waiting)})
		type outcome struct {
			d       engine.Decl
			adopted bool
			err     error
		}
		results := make(chan outcome, len(ready))
		var wg sync.WaitGroup
		for _, d := range ready {
			wg.Go(func() {
				adopted, err := r.applyOne(ctx, d)
				results <- outcome{d, adopted, err}
			})
		}
		wg.Wait()
		close(results)
		var firstErr error
		for o := range results {
			switch {
			case o.adopted:
				r.emit(Event{Kind: EventDone, Round: round, Key: o.d.Key, Action: engine.Adopt, Physical: o.d.Adopt.Physical})
			case o.d.Adopt != nil && o.err != nil:
				o.d.Action = engine.Adopt // the adoption itself failed
			}
			if o.err == nil && o.d.Action == engine.Same {
				continue // an adoption with nothing after it
			}
			if o.err != nil {
				if firstErr == nil {
					firstErr = provider.WithFix(provider.WithCode(provider.Code(o.err), fmt.Errorf("%s %s: %s", o.d.Action, o.d.Key, firstLine(o.err))), provider.Fix(o.err))
				}
				d := diag.FromError(o.err, dc)
				d.Key, d.At, d.Message = o.d.Key, o.d.At, fmt.Sprintf("%s %s: %s", o.d.Action, o.d.Key, d.Message)
				d.Blocked = blockedBy(o.d.Key, waiting, func(w engine.Decl) string { return w.Key }, func(w engine.Decl) []string { return w.Deps })
				res.Diagnostics = append(res.Diagnostics, d)
				r.emit(Event{Kind: EventFailed, Round: round, Key: o.d.Key, Action: o.d.Action, Err: firstLine(o.err)})
			} else {
				r.emit(Event{Kind: EventDone, Round: round, Key: o.d.Key, Action: o.d.Action})
			}
		}
		if firstErr != nil {
			return endErr(firstErr)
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

// callOptions are the options that bound one resource's provider calls:
// the declaration's, or the row's for a resource the program dropped.
type callOptions struct {
	timeouts provider.Timeouts
	attempts int
}

func declaredOptions(d engine.Decl) callOptions {
	return callOptions{d.Options.Timeouts, d.Options.Retry.Attempts}
}
func rowOptions(r *state.Row) callOptions { return callOptions{r.Timeouts, r.Attempts} }

// limits bound one provider call: how long each try may take, from the
// resource's timeouts option, else its type's, else the provider's own,
// and how many tries an error the provider declares transient gets.
type limits struct {
	op        string // create, update or delete
	timeout   time.Duration
	written   string // the timeout as the option or schema gave it
	attempts  int
	transient func(code string) bool
}

func limitsFor(p provider.Provider, typ, op string, o callOptions) limits {
	sc := p.Schema()
	l := limits{op: op, written: o.timeouts.For(op), attempts: max(o.attempts, 1),
		transient: func(code string) bool { return sc.IsTransient(typ, code) }}
	if t, ok := sc.TypeOf(typ); ok && l.written == "" {
		l.written = t.Timeouts.For(op)
	}
	if l.written != "" {
		l.timeout, _ = provider.ParseDuration(l.written)
	}
	return l
}

// Backoff between the tries of a retry: it doubles from the first, up to
// the most.
const (
	FirstBackoff = time.Second
	MostBackoff  = 30 * time.Second
)

func backoff(try int) time.Duration {
	if try > 6 {
		return MostBackoff
	}
	return min(FirstBackoff<<(try-1), MostBackoff)
}

// call runs fn within l, trying it again after an error the provider
// declares transient, up to l.attempts tries. It stops trying when ctx
// ends or steier abort asks the run to stop. A provider call is idempotent
// (docs/providers.md), so a try after a failed one is safe. A try that runs
// past its timeout fails the call with E_TIMEOUT, untried again. What it
// started stays where it got to, as after a crash, and the next apply picks
// it up: a create finds its thing by tag.
func (r *Runner) call(ctx context.Context, l limits, fn func(context.Context) error) error {
	for try := 1; ; try++ {
		err := r.try(ctx, l, fn)
		if err == nil || provider.Code(err) == "E_TIMEOUT" || !l.transient(provider.Code(err)) {
			return err
		}
		if try == l.attempts {
			if try == 1 {
				return err
			}
			return fmt.Errorf("%w, after %d tries", err, try)
		}
		stopped := func() error {
			if ctx.Err() != nil {
				return fmt.Errorf("%w, after %d of %d tries: the run was cancelled", err, try, l.attempts)
			}
			switch why := r.halted(ctx, false); {
			case why == errAborted:
				return fmt.Errorf("%w, after %d of %d tries: steier abort stopped the retries", err, try, l.attempts)
			case why != nil:
				return fmt.Errorf("%w, after %d of %d tries: %v", err, try, l.attempts, why)
			}
			return nil
		}
		if s := stopped(); s != nil {
			return s
		}
		_ = r.pause(ctx, backoff(try))
		if s := stopped(); s != nil {
			return s
		}
	}
}

// try runs fn once, within l's timeout.
func (r *Runner) try(ctx context.Context, l limits, fn func(context.Context) error) error {
	cctx, cancel := ctx, context.CancelFunc(func() {})
	if l.timeout > 0 {
		cctx, cancel = context.WithTimeout(ctx, l.timeout)
	}
	err := fn(cctx)
	late := l.timeout > 0 && ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil && late {
		return provider.Errorf("E_TIMEOUT", "the %s ran past its timeout of %s. Apply again to pick up what it started, or raise the timeouts option", l.op, l.written)
	}
	return err
}

// pause waits d between tries, or less when ctx ends or steier abort asks
// the run to stop.
func (r *Runner) pause(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	done := time.NewTimer(d)
	defer done.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done.C:
			return nil
		case <-poll.C:
			if r.halted(ctx, false) != nil {
				return nil
			}
		}
	}
}

// delete deletes the recorded row within the limits o gives it.
func (r *Runner) delete(ctx context.Context, key string, row *state.Row, o callOptions) error {
	p, err := r.providerFor(row.Provider)
	if err != nil {
		return err
	}
	err = r.call(ctx, limitsFor(p, row.Type, "delete", o), func(ctx context.Context) error {
		return p.Delete(ctx, provider.DeleteRequest{Env: r.Engine.Env, Type: row.Type, Key: key, Prior: priorOf(row)})
	})
	if err != nil {
		return err
	}
	return r.State.Drop(ctx, key)
}

// applyOne makes one ready change. An adoption records its row first, and
// adopted reports that it did, whatever the update or replace after it
// did.
func (r *Runner) applyOne(ctx context.Context, d engine.Decl) (adopted bool, err error) {
	prior := r.State.Get(d.Key)
	if d.Action == engine.Mark && prior != nil {
		next := *prior
		next.Protect, next.Retain, next.Timeouts, next.Attempts = d.Options.Protect, d.Options.Retain, d.Options.Timeouts, d.Options.Retry.Attempts
		return false, r.State.Put(ctx, d.Key, &next)
	}
	if a := d.Adopt; a != nil && prior == nil {
		if err := r.record(ctx, d, a.Props, a.Outputs, a.Physical); err != nil {
			return false, err
		}
		if d.Action == engine.Same {
			return true, nil
		}
		adopted, prior = true, r.State.Get(d.Key)
	}
	p, err := r.providerFor(d.Provider)
	if err != nil {
		return adopted, err
	}
	if d.Action == engine.Replace && prior != nil {
		if err := r.delete(ctx, d.Key, prior, declaredOptions(d)); err != nil {
			return adopted, fmt.Errorf("delete before replace: %w", err)
		}
		prior = nil
	}
	req := provider.ApplyRequest{Env: r.Engine.Env, Op: provider.Create, Type: d.Type, Key: d.Key, Config: d.Config, Props: d.Props}
	if prior != nil {
		pr := priorOf(prior)
		req.Op, req.Prior = provider.Update, &pr
	}
	var out provider.ApplyResult
	err = r.call(ctx, limitsFor(p, d.Type, string(req.Op), declaredOptions(d)), func(ctx context.Context) (err error) {
		out, err = p.Apply(ctx, req)
		return err
	})
	if err != nil {
		return adopted, err
	}
	return adopted, r.record(ctx, d, d.Props, out.Outputs, out.Physical)
}

// record stores the row for d: props and outputs as applied or adopted,
// the options it keeps and a pin of each secret the props take.
func (r *Runner) record(ctx context.Context, d engine.Decl, props, outputs json.RawMessage, physical string) error {
	var old map[string]string
	if prior := r.State.Get(d.Key); prior != nil {
		old = prior.Secrets
	}
	row := &state.Row{Type: d.Type, Provider: d.Provider, Config: d.Config, Props: props, Outputs: outputs, Deps: d.Deps, Physical: physical,
		Protect: d.Options.Protect, Retain: d.Options.Retain, Timeouts: d.Options.Timeouts, Attempts: d.Options.Retry.Attempts,
		Secrets: provider.PinSecrets(r.pinScope(), provider.SecretNames(props), r.Engine.Env.Secrets, old)}
	return r.State.Record(ctx, d.Key, row, r.Providers.Origin(d.Provider))
}

// failure is a change that failed, with the keys its failure left undone.
type failure struct {
	key     string
	blocked []string
	err     error
}

func (f *failure) Error() string { return f.err.Error() }
func (f *failure) Unwrap() error { return f.err }

// blockedBy is what the failure of key holds up: the changes of rest that
// wait on it, directly or through one another, by their keys. waitsOn
// names what a change waits on.
func blockedBy[T any](key string, rest []T, keyOf func(T) string, waitsOn func(T) []string) []string {
	held := map[string]bool{key: true}
	out := []string{}
	for grew := true; grew; {
		grew = false
		for _, c := range rest {
			k := keyOf(c)
			if held[k] {
				continue
			}
			if slices.ContainsFunc(waitsOn(c), func(w string) bool { return held[w] }) {
				held[k], grew = true, true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// leave carries out what leaving planned, in order, until one fails or the
// run halts. It returns the change the run halted before. A failure names
// the rows left after it that wait for it to go: those the failed row
// depends on, as rows deps records, directly or through one another.
func (r *Runner) leave(ctx context.Context, changes []Change, rows map[string]*state.Row) (stopped string, err error) {
	for i, c := range changes {
		if r.halted(ctx, true) != nil {
			return fmt.Sprintf("%s %s", c.Action, c.Key), nil
		}
		var err error
		if c.Action == engine.Forget {
			err = r.State.Drop(ctx, c.Key)
		} else {
			err = r.delete(ctx, c.Key, rows[c.Key], rowOptions(rows[c.Key]))
		}
		if err != nil {
			r.emit(Event{Kind: EventFailed, Key: c.Key, Action: c.Action, Err: firstLine(err)})
			// A row waits for every row that depends on it to go.
			dependents := map[string][]string{}
			for k, row := range rows {
				for _, d := range row.Deps {
					dependents[d] = append(dependents[d], k)
				}
			}
			blocked := blockedBy(c.Key, changes[i+1:], func(c Change) string { return c.Key }, func(c Change) []string { return dependents[c.Key] })
			err = provider.WithFix(provider.WithCode(provider.Code(err), fmt.Errorf("%s %s: %s", c.Action, c.Key, firstLine(err))), provider.Fix(err))
			return "", &failure{c.Key, blocked, err}
		}
		r.emit(Event{Kind: EventDone, Key: c.Key, Action: c.Action, Physical: c.Physical})
	}
	return "", nil
}

// DestroyPlan is what a destroy would do to each row, dependents first:
// delete it, or forget it when retained. It fails with E_HAS_CONSUMERS
// while another stack reads this one, and with E_PROTECTED when any row is
// protected.
func (r *Runner) DestroyPlan() ([]Change, error) {
	if err := destroyBlocked(r.State.StackConsumers()); err != nil {
		return nil, err
	}
	return leaving(r.State.Snapshot(), nil)
}

// Destroy deletes every row, dependents first, and forgets retained ones.
// A protected row, or another stack reading this one, stops it before
// anything is deleted.
func (r *Runner) Destroy(ctx context.Context) Result {
	start := time.Now()
	res := Result{Status: Converged, Diagnostics: []diag.Diagnostic{}}
	progress := r.Progress
	r.Progress = func(e Event) {
		res.Events = append(res.Events, e)
		if progress != nil {
			progress(e)
		}
	}
	defer func() { r.Progress = progress }()
	changes, err := r.DestroyPlan()
	var stopped string
	if err == nil {
		stopped, err = r.leave(ctx, changes, r.State.Snapshot())
	}
	// A destroyed stage has nothing deployed for another stack to read,
	// and reads none.
	if err == nil && stopped == "" {
		err = r.releaseAll(ctx)
	}
	switch {
	case err != nil:
		res.Status, res.Code, res.Message = Failed, provider.Code(err), err.Error()
		res.Fix = provider.Fix(err)
		d := diag.FromError(err, diag.Context{Stage: r.Engine.Env.Stage})
		if f := (*failure)(nil); errors.As(err, &f) {
			d.Key, d.Blocked = f.key, f.blocked
		}
		res.Diagnostics = []diag.Diagnostic{d}
	case stopped != "":
		res.Status, res.Code, res.Message = stop(r.halted(ctx, false), stopped)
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
