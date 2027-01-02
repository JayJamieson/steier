// SPDX-License-Identifier: MIT

// Package apply turns what the engine finds into changes and makes them:
// the plan a user reads, saved plans, the apply loop, destroy and refresh.
package apply

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/engine"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// Change is one thing a plan would do. Options are the declared ones, for
// a change that records them. Physical names what a forget leaves live, or
// what an adoption takes over. A move is keyed by the old key, and To is
// the new one. Uncompared are the writeOnly props an adoption takes from
// the program without comparing them with what is live.
type Change struct {
	Key        string          `json:"key"`
	Action     engine.Action   `json:"action"`
	At         string          `json:"at,omitempty"`
	Props      json.RawMessage `json:"props,omitempty"`
	Options    engine.Options  `json:"options,omitzero"`
	Physical   string          `json:"physical,omitempty"`
	To         string          `json:"to,omitempty"`
	Uncompared []string        `json:"uncompared,omitempty"`
}

// View is a plan as the user reads it: the changes of one pass against the
// state, where the pass stopped, and a preview of each answer to a decision
// on a value known only after apply.
type View struct {
	// Assume is what a preview assumes, in the order it was assumed.
	Assume []engine.Assumption `json:"assume,omitempty"`
	// Pins are the other stacks' outputs the plan used, with its previews.
	// Only the top view of a plan has them.
	Pins     Pins            `json:"pins,omitempty"`
	Changes  []Change        `json:"changes"`
	Stop     *engine.Stop    `json:"stop,omitempty"`
	Error    string          `json:"error,omitempty"`
	Outputs  json.RawMessage `json:"outputs,omitempty"`
	Previews []*View         `json:"previews,omitempty"`
	// secrets pins the secrets the plan's props take, for a saved plan. A
	// plan's output does not show them.
	secrets map[string]string
}

// Failed reports whether the program could not be planned: it failed to run
// or broke a rule.
func (v *View) Failed() bool {
	return v.Error != "" || (v.Stop != nil && v.Stop.Kind == engine.StopError)
}

// Complete reports whether the pass ran to the end of the program.
func (v *View) Complete() bool { return v.Error == "" && v.Stop == nil }

// Summary counts the view's changes by action, leaving out an action with
// none. A preview's changes count in the preview's own summary.
func (v *View) Summary() map[engine.Action]int {
	out := map[engine.Action]int{}
	for _, c := range v.Changes {
		out[c.Action]++
	}
	return out
}

// MarshalJSON adds complete and summary to the view's fields, so a reader
// of the JSON need not work them out from stop and changes.
func (v View) MarshalJSON() ([]byte, error) {
	type plain View
	return json.Marshal(struct {
		plain
		Complete bool                  `json:"complete"`
		Summary  map[engine.Action]int `json:"summary"`
	}{plain(v), v.Complete(), v.Summary()})
}

// NewView reads an engine plan against st. rotated holds the rows whose
// secrets changed since they were applied.
func NewView(pl *engine.Plan, st *state.State, rotated map[string]bool) *View {
	rows := st.Snapshot()
	p := pl.Pass
	markStale(p.Decls, rows, rotated)
	v := &View{Assume: pl.Assume, Changes: []Change{}, Stop: p.Stop}
	if p.Err != nil {
		v.Error, _, _ = strings.Cut(p.Err.Error(), "\n")
		return v
	}
	declared := map[string]bool{}
	for _, d := range p.Decls {
		declared[d.Key] = true
		if d.MoveFrom != "" {
			declared[d.MoveFrom] = true
			v.Changes = append(v.Changes, Change{Key: d.MoveFrom, Action: engine.Move, At: d.At, To: d.Key})
		}
		if a := d.Adopt; a != nil {
			v.Changes = append(v.Changes, Change{Key: d.Key, Action: engine.Adopt, At: d.At, Options: d.Options, Physical: a.Physical, Uncompared: a.Uncompared})
		}
		if d.Action != engine.Same {
			v.Changes = append(v.Changes, Change{Key: d.Key, Action: d.Action, At: d.At, Props: d.Props, Options: d.Options})
		}
	}
	if p.Stop == nil {
		leave, err := leaving(rows, declared)
		if err == nil {
			err = dropsUsed(st.StackConsumers(), p.Outputs)
		}
		if err != nil {
			v.Stop = &engine.Stop{Kind: engine.StopError, Code: provider.Code(err), Message: err.Error(), Fix: provider.Fix(err)}
			return v
		}
		if s := recreated(p.Decls, leave, rows); s != nil {
			v.Stop = s
			return v
		}
		v.Changes = append(v.Changes, leave...)
		var out struct {
			Outputs json.RawMessage `json:"outputs"`
		}
		_ = json.Unmarshal(p.Outputs, &out)
		v.Outputs = out.Outputs
	}
	for _, pv := range pl.Previews {
		v.Previews = append(v.Previews, NewView(pv, st, rotated))
	}
	return v
}

// recreated finds a stateful thing the plan deletes while it creates an
// identical one under another key: the same type and props. That is most
// likely a rename missing its renamedFrom, and applying it would lose what
// the thing holds, so it is E_RECREATE_AMBIGUOUS at the create.
func recreated(decls []engine.Decl, leave []Change, rows map[string]*state.Row) *engine.Stop {
	for _, d := range decls {
		if d.Action != engine.Create || !d.Stateful || d.MoveFrom != "" || d.Adopt != nil {
			continue
		}
		for _, c := range leave {
			row := rows[c.Key]
			if c.Action != engine.Delete || row.Type != d.Type || !sameJSON(row.Props, d.Props) {
				continue
			}
			return &engine.Stop{Kind: engine.StopError, Code: "E_RECREATE_AMBIGUOUS", At: d.At,
				Message: fmt.Sprintf("%s leaves the program as %s, identical, is created, so apply would delete it and make it again, losing what it holds", c.Key, d.Key),
				Fix:     fmt.Sprintf("add renamedFrom: %q to the options of %s to keep it under the new key, or apply the delete and the create apart", c.Key, d.Key)}
		}
	}
	return nil
}

// sameJSON reports whether a and b hold the same JSON value.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return bytes.Equal(xb, yb)
}

// fillFixes gives each rule a pass of v broke the catalog's fix for its
// code, unless the site that found it gave one.
func fillFixes(v *View, c diag.Context) {
	if st := v.Stop; st != nil && st.Kind == engine.StopError && st.Fix == "" {
		st.Fix = diag.FixFor(st.Code, c)
	}
	for _, pv := range v.Previews {
		fillFixes(pv, c)
	}
}

// Diagnose lists what v and its previews failed with, each once: a rule
// the program broke, or an error it threw, which is E_PROGRAM.
func Diagnose(v *View, c diag.Context) []diag.Diagnostic {
	out := []diag.Diagnostic{}
	type seenKey struct{ code, at, message, fix string }
	seen := map[seenKey]bool{}
	var walk func(*View)
	walk = func(v *View) {
		var d diag.Diagnostic
		switch st := v.Stop; {
		case v.Error != "":
			d = diag.New("E_PROGRAM", "", v.Error, "", c)
		case st != nil && st.Kind == engine.StopError:
			d = diag.New(st.Code, st.At, st.Message, st.Fix, c)
		}
		if k := (seenKey{d.Code, d.At, d.Message, d.Fix}); d.Code != "" && !seen[k] {
			seen[k] = true
			out = append(out, d)
		}
		for _, pv := range v.Previews {
			walk(pv)
		}
	}
	walk(v)
	return out
}

// quiet reports whether an action leaves the thing itself alone, so what
// depends on it need not wait for it.
func quiet(a engine.Action) bool { return a == engine.Same || a == engine.Mark }

// markStale turns "same" or "mark" into "update" for a declaration whose
// dependency was recreated after it was applied, whose row refresh found
// drifted, or whose row takes a secret that changed since, as rotated
// holds.
func markStale(decls []engine.Decl, rows map[string]*state.Row, rotated map[string]bool) {
	for i, d := range decls {
		row := rows[d.Key]
		if d.MoveFrom != "" {
			row = rows[d.MoveFrom]
		}
		if !quiet(d.Action) || row == nil {
			continue
		}
		if row.Drifted || rotated[d.Key] || (d.MoveFrom != "" && rotated[d.MoveFrom]) {
			decls[i].Action = engine.Update
			continue
		}
		for _, dep := range d.Deps {
			if dr := rows[dep]; dr != nil && dr.Gen != row.DepGens[dep] {
				decls[i].Action = engine.Update
				break
			}
		}
	}
}

// leaving is what becomes of the rows the program no longer declares, in
// the order orphans gives, or of every row when declared is nil, as in a
// destroy. A retained row is forgotten and the rest deleted. A protected
// row, retained or not, fails it with E_PROTECTED: its protect comes off
// only in a deploy that still declares it.
func leaving(rows map[string]*state.Row, declared map[string]bool) ([]Change, error) {
	var out []Change
	var protected []string
	for _, k := range orphans(rows, declared) {
		if rows[k].Protect {
			protected = append(protected, k)
			continue
		}
		if rows[k].Retain {
			out = append(out, Change{Key: k, Action: engine.Forget, Physical: rows[k].Physical})
			continue
		}
		out = append(out, Change{Key: k, Action: engine.Delete})
	}
	if len(protected) > 0 {
		keys := strings.Join(protected, ", ")
		if declared == nil {
			return nil, provider.Errorf("E_PROTECTED", "%s is protected. Apply the program with protect taken off it, then destroy", keys)
		}
		return nil, provider.Errorf("E_PROTECTED", "%s is protected, and the program no longer declares it. Declare it without protect and apply, then remove it", keys)
	}
	return out, nil
}

// orphans are rows the program no longer declares, ordered so that a row is
// deleted only after every row that depends on it.
func orphans(rows map[string]*state.Row, declared map[string]bool) []string {
	left := map[string]bool{}
	for k := range rows {
		if !declared[k] {
			left[k] = true
		}
	}
	var order []string
	for len(left) > 0 {
		var batch []string
		for k := range left {
			needed := false
			for other, r := range rows {
				if other != k && (left[other] || declared[other]) && slices.Contains(r.Deps, k) {
					needed = true
					break
				}
			}
			if !needed {
				batch = append(batch, k)
			}
		}
		if len(batch) == 0 {
			for k := range left {
				batch = append(batch, k)
			}
		}
		sort.Strings(batch)
		for _, k := range batch {
			delete(left, k)
		}
		order = append(order, batch...)
	}
	return order
}

// rotatedRows are the rows that take a secret whose value no longer matches
// the pin the row recorded. A secret r cannot resolve now is not counted:
// the update that uses it would fail.
func rotatedRows(rows map[string]*state.Row, r provider.SecretResolver) map[string]bool {
	out := map[string]bool{}
	if r == nil {
		return out
	}
	values := map[string]*string{}
	for k, row := range rows {
		for name, pin := range row.Secrets {
			v, ok := values[name]
			if !ok {
				if s, err := r.Resolve(name); err == nil {
					v = &s
				}
				values[name] = v
			}
			if v != nil && !provider.PinMatches(pin, *v) {
				out[k] = true
			}
		}
	}
	return out
}

// planSecrets are the names of the secrets the props of every pass of pl
// take, each once.
func planSecrets(pl *engine.Plan) []string {
	var props []json.RawMessage
	var walk func(*engine.Plan)
	walk = func(pl *engine.Plan) {
		for _, d := range pl.Pass.Decls {
			props = append(props, d.Props)
		}
		for _, pv := range pl.Previews {
			walk(pv)
		}
	}
	walk(pl)
	return provider.SecretNames(props...)
}

// Pins are other stacks' outputs a plan used: by the stack's key,
// "<path>@<stage>", then by output name, the digest of its value, or
// "absent" for a name the program asked about that the stack lacks.
type Pins map[string]map[string]string

// pinsOf collects what every pass of pl used, pinned to the values lk
// served.
func pinsOf(pl *engine.Plan, lk *engine.Lookups) Pins {
	pins := Pins{}
	var walk func(*engine.Plan)
	walk = func(pl *engine.Plan) {
		for _, u := range pl.Pass.Uses {
			if pins[u.Stack] == nil {
				pins[u.Stack] = map[string]string{}
			}
			pins[u.Stack][u.Output] = outputDigest(lk.Stacks[u.Stack].Outputs, u.Output)
		}
		for _, pv := range pl.Previews {
			walk(pv)
		}
	}
	walk(pl)
	if len(pins) == 0 {
		return nil
	}
	return pins
}

// outputDigest is the pin of one output: the SHA-256 of its value as
// compact JSON, or "absent".
func outputDigest(outputs json.RawMessage, name string) string {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(outputs, &m)
	v, ok := m[name]
	if !ok {
		return "absent"
	}
	var c bytes.Buffer
	_ = json.Compact(&c, v)
	sum := sha256.Sum256(c.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Saved is what plan --out writes and apply --plan holds the run to. Each
// branch is one way the approved plan can go: the main pass plus one chain
// of previews.
type Saved struct {
	Version     int    `json:"version"`
	Stage       string `json:"stage"`
	Fingerprint string `json:"fingerprint"`
	Pins        Pins   `json:"pins,omitempty"`
	// Secrets pins each secret the plan's props take, by name: a
	// fingerprint, never the value. Apply stops with E_SECRET_ROTATED when
	// one no longer matches.
	Secrets  map[string]string          `json:"secrets,omitempty"`
	Branches []map[string]engine.Action `json:"branches"`
	Complete bool                       `json:"complete"`
}

// Fingerprint hashes everything a plan depends on: the rewritten program,
// the provider folders, the stage, its state and the other stacks' outputs
// it pinned.
func Fingerprint(proj *engine.Project, st *state.State, pins Pins) string {
	h := sha256.New()
	var names []string
	_ = fs.WalkDir(proj.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return nil
	})
	sort.Strings(names)
	for _, n := range names {
		b, _ := fs.ReadFile(proj.FS, n)
		fmt.Fprintf(h, "%s\x00%d\x00", n, len(b))
		h.Write(b)
	}
	h.Write(proj.Schema)
	fmt.Fprintf(h, "\x00%s\x00%s\x00", proj.Digest, proj.Stage)
	h.Write(st.JSON())
	pj, _ := json.Marshal(pins) // maps marshal with sorted keys
	h.Write(pj)
	return hex.EncodeToString(h.Sum(nil))
}

// adoptionKey is what an adoption is keyed by in a saved plan's branches:
// the key and the physical ID, as "key@physical". The update or replace
// after it is keyed by the key, so both fit one branch. The import runs
// again at apply, so a thing that changed since the plan gives another
// follow-up, and a different ID another entry, which the plan did not
// approve.
func adoptionKey(key, physical string) string { return key + "@" + physical }

// NewSaved records v as the approved plan for proj and st.
func NewSaved(v *View, proj *engine.Project, st *state.State) *Saved {
	bs, complete := branches(v, nil)
	return &Saved{Version: 1, Stage: proj.Stage, Fingerprint: Fingerprint(proj, st, v.Pins), Pins: v.Pins, Secrets: v.secrets, Branches: bs, Complete: complete}
}

func branches(v *View, inherited map[string]engine.Action) ([]map[string]engine.Action, bool) {
	cur := map[string]engine.Action{}
	for k, a := range inherited {
		cur[k] = a
	}
	for _, c := range v.Changes {
		if c.Action == engine.Adopt {
			cur[adoptionKey(c.Key, c.Physical)] = c.Action
		} else {
			cur[c.Key] = c.Action
		}
	}
	if len(v.Previews) == 0 {
		return []map[string]engine.Action{cur}, v.Complete()
	}
	var out []map[string]engine.Action
	complete := true
	for _, pv := range v.Previews {
		bs, c := branches(pv, cur)
		out = append(out, bs...)
		complete = complete && c
	}
	return out, complete
}

// WriteFile saves the plan to path.
func (s *Saved) WriteFile(path string) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// ReadSaved loads a plan plan --out wrote.
func ReadSaved(path string) (*Saved, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Saved
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s is not a saved plan: %w", path, err)
	}
	return &s, nil
}

// covers says whether an approved action permits the action the apply is
// about to take. A replace permits an update, and either permits a mark,
// each of which does less.
func covers(approved, action engine.Action) bool {
	switch {
	case approved == action:
		return true
	case approved == engine.Replace:
		return action == engine.Update || action == engine.Mark
	case approved == engine.Update:
		return action == engine.Mark
	}
	return false
}

// allows reports whether every change applied so far, plus next, fits one
// approved branch, and names the first change no branch approves.
func (s *Saved) allows(applied, next map[string]engine.Action) (bool, string) {
	var miss string
	for _, b := range s.Branches {
		ok := true
		for _, set := range []map[string]engine.Action{applied, next} {
			keys := make([]string, 0, len(set))
			for k := range set {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if !covers(b[k], set[k]) {
					ok = false
					if miss == "" {
						miss = fmt.Sprintf("%s %s", set[k], k)
					}
				}
			}
		}
		if ok {
			return true, ""
		}
	}
	return false, miss
}
