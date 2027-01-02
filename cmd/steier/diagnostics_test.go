// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/slicertest"
)

// TestDiagnostics: every error plan and apply report is { code, at,
// message, fix }, listed as diagnostics with --json, and a terminal prints
// the fix under the message.
func TestDiagnostics(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "web"), journals: t.TempDir()}
	e.want(0, []string{"init"})
	copySlicer(t, filepath.Join(e.dir, "providers", "slicer"))
	if r := e.run(slicerToken+"\n", "secret", "set", "slicer_token"); r.code != 0 {
		t.Fatalf("secret set: %+v", r)
	}
	head := `const slicer = steier.provider("./providers/slicer", { url: "` + fake.Socket + `", token: steier.secret("slicer_token"), group: "vm" })
`
	diagnostics := func(r result) []diag.Diagnostic {
		t.Helper()
		var out struct {
			Diagnostics []diag.Diagnostic `json:"diagnostics"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || out.Diagnostics == nil {
			t.Fatalf("no diagnostics in %s (%v)", r.stdout, err)
		}
		return out.Diagnostics
	}

	// A rule the program broke, at its line, with the nearest name.
	e.write("steier.js", head+`slicer.vm.VM("web", { cpuz: 1 })
`)
	ds := diagnostics(e.want(1, []string{"plan", "--json"}))
	if len(ds) != 1 || ds[0].Code != "E_UNKNOWN_PROP" || ds[0].At != "steier.js:2" || ds[0].Fix != "use cpus, the prop nearest cpuz" || !strings.Contains(ds[0].Message, "has no prop cpuz") {
		t.Errorf("plan --json diagnostics = %+v", ds)
	}
	e.want(1, []string{"plan"}, "E_UNKNOWN_PROP at steier.js:2", "\n  fix: use cpus, the prop nearest cpuz")
	ds = diagnostics(e.want(1, []string{"apply", "--json"}))
	if len(ds) != 1 || ds[0].Code != "E_UNKNOWN_PROP" || ds[0].At != "steier.js:2" || ds[0].Fix != "use cpus, the prop nearest cpuz" {
		t.Errorf("apply --json diagnostics = %+v", ds)
	}

	// A plan with nothing wrong lists none.
	e.write("steier.js", head+`const web = slicer.vm.VM("web", {})
slicer.vm.File("page", { vm: web.hostname, path: "/srv/index.html", content: "v1" })
`)
	r := e.want(0, []string{"plan", "--json"})
	if ds := diagnostics(r); len(ds) != 0 {
		t.Errorf("a plan with nothing wrong has diagnostics %+v", ds)
	}
	// It ran to the end, and counts its changes by action.
	var plan struct {
		Plan struct {
			Complete bool           `json:"complete"`
			Summary  map[string]int `json:"summary"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &plan); err != nil || !plan.Plan.Complete || len(plan.Plan.Summary) != 1 || plan.Plan.Summary["create"] != 2 {
		t.Errorf("plan --json: complete %v, summary %v (%v)", plan.Plan.Complete, plan.Plan.Summary, err)
	}
	e.want(0, []string{"apply", "--yes"}, "converged")

	// A change that fails at apply names its resource, with the fix the
	// code has, for the stage.
	fake.RemoveVM("vm-1")
	e.write("steier.js", head+`const web = slicer.vm.VM("web", {})
slicer.vm.File("page", { vm: web.hostname, path: "/srv/index.html", content: "v2" })
`)
	ds = diagnostics(e.want(1, []string{"apply", "--json"}))
	if len(ds) != 1 || ds[0].Code != "E_RESOURCE_GONE" || ds[0].Key != "slicer.vm.File:page" || ds[0].At != "steier.js:3" || ds[0].Fix != "run steier refresh --write --stage dev, then plan again" || ds[0].Blocked == nil || len(ds[0].Blocked) != 0 {
		t.Errorf("apply --json diagnostics = %+v", ds)
	}
	e.want(1, []string{"apply"}, "E_RESOURCE_GONE", "\n  fix: run steier refresh --write --stage dev, then plan again")

	// An error before any program runs has a code and a fix too.
	ds = diagnostics(e.want(1, []string{"plan", "--json", "--stage", "prod"}))
	if len(ds) != 1 || ds[0].Code != "E_STAGE_UNKNOWN" || ds[0].Fix != "run steier stage new prod, or pass a stage steier stage ls lists" {
		t.Errorf("plan --stage prod --json diagnostics = %+v", ds)
	}
	e.want(1, []string{"plan", "--stage", "prod"}, "E_STAGE_UNKNOWN", "fix: run steier stage new prod")
}
