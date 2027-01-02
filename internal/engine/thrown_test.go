// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
)

// TestStackAt reads stacks as ajar v0.3.0 reports them.
func TestStackAt(t *testing.T) {
	mounts := map[string]string{".providers/site/": "providers/site/"}
	for stack, want := range map[string]string{
		"ReferenceError: regions is not defined\n    at steier.js:6:15":                                                      "steier.js:6",
		"ReferenceError: nope is not defined\n    at g (lib/a.js:4:23)\n    at steier.js:3:1":                                "lib/a.js:4",
		"SyntaxError: unexpected character 'x' in JSON at position 1\n    at JSON.parse (<anonymous>)\n    at steier.js:2:6": "steier.js:2",
		"Error: bad\n    at StaticSite (.providers/site/components.js:2:9)\n    at steier.js:1:27":                           "providers/site/components.js:2",
		"Error: see lib/a.js:3\n    at __entry.js:1:40":                                                                      "",
		"Error: sandbox: module \"network.js\": open network.js: file does not exist":                                        "",
		"": "",
	} {
		if got := stackAt(stack, mounts); got != want {
			t.Errorf("stackAt(%q) = %q, want %q", stack, got, want)
		}
	}
}

// TestThrownIsProgramAtItsLine runs programs that throw through the plan
// sandbox, so a change in how ajar reports a stack fails here.
func TestThrownIsProgramAtItsLine(t *testing.T) {
	leakcheck.Check(t)
	for _, c := range []struct {
		files   map[string]string
		at, msg string
	}{
		{map[string]string{"steier.js": "const fake = steier.provider(\"./fake\")\n\n\nconst b = fake.s3.Bucket(\"b\", {})\n\nconst zones = regions.map((r) => r + \"a\")\n"}, "steier.js:6", "ReferenceError: regions is not defined"},
		{map[string]string{"steier.js": "import { f } from \"./lib/a.js\"\n\nf()\n", "lib/a.js": "export function f() {\n  return g()\n}\nfunction g() { return nope.x }\n"}, "lib/a.js:4", "ReferenceError: nope is not defined"},
		{map[string]string{"steier.js": "import { f } from \"./lib/a.js\"\n", "lib/a.js": "\n\nexport const f = nope.x\n"}, "lib/a.js:3", "ReferenceError: nope is not defined"},
		{map[string]string{"steier.js": "const s = `a\n${1}\nb`\nJSON.parse(\"{x\")\n"}, "steier.js:4", "SyntaxError: unexpected character 'x' in JSON at position 1"},
		{map[string]string{"steier.js": "\nthrow \"boom\"\n"}, "", "uncaught boom"},
	} {
		pl := planDir(t, c.files, "dev")
		st := pl.Pass.Stop
		if pl.Pass.Err != nil || st == nil || st.Code != "E_PROGRAM" || st.At != c.at || !strings.Contains(st.Message, c.msg) {
			t.Errorf("%v: stop = %+v, err = %v, want E_PROGRAM at %q %q", c.files, st, pl.Pass.Err, c.at, c.msg)
		}
	}
}
