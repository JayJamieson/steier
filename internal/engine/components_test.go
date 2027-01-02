// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
)

const siteSchema = `{"name":"site","types":{"page.Page":{"props":{"title":{"type":"string"}},"outputs":{"url":{"type":"string"}}}}}`

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// at is a folder a remote source is pinned to.
type at string

func (d at) Locate(ctx context.Context, src provider.Source) (string, provider.Origin, error) {
	return string(d), provider.Origin{Source: src.String(), Commit: "c1", SHA256: "s1"}, nil
}

// TestComponentLocations shows that a component's declarations and errors
// name its file by the source of a provider outside the project, as they
// name a folder of the project by its path.
func TestComponentLocations(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	cache := t.TempDir()
	writeFiles(t, cache, map[string]string{
		"schema.json": siteSchema,
		"components.js": `export function StaticSite(id, { title }, self) {
  self.page.Page("page", { title })
  if (title === "bad") title.slice(0)
  self.page.Page("other", { nope: 1 })
}
`,
	})
	dir := t.TempDir()
	e := &Engine{Rewriter: rw, Open: openScenario(openFake), Remote: at(cache)}
	for src, prefix := range map[string]string{
		"github.com/acme/infra/site@v1": "github.com/acme/infra/site@v1/",
		"https://example.com/site.tgz":  "https://example.com/site.tgz/",
	} {
		writeFiles(t, dir, map[string]string{"steier.js": `steier.provider("` + src + `").StaticSite("blog", { title: "Blog" })`})
		proj, err := e.Load(ctx, dir, "dev")
		if err != nil {
			t.Fatal(err)
		}
		if c := proj.Components["site"]; c.File != prefix+"components.js" || strings.Join(c.Names, ",") != "StaticSite" {
			t.Errorf("components = %+v", c)
		}
		p := e.Plan(ctx, proj, nil, NewLookups()).Pass
		if len(p.Decls) != 1 || p.Decls[0].At != prefix+"components.js:2" || p.Decls[0].Key != "site.page.Page:blog/page" {
			t.Errorf("%s: decls = %+v", src, p.Decls)
		}
		if p.Stop == nil || p.Stop.Code != "E_UNKNOWN_PROP" || p.Stop.At != prefix+"components.js:4" {
			t.Errorf("%s: stop = %+v", src, p.Stop)
		}
	}
	// A folder outside the project is named by its path from it.
	out := filepath.Join(t.TempDir(), "site")
	writeFiles(t, out, map[string]string{"schema.json": siteSchema, "components.js": `export function StaticSite(id, args, self) { self.page.Page("page", {}) }`})
	rel, _ := filepath.Rel(dir, out)
	writeFiles(t, dir, map[string]string{"steier.js": `steier.provider("` + filepath.ToSlash(rel) + `").StaticSite("blog")`})
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if p := e.Plan(ctx, proj, nil, NewLookups()).Pass; !p.Complete() || p.Decls[0].At != filepath.ToSlash(rel)+"/components.js:1" {
		t.Errorf("a folder outside the project: %+v", p)
	}
}

// TestComponentRules covers what a provider's components.js may not do,
// and how a program may not call a component.
var leadingAt = regexp.MustCompile(`^(\S+\.js:\d+):\d+: `)

func TestComponentRules(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	e := &Engine{Rewriter: rw, Open: openScenario(openFake)}
	program := `steier.provider("./site").StaticSite("blog", {})`
	for _, c := range []struct {
		files      map[string]string
		code, want string
	}{
		{map[string]string{"site/components.js": `import x from "lodash"`}, "E_IMPORT", `site/components.js:1:1: lodash is not a module of the provider's folder`},
		{map[string]string{"site/components.js": `export function StaticSite() { import("./x.js") }`}, "E_IMPORT", "site/components.js:1:32: a component imports its modules with import declarations, not import()"},
		{map[string]string{"site/components.js": `export * from "./lib/gone.js"`}, "E_IMPORT", "site/components.js:1:1: provider site has no module lib/gone.js"},
		{map[string]string{"site/components.js": `export { x } from "./a.js"`, "site/a.js": `export { x } from "../steier.js"`}, "E_IMPORT", "site/a.js:1:1: ../steier.js is outside the provider's folder"},
		{map[string]string{"site/components.js": `export default function (id) {}`}, "E_PROVIDER_LOAD", "export it by one"},
		{map[string]string{"site/components.js": `export const then = () => {}`}, "E_PROVIDER_LOAD", "cannot be named then"},
		{map[string]string{"site/components.js": "", "site/schema.json": `{"name":"site"}`, "steier.js": `steier.provider("./site")`}, "", ""},
		{map[string]string{"site/schema.json": `{"name":"site"}`, "steier.js": `steier.provider("./site")`}, "E_PROVIDER_LOAD", "provider site from ./site has no types, no reads and no components.js: it offers nothing"},
		{map[string]string{"steier.js": `import { StaticSite } from "./.providers/site/components.js"`}, "E_IMPORT", "steier.js:1:1: .providers/site/components.js is in a provider folder"},
		{map[string]string{"lib/a.js": `export * from "../site/components.js"`, "steier.js": `import "./lib/a.js"`, "site/components.js": `export function StaticSite() {}`}, "E_IMPORT", "lib/a.js:1:1: site/components.js is in a provider folder, not a module of the program"},
	} {
		dir := t.TempDir()
		files := map[string]string{"steier.js": program, "site/schema.json": siteSchema}
		for k, v := range c.files {
			files[k] = v
		}
		writeFiles(t, dir, files)
		_, err := e.Load(ctx, dir, "dev")
		if c.code == "" {
			if err != nil {
				t.Errorf("%v: %v", c.files, err)
			}
			continue
		}
		if provider.Code(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want %s %q", c.files, err, c.code, c.want)
		}
		// An error that leads with its place carries the file and line as
		// its at.
		if m := leadingAt.FindStringSubmatch(c.want); m != nil && provider.At(err) != m[1] {
			t.Errorf("%v: at = %q, want %q", c.files, provider.At(err), m[1])
		}
	}

	for _, c := range []struct {
		components, program string
		code, at, want      string
	}{
		{`export const StaticSite = 1`, program, "E_PROVIDER_LOAD", "site/components.js", "StaticSite of provider site is not a function"},
		{`export function StaticSite(id, args, self) {}`, `const s = steier.provider("./site"); s.StaticSite(s.page.Page("p", {}).url, {})`, "E_ID_DERIVED", "steier.js:1", "the ID of site.StaticSite is built from a resource output"},
		{`export function StaticSite(id, args, self) {}`, `steier.provider("./site").StaticSite(1, {})`, "E_PROGRAM", "steier.js:1", "is a string"},
		{`export function StaticSite(id, args, self) {}`, `steier.provider("./site").StaticSite("a", {}, {})`, "E_PROGRAM", "steier.js:1", "takes an ID and one object of arguments"},
		{`export function StaticSite(id, args, self) { const f = steier.provider; f("./x") }`, program, "E_PROGRAM", "site/components.js:1", "call steier.provider directly"},
		{`export function StaticSite(id, args, self) { self.Other("x", {}) }`, program, "E_UNKNOWN_TYPE", "site/components.js:1", "site has no type, read or component Other"},
		{"export function StaticSite(id, args, self) {\n  return args.nope.title\n}", program, "E_PROGRAM", "site/components.js:2", "TypeError"},
		{`export function StaticSite(id, args, self) { self.page.count() }`, program, "E_PROVIDER_NEEDS_CONFIG", "site/components.js:1", "site.page.count needs config url"},
	} {
		dir := t.TempDir()
		schema := siteSchema
		if strings.Contains(c.components, "count") {
			schema = `{"name":"site","config":{"url":{"type":"string","required":true}},"types":{},"reads":{"page.count":{}}}`
		}
		writeFiles(t, dir, map[string]string{"steier.js": c.program, "site/schema.json": schema, "site/components.js": c.components})
		proj, err := e.Load(ctx, dir, "dev")
		if err != nil {
			t.Fatal(err)
		}
		st := e.Plan(ctx, proj, nil, NewLookups()).Pass.Stop
		if st == nil || st.Code != c.code || st.At != c.at || !strings.Contains(st.Message, c.want) {
			t.Errorf("%s / %s: stop = %+v, want %s at %s %q", c.components, c.program, st, c.code, c.at, c.want)
		}
	}
}
