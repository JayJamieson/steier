// SPDX-License-Identifier: MIT

// Package rewrite instruments a program file so the planner sees every
// decision it makes. It parses the file with acorn inside an ajar sandbox and
// wraps conditions, comparisons, arithmetic, templates and JSON.stringify in
// calls to the planner's __d helpers.
package rewrite

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/JayJamieson/ajar/sandbox"
	"github.com/JayJamieson/ajar/source"

	"github.com/JayJamieson/steier/internal/provider"
)

//go:embed js/acorn.mjs js/rewrite.js
var files embed.FS

// Rewriter holds one sandbox with acorn loaded. It is not safe for
// concurrent use.
type Rewriter struct{ sb sandbox.Sandbox }

// New loads the rewriter. Close it when done.
func New(ctx context.Context) (*Rewriter, error) {
	sub, _ := fs.Sub(files, "js")
	sb, err := sandbox.New(sandbox.Config{Source: source.FS(sub), CallTimeout: 30 * time.Second, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		return nil, err
	}
	if err := sb.Load(ctx, "rewrite.js"); err != nil {
		_ = sb.Close()
		return nil, err
	}
	return &Rewriter{sb}, nil
}

// ProviderRef is a steier.provider call: where it is and the source it
// names.
type ProviderRef struct {
	At     string     `json:"at"`
	Source SourceExpr `json:"source"`
}

// SourceExpr is a provider source as a call writes it: a literal Value, or
// a conditional on the stage between two sources.
type SourceExpr struct {
	Value string      `json:"value,omitempty"`
	If    *StageTest  `json:"if,omitempty"`
	Then  *SourceExpr `json:"then,omitempty"`
	Else  *SourceExpr `json:"else,omitempty"`
}

// StageTest is a condition on steier.stage alone: Op "is" compares it with
// Stage, and "not", "and" and "or" combine Args.
type StageTest struct {
	Op    string      `json:"op"`
	Stage string      `json:"stage,omitempty"`
	Args  []StageTest `json:"args,omitempty"`
}

// Holds reports whether the test holds in stage.
func (t StageTest) Holds(stage string) bool {
	switch t.Op {
	case "is":
		return stage == t.Stage
	case "not":
		return !t.Args[0].Holds(stage)
	case "and":
		return t.Args[0].Holds(stage) && t.Args[1].Holds(stage)
	case "or":
		return t.Args[0].Holds(stage) || t.Args[1].Holds(stage)
	}
	return false
}

// In returns the source the call names in stage.
func (e SourceExpr) In(stage string) string {
	if e.If == nil {
		return e.Value
	}
	if e.If.Holds(stage) {
		return e.Then.In(stage)
	}
	return e.Else.In(stage)
}

// Values returns every source the call may name, in any stage, in the
// order written.
func (e SourceExpr) Values() []string {
	if e.If == nil {
		return []string{e.Value}
	}
	return append(e.Then.Values(), e.Else.Values()...)
}

// Result is one rewritten file.
type Result struct {
	Code      string        `json:"code"`
	Edits     int           `json:"edits"`
	Providers []ProviderRef `json:"providers"`
	// Imports are the modules the file names: each import and export
	// from, and each import(), in the order written.
	Imports []Import `json:"imports"`
	// Exports are the names the file exports itself, default included,
	// and ExportAll the modules it re-exports with export * from.
	Exports   []string `json:"exports"`
	ExportAll []string `json:"exportAll"`
	// DefaultAt is where the file's default export is, as file:line:col,
	// or empty when it has none.
	DefaultAt string `json:"defaultAt,omitempty"`
	// Error is a rule the file breaks, which Rewrite returns as its error.
	Error *Broken `json:"error,omitempty"`
}

// Broken is a rule a file breaks at a place in it, file:line:column.
type Broken struct {
	Code    string `json:"code"`
	At      string `json:"at"`
	Message string `json:"message"`
}

// Import is a module a file names. Spec is empty for an import() whose
// specifier is not a literal.
type Import struct {
	Spec    string `json:"spec"`
	Dynamic bool   `json:"dynamic,omitempty"`
	At      string `json:"at"`
}

// Rewrite instruments one file. file is the project-relative name used in
// locations. A steier.provider call becomes __d.provider(at, config), and
// its source is listed in Providers. A file that does not parse is
// E_SYNTAX, and a source the loader cannot read E_PROVIDER_SOURCE, each at
// its place in the file.
func (r *Rewriter) Rewrite(ctx context.Context, src, file string) (Result, error) {
	a, _ := json.Marshal(src)
	b, _ := json.Marshal(file)
	out, err := r.sb.Call(ctx, "rewrite", a, b)
	if err != nil {
		var se *sandbox.ScriptError
		if errors.As(err, &se) {
			return Result{}, fmt.Errorf("rewrite %s: %s", file, se.Message)
		}
		return Result{}, fmt.Errorf("rewrite %s: %w", file, err)
	}
	var res Result
	if err := json.Unmarshal(out, &res); err != nil {
		return Result{}, err
	}
	if b := res.Error; b != nil {
		return Result{}, provider.WithAt(provider.Errorf(b.Code, "%s: %s", b.At, b.Message), b.At)
	}
	return res, nil
}

// Close releases the sandbox.
func (r *Rewriter) Close() error { return r.sb.Close() }
