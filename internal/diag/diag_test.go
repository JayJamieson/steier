// SPDX-License-Identifier: MIT

package diag

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

var update = flag.Bool("update", false, "rewrite the Errors section of docs/reference.md")

var codeToken = regexp.MustCompile(`\bE_[A-Z][A-Z0-9_]*\b`)

// emitted finds every E_ code in steier's source: the Go, JavaScript and
// JSON files of internal, cmd and providers, tests and comments left out.
// The fake provider and the fake Slicer daemon stand in for providers in
// tests, and the catalog is what is checked.
func emitted(t *testing.T) map[string]string {
	t.Helper()
	skip := map[string]bool{"internal/fakeprovider": true, "internal/slicertest": true, "internal/diag/catalog.go": true}
	out := map[string]string{}
	for _, root := range []string{"internal", "cmd", "providers"} {
		err := filepath.WalkDir(filepath.Join("..", "..", root), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(filepath.Join("..", ".."), p)
			rel = filepath.ToSlash(rel)
			if skip[rel] {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if d.IsDir() || strings.HasSuffix(p, "_test.go") || (ext != ".go" && ext != ".js" && ext != ".json") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for n, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				for _, c := range codeToken.FindAllString(line, -1) {
					if _, ok := out[c]; !ok {
						out[c] = rel + ":" + strconv.Itoa(n+1)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestEveryCodeHasAnEntry fails when the source emits a code the catalog
// lacks, so a new code comes with its meaning and its fix, and when the
// catalog holds a code nothing emits.
func TestEveryCodeHasAnEntry(t *testing.T) {
	found := emitted(t)
	var missing []string
	for c, at := range found {
		if _, ok := Lookup(c); !ok {
			missing = append(missing, c+" ("+at+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("codes with no catalog entry in internal/diag/catalog.go: %s", strings.Join(missing, ", "))
	}
	for _, e := range catalog {
		if _, ok := found[e.Code]; !ok {
			t.Errorf("the catalog has %s, which nothing emits", e.Code)
		}
		if e.When == "" || e.Fix == "" {
			t.Errorf("%s has no meaning or no fix", e.Code)
		}
	}
}

// section is the Errors section of the reference, made from the catalog.
func section() string {
	return "## Errors\n\n" +
		"Every error steier reports is `{ code, at, message, fix }`. `at` is the file and line of the program or of a provider's components, from the project, where there is one, and `fix` is the next step: the command to run or the change to make. `plan --json` and `apply --json` list them as `diagnostics`, and a terminal prints the fix under the message. A fix below names the stage the command ran for as `<stage>`. A site that knows a better fix, such as the name nearest a misspelt one, or the ID to adopt that a provider gives, says it in place of the one here.\n\n" +
		Table("") +
		"\nThe Slicer provider's own codes, besides steier's `E_NOT_FOUND`, `E_OWNED` and `E_RESOURCE_GONE`:\n\n" +
		Table("slicer")
}

// TestReferenceMatches checks docs/reference.md's Errors section against
// the catalog. go test ./internal/diag -update rewrites it.
func TestReferenceMatches(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "reference.md")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	start := strings.Index(doc, "\n## Errors\n")
	if start < 0 {
		t.Fatal("docs/reference.md has no ## Errors section")
	}
	start++
	end := strings.Index(doc[start+1:], "\n## ")
	if end < 0 {
		end = len(doc)
	} else {
		end += start + 2
	}
	want := section() + "\n"
	if *update {
		if err := os.WriteFile(path, []byte(doc[:start]+want+doc[end:]), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got := doc[start:end]; got != want {
		t.Errorf("the Errors section of docs/reference.md is not the catalog's. Run go test ./internal/diag -update. It is:\n%s\nand the catalog makes:\n%s", got, want)
	}
}

func TestFromErrorCarriesItsPlace(t *testing.T) {
	err := provider.WithAt(provider.Errorf("E_IMPORT", "steier.js:4:1: there is no module network.js in the project"), "steier.js:4:1")
	d := FromError(err, Context{})
	if d.Code != "E_IMPORT" || d.At != "steier.js:4" || d.Message != "steier.js:4:1: there is no module network.js in the project" {
		t.Errorf("FromError = %+v", d)
	}
	if d := FromError(errors.New("no steier.js"), Context{}); d.Code != Unknown || d.At != "" {
		t.Errorf("FromError of a bare error = %+v", d)
	}
}
