// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/pin"
	"github.com/JayJamieson/steier/internal/pintest"
	"github.com/JayJamieson/steier/internal/slicertest"
)

// TestRemoteProvider applies the Slicer provider fetched from a fake of
// GitHub, packed as the tarball GitHub serves, against the fake daemon.
func TestRemoteProvider(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	gh := pintest.NewGitHub(t)
	slicer := pintest.ReadDir(t, filepath.Join("..", "..", "providers", "slicer"))
	repo := map[string]string{"README.md": "providers\n"}
	for name, body := range slicer {
		repo["slicer/"+name] = body
	}
	first := gh.Push("acme/providers", "main", repo)

	cache := t.TempDir()
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "web"), journals: t.TempDir()}
	e.env = []string{pin.CacheEnv + "=" + cache, pin.GitHubAPIEnv + "=" + gh.URL, pin.TokenEnv + "=e2e-gh-token"}
	e.want(0, []string{"init"}, "initialized project web")
	if r := e.run(slicerToken+"\n", "secret", "set", "slicer_token"); r.code != 0 {
		t.Fatalf("secret set slicer_token: %+v", r)
	}
	// A const at the top of the file, bound to a conditional on the stage.
	program := `const source = steier.stage === "local" ? "./providers/slicer" : "github.com/acme/providers/slicer@main"
` + strings.Replace(strings.ReplaceAll(fixture(t, "steier.js"), "__SOCKET__", fake.Socket), `steier.provider("./providers/slicer"`, "steier.provider(source", 1)
	e.write("steier.js", program)
	e.write("files/index.html", fixture(t, "files/index.html"))

	e.want(1, []string{"plan"}, "E_PROVIDER_UNLOCKED", "github.com/acme/providers/slicer@main has no pin in steier.lock: run steier lock")
	e.want(0, []string{"lock"}, "pinned   github.com/acme/providers/slicer@main  slicer at "+first[:12])
	var lock pin.Lock
	if err := json.Unmarshal([]byte(e.read("steier.lock")), &lock); err != nil {
		t.Fatal(err)
	}
	pinned := lock.Providers["github.com/acme/providers/slicer@main"]
	if len(lock.Providers) != 1 || pinned.Commit != first || pinned.Name != "slicer" {
		t.Fatalf("steier.lock = %s", e.read("steier.lock"))
	}
	if gh.Auth()[0] != "Bearer e2e-gh-token" {
		t.Errorf("the GitHub API got Authorization %q", gh.Auth()[0])
	}
	e.want(0, []string{"schema"}, "slicer  github.com/acme/providers/slicer@main at "+first[:12]+", sha256 "+pinned.SHA256[:12], "type  slicer.vm.VM")

	e.want(0, []string{"apply", "--yes"}, "converged", "+   slicer.vm.VM:web  done", "+   slicer.vm.Download:copy  done")
	if n := len(e.rows()); n != 4 {
		t.Fatalf("state has %d rows, want 4", n)
	}
	var st struct {
		Providers map[string]map[string]string `json:"providers"`
	}
	_ = json.Unmarshal([]byte(e.read(".steier/stages/dev/state.json")), &st)
	if o := st.Providers["slicer"]; o["source"] != "github.com/acme/providers/slicer@main" || o["commit"] != first || o["sha256"] != pinned.SHA256 {
		t.Errorf("the state records the provider as %v", o)
	}

	// The branch moves. lock keeps the pin, and a saved plan goes stale
	// once lock --update moves it.
	planFile := filepath.Join(e.dir, "plan.json")
	e.want(0, []string{"plan", "--out", planFile}, "saved to")
	moved := map[string]string{}
	for name, body := range repo {
		moved[name] = body
	}
	moved["slicer/driver.js"] += "\n// v2\n"
	second := gh.Push("acme/providers", "main", moved)
	e.want(0, []string{"lock"}, "kept     github.com/acme/providers/slicer@main  slicer at "+first[:12])
	e.want(0, []string{"apply", "--plan", planFile}, "converged")
	e.want(0, []string{"plan", "--out", planFile}, "saved to")
	e.want(0, []string{"lock", "--update"}, "updated  github.com/acme/providers/slicer@main  slicer at "+second[:12], "was slicer at "+first[:12])
	e.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE")
	e.want(0, []string{"apply", "--yes"}, "converged in 1 round(s)")

	// A fresh checkout has an empty cache: plan fetches the pinned commit
	// and checks its digest, resolving no ref.
	fresh := t.TempDir()
	e.env[0] = pin.CacheEnv + "=" + fresh
	before := len(gh.Auth())
	e.want(0, []string{"plan"}, "0 change(s)")
	if len(gh.Auth()) != before+1 {
		t.Errorf("plan on an empty cache made %d GitHub requests, want the one archive", len(gh.Auth())-before)
	}

	// A cached copy edited by hand fails its digest.
	_ = json.Unmarshal([]byte(e.read("steier.lock")), &lock)
	now := lock.Providers["github.com/acme/providers/slicer@main"]
	if now.Commit != second {
		t.Fatalf("after --update the pin is %+v", now)
	}
	cached := filepath.Join(fresh, "providers", now.SHA256, "driver.js")
	driver, err := os.ReadFile(cached)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(cached, append(driver, "\n// edited in the cache\n"...), 0o644)
	e.want(1, []string{"plan"}, "E_LOCK_MISMATCH", "no longer has the pinned digest")
	_ = os.WriteFile(cached, driver, 0o644)

	// The program drops the provider and lock drops its pin. destroy still
	// reaches it, by the pin the state recorded, fetching it again into an
	// empty cache.
	e.write("steier.js", "export const stage = steier.stage\n")
	e.want(0, []string{"lock"}, "dropped  github.com/acme/providers/slicer@main")
	if strings.Contains(e.read("steier.lock"), "slicer") {
		t.Errorf("steier.lock still pins the dropped source:\n%s", e.read("steier.lock"))
	}
	e.env[0] = pin.CacheEnv + "=" + t.TempDir()
	e.want(0, []string{"destroy", "--yes"}, "-   slicer.vm.VM:web  done", "destroyed")
	if n := len(e.rows()); n != 0 {
		t.Errorf("state holds %d rows after destroy", n)
	}
	if n := len(fake.VMs()); n != 0 {
		t.Errorf("%d VMs live after destroy", n)
	}
}

// TestStackOutputsWithPinnedProviders runs two stacks that fetch the
// Slicer provider by its pin, app reading core's outputs. app's saved plan
// goes stale when its provider's pin moves, and when an output it used
// changes. Each stack keeps its own pin, and destroy reaches each provider
// by the pin its state recorded, into an empty cache.
func TestStackOutputsWithPinnedProviders(t *testing.T) {
	fake := slicertest.Start(t, slicerToken)
	gh := pintest.NewGitHub(t)
	repo := map[string]string{}
	for name, body := range pintest.ReadDir(t, filepath.Join("..", "..", "providers", "slicer")) {
		repo["slicer/"+name] = body
	}
	first := gh.Push("acme/providers", "main", repo)

	bin, root, journals := buildSteier(t), t.TempDir(), t.TempDir()
	env := func() []string {
		return []string{"STEIER_SECRET_SLICER_TOKEN=" + slicerToken, pin.CacheEnv + "=" + t.TempDir(), pin.GitHubAPIEnv + "=" + gh.URL}
	}
	core := &e2e{t: t, bin: bin, dir: filepath.Join(root, "core"), journals: journals, env: env()}
	app := &e2e{t: t, bin: bin, dir: filepath.Join(root, "app"), journals: journals, env: env()}
	head := `const slicer = steier.provider("github.com/acme/providers/slicer@main", { url: "` + fake.Socket + `", token: steier.secret("slicer_token") })
`
	for _, e := range []*e2e{core, app} {
		e.want(0, []string{"init"}, "initialized project")
	}
	coreProgram := head + `const db = slicer.vm.VM("db", { cpus: 1, ramGb: 1 })
export const dbIp = db.ip
export const region = "nz"
`
	core.write("steier.js", coreProgram)
	core.want(0, []string{"lock"}, "pinned   github.com/acme/providers/slicer@main  slicer at "+first[:12])
	core.want(0, []string{"apply", "--yes"}, "converged")

	app.write("steier.js", head+`const core = steier.outputs("../core", { stage: steier.stage })
slicer.vm.VM("web", { cpus: 1, ramGb: 1, tags: ["db=" + core.dbIp] })
export const region = core.region
`)
	app.want(0, []string{"lock"}, "pinned   github.com/acme/providers/slicer@main  slicer at "+first[:12])
	planFile := filepath.Join(t.TempDir(), "plan.json")
	app.want(0, []string{"plan", "--out", planFile}, "reads ../core@dev: dbIp, region", `"tags":["db=192.168.137.2"]`)

	// The provider's branch moves and app follows it: the plan is stale by
	// the pin. core keeps the pin it has.
	moved := map[string]string{}
	for name, body := range repo {
		moved[name] = body
	}
	moved["slicer/driver.js"] += "\n// v2\n"
	second := gh.Push("acme/providers", "main", moved)
	app.want(0, []string{"lock", "--update"}, "updated  github.com/acme/providers/slicer@main  slicer at "+second[:12])
	app.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE")
	app.want(0, []string{"plan", "--out", planFile}, "saved to")

	// core's output changes: the plan is stale by the output.
	core.write("steier.js", strings.Replace(coreProgram, `"nz"`, `"au"`, 1))
	core.want(0, []string{"apply", "--yes"}, "converged")
	app.want(1, []string{"apply", "--plan", planFile}, "E_PLAN_STALE", "output region of ../core@dev changed since the plan")
	app.want(0, []string{"plan", "--out", planFile}, `"region":"au"`)
	app.want(0, []string{"apply", "--plan", planFile}, "converged", `"region":"au"`)

	recorded := func(e *e2e) string {
		var st struct {
			Providers map[string]map[string]string `json:"providers"`
		}
		_ = json.Unmarshal([]byte(e.read(".steier/stages/dev/state.json")), &st)
		return st.Providers["slicer"]["commit"]
	}
	if c, a := recorded(core), recorded(app); c != first || a != second {
		t.Errorf("the states record commits core %s and app %s, want %s and %s", c, a, first, second)
	}

	// core can't be destroyed while app reads it. Each destroy loads its
	// provider by its own recorded pin, fetched into an empty cache.
	core.want(1, []string{"destroy", "--yes"}, "E_HAS_CONSUMERS", "app@dev (../app) read this stack's outputs")
	for _, e := range []*e2e{app, core} {
		e.write("steier.js", "export const stage = steier.stage\n")
		e.want(0, []string{"lock"}, "dropped  github.com/acme/providers/slicer@main")
		e.env = env()
		e.want(0, []string{"destroy", "--yes"}, "destroyed")
	}
	if n := len(fake.VMs()); n != 0 {
		t.Errorf("%d VMs live after both destroys", n)
	}
}
