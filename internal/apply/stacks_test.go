// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// memStacks serves steier.outputs from memory, by "<path>@<stage>".
type memStacks struct {
	mu      sync.Mutex
	outputs map[string]string
	log     []string
	state   func() *state.State
	calls   func() int
}

func (m *memStacks) Outputs(ctx context.Context, path, stage string) (string, json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out, ok := m.outputs[path+"@"+stage]
	if !ok {
		return "", nil, provider.Errorf("E_STACK_GONE", "%s@%s has nothing deployed", path, stage)
	}
	return "core", json.RawMessage(out), nil
}

// Claim and Release keep each record in claims, and note whether the
// run's state listed the stack first and how many provider calls came
// before.
func (m *memStacks) Claim(ctx context.Context, path, stage string, names []string, exact bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	listed := false
	for _, r := range m.state().StackReads() {
		listed = listed || r.Key() == path+"@"+stage
	}
	m.log = append(m.log, fmt.Sprintf("claim %s@%s %s exact=%v listed=%v calls=%d", path, stage, strings.Join(names, ","), exact, listed, m.calls()))
	return nil
}

func (m *memStacks) Release(ctx context.Context, path, stage string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.log = append(m.log, fmt.Sprintf("release %s@%s", path, stage))
	return nil
}

func (m *memStacks) set(key, out string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.outputs[key] = out
}

// TestSavedPlanPinsEachOutputUsed makes a saved plan stale by changing an
// output it used, and not by changing one it did not.
func TestSavedPlanPinsEachOutputUsed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	stacks := &memStacks{outputs: map[string]string{"../core@dev": `{"domain":"example.com","zone":"z-1"}`}}
	f.runner.Engine.Stacks = stacks
	f.write(`const core = steier.outputs("../core", { stage: steier.stage })
steier.provider("./fake").dns.Record("www", { name: core.domain, value: "10.0.0.1" })
`)
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	if pin := v.Pins["../core@dev"]; len(pin) != 1 || !strings.HasPrefix(pin["domain"], "sha256:") {
		t.Fatalf("pins = %v", v.Pins)
	}
	saved := NewSaved(v, proj, f.runner.State)
	stacks.set("../core@dev", `{"domain":"example.com","zone":"z-2"}`)
	if res := f.runner.Apply(ctx, proj, saved); res.Status != Converged {
		t.Fatalf("a change of an output the plan did not use: %+v", res)
	}

	f.write(`const core = steier.outputs("../core", { stage: steier.stage })
steier.provider("./fake").dns.Record("www", { name: core.domain, value: "10.0.0.2" })
`)
	proj = f.project()
	saved = NewSaved(f.runner.Plan(ctx, proj), proj, f.runner.State)
	stacks.set("../core@dev", `{"domain":"example.org","zone":"z-2"}`)
	res := f.runner.Apply(ctx, proj, saved)
	if res.Code != "E_PLAN_STALE" || !strings.Contains(res.Message, "output domain of ../core@dev changed since the plan") {
		t.Fatalf("a change of an output the plan used: %+v", res)
	}
	stacks.set("../core@dev", `{"zone":"z-2"}`)
	if res := f.runner.Apply(ctx, proj, saved); res.Code != "E_PLAN_STALE" {
		t.Fatalf("an output the plan used, gone: %+v", res)
	}
}

// TestConsumerRecords records the run in the stack it reads before any
// provider call, with the stack listed in its own state first, names what
// it uses exactly once it converges, and releases the stack when the
// program stops reading it, and on destroy.
func TestConsumerRecords(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	stacks := &memStacks{outputs: map[string]string{"../core@dev": `{"domain":"example.com","zone":"z-1"}`, "../net@dev": `{"cidr":"10.0.0.0/16"}`},
		state: func() *state.State { return f.runner.State }, calls: func() int { return len(f.fake.Calls()) }}
	f.runner.Engine.Stacks, f.runner.Stacks = stacks, stacks
	f.write(`const core = steier.outputs("../core", { stage: steier.stage })
const net = steier.outputs("../net", { stage: "dev" })
steier.provider("./fake").dns.Record("www", { name: core.domain, value: net.cidr })
export const zone = "zone" in core ? "yes" : "no"
`)
	if res := f.apply(nil); res.Status != Converged {
		t.Fatalf("apply = %+v", res)
	}
	want := []string{
		"claim ../core@dev domain,zone exact=false listed=true calls=0",
		"claim ../net@dev cidr exact=false listed=true calls=0",
		"claim ../core@dev domain,zone exact=true listed=true calls=1",
		"claim ../net@dev cidr exact=true listed=true calls=1",
	}
	if got := strings.Join(stacks.log, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("records:\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	if reads := f.runner.State.StackReads(); len(reads) != 2 || reads[0].Project != "core" {
		t.Errorf("the state's reads are %+v", reads)
	}

	stacks.log = nil
	f.write(`const core = steier.outputs("../core", { stage: steier.stage })
steier.provider("./fake").dns.Record("www", { name: core.domain, value: "10.0.0.1" })
`)
	f.mustConverge()
	want = []string{
		"claim ../core@dev domain exact=false listed=true calls=1",
		"claim ../core@dev domain exact=true listed=true calls=2",
		"release ../net@dev",
	}
	if got := strings.Join(stacks.log, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("records:\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	if reads := f.runner.State.StackReads(); len(reads) != 1 || strings.Join(reads[0].Outputs, ",") != "domain" {
		t.Errorf("the state's reads are %+v", reads)
	}

	stacks.log = nil
	if res := f.runner.Destroy(ctx); res.Status != Converged {
		t.Fatalf("destroy = %+v", res)
	}
	if got := strings.Join(stacks.log, ","); got != "release ../core@dev" || f.runner.State.StackReads() != nil || f.runner.State.StackOutputs() != nil {
		t.Errorf("destroy recorded %s and left reads %v, outputs %s", got, f.runner.State.StackReads(), f.runner.State.StackOutputs())
	}
}
