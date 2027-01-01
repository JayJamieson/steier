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

	code, edits, err := r.Rewrite(ctx, "if (a === 1) x = `v${b}`\n", "steier.js")
	if err != nil {
		t.Fatal(err)
	}
	want := `if (__d.test(__d.op("===", a, 1, "steier.js:1:5"), "steier.js:1:5")) x = __d.tpl(["v",""], [b], "steier.js:1:18")` + "\n"
	if code != want || edits != 3 {
		t.Errorf("Rewrite =\n%s (%d edits)\nwant\n%s (3 edits)", code, edits, want)
	}

	if _, _, err := r.Rewrite(ctx, "if (", "bad.js"); err == nil || !strings.Contains(err.Error(), "bad.js") {
		t.Errorf("a syntax error should fail naming the file, got %v", err)
	}
}
