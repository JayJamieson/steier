// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

// memStacks serves steier.outputs from memory, by "<path>@<stage>".
type memStacks struct {
	mu      sync.Mutex
	outputs map[string]string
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
