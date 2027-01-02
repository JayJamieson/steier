// SPDX-License-Identifier: MIT

package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// journal is a provider with only components. Week uses the notes
// instance its caller passes, and calls that provider's own component.
var journal = map[string]string{
	"schema.json": `{ "name": "journal" }` + "\n",
	"components.js": `// SPDX-License-Identifier: MIT

export function Week(id, { notes, days }) {
  return notes.Thread("days", { title: "Week " + id, posts: days })
}
`,
}

// TestExampleComponents applies a program that calls the example notes
// provider's component, and one of a provider with only components, and
// shows that a second apply changes nothing.
func TestExampleComponents(t *testing.T) {
	api := &notesAPI{notes: map[string]map[string]string{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	e := &e2e{t: t, bin: buildSteier(t), dir: filepath.Join(t.TempDir(), "notes"), journals: t.TempDir()}
	e.want(0, []string{"init"}, "initialized project notes")
	if err := os.CopyFS(filepath.Join(e.dir, "providers", "notes"), os.DirFS(filepath.Join("..", "..", "docs", "example-provider", "notes"))); err != nil {
		t.Fatal(err)
	}
	for name, body := range journal {
		e.write("providers/journal/"+name, body)
	}
	if r := e.run("notes-secret\n", "secret", "set", "notes_token"); r.code != 0 {
		t.Fatalf("secret set: %+v", r)
	}
	e.write("steier.js", `const notes = steier.provider("./providers/notes", { url: "`+srv.URL+`", token: steier.secret("notes_token") })
const journal = steier.provider("./providers/journal")
export const launch = notes.Thread("launch", { title: "Launch", posts: ["plan", "go"] })
export const week = journal.Week("w1", { notes, days: ["monday"] })
`)
	e.want(0, []string{"schema"}, "component  notes.Thread", "journal  ./providers/journal", "component  journal.Week")
	e.want(0, []string{"schema", "journal"}, `"components": [`, `"Week"`)
	e.want(0, []string{"schema", "notes.Thread"}, `"file": "providers/notes/components.js"`)
	e.want(0, []string{"plan"},
		"+   notes.note.Note:launch/post-1  (providers/notes/components.js:12)",
		"+   notes.note.Note:launch/index  (providers/notes/components.js:13)",
		"+   notes.note.Note:w1/days/post-1", "+   notes.note.Note:w1/days/index", "5 change(s)")
	e.want(0, []string{"apply", "--yes"}, "converged")

	held := api.held()
	if len(held) != 5 {
		t.Fatalf("the API holds %v", held)
	}
	var index map[string]string
	for _, n := range held {
		if n["tag"] == "steier=notes/dev/notes.note.Note:launch/index" {
			index = n
		}
	}
	if index == nil || len(strings.Split(index["body"], "\n")) != 2 || index["title"] != "Launch" {
		t.Fatalf("the launch index note is %v, in %v", index, held)
	}
	for _, id := range strings.Split(index["body"], "\n") {
		if !strings.HasPrefix(held[id]["tag"], "steier=notes/dev/notes.note.Note:launch/post-") {
			t.Errorf("the index lists %s, which is %v", id, held[id])
		}
	}

	before := e.read(".steier/stages/dev/state.json")
	e.want(0, []string{"plan"}, "0 change(s)")
	e.want(0, []string{"apply", "--yes"}, "converged in 1 round(s)")
	if after := e.read(".steier/stages/dev/state.json"); after != before {
		t.Errorf("a second apply changed the state:\n%s\nthen\n%s", before, after)
	}
	if strings.Contains(before, `"journal"`) {
		t.Errorf("the state records journal, which has no rows:\n%s", before)
	}

	e.want(0, []string{"destroy", "--yes"}, "destroyed")
	if held := api.held(); len(held) != 0 {
		t.Fatalf("destroy left %v", held)
	}
}
