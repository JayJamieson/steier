// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/JayJamieson/steier/docs"
	"github.com/JayJamieson/steier/internal/apply"
	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/engine"
	"github.com/JayJamieson/steier/internal/jsdriver"
	"github.com/JayJamieson/steier/internal/pin"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
	"github.com/JayJamieson/steier/internal/state"
)

// session is an opened stage with an engine ready to run its program.
type session struct {
	ws     *state.Workspace
	stage  *state.Stage
	state  *state.State
	runner *apply.Runner
	rw     *rewrite.Rewriter
	warn   io.Writer
	pinned *pin.Pinned
}

// workspace opens the project, able to load the state store it names.
func (c *cli) workspace() (*state.Workspace, error) {
	ws, err := state.Open(c.dir)
	if err != nil {
		return nil, err
	}
	ws.LoadStore = func(dir string, config json.RawMessage, env provider.Env) (state.Store, error) {
		env.Log = c.log()
		return jsdriver.LoadStore(dir, config, env)
	}
	return ws, nil
}

func (c *cli) log() *slog.Logger { return slog.New(slog.NewTextHandler(c.stderr, nil)) }

func (c *cli) open(ctx context.Context) (*session, error) {
	ws, err := c.workspace()
	if err != nil {
		return nil, err
	}
	stage, err := ws.Stage(c.stage)
	if err != nil {
		return nil, err
	}
	st, err := stage.Load(ctx)
	if err != nil {
		return nil, err
	}
	lock, err := pin.ReadLock(ws.Dir)
	if err != nil {
		return nil, err
	}
	pinned := &pin.Pinned{Lock: lock, Fetcher: pin.FromEnv()}
	rw, err := rewrite.New(ctx)
	if err != nil {
		return nil, err
	}
	env := provider.Env{
		Project: ws.Project.Name,
		Stage:   stage.Name,
		Dir:     ws.Dir,
		Secrets: stage.Secrets(),
		Log:     c.log(),
	}
	stacks := ws.Stacks(stage.Name)
	eng := &engine.Engine{Rewriter: rw, Open: jsdriver.Load, Remote: pinned, Env: env, Stacks: stacks}
	return &session{ws: ws, stage: stage, state: st, rw: rw, pinned: pinned, runner: &apply.Runner{Engine: eng, State: st, Stacks: stacks}, warn: c.stderr}, nil
}

func (s *session) close() { s.rw.Close() }

// load loads the program and the providers it names, plus those the state
// recorded for rows the program no longer declares.
func (s *session) load(ctx context.Context) (*engine.Project, error) {
	proj, err := s.runner.Engine.Load(ctx, s.ws.Dir, s.stage.Name)
	if err != nil {
		return nil, err
	}
	s.runner.Providers = proj.Providers
	return proj, s.addRecorded(ctx)
}

// loadRecorded loads only the providers the state recorded, for commands
// that act on the state without running the program.
func (s *session) loadRecorded(ctx context.Context) error {
	s.runner.Providers = provider.NewRegistry()
	return s.addRecorded(ctx)
}

// addRecorded loads each provider the state recorded that the program does
// not name: a folder of the project, or a remote source at the pin it was
// applied with.
func (s *session) addRecorded(ctx context.Context) error {
	for name, origin := range s.state.ProviderOrigins() {
		if _, ok := s.runner.Providers.Lookup(name); ok {
			continue
		}
		abs := filepath.Join(s.ws.Dir, filepath.FromSlash(origin.Dir))
		if origin.Source != "" {
			var err error
			if abs, err = s.pinned.Recorded(ctx, origin); err != nil {
				return fmt.Errorf("provider %s, recorded in the state from %s: %w", name, origin, err)
			}
		}
		p, err := jsdriver.Load(abs)
		if err != nil {
			return fmt.Errorf("provider %s, recorded in the state at %s: %w", name, origin, err)
		}
		if err := s.runner.Providers.Register(p, abs, origin); err != nil {
			return err
		}
	}
	return nil
}

// lock takes the stage lock and lets the runner hear steier abort.
func (s *session) lock(ctx context.Context) (*state.Lock, error) {
	l, err := s.stage.Lock(ctx, s.state)
	if err != nil {
		return nil, err
	}
	if p := l.Replaced; p != nil {
		fmt.Fprintf(s.warn, "took over the stage lock of %s, whose lease expired at %s. A change it made and did not record is adopted by its tag.\n",
			p, p.Expires.Format(time.RFC3339))
	}
	s.runner.Lock = l
	return l, nil
}

func cmdInit(ctx context.Context, c *cli, args []string) int {
	if len(args) > 0 {
		c.dir = args[0]
	}
	ws, err := state.Init(c.dir)
	if err != nil {
		return c.fail(err)
	}
	if c.json {
		writeJSON(c.stdout, map[string]any{"dir": ws.Dir, "project": ws.Project})
		return 0
	}
	fmt.Fprintf(c.stdout, "initialized project %s in %s with the stage %s.\n", ws.Project.Name, ws.Dir, state.DefaultStage)
	fmt.Fprintln(c.stdout, "next: steier plan shows what apply would do. steier reference lists what steier.js can say.")
	return 0
}

func cmdReference(ctx context.Context, c *cli, args []string) int {
	if c.json {
		writeJSON(c.stdout, map[string]string{"reference": docs.Reference})
		return 0
	}
	fmt.Fprint(c.stdout, docs.Reference)
	return 0
}

func cmdStage(ctx context.Context, c *cli, args []string) int {
	if len(args) == 0 {
		return usageError(c, "stage needs new <name>, ls or rm <name>")
	}
	ws, err := c.workspace()
	if err != nil {
		return c.fail(err)
	}
	switch {
	case args[0] == "ls" && len(args) == 1:
		if c.json {
			writeJSON(c.stdout, map[string]any{"stages": ws.Project.Stages})
			return 0
		}
		for _, s := range ws.Project.Stages {
			fmt.Fprintln(c.stdout, s)
		}
	case args[0] == "new" && len(args) == 2:
		if err := ws.AddStage(args[1]); err != nil {
			return c.fail(err)
		}
		report(c, map[string]any{"created": args[1]}, "created stage %s\n", args[1])
	case args[0] == "rm" && len(args) == 2:
		n, err := ws.RemoveStage(ctx, args[1], c.force)
		if err != nil {
			return c.fail(err)
		}
		msg := fmt.Sprintf("removed stage %s", args[1])
		if n > 0 {
			msg += fmt.Sprintf(" and forgot %d resource(s) without deleting them", n)
		}
		report(c, map[string]any{"removed": args[1], "forgotten": n}, "%s\n", msg)
	default:
		return usageError(c, "stage needs new <name>, ls or rm <name>")
	}
	return 0
}

func usageError(c *cli, msg string) int {
	c.errorf("%s", msg)
	return 2
}

func report(c *cli, v any, format string, args ...any) {
	if c.json {
		writeJSON(c.stdout, v)
		return
	}
	fmt.Fprintf(c.stdout, format, args...)
}

func cmdPlan(ctx context.Context, c *cli, args []string) int {
	s, err := c.open(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer s.close()
	proj, err := s.load(ctx)
	if err != nil {
		return c.fail(err)
	}
	v := s.runner.Plan(ctx, proj)
	code := 0
	if v.Failed() {
		code = 1
	}
	if c.out != "" && code == 0 {
		if err := apply.NewSaved(v, proj, s.state).WriteFile(c.out); err != nil {
			return c.fail(err)
		}
	}
	if c.json {
		writeJSON(c.stdout, map[string]any{"plan": v, "saved": c.out, "diagnostics": apply.Diagnose(v, diag.Context{Stage: c.stage})})
		return code
	}
	writeView(c.stdout, v, "")
	if c.out != "" && code == 0 {
		fmt.Fprintf(c.stdout, "  saved to %s. steier apply --plan %s applies exactly this.\n", c.out, c.out)
	}
	return code
}

// confirm asks at a terminal and says yes everywhere else.
func (c *cli) confirm(question string) bool {
	if c.yes || c.json || !c.interactive {
		return true
	}
	fmt.Fprintf(c.stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(c.stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func cmdApply(ctx context.Context, c *cli, args []string) int {
	s, err := c.open(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer s.close()
	lock, err := s.lock(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer lock.Close()
	proj, err := s.load(ctx)
	if err != nil {
		return c.fail(err)
	}
	var approved *apply.Saved
	switch {
	case c.plan != "":
		if approved, err = apply.ReadSaved(c.plan); err != nil {
			return c.fail(err)
		}
	case c.interactive && !c.yes && !c.json:
		// What the user approves here bounds the run, as a saved plan would.
		v := s.runner.Plan(ctx, proj)
		writeView(c.stdout, v, "")
		if v.Failed() {
			return 1
		}
		if len(v.Changes) == 0 && v.Complete() {
			return 0
		}
		if !c.confirm("apply these changes?") {
			fmt.Fprintln(c.stdout, "nothing applied")
			return 1
		}
		approved = apply.NewSaved(v, proj, s.state)
	}
	if !c.json {
		s.runner.Progress = func(e apply.Event) { writeEvent(c.stdout, e) }
	}
	res := s.runner.Apply(ctx, proj, approved)
	done := fmt.Sprintf("converged in %d round(s), %s. outputs %s", res.Rounds, res.Elapsed.Round(time.Millisecond), compact(res.Outputs))
	return c.finish(res, done, func() {
		if res.Next != nil {
			writeView(c.stdout, res.Next, "")
		}
	})
}

// finish prints how a run ended and returns its exit code.
func (c *cli) finish(res apply.Result, done string, next func()) int {
	code := map[apply.Status]int{apply.Converged: 0, apply.Incomplete: 3}[res.Status]
	if res.Status == apply.Failed || res.Status == apply.Aborted {
		code = 1
	}
	if c.json {
		writeJSON(c.stdout, res)
		return code
	}
	switch res.Status {
	case apply.Converged:
		fmt.Fprintln(c.stdout, done)
	case apply.Incomplete:
		fmt.Fprintf(c.stdout, "incomplete: %s. The next plan:\n", res.Message)
		next()
	case apply.Aborted:
		fmt.Fprintf(c.stdout, "aborted: %s\n", res.Message)
	default:
		if res.Code != "" && !strings.HasPrefix(res.Message, res.Code) {
			fmt.Fprintf(c.stdout, "%s: %s\n", res.Code, res.Message)
		} else {
			fmt.Fprintf(c.stdout, "failed: %s\n", res.Message)
		}
		for _, d := range res.Diagnostics {
			if len(res.Diagnostics) > 1 && d.Key != "" {
				fmt.Fprintf(c.stdout, "  fix for %s: %s\n", d.Key, d.Fix)
			} else {
				fmt.Fprintf(c.stdout, "  fix: %s\n", d.Fix)
			}
			if len(d.Blocked) > 0 {
				fmt.Fprintf(c.stdout, "  blocked by %s: %s\n", d.Key, strings.Join(d.Blocked, ", "))
			}
		}
	}
	return code
}

func cmdDestroy(ctx context.Context, c *cli, args []string) int {
	s, err := c.open(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer s.close()
	lock, err := s.lock(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer lock.Close()
	if err := s.loadRecorded(ctx); err != nil {
		return c.fail(err)
	}
	// A destroy that would fail is not worth asking about: Destroy reports it.
	if changes, err := s.runner.DestroyPlan(); err == nil && len(changes) > 0 && c.interactive && !c.yes && !c.json {
		for _, ch := range changes {
			writeChange(c.stdout, ch, "")
		}
		if !c.confirm(fmt.Sprintf("destroy these %d resource(s)?", len(changes))) {
			fmt.Fprintln(c.stdout, "nothing deleted")
			return 1
		}
	}
	if !c.json {
		s.runner.Progress = func(e apply.Event) { writeEvent(c.stdout, e) }
	}
	return c.finish(s.runner.Destroy(ctx), "destroyed", nil)
}

func cmdRefresh(ctx context.Context, c *cli, args []string) int {
	s, err := c.open(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer s.close()
	if c.write {
		lock, err := s.lock(ctx)
		if err != nil {
			return c.fail(err)
		}
		defer lock.Close()
	}
	if err := s.loadRecorded(ctx); err != nil {
		return c.fail(err)
	}
	rows, err := s.runner.Refresh(ctx, c.write)
	if err != nil {
		return c.fail(err)
	}
	failed, drifted := 0, 0
	for _, r := range rows {
		switch r.Health {
		case apply.ReadFailed:
			failed++
		case apply.Drifted, apply.Gone:
			drifted++
		}
	}
	code := 0
	if c.check {
		switch {
		case failed > 0:
			code = 1
		case drifted > 0:
			code = 2
		}
	}
	if c.json {
		if rows == nil {
			rows = []apply.RowHealth{}
		}
		writeJSON(c.stdout, map[string]any{"rows": rows, "drifted": drifted, "failed": failed, "written": c.write})
		return code
	}
	for _, r := range rows {
		switch r.Health {
		case apply.Clean:
			fmt.Fprintf(c.stdout, "  =   %s\n", r.Key)
		case apply.Drifted:
			fmt.Fprintf(c.stdout, "  ~   %s  drift: %s\n", r.Key, strings.Join(r.Drift, "; "))
		case apply.Gone:
			fmt.Fprintf(c.stdout, "  !   %s  gone\n", r.Key)
		case apply.ReadFailed:
			fmt.Fprintf(c.stdout, "  ?   %s  read failed: %s\n", r.Key, r.Err)
		}
	}
	switch {
	case failed == 0 && drifted == 0:
		fmt.Fprintln(c.stdout, "clean")
	case c.write:
		fmt.Fprintf(c.stdout, "%d drifted or gone, %d unreadable. Drift is recorded in the state; steier apply repairs it.\n", drifted, failed)
	default:
		fmt.Fprintf(c.stdout, "%d drifted or gone, %d unreadable. steier refresh --write records it, then steier apply repairs it.\n", drifted, failed)
	}
	return code
}

func cmdStatus(ctx context.Context, c *cli, args []string) int {
	ws, err := c.workspace()
	if err != nil {
		return c.fail(err)
	}
	stage, err := ws.Stage(c.stage)
	if err != nil {
		return c.fail(err)
	}
	st, err := stage.Load(ctx)
	if err != nil {
		return c.fail(err)
	}
	type resource struct {
		Key      string `json:"key"`
		Provider string `json:"provider"`
		Physical string `json:"physical"`
		Gen      int64  `json:"gen"`
		Drifted  bool   `json:"drifted,omitempty"`
	}
	resources := []resource{}
	drifted := 0
	rows := st.Snapshot()
	for _, k := range st.Keys() {
		r := rows[k]
		resources = append(resources, resource{k, r.Provider, r.Physical, r.Gen, r.Drifted})
		if r.Drifted {
			drifted++
		}
	}
	holder, err := stage.Holder(ctx)
	if err != nil {
		return c.fail(err)
	}
	locked := holder != nil && holder.Live(time.Now())
	type consumer struct {
		Stack   string   `json:"stack"`
		Project string   `json:"project"`
		Outputs []string `json:"outputs"`
	}
	outputs, reads, consumers := st.StackOutputs(), st.StackReads(), []consumer{}
	if reads == nil {
		reads = []state.StackRead{}
	}
	for key, cr := range st.StackConsumers() {
		consumers = append(consumers, consumer{key, cr.Project, cr.Outputs})
	}
	sort.Slice(consumers, func(i, j int) bool { return consumers[i].Stack < consumers[j].Stack })
	var next []string
	switch {
	case locked:
		next = append(next, "a run holds the stage lock: wait for it, or steier abort asks it to stop")
	case len(resources) == 0 && outputs == nil:
		next = append(next, "steier plan shows what apply would create", "steier apply creates it")
	default:
		if drifted > 0 {
			next = append(next, fmt.Sprintf("steier apply repairs the %d drifted resource(s)", drifted))
		}
		next = append(next, "steier plan shows what the program would change", "steier refresh --check looks for drift")
		if len(consumers) > 0 {
			next = append(next, fmt.Sprintf("steier destroy refuses while %d other stack(s) read this one", len(consumers)))
		} else {
			next = append(next, "steier destroy deletes everything in this stage")
		}
	}
	if c.json {
		writeJSON(c.stdout, map[string]any{"project": ws.Project.Name, "stage": stage.Name, "stages": ws.Project.Stages,
			"resources": resources, "outputs": outputs, "reads": reads, "consumers": consumers, "locked": locked, "lock": holder, "next": next})
		return 0
	}
	fmt.Fprintf(c.stdout, "project %s, stage %s (stages: %s)\n", ws.Project.Name, stage.Name, strings.Join(ws.Project.Stages, ", "))
	if holder != nil {
		fmt.Fprintf(c.stdout, "%s\n", lockLine(holder, locked))
	}
	fmt.Fprintf(c.stdout, "%d resource(s)\n", len(resources))
	for _, r := range resources {
		mark := ""
		if r.Drifted {
			mark = "  drifted"
		}
		fmt.Fprintf(c.stdout, "  %-40s gen %-3d %s%s\n", r.Key, r.Gen, r.Physical, mark)
	}
	if outputs == nil {
		fmt.Fprintln(c.stdout, "outputs: none, nothing is deployed")
	} else {
		fmt.Fprintf(c.stdout, "outputs %s\n", compact(outputs))
	}
	for _, r := range reads {
		fmt.Fprintf(c.stdout, "reads %s (%s@%s): %s\n", r.Key(), r.Project, r.Stage, strings.Join(r.Outputs, ", "))
	}
	for _, cr := range consumers {
		_, stage := state.SplitKey(cr.Stack)
		fmt.Fprintf(c.stdout, "read by %s (%s@%s): %s\n", cr.Stack, cr.Project, stage, strings.Join(cr.Outputs, ", "))
	}
	fmt.Fprintln(c.stdout, "next:")
	for _, n := range next {
		fmt.Fprintf(c.stdout, "  %s\n", n)
	}
	return 0
}

// lockLine describes who holds the stage lock, and until when.
func lockLine(l *state.Lease, live bool) string {
	line := fmt.Sprintf("locked by %s since %s", l, l.Acquired.Format(time.RFC3339))
	switch {
	case l.Expires.IsZero():
	case live:
		line += ", lease until " + l.Expires.Format(time.RFC3339)
	default:
		line = fmt.Sprintf("not locked: the lease of %s expired at %s, and the next run takes it over", l, l.Expires.Format(time.RFC3339))
	}
	if l.Abort && live {
		line += ", asked to abort"
	}
	return line
}

// cmdLock pins every remote source the program names, in any stage, in
// steier.lock. It is the only command that resolves a ref.
func cmdLock(ctx context.Context, c *cli, args []string) int {
	if len(args) > 0 {
		return usageError(c, "usage: steier lock [--update]")
	}
	ws, err := c.workspace()
	if err != nil {
		return c.fail(err)
	}
	rw, err := rewrite.New(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer rw.Close()
	sources, err := (&engine.Engine{Rewriter: rw}).Sources(ctx, ws.Dir)
	if err != nil {
		return c.fail(err)
	}
	changes, err := pin.FromEnv().LockDir(ctx, ws.Dir, sources, c.update)
	if err != nil {
		return c.fail(err)
	}
	if c.json {
		writeJSON(c.stdout, map[string]any{"changes": changes})
		return 0
	}
	if len(changes) == 0 {
		fmt.Fprintln(c.stdout, "the program names no remote provider source: nothing to pin")
	}
	for _, ch := range changes {
		fmt.Fprintf(c.stdout, "%-8s %s  %s\n", ch.Action, ch.Source, describePin(ch.Pin))
		if ch.Was != nil {
			fmt.Fprintf(c.stdout, "         was %s\n", describePin(*ch.Was))
		}
	}
	return 0
}

func describePin(e pin.Entry) string {
	out := e.Name
	if e.Commit != "" {
		out += " at " + e.Commit[:12]
	}
	return out + ", sha256 " + e.SHA256[:12]
}

// cmdSchema lists the providers the program names, with where each came
// from. It finds them the way plan does, reading each steier.provider
// call's source, so it runs no pass and needs no daemon.
func cmdSchema(ctx context.Context, c *cli, args []string) int {
	s, err := c.open(ctx)
	if err != nil {
		return c.fail(err)
	}
	defer s.close()
	proj, err := s.load(ctx)
	if err != nil {
		return c.fail(err)
	}
	reg := proj.Providers
	if len(args) == 0 {
		type entry struct {
			Provider string `json:"provider"`
			// Source is the local folder or the remote source.
			Source string `json:"source"`
			// Commit and SHA256 are the pin. A local folder has no commit,
			// and SHA256 is its digest as it is now.
			Commit string   `json:"commit,omitempty"`
			SHA256 string   `json:"sha256"`
			Dir    string   `json:"dir"`
			Types  []string `json:"types"`
			Reads  []string `json:"reads"`
			// Components are what the provider's components.js exports.
			Components []string `json:"components"`
		}
		out := []entry{}
		for _, name := range reg.Names() {
			p, _ := reg.Lookup(name)
			sc := p.Schema()
			o := reg.Origin(name)
			e := entry{Provider: name, Source: o.Source, Commit: o.Commit, SHA256: o.SHA256, Dir: reg.Dir(name), Types: []string{}, Reads: []string{}}
			if o.Source == "" {
				e.Source = o.String()
				e.Dir = o.Dir
				if e.SHA256, err = pin.Digest(reg.Dir(name)); err != nil {
					return c.fail(err)
				}
			}
			for t := range sc.Types {
				e.Types = append(e.Types, name+"."+t)
			}
			for r := range sc.Reads {
				e.Reads = append(e.Reads, name+"."+r)
			}
			sort.Strings(e.Types)
			sort.Strings(e.Reads)
			e.Components = []string{}
			for _, n := range proj.Components[name].Names {
				e.Components = append(e.Components, name+"."+n)
			}
			out = append(out, e)
		}
		if c.json {
			writeJSON(c.stdout, map[string]any{"providers": out})
			return 0
		}
		if len(out) == 0 {
			fmt.Fprintln(c.stdout, "the program names no provider")
		}
		for _, e := range out {
			fmt.Fprintf(c.stdout, "%s  %s", e.Provider, e.Source)
			if e.Commit != "" {
				fmt.Fprintf(c.stdout, " at %s", e.Commit[:12])
			}
			fmt.Fprintf(c.stdout, ", sha256 %s\n", e.SHA256[:12])
			for _, t := range e.Types {
				fmt.Fprintf(c.stdout, "  type  %s\n", t)
			}
			for _, r := range e.Reads {
				fmt.Fprintf(c.stdout, "  read  %s\n", r)
			}
			for _, n := range e.Components {
				fmt.Fprintf(c.stdout, "  component  %s\n", n)
			}
		}
		return 0
	}
	name, rest, _ := strings.Cut(args[0], ".")
	p, ok := reg.Lookup(name)
	if !ok {
		return c.errorf("the program names no provider %s. It names: %s", name, strings.Join(reg.Names(), ", "))
	}
	sc := p.Schema()
	comps := proj.Components[name]
	var v any = struct {
		provider.Schema
		Components []string `json:"components,omitempty"`
	}{sc, comps.Names}
	if rest != "" {
		if t, ok := sc.Types[rest]; ok {
			v = t
		} else if r, ok := sc.Reads[rest]; ok {
			v = r
		} else if slices.Contains(comps.Names, rest) {
			v = map[string]string{"component": args[0], "file": comps.File}
		} else {
			return c.errorf("provider %s has no type, read or component %s", name, rest)
		}
	}
	writeJSON(c.stdout, v)
	return 0
}

func cmdSecret(ctx context.Context, c *cli, args []string) int {
	if len(args) != 2 || args[0] != "set" {
		return usageError(c, "usage: steier secret set <name>, with the value on stdin")
	}
	ws, err := c.workspace()
	if err != nil {
		return c.fail(err)
	}
	stage, err := ws.Stage(c.stage)
	if err != nil {
		return c.fail(err)
	}
	if c.interactive {
		fmt.Fprintf(c.stderr, "value for %s (it will echo), then Enter: ", args[1])
	}
	var value string
	if c.interactive {
		value, _ = bufio.NewReader(c.stdin).ReadString('\n')
	} else {
		b, err := io.ReadAll(c.stdin)
		if err != nil {
			return c.fail(err)
		}
		value = string(b)
	}
	value = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
	if err := stage.SetSecret(args[1], value); err != nil {
		return c.fail(err)
	}
	report(c, map[string]any{"set": args[1], "stage": stage.Name}, "stored secret %s for stage %s. %s overrides it.\n", args[1], stage.Name, state.SecretEnv(args[1]))
	return 0
}

func cmdAbort(ctx context.Context, c *cli, args []string) int {
	ws, err := c.workspace()
	if err != nil {
		return c.fail(err)
	}
	stage, err := ws.Stage(c.stage)
	if err != nil {
		return c.fail(err)
	}
	ok, err := stage.RequestAbort(ctx)
	if err != nil {
		return c.fail(err)
	}
	if !ok {
		return c.errorf("nothing to abort: no run holds the lock on stage %s", stage.Name)
	}
	report(c, map[string]any{"aborting": stage.Name}, "asked the run on stage %s to stop once its changes in flight finish\n", stage.Name)
	return 0
}

func writeJSON(w io.Writer, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Fprintln(w, string(b))
}
