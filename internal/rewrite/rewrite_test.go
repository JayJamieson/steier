// SPDX-License-Identifier: MIT

package rewrite

import (
	"context"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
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
	want := `const s = __d.provider("lib/a.js", "./providers/slicer", { group: __d.op("+", "vm", x, "lib/a.js:1:58") })`
	if res.Code != want || len(res.Providers) != 1 || res.Providers[0] != (ProviderRef{"./providers/slicer", "lib/a.js:1:11"}) {
		t.Errorf("Rewrite = %s %+v", res.Code, res.Providers)
	}
	for src, msg := range map[string]string{
		`steier.provider(name)`:           "string literal path",
		`steier.provider("slicer")`:       "must start with ./ or ../",
		`steier.provider("./a", {}, "x")`: "a path and a config",
	} {
		if _, err := r.Rewrite(ctx, src, "steier.js"); err == nil || !strings.Contains(err.Error(), msg) || !strings.Contains(err.Error(), "steier.js:1:1") {
			t.Errorf("%s: err = %v, want %q", src, err, msg)
		}
	}
}
