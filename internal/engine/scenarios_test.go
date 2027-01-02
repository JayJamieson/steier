// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/fakeprovider"
	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
)

var update = flag.Bool("update", false, "rewrite testdata/scenarios/golden.txt")

const scenarioDir = "../../testdata/scenarios"

// TestScenarios plans each scenario against the in-memory Go provider and
// compares the plans with golden.txt. Each scenario's steier.js states what
// it expects on its "// expect" line, which the output repeats.
func TestScenarios(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	e := &Engine{Rewriter: rw, Open: openFake}

	dirs, _ := filepath.Glob(filepath.Join(scenarioDir, "*"))
	sort.Strings(dirs)
	var b strings.Builder
	for _, d := range dirs {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		// live.json holds what the fake has that steier did not make, by
		// physical ID, for adopt to find.
		e.Open = openScenario(openFake)
		if b, err := os.ReadFile(filepath.Join(d, "live.json")); err == nil {
			var live map[string]struct {
				Type  string          `json:"type"`
				Props json.RawMessage `json:"props"`
			}
			if err := json.Unmarshal(b, &live); err != nil {
				t.Fatalf("%s: %v", d, err)
			}
			e.Open = openScenario(func(string) (provider.Provider, error) {
				f := fakeprovider.New()
				for id, r := range live {
					f.Add(id, r.Type, string(r.Props))
				}
				return f, nil
			})
		}
		// stacks.json holds other stacks' outputs by "<path>@<stage>", for
		// steier.outputs to read.
		e.Stacks = nil
		if b, err := os.ReadFile(filepath.Join(d, "stacks.json")); err == nil {
			var stacks fileStacks
			if err := json.Unmarshal(b, &stacks); err != nil {
				t.Fatalf("%s: %v", d, err)
			}
			e.Stacks = stacks
		}
		proj, err := e.Load(ctx, d, "dev")
		if err != nil {
			at := ""
			if a := provider.At(err); a != "" {
				at = " at " + a + ":"
			}
			fmt.Fprintf(&b, "== %s\n   %s\n   LOAD ERROR %s%s %v\n", filepath.Base(d), expectLine(t, d), provider.Code(err), at, err)
			continue
		}
		state, _ := os.ReadFile(filepath.Join(d, "state.json"))
		fmt.Fprintf(&b, "== %s\n   %s\n", filepath.Base(d), expectLine(t, d))
		writePlan(&b, e.Plan(ctx, proj, state, NewLookups()), "")
	}
	golden := filepath.Join(scenarioDir, "golden.txt")
	if *update {
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != string(want) {
		t.Errorf("scenario plans differ from %s. Got:\n%s", golden, got)
	}
}

// fileStacks serves steier.outputs from a scenario's stacks.json: each
// stack's project and outputs, by "<path>@<stage>". A stack it lacks is
// E_STACK_GONE.
type fileStacks map[string]struct {
	Project string          `json:"project"`
	Outputs json.RawMessage `json:"outputs"`
}

func (f fileStacks) Outputs(ctx context.Context, path, stage string) (string, json.RawMessage, error) {
	s, ok := f[path+"@"+stage]
	if !ok {
		return "", nil, provider.Errorf("E_STACK_GONE", "%s@%s has nothing deployed", path, stage)
	}
	return s.Project, s.Outputs, nil
}

// openScenario opens a folder of the scenario that has a schema.json as a
// provider with that schema, which plans and does nothing else, and any
// other source with fake.
func openScenario(fake Opener) Opener {
	return func(dir string) (provider.Provider, error) {
		b, err := os.ReadFile(filepath.Join(dir, SchemaFile))
		if errors.Is(err, fs.ErrNotExist) {
			return fake(dir)
		}
		if err != nil {
			return nil, err
		}
		s, err := provider.ParseSchema(b)
		if err != nil {
			return nil, err
		}
		return schemaOnly{fakeprovider.New(), s}, nil
	}
}

// schemaOnly is a provider with a folder's schema. The scenarios only
// plan, so it needs nothing else.
type schemaOnly struct {
	provider.Provider
	schema provider.Schema
}

func (s schemaOnly) Schema() provider.Schema { return s.schema }

func expectLine(t *testing.T, dir string) string {
	src, err := os.ReadFile(filepath.Join(dir, EntryFile))
	if err != nil {
		t.Fatal(err)
	}
	var out string
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "// expect:") || strings.HasPrefix(line, "// expect (") {
			out += strings.TrimSpace(strings.TrimPrefix(line, "//")) + " "
		}
	}
	return out
}

func writePlan(b *strings.Builder, pl *Plan, indent string) {
	if len(pl.Assume) > 0 {
		var keys []string
		for _, a := range pl.Assume {
			keys = append(keys, fmt.Sprintf("%s=%v", a.Key, a.Answer))
		}
		fmt.Fprintf(b, "%s  preview assuming %s\n", indent, strings.Join(keys, " "))
	}
	p := pl.Pass
	for _, d := range p.Decls {
		deps := ""
		if len(d.Deps) > 0 {
			deps = " deps=" + strings.Join(d.Deps, ",")
		}
		if d.MoveFrom != "" {
			deps += " moveFrom=" + d.MoveFrom
		}
		if a := d.Adopt; a != nil {
			deps += fmt.Sprintf(" adopt=%s live=%s", a.Physical, a.Props)
			if len(a.Uncompared) > 0 {
				deps += " uncompared=" + strings.Join(a.Uncompared, ",")
			}
		}
		if d.Options != (Options{}) {
			o, _ := json.Marshal(d.Options)
			deps += " options=" + string(o)
		}
		fmt.Fprintf(b, "%s      %-7s %s%s props=%s  (%s)\n", indent, d.Action, d.Key, deps, d.Props, d.At)
	}
	if len(p.Uses) > 0 {
		var uses []string
		for _, u := range p.Uses {
			uses = append(uses, u.Stack+" "+u.Output)
		}
		fmt.Fprintf(b, "%s      uses %s\n", indent, strings.Join(uses, ", "))
	}
	switch {
	case p.Err != nil:
		msg, _, _ := strings.Cut(p.Err.Error(), "\n")
		fmt.Fprintf(b, "%s      ERROR %v\n", indent, msg)
	case p.Stop != nil && p.Stop.Kind == StopError:
		fmt.Fprintf(b, "%s      %s at %s: %s\n", indent, p.Stop.Code, p.Stop.At, p.Stop.Message)
		if p.Stop.Fix != "" {
			fmt.Fprintf(b, "%s        fix: %s\n", indent, p.Stop.Fix)
		}
	case p.Stop != nil && p.Stop.Kind == StopPlain:
		fmt.Fprintf(b, "%s      PLAIN CUT at %s: %s (on %s)\n", indent, p.Stop.At, p.Stop.Why, strings.Join(p.Stop.Refs, ","))
	case p.Stop != nil:
		fmt.Fprintf(b, "%s      BOOLEAN CUT at %s: %s\n", indent, p.Stop.At, p.Stop.Key)
	default:
		fmt.Fprintf(b, "%s      complete, outputs=%s\n", indent, p.Outputs)
	}
	for _, pv := range pl.Previews {
		writePlan(b, pv, indent+"  ")
	}
}
