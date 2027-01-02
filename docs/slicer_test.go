// SPDX-License-Identifier: MIT

package docs

import (
	"os"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/provider"
)

// TestSlicerReference checks slicer.md against the Slicer provider's
// schema.json: each config key, prop, output, read argument and result field
// has a row in its section's table, with the schema's type and flags, and
// the page has no row the schema lacks. It also checks that the page names
// each code the catalog lists for the provider.
func TestSlicerReference(t *testing.T) {
	b, err := os.ReadFile("../providers/slicer/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := provider.ParseSchema(b)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("slicer.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := tables(string(page))

	want := map[string]provider.Fields{"Config": s.Config}
	for name, typ := range s.Types {
		full := s.Name + "." + name
		want[full+" Props"] = typ.Props
		want[full+" Outputs"] = typ.Outputs
	}
	for name, r := range s.Reads {
		full := s.Name + "." + name
		want[full+" Arguments"] = r.Args
		if r.Result != nil {
			want[full+" Result"] = r.Result.Fields
		}
	}
	for table, fields := range want {
		rows := doc[table]
		for _, f := range fields {
			got, ok := rows[f.Name]
			if !ok {
				t.Errorf("slicer.md has no row for %s in %q", f.Name, table)
				continue
			}
			if w := row(f); got != w {
				t.Errorf("slicer.md's row for %s in %q is %q, and schema.json makes it %q", f.Name, table, got, w)
			}
		}
		for name := range rows {
			if _, ok := fields.Get(name); !ok {
				t.Errorf("slicer.md has a row for %s in %q, which schema.json does not have", name, table)
			}
		}
	}
	for table := range doc {
		if _, ok := want[table]; !ok {
			t.Errorf("slicer.md has a table %q that schema.json does not describe", table)
		}
	}
	for _, e := range diag.Entries() {
		if e.Provider == s.Name && !strings.Contains(string(page), "`"+e.Code+"`") {
			t.Errorf("slicer.md does not name %s, a code of the catalog's %s entries", e.Code, s.Name)
		}
	}
}

// row is a field's type and flags as slicer.md writes them.
func row(f provider.Field) string {
	typ := string(f.Type)
	if f.Of != nil {
		typ += " of " + string(f.Of.Type)
	}
	var flags []string
	for _, fl := range []struct {
		on   bool
		name string
	}{{f.Required, "required"}, {f.Replace, "replace"}, {f.Secret, "secret"}, {f.SecretOK, "secretOk"},
		{f.WriteOnly, "writeOnly"}, {f.Echo != "", "echo"}, {f.Stable, "stable"}} {
		if fl.on {
			flags = append(flags, "`"+fl.name+"`")
		}
	}
	return typ + " | " + strings.Join(flags, ", ")
}

// tables reads the field tables of slicer.md, those whose columns start
// with a name, Type and Flags. Each is keyed by the level-2 heading above
// it and the level-3 heading, if any, such as "slicer.vm.VM Props" or
// "Config". A row maps the name in its first column to its type and flags.
func tables(page string) map[string]map[string]string {
	out := map[string]map[string]string{}
	var h2, h3 string
	var rows map[string]string
	for line := range strings.Lines(page) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			rows = nil
		}
		switch {
		case strings.HasPrefix(line, "## "):
			h2, h3 = strings.Trim(line[3:], "` "), ""
		case strings.HasPrefix(line, "### "):
			h3 = line[4:]
		case strings.HasPrefix(line, "|"):
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			switch {
			case len(cells) < 3 || strings.HasPrefix(cells[0], "---"):
			case cells[1] == "Type" && cells[2] == "Flags":
				key := strings.TrimSpace(h2 + " " + h3)
				rows = map[string]string{}
				out[key] = rows
			case rows != nil:
				rows[strings.Trim(cells[0], "`")] = cells[1] + " | " + cells[2]
			}
		}
	}
	return out
}
