// SPDX-License-Identifier: MIT

package apply

import (
	"sort"
	"strings"
	"testing"
)

// A boolean cut's questions of one value share an assumption, so a saved
// plan has a branch for each answer, and the apply that takes one of them
// converges within it.
func TestSavedPlanApprovesAPreview(t *testing.T) {
	f := newFixture(t)
	f.write(`const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
if (b.region) fake.dns.Record("regional", { name: "r", value: b.region })
fake.dns.Record("label", { name: "l", value: b.region !== "" ? "set" : "empty" })
`)
	v, res := f.appliedSaved()
	if len(v.Previews) != 2 || len(v.Previews[0].Assume) != 1 || v.Previews[0].Assume[0].Key != "truthy:fake.s3.Bucket:assets.region" {
		t.Fatalf("plan previews = %+v", v.Previews)
	}
	got := changed(res)
	sort.Strings(got)
	if res.Status != Converged || strings.Join(got, ",") != "create fake.dns.Record:label,create fake.dns.Record:regional,create fake.s3.Bucket:assets" {
		t.Errorf("apply = %+v, changed %v", res, changed(res))
	}
	if rec := f.runner.State.Get("fake.dns.Record:label"); rec == nil || string(rec.Props) != `{"name":"l","value":"set"}` {
		t.Errorf("label = %+v", rec)
	}
}

// Past four combinations a decision is a plain cut: the plan does not show
// what comes after it, so the apply stops there with the next plan.
func TestSavedPlanStopsPastThePreviews(t *testing.T) {
	f := newFixture(t)
	f.write(`const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const fn = fake.lambda.Function("api", {})
const r = fake.dns.Record("rec", { name: "n", value: "v" })
const name = (b.region ? "a" : "-") + (fn.url ? "b" : "-") + (r.fqdn ? "c" : "-")
fake.dns.Record("last", { name, value: "x" })
`)
	v, res := f.appliedSaved()
	saved := NewSaved(v, f.project(), f.runner.State)
	if saved.Complete || len(saved.Branches) != 4 {
		t.Errorf("saved plan: complete %v, %d branches", saved.Complete, len(saved.Branches))
	}
	if res.Status != Incomplete || !strings.Contains(res.Message, "create fake.dns.Record:last") {
		t.Errorf("apply = %+v", res)
	}
}
