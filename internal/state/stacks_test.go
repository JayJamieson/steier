// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

func TestVersionOneStateLoads(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.json")
	old := `{"version": 1, "lastGen": 1, "rows": {"a": {"type": "x.y.Z", "provider": "x", "config": {}, "props": {}, "outputs": {}, "deps": [], "physical": "p", "gen": 1}}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := loadState(ctx, fileStore{path})
	if err != nil {
		t.Fatal(err)
	}
	if st.Get("a") == nil || st.StackOutputs() != nil || st.StackReads() != nil || st.StackConsumers() != nil {
		t.Fatalf("a version 1 state loaded as %+v", st)
	}
	if err := st.SetStack(ctx, json.RawMessage(`{"ip":"10.0.0.1"}`), nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"version": 2`) || !strings.Contains(string(b), `"ip": "10.0.0.1"`) {
		t.Errorf("the saved state is\n%s", b)
	}

	if err := os.WriteFile(path, []byte(`{"version": 3, "rows": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadState(ctx, fileStore{path}); err == nil || !strings.Contains(err.Error(), "newer steier") {
		t.Errorf("a version 3 state loaded: %v", err)
	}
}

func TestSetStackSavesOnlyAChange(t *testing.T) {
	ctx := context.Background()
	m := &memStore{}
	st, _ := loadState(ctx, m)
	reads := []StackRead{{Path: "../net", Stage: "dev", Project: "net", Outputs: []string{"b", "a"}}}
	if err := st.SetStack(ctx, json.RawMessage(`{"a":1}`), reads); err != nil {
		t.Fatal(err)
	}
	v := m.version
	if err := st.SetStack(ctx, json.RawMessage("{\n  \"a\": 1\n}"), reads); err != nil || m.version != v {
		t.Errorf("the same outputs and reads wrote the state again: %v", err)
	}
	if got := st.StackReads(); len(got) != 1 || strings.Join(got[0].Outputs, ",") != "a,b" {
		t.Errorf("reads = %+v", got)
	}
	if err := st.AddReads(ctx, []StackRead{{Path: "../net", Stage: "dev", Outputs: []string{"c"}}, {Path: ".", Stage: "prod", Outputs: []string{"x"}}}); err != nil {
		t.Fatal(err)
	}
	got := st.StackReads()
	if len(got) != 2 || got[1].Key() != ".@prod" || strings.Join(got[0].Outputs, ",") != "a,b,c" || got[0].Project != "net" {
		t.Errorf("after AddReads, reads = %+v", got)
	}
	if err := st.ClearStack(ctx); err != nil || st.StackOutputs() != nil || st.StackReads() != nil {
		t.Errorf("ClearStack left %s and %v: %v", st.StackOutputs(), st.StackReads(), err)
	}
}

// TestConsumerRecordsDoNotStopTheProducer records a consumer through the
// producer's store while the producer's own run holds its state: the run's
// next write takes the record and goes on. Any other change is still a
// conflict.
func TestConsumerRecordsDoNotStopTheProducer(t *testing.T) {
	ctx := context.Background()
	w := initProject(t)
	stage, _ := w.Stage("dev")
	if err := stage.UpdateConsumers(ctx, true, func(map[string]Consumer) bool { return true }); !errors.Is(err, ErrNotDeployed) {
		t.Fatalf("a record in a stage with no state = %v", err)
	}
	if err := stage.UpdateConsumers(ctx, false, func(map[string]Consumer) bool { t.Fatal("fn ran"); return true }); err != nil {
		t.Fatalf("a release from a stage with no state = %v", err)
	}
	run, _ := stage.Load(ctx)
	if err := run.SetStack(ctx, json.RawMessage(`{"ip":"10.0.0.1"}`), nil); err != nil {
		t.Fatal(err)
	}
	add := func(m map[string]Consumer) bool {
		m[ConsumerKey("../app", "dev")] = Consumer{Project: "app", Outputs: []string{"ip"}}
		return true
	}
	if err := stage.UpdateConsumers(ctx, true, add); err != nil {
		t.Fatal(err)
	}
	if err := run.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatalf("the producer's run after a consumer recorded itself: %v", err)
	}
	again, _ := stage.Load(ctx)
	if again.Get("a") == nil || again.StackConsumers()["../app@dev"].Project != "app" {
		t.Fatalf("the state lost the row or the record: rows %v, consumers %v", again.Keys(), again.StackConsumers())
	}
	if c := run.StackConsumers(); len(c) != 1 {
		t.Errorf("the run did not take the record: %v", c)
	}

	if err := again.Drop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := run.Record(ctx, "b", &Row{}, provider.LocalOrigin("providers/x")); !errors.Is(err, ErrConflict) {
		t.Errorf("a write over another run's row = %v, want a conflict", err)
	}

	release := func(m map[string]Consumer) bool {
		_, ok := m["../app@dev"]
		delete(m, "../app@dev")
		return ok
	}
	if err := stage.UpdateConsumers(ctx, false, release); err != nil {
		t.Fatal(err)
	}
	if final, _ := stage.Load(ctx); final.StackConsumers() != nil {
		t.Errorf("the release left %v", final.StackConsumers())
	}
}

// TestStacksFindACycle follows the reads each stack recorded: a, read by
// c, reads b, which reads c.
func TestStacksFindACycle(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	deploy := func(name string, reads ...StackRead) *Workspace {
		w, err := Init(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		stage, _ := w.Stage("dev")
		st, _ := stage.Load(ctx)
		if err := st.SetStack(ctx, json.RawMessage(`{"name":"`+name+`"}`), reads); err != nil {
			t.Fatal(err)
		}
		return w
	}
	deploy("a", StackRead{Path: "../b", Stage: "dev", Outputs: []string{"name"}})
	deploy("b", StackRead{Path: "../c", Stage: "dev", Outputs: []string{"name"}})
	c := deploy("c")

	_, _, err := c.Stacks("dev").Outputs(ctx, "../a", "dev")
	if provider.Code(err) != "E_STACK_CYCLE" || !strings.Contains(err.Error(), "c@dev reads a@dev, which reads b@dev, which reads c@dev") {
		t.Fatalf("c reading a = %v", err)
	}
	project, out, err := c.Stacks("dev").Outputs(ctx, "../b", "prod")
	if provider.Code(err) != "E_STACK_GONE" {
		t.Errorf("a stage b lacks = %q, %s, %v", project, out, err)
	}
	if _, _, err := c.Stacks("dev").Outputs(ctx, "../none", "dev"); provider.Code(err) != "E_STACK_GONE" {
		t.Errorf("a directory with no project = %v", err)
	}
	project, out, err = deploy("d").Stacks("dev").Outputs(ctx, "../a", "dev")
	if err != nil || project != "a" || string(out) != `{"name":"a"}` {
		t.Errorf("d reading a = %q, %s, %v", project, out, err)
	}
}
