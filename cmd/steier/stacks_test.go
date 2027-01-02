// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/slicertest"
	"github.com/JayJamieson/steier/internal/storetest"
)

// stacks is two projects in one directory, core and app, where app reads
// core's outputs. core keeps its state in a JavaScript store on a test
// server, so app reads it through that store.
type stacks struct {
	core, app *e2e
	store     *storetest.Server
	head      string
}

func newStacks(t *testing.T) *stacks {
	fake := slicertest.Start(t, slicerToken)
	store := storetest.New("state-secret")
	srv := httptest.NewServer(store)
	t.Cleanup(srv.Close)
	bin, root, journals := buildSteier(t), t.TempDir(), t.TempDir()
	env := []string{"STEIER_SECRET_SLICER_TOKEN=" + slicerToken}
	s := &stacks{store: store,
		core: &e2e{t: t, bin: bin, dir: filepath.Join(root, "core"), journals: journals, env: env},
		app:  &e2e{t: t, bin: bin, dir: filepath.Join(root, "app"), journals: journals, env: env},
		head: `const slicer = steier.provider("./providers/slicer", { url: "` + fake.Socket + `", token: steier.secret("slicer_token") })
`}
	for _, e := range []*e2e{s.core, s.app} {
		e.want(0, []string{"init"}, "initialized project")
		copySlicer(t, filepath.Join(e.dir, "providers", "slicer"))
	}
	if err := os.CopyFS(filepath.Join(s.core.dir, "stores", "http"), os.DirFS(filepath.Join("..", "..", "docs", "example-store", "http"))); err != nil {
		t.Fatal(err)
	}
	s.core.write("steier.json", `{"name": "core", "stages": ["dev"],
  "state": {"store": "./stores/http", "config": {"url": "`+srv.URL+`", "token": {"$secret": "secret:state_token"}}}}
`)
	// Only core has the store's token: app's read resolves it with core's
	// secrets.
	if r := s.core.run("state-secret\n", "secret", "set", "state_token"); r.code != 0 {
		t.Fatalf("secret set state_token: %+v", r)
	}
	return s
}

// consumers is the consumers record in core's state document, the last
// field, or "" when there is none.
func (s *stacks) consumers() string {
	doc, _ := s.store.Doc("/core/dev")
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(doc), &fields)
	return string(fields["consumers"])
}

func TestStackOutputs(t *testing.T) {
	s := newStacks(t)
	app := s.head + `const core = steier.outputs("../core", { stage: steier.stage })
slicer.vm.VM("web", { cpus: 1, ramGb: 1, tags: ["db=" + core.dbIp] })
export const db = core.dbIp
`
	s.app.write("steier.js", app)
	s.app.want(1, []string{"plan"}, "E_STACK_GONE at steier.js:2", "nothing is deployed in stage dev of core")

	s.core.write("steier.js", s.head+`const db = slicer.vm.VM("db", { cpus: 1, ramGb: 1 })
export const dbIp = db.ip
export const region = "nz"
`)
	s.core.want(0, []string{"apply", "--yes"}, "converged")
	if doc, _ := s.store.Doc("/core/dev"); !strings.Contains(doc, `"dbIp": "192.168.137.2"`) {
		t.Fatalf("core's state holds no outputs:\n%s", doc)
	}

	s.app.want(0, []string{"plan"}, "reads ../core@dev: dbIp", `"tags":["db=192.168.137.2"]`)
	s.app.want(0, []string{"apply", "--yes"}, "converged", `"db":"192.168.137.2"`)
	state := s.app.read(".steier/stages/dev/state.json")
	s.app.want(0, []string{"apply"}, "converged in 1 round(s)")
	if again := s.app.read(".steier/stages/dev/state.json"); again != state {
		t.Errorf("a second apply changed the state:\n%s\nthen\n%s", state, again)
	}

	// A saved plan pins each output it used.
	planFile := filepath.Join(t.TempDir(), "plan.json")
	s.app.write("steier.js", app+"export const region = core.region\n")
	s.app.want(0, []string{"plan", "--out", planFile}, "reads ../core@dev: dbIp, region")
	s.core.write("steier.js", s.head+`const db = slicer.vm.VM("db", { cpus: 1, ramGb: 1 })
export const dbIp = db.ip
export const region = "au"
`)
	s.core.want(0, []string{"apply", "--yes"}, "converged")
	s.app.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE", "output region of ../core@dev changed since the plan")
	s.app.want(0, []string{"plan", "--out", planFile}, `"region":"au"`)
	s.app.want(0, []string{"apply", "--plan", planFile}, "converged")

	s.app.write("steier.js", app+"export const zone = core.zone\n")
	s.app.want(1, []string{"plan"}, "E_OUTPUT_MISSING at steier.js:5", "../core@dev has no output zone. It has dbIp, region")
	s.app.write("steier.js", strings.Replace(app, "steier.stage", `"prod"`, 1))
	s.app.want(1, []string{"plan"}, "E_STACK_GONE", "project core has no stage prod")

	// core can't drop an output app uses.
	s.app.write("steier.js", app+"export const region = core.region\n")
	s.app.want(0, []string{"apply", "--yes"}, "converged")
	if c := s.consumers(); !strings.Contains(c, `"../app@dev": {`) || !strings.Contains(c, `"project": "app"`) || !strings.Contains(c, `"region"`) {
		t.Fatalf("core's consumers are %q", c)
	}
	withoutRegion := s.head + `const db = slicer.vm.VM("db", { cpus: 1, ramGb: 1 })
export const dbIp = db.ip
`
	s.core.want(0, []string{"status"}, `outputs {"dbIp":"192.168.137.2","region":"au"}`, "read by ../app@dev (app@dev): dbIp, region",
		"steier destroy refuses while 1 other stack(s) read this one")
	s.app.want(0, []string{"status"}, "reads ../core@dev (core@dev): dbIp, region")
	s.core.write("steier.js", withoutRegion)
	s.core.want(1, []string{"plan"}, "E_HAS_CONSUMERS", "app@dev (../app) uses region")
	s.core.want(1, []string{"apply", "--yes"}, "E_HAS_CONSUMERS")
	// Once app stops reading it, its record names dbIp alone.
	s.app.write("steier.js", app)
	s.app.want(0, []string{"apply", "--yes"}, "converged")
	if c := s.consumers(); !strings.Contains(c, `"dbIp"`) || strings.Contains(c, `"region"`) {
		t.Fatalf("core's consumers are %q", c)
	}
	s.core.want(0, []string{"apply", "--yes"}, "converged")

	// Two stacks can't read each other.
	s.core.write("steier.js", withoutRegion+`export const web = steier.outputs("../app", { stage: steier.stage }).db
`)
	s.core.want(1, []string{"plan"}, "E_STACK_CYCLE at steier.js:4", "core@dev reads app@dev, which reads core@dev")
	s.core.write("steier.js", withoutRegion)

	// core can't be destroyed while app reads it, and app's destroy
	// releases it.
	s.core.want(1, []string{"destroy", "--yes"}, "E_HAS_CONSUMERS", "app@dev (../app) read this stack's outputs")
	s.app.want(0, []string{"destroy", "--yes"}, "destroyed")
	if c := s.consumers(); c != "" {
		t.Errorf("app's destroy left its record: %s", c)
	}
	s.core.want(0, []string{"destroy", "--yes"}, "destroyed")
	s.app.want(1, []string{"plan"}, "E_STACK_GONE", "nothing is deployed in stage dev of core")

	if strings.Contains(s.app.seen.String()+s.core.seen.String(), "state-secret") {
		t.Fatal("the state token reached the output")
	}
}

// TestStackOutputsAcrossStages reads another stage of the same project
// with ".".
func TestStackOutputsAcrossStages(t *testing.T) {
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "solo"), journals: t.TempDir()}
	e.want(0, []string{"init"}, "initialized project solo")
	e.want(0, []string{"stage", "new", "prod"}, "created stage prod")
	e.write("steier.js", `export const name = "solo-" + steier.stage
export const peer = steier.stage === "dev" ? steier.outputs(".", { stage: "prod" }).name : null
`)
	e.want(1, []string{"plan"}, "E_STACK_GONE", "nothing is deployed in stage prod of solo")
	e.want(0, []string{"apply", "--stage", "prod"}, `"peer":null`)
	e.want(0, []string{"plan"}, "reads .@prod: name", `"peer":"solo-prod"`)
	e.want(0, []string{"apply"}, `"peer":"solo-prod"`)
	e.want(0, []string{"status", "--stage", "prod"}, "read by .@dev (solo@dev): name")
	e.want(1, []string{"destroy", "--stage", "prod"}, "E_HAS_CONSUMERS", "solo@dev (.) read this stack's outputs")
	e.want(1, []string{"stage", "rm", "prod"}, "E_HAS_CONSUMERS", "solo@dev (.) read stage prod")

	e.write("steier.js", `export const name = steier.outputs(".", { stage: steier.stage }).name
`)
	e.want(1, []string{"plan"}, "E_STACK_CYCLE", "solo@dev reads its own outputs")

	// Removing dev removes its record from prod.
	e.want(0, []string{"stage", "rm", "dev"}, "removed stage dev")
	if st := e.read(".steier/stages/prod/state.json"); strings.Contains(st, `"consumers"`) {
		t.Errorf("stage rm dev left its record in prod:\n%s", st)
	}
	e.want(0, []string{"destroy", "--stage", "prod"}, "destroyed")
}

// TestSecretOutputsStayInTheirStack: an output that holds a secret handle
// is recorded as the handle, and another stack reading it is
// E_SECRET_OUTPUT. Its other outputs read as usual.
func TestSecretOutputsStayInTheirStack(t *testing.T) {
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "solo"), journals: t.TempDir(),
		env: []string{"STEIER_SECRET_DB=s3cr3t-value"}}
	e.want(0, []string{"init"}, "initialized project solo")
	e.want(0, []string{"stage", "new", "prod"}, "created stage prod")
	e.write("steier.js", `export const name = "solo-" + steier.stage
export const dbUrl = steier.stage === "prod" ? `+"`postgres://app:${steier.secret(\"db\")}@db/app`"+` : steier.outputs(".", { stage: "prod" }).name
`)
	e.want(0, []string{"apply", "--stage", "prod"}, "converged")
	if st := e.read(".steier/stages/prod/state.json"); !strings.Contains(st, `"$secret": "secret:db"`) || strings.Contains(st, "s3cr3t-value") {
		t.Fatalf("prod's state should hold the handle and never the value:\n%s", st)
	}
	e.want(0, []string{"apply"}, `"dbUrl":"solo-prod"`)
	e.write("steier.js", `export const name = "solo-" + steier.stage
export const dbUrl = steier.stage === "prod" ? `+"`postgres://app:${steier.secret(\"db\")}@db/app`"+` : steier.outputs(".", { stage: "prod" }).dbUrl
`)
	e.want(1, []string{"plan"}, "E_SECRET_OUTPUT at steier.js:2", "output dbUrl of .@prod holds a secret handle")
	if strings.Contains(e.seen.String(), "s3cr3t-value") {
		t.Fatal("the secret's value reached the output")
	}
}
