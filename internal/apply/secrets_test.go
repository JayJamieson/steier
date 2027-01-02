// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

// A row pins each secret its props take, never the value. A secret that
// changed shows as an update of everything that takes it, and the apply
// pins its new value.
func TestRotatedSecretUpdatesWhatTakesIt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.mustConverge()
	row := f.runner.State.Get("fake.lambda.Function:api")
	pin := row.Secrets["db"]
	if !provider.PinMatches(pin, "s3cr3t-value") || len(row.Secrets) != 1 || f.runner.State.Get("fake.s3.Bucket:assets").Secrets != nil {
		t.Fatalf("rows pin %v and %v", row.Secrets, f.runner.State.Get("fake.s3.Bucket:assets").Secrets)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, ".steier", "stages", "dev", "state.json")); strings.Contains(string(b), "s3cr3t-value") {
		t.Fatal("the state holds the secret's value")
	}

	f.runner.Engine.Env.Secrets = provider.StaticSecrets{"db": "rotated-value"}
	if got := planned(f.runner.Plan(ctx, f.project())); got != "update fake.lambda.Function:api" {
		t.Errorf("a plan after the secret rotated = %s", got)
	}
	res := f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "update fake.lambda.Function:api" {
		t.Errorf("apply after the secret rotated changed %s", got)
	}
	if p := f.runner.State.Get("fake.lambda.Function:api").Secrets["db"]; p == pin || !provider.PinMatches(p, "rotated-value") {
		t.Errorf("the row's pin after the update = %s", p)
	}
	if again := f.runner.Plan(ctx, f.project()); len(again.Changes) != 0 {
		t.Errorf("a plan after that = %s", planned(again))
	}
}

// A saved plan pins the secrets its props take, never the value. One that
// changed by apply stops the run with E_SECRET_ROTATED before anything
// runs.
func TestSavedPlanStopsWhenASecretRotates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	proj := f.project()
	saved := NewSaved(f.runner.Plan(ctx, proj), proj, f.runner.State)
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saved.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "s3cr3t-value") || !provider.PinMatches(saved.Secrets["db"], "s3cr3t-value") {
		t.Fatalf("the saved plan pins %v", saved.Secrets)
	}
	f.runner.Engine.Env.Secrets = provider.StaticSecrets{"db": "rotated-value"}
	res := f.apply(saved)
	if res.Status != Failed || res.Code != "E_SECRET_ROTATED" || !strings.Contains(res.Message, "secret db") || len(f.fake.Calls()) != 0 {
		t.Fatalf("apply = %+v, calls %v", res, f.fake.Calls())
	}
	if d := res.Diagnostics; len(d) != 1 || d[0].Code != "E_SECRET_ROTATED" || !strings.HasPrefix(d[0].Fix, "plan again") {
		t.Errorf("diagnostics = %+v", d)
	}
	f.runner.Engine.Env.Secrets = provider.StaticSecrets{"db": "s3cr3t-value"}
	if res := f.apply(saved); res.Status != Converged {
		t.Errorf("apply with the secret the plan pinned = %+v", res)
	}
}
