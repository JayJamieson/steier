// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/fakeprovider"
	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
)

// openFake opens the in-memory Go provider for any folder, which is how these
// tests prove the engine needs nothing but the provider interface.
func openFake(dir string) (provider.Provider, error) { return fakeprovider.New(), nil }

func planDir(t *testing.T, files map[string]string, stage string) *Plan {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	e := &Engine{Rewriter: rw, Open: openFake}
	proj, err := e.Load(ctx, dir, stage)
	if err != nil {
		t.Fatal(err)
	}
	return e.Plan(ctx, proj, nil, NewLookups())
}

func TestStageAndAssets(t *testing.T) {
	leakcheck.Check(t)
	pl := planDir(t, map[string]string{
		"steier.js": `const fake = steier.provider("./fake")
const a = steier.asset("files/a.txt")
fake.dns.Record("r", { name: steier.stage, value: a.hash })
`,
		"files/a.txt": "hello\n",
	}, "prod")
	if !pl.Pass.Complete() || len(pl.Pass.Decls) != 1 {
		t.Fatalf("pass = %+v", pl.Pass)
	}
	want := `{"name":"prod","value":"5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"}`
	if got := string(pl.Pass.Decls[0].Props); got != want {
		t.Errorf("props = %s, want %s", got, want)
	}
}

func TestRuleBreaksStopThePass(t *testing.T) {
	leakcheck.Check(t)
	for src, code := range map[string]string{
		`steier.asset("missing.txt")`: "E_ASSET_MISSING",
		`export default [1]`:          "E_OUTPUTS",
		`export default "x"`:          "E_OUTPUTS",
		`export default new Map()`:    "E_OUTPUTS",
		`export default steier.provider("./fake").s3.Bucket("b", {})`:                                                                   "E_OUTPUTS",
		`export const a = 1; export default { a: 2 }`:                                                                                   "E_OUTPUTS",
		`export const a = 1; export default { b: 2 }`:                                                                                   "",
		`steier.provider("./fake").s3.Bucket("b", { nme: 1 })`:                                                                          "E_UNKNOWN_PROP",
		`steier.provider("./fake").s3.Nope("b", {})`:                                                                                    "E_UNKNOWN_TYPE",
		`steier.provider("./fake", { regon: "x" })`:                                                                                     "E_UNKNOWN_PROP",
		`steier.provider("./fake", { apiKey: "literal" })`:                                                                              "E_SECRET_LITERAL",
		`steier.provider("./fake", { region: steier.secret("r") })`:                                                                     "E_SECRET_LEAK",
		`steier.provider("./fake", { region: "x", apiKey: steier.secret("k") })`:                                                        "",
		`steier.provider("./fake").s3.Bucket("b", {}, "protect")`:                                                                       "E_OPTION",
		`steier.provider("./fake").s3.Bucket("b", {}, [])`:                                                                              "E_OPTION",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.s3.Bucket("b", {}, a)`:                                  "E_OPTION",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.s3.Bucket("b", {}, { dependsOn: [a.arn] })`:             "E_OPTION",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.s3.Bucket("b", {}, { dependsOn: [a], x: undefined })`:   "E_OPTION",
		`steier.provider("./fake").dns.Record("r", { name: "r", value: undefined })`:                                                    "E_MISSING_PROP",
		`steier.provider("./fake").s3.Bucket("b", { name: undefined })`:                                                                 "",
		`steier.provider("./fake").lambda.Function("f", { policy: "{}" })`:                                                              "",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.lambda.Function("f", { policy: { arn: a.arn } })`:       "",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.lambda.Function("f", { policy: ` + "`${a.arn}`" + ` })`: "",
		`steier.provider("./fake").s3.Bucket("b", { name: null })`:                                                                      "E_PROP_TYPE",
		`steier.provider("./fake").s3.Bucket("b", { name: 1 })`:                                                                         "E_PROP_TYPE",
		`steier.provider("./fake").s3.Bucket("b", { tags: {} })`:                                                                        "E_PROP_TYPE",
		`steier.provider("./fake").lambda.Function("f", { env: [] })`:                                                                   "E_PROP_TYPE",
		`steier.provider("./fake").lambda.Function("f", { size: ` + "`${1}`" + ` })`:                                                    "E_PROP_TYPE",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", { name: "x" }); f.lambda.Function("f", { size: a.name })`:      "E_PROP_TYPE",
		`const f = steier.provider("./fake"); const a = f.s3.Bucket("a", {}); f.s3.Bucket("b", { name: a.port > 1 })`:                   "E_PROP_TYPE",
	} {
		pl := planDir(t, map[string]string{"steier.js": src}, "dev")
		if st := pl.Pass.Stop; code == "" && st != nil || code != "" && (st == nil || st.Code != code) {
			t.Errorf("%s: stop = %+v, want %s", src, st, code)
		}
	}
}

func TestLoadNeedsAnEntryFile(t *testing.T) {
	e := &Engine{Open: openFake}
	if _, err := e.Load(context.Background(), t.TempDir(), "dev"); err == nil || !strings.Contains(err.Error(), "steier init") {
		t.Errorf("Load of an empty dir = %v", err)
	}
}

func TestPassWithoutAssumptionsAnswersNothing(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	src := `const fake = steier.provider("./fake")
const b = fake.s3.Bucket("b", {})
if (b.region === "x") fake.dns.Record("r", { name: "r", value: "1" })
`
	if err := os.WriteFile(filepath.Join(dir, "steier.js"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	e := &Engine{Rewriter: rw, Open: openFake}
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	p := e.Pass(ctx, proj, nil, nil, NewLookups())
	if p.Err != nil || p.Stop == nil || p.Stop.Kind != StopBoolean {
		t.Errorf("a pass with nil assumptions = %+v, want a boolean cut", p)
	}
}

func TestProviderFolders(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(`import "./lib/a.js"
steier.provider("./p").dns.Record("top", { name: "t", value: "1" })
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "lib", "a.js"), []byte(`steier.provider("../p").dns.Record("lib", { name: "l", value: "1" })
`), 0o644)
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	var opened []string
	e := &Engine{Rewriter: rw, Open: func(d string) (provider.Provider, error) {
		opened = append(opened, d)
		return fakeprovider.New(), nil
	}}
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != filepath.Join(dir, "p") {
		t.Errorf("opened %v, want the one folder both files name", opened)
	}
	p := e.Plan(ctx, proj, nil, NewLookups()).Pass
	if !p.Complete() || len(p.Decls) != 2 {
		t.Errorf("pass = %+v", p)
	}

	_ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(`const f = steier.provider; f("./p")`), 0o644)
	_ = os.Remove(filepath.Join(dir, "lib", "a.js"))
	proj, _ = e.Load(ctx, dir, "dev")
	if st := e.Plan(ctx, proj, nil, NewLookups()).Pass.Stop; st == nil || st.Code != "E_PROGRAM" {
		t.Errorf("an indirect steier.provider call = %+v", st)
	}

	e.Open = func(d string) (provider.Provider, error) { return nil, os.ErrNotExist }
	_ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(`steier.provider("./missing")`), 0o644)
	if _, err := e.Load(ctx, dir, "dev"); err == nil || !strings.Contains(err.Error(), "steier.js:1:1: provider ./missing") {
		t.Errorf("a missing provider folder = %v", err)
	}
}

func TestStageSources(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	var opened []string
	e := &Engine{Rewriter: rw, Open: func(d string) (provider.Provider, error) {
		opened = append(opened, d)
		return fakeprovider.New(), nil
	}}
	write := func(src string) { _ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(src), 0o644) }

	write(`const src = steier.stage === "prod" ? "./p-prod" : "./p-dev"
steier.provider(src).dns.Record("r", { name: "r", value: "1" })
`)
	for _, stage := range []string{"prod", "dev"} {
		opened = nil
		proj, err := e.Load(ctx, dir, stage)
		if err != nil {
			t.Fatal(err)
		}
		if len(opened) != 1 || opened[0] != filepath.Join(dir, "p-"+stage) {
			t.Errorf("%s opened %v", stage, opened)
		}
		if p := e.Plan(ctx, proj, nil, NewLookups()).Pass; !p.Complete() || len(p.Decls) != 1 {
			t.Errorf("%s: pass = %+v", stage, p)
		}
	}

	// A source another stage names is checked in this one too.
	write(`steier.provider(steier.stage === "prod" ? "aws" : "./p-dev")`)
	if _, err := e.Load(ctx, dir, "dev"); provider.Code(err) != "E_PROVIDER_SOURCE" || !strings.Contains(err.Error(), "steier.js:1:1") {
		t.Errorf("a bad source in another stage = %v", err)
	}
	write(`steier.provider("github.com/acme/infra/p@v1")`)
	if _, err := e.Load(ctx, dir, "dev"); provider.Code(err) != "E_PROVIDER_UNLOCKED" {
		t.Errorf("a remote source with no pin = %v", err)
	}
}

func TestTwoVersionsOfAProviderConflict(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	e := &Engine{Rewriter: rw, Open: openFake}
	// Both folders hold a provider named fake. One stage may name either,
	// but not both.
	_ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(`steier.provider("./fake-a")
steier.provider(steier.stage === "prod" ? "./fake-a" : "./fake-b")
`), 0o644)
	if _, err := e.Load(ctx, dir, "prod"); err != nil {
		t.Errorf("one version in prod = %v", err)
	}
	_, err = e.Load(ctx, dir, "dev")
	if provider.Code(err) != "E_PROVIDER_VERSION_CONFLICT" || !strings.Contains(err.Error(), "steier.js:2:1") || !strings.Contains(err.Error(), "./fake-a and ./fake-b") || !strings.Contains(err.Error(), "steier.js:1:1 names the other") {
		t.Errorf("two versions in dev = %v", err)
	}

	// Two refs of one repository are two versions too, and one ref named
	// in two files is one.
	e.Remote = pinnedAt{}
	_ = os.WriteFile(filepath.Join(dir, "steier.js"), []byte(`import "./lib.js"
steier.provider("github.com/acme/fake@v1")
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "lib.js"), []byte(`steier.provider("github.com/acme/fake@v1")`), 0o644)
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil || proj.Providers.Origin("fake").Source != "github.com/acme/fake@v1" {
		t.Fatalf("one ref in two files = %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "lib.js"), []byte(`steier.provider("github.com/acme/fake@v2")`), 0o644)
	if _, err := e.Load(ctx, dir, "dev"); provider.Code(err) != "E_PROVIDER_VERSION_CONFLICT" || !strings.Contains(err.Error(), "steier.js:2:1") || !strings.Contains(err.Error(), "lib.js:1:1 names the other") {
		t.Errorf("two refs = %v", err)
	}
}

// pinnedAt pins every remote source to a commit named after its ref.
type pinnedAt struct{}

func (pinnedAt) Locate(ctx context.Context, src provider.Source) (string, provider.Origin, error) {
	return "/cache/" + src.Ref, provider.Origin{Source: src.String(), Commit: "commit-" + src.Ref, SHA256: "sum-" + src.Ref}, nil
}

// misfit is the fake with a read that returns what its schema's result
// does not describe.
type misfit struct{ *fakeprovider.Provider }

func (misfit) Read(ctx context.Context, req provider.ReadRequest) (json.RawMessage, error) {
	return json.RawMessage(`{"arn":"arn:x","region":1}`), nil
}

// TestReadResultMustFitItsSchema: the planner typed a pending result by
// the schema, so a result served that does not fit it fails the read.
func TestReadResultMustFitItsSchema(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	src := `const found = steier.provider("./fake").s3.findBucket({ name: "logs" })` + "\n"
	if err := os.WriteFile(filepath.Join(dir, EntryFile), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	e := &Engine{Rewriter: rw, Open: func(string) (provider.Provider, error) { return misfit{fakeprovider.New()}, nil }}
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	st := e.Plan(ctx, proj, nil, NewLookups()).Pass.Stop
	if st == nil || st.Code != "E_READ" || st.At != "steier.js:1" || st.Message != "fake.s3.findBucket returned a result its schema does not describe: result.region is a number, and the schema says string" {
		t.Errorf("stop = %+v", st)
	}
}

// TestProgramImports checks that a module the program imports, from its
// entry on, is a file of the project, and that a file nothing imports may
// import anything.
func TestProgramImports(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	e := &Engine{Rewriter: rw, Open: openFake}
	for _, c := range []struct {
		files   map[string]string
		at, msg string
	}{
		{map[string]string{"steier.js": "// network\n\n\nimport { cidr } from \"./network.js\"\n"}, "steier.js:4", `steier.js:4:1: ./network.js is not a module of the program: the project has no network.js`},
		{map[string]string{"steier.js": `import { f } from "./lib/a.js"`, "lib/a.js": "\nexport * from \"./gone.js\"\n"}, "lib/a.js:2", `lib/a.js:2:1: ./gone.js is not a module of the program: the project has no lib/gone.js`},
		{map[string]string{"steier.js": `import "../outside.js"`}, "steier.js:1", `../outside.js is not a module of the program`},
		{map[string]string{"steier.js": `import "./out/x.js"`, "out/x.js": ``}, "steier.js:1", `./out/x.js is not a module of the program`},
		{map[string]string{"steier.js": `import _ from "lodash"`}, "steier.js:1", `lodash is not a file of the project`},
		{map[string]string{"steier.js": `import "./lib/a.js"`, "lib/a.js": ``, "scripts/build.js": `import { build } from "vite"; import "./gone.js"`}, "", ""},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, c.files)
		_, err := e.Load(ctx, dir, "dev")
		if c.at == "" {
			if err != nil {
				t.Errorf("%v: %v", c.files, err)
			}
			continue
		}
		if provider.Code(err) != "E_IMPORT" || provider.At(err) != c.at || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%v: err = %v (%s at %s), want E_IMPORT at %s %q", c.files, err, provider.Code(err), provider.At(err), c.at, c.msg)
		}
	}
}
