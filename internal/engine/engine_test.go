// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/fakeprovider"
	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
)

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
	reg := provider.NewRegistry()
	reg.Register("fake", fakeprovider.New())
	e := &Engine{Rewriter: rw, Providers: reg}
	proj, err := e.Load(ctx, dir, stage)
	if err != nil {
		t.Fatal(err)
	}
	return e.Plan(ctx, proj, nil, NewLookups(), nil)
}

func TestStageAndAssets(t *testing.T) {
	leakcheck.Check(t)
	pl := planDir(t, map[string]string{
		"steier.js": `const fake = steier.provider("fake")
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
		`steier.asset("missing.txt")`:                        "E_ASSET_MISSING",
		`steier.provider("nope")`:                            "E_UNKNOWN_PROVIDER",
		`steier.provider("fake").s3.Bucket("b", { nme: 1 })`: "E_UNKNOWN_PROP",
		`steier.provider("fake").s3.Nope("b", {})`:           "E_UNKNOWN_TYPE",
	} {
		pl := planDir(t, map[string]string{"steier.js": src}, "dev")
		if st := pl.Pass.Stop; st == nil || st.Code != code {
			t.Errorf("%s: stop = %+v, want %s", src, st, code)
		}
	}
}

func TestLoadNeedsAnEntryFile(t *testing.T) {
	e := &Engine{Providers: provider.NewRegistry()}
	if _, err := e.Load(context.Background(), t.TempDir(), "dev"); err == nil || !strings.Contains(err.Error(), "steier init") {
		t.Errorf("Load of an empty dir = %v", err)
	}
}

func TestPassWithoutAssumptionsAnswersNothing(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	dir := t.TempDir()
	src := `const fake = steier.provider("fake")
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
	reg := provider.NewRegistry()
	reg.Register("fake", fakeprovider.New())
	e := &Engine{Rewriter: rw, Providers: reg}
	proj, err := e.Load(ctx, dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	p := e.Pass(ctx, proj, nil, nil, NewLookups())
	if p.Err != nil || p.Stop == nil || p.Stop.Kind != StopBoolean {
		t.Errorf("a pass with nil assumptions = %+v, want a boolean cut", p)
	}
}
