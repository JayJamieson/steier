// SPDX-License-Identifier: MIT

package rewrite

import (
	"context"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

func TestRewrite(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	r, err := New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })

	res, err := r.Rewrite(ctx, "if (a === 1) x = `v${b}`\n", "steier.js")
	if err != nil {
		t.Fatal(err)
	}
	want := `if (__d.test(__d.op("===", a, 1, "steier.js:1:5"), "steier.js:1:5")) x = __d.tpl(["v",""], [b], "steier.js:1:18")` + "\n"
	if res.Code != want || res.Edits != 3 {
		t.Errorf("Rewrite =\n%s (%d edits)\nwant\n%s (3 edits)", res.Code, res.Edits, want)
	}

	// A copy of one value asks the prelude. One with members of its own,
	// or two spreads, stays an object literal.
	for src, want := range map[string]string{
		"const c = { ...a.b, }":           "const c = __d.copy(a.b)",
		"const c = { ...{ ...x } }":       "const c = __d.copy(__d.copy(x))",
		"const c = { ...a, d: 1 }":        "const c = { ...a, d: 1 }",
		"const { ...c } = { ...a, ...b }": "const { ...c } = { ...a, ...b }",
	} {
		res, err := r.Rewrite(ctx, src, "steier.js")
		if err != nil {
			t.Fatal(err)
		}
		if res.Code != want {
			t.Errorf("Rewrite(%s) = %s, want %s", src, res.Code, want)
		}
	}

	if _, err := r.Rewrite(ctx, "if (", "bad.js"); err == nil || !strings.Contains(err.Error(), "bad.js") {
		t.Errorf("a syntax error should fail naming the file, got %v", err)
	}
}

func TestProviderCalls(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	r, err := New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })

	res, err := r.Rewrite(ctx, `const s = steier.provider("./providers/slicer", { group: "vm" + x })`, "lib/a.js")
	if err != nil {
		t.Fatal(err)
	}
	want := `const s = __d.provider("lib/a.js:1:11", { group: __d.op("+", "vm", x, "lib/a.js:1:58") })`
	if res.Code != want || len(res.Providers) != 1 || res.Providers[0].At != "lib/a.js:1:11" || res.Providers[0].Source.In("dev") != "./providers/slicer" {
		t.Errorf("Rewrite = %s %+v", res.Code, res.Providers)
	}

	// A conditional on the stage and a top-level const are read without
	// running the program.
	src := `const remote = "github.com/acme/infra/notes@v1"
export const local = steier.stage !== "prod" && steier.stage !== "staging" ? "./notes" : (remote)
const a = steier.provider(steier.stage === "prod" ? remote : "./notes")
const b = steier.provider(local, {})
`
	res, err = r.Rewrite(ctx, src, "steier.js")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Providers) != 2 || !strings.Contains(res.Code, `const a = __d.provider("steier.js:3:11")`) || !strings.Contains(res.Code, `__d.provider("steier.js:4:11", {})`) {
		t.Fatalf("Rewrite = %s %+v", res.Code, res.Providers)
	}
	for _, c := range []struct {
		ref          int
		stage, wants string
	}{{0, "prod", "github.com/acme/infra/notes@v1"}, {0, "dev", "./notes"}, {1, "prod", "github.com/acme/infra/notes@v1"}, {1, "staging", "github.com/acme/infra/notes@v1"}, {1, "dev", "./notes"}} {
		if got := res.Providers[c.ref].Source.In(c.stage); got != c.wants {
			t.Errorf("call %d in %s names %q, want %q", c.ref, c.stage, got, c.wants)
		}
	}
	if v := res.Providers[1].Source.Values(); len(v) != 2 || v[0] != "./notes" {
		t.Errorf("Values = %v", v)
	}

	for src, msg := range map[string]string{
		`steier.provider(name)`:                                                       "not a const at the top of this file",
		`steier.provider()`:                                                           "written out where it is called",
		`steier.provider("./a", {}, "x")`:                                             "a source and a config",
		`steier.provider("./" + x)`:                                                   "written out where it is called",
		`steier.provider(x ? "./a" : "./b")`:                                          "may test only steier.stage",
		`steier.provider(steier.stage === y ? "./a" : "./b")`:                         "may test only steier.stage",
		`steier.provider(steier.stage === "p" ? "./a" : f())`:                         "written out where it is called",
		"steier.provider(`./${x}`)":                                                   "written out where it is called",
		`steier.provider(s); let s = "./a"`:                                           "not a const at the top",
		`steier.provider(s); const s = "./a"; function f(s) {}`:                       "bound more than once",
		`steier.provider(s); const s = steier.stage === "p" ? t : "./a"; const t = s`: "bound to itself",
		`steier.provider(s); const s = t; let t = "./a"`:                              "t is not a const",
		`steier.provider(s); import { s } from "./x.js"`:                              "not a const at the top",
		`steier.provider(s); function f() { const s = "./a" }`:                        "not a const at the top",
		`steier.provider(s); const s = "./a"; try {} catch (s) {}`:                    "bound more than once",
		`steier.provider(s); const s = "./a"; function f({ q: [s2, ...s] }) {}`:       "bound more than once",
	} {
		_, err := r.Rewrite(ctx, src, "steier.js")
		if provider.Code(err) != "E_PROVIDER_SOURCE" || !strings.Contains(err.Error(), msg) || !strings.Contains(err.Error(), "steier.js:1:1") {
			t.Errorf("%s: err = %v, want E_PROVIDER_SOURCE %q", src, err, msg)
		}
	}
}

func TestImportsAndExports(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	r, err := New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })

	src := `import { a } from "./lib/a.js"
export { b as c, d } from "../b.js"
export * from "./all.js"
export * as ns from "./ns.js"
export function Site(id, args, self) {}
export const x = 1, { y, z: [w] } = {}
export class K {}
export default 1
const e = 2
export { e as "quoted" }
import(name)
import("./lazy.js")
`
	res, err := r.Rewrite(ctx, src, "providers/site/components.js")
	if err != nil {
		t.Fatal(err)
	}
	var specs []string
	for _, i := range res.Imports {
		s := i.Spec
		if i.Dynamic {
			s = "import(" + s + ")"
		}
		specs = append(specs, s)
	}
	if got, want := strings.Join(specs, " "), "./lib/a.js ../b.js ./all.js ./ns.js import() import(./lazy.js)"; got != want {
		t.Errorf("imports = %s, want %s", got, want)
	}
	if res.Imports[1].At != "providers/site/components.js:2:1" {
		t.Errorf("the second import is at %s", res.Imports[1].At)
	}
	if got, want := strings.Join(res.Exports, " "), "c d ns Site x y w K default quoted"; got != want {
		t.Errorf("exports = %s, want %s", got, want)
	}
	if len(res.ExportAll) != 1 || res.ExportAll[0] != "./all.js" {
		t.Errorf("exportAll = %v", res.ExportAll)
	}
	if res.DefaultAt != "providers/site/components.js:8:1" {
		t.Errorf("the default export is at %q", res.DefaultAt)
	}
	for src, want := range map[string]string{"const a = 1\nexport { a as default }": "m.js:2:10", "export * as default from \"./x.js\"": "m.js:1:1", "export const a = 1": ""} {
		res, err := r.Rewrite(ctx, src, "m.js")
		if err != nil {
			t.Fatal(err)
		}
		if res.DefaultAt != want {
			t.Errorf("%s: the default export is at %q, want %q", src, res.DefaultAt, want)
		}
	}
}
