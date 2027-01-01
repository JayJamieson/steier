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
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/JayJamieson/ajar/sandbox"
	"github.com/JayJamieson/ajar/source"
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

// Rewrite returns the instrumented source of one file and the number of
// sites it wrapped. file is the project-relative name used in locations.
func (r *Rewriter) Rewrite(ctx context.Context, src, file string) (code string, edits int, err error) {
	a, _ := json.Marshal(src)
	b, _ := json.Marshal(file)
	out, err := r.sb.Call(ctx, "rewrite", a, b)
	if err != nil {
		return "", 0, fmt.Errorf("rewrite %s: %w", file, err)
	}
	var res struct {
		Code  string `json:"code"`
		Edits int    `json:"edits"`
	}
	err = json.Unmarshal(out, &res)
	return res.Code, res.Edits, err
}

// Close releases the sandbox.
func (r *Rewriter) Close() error { return r.sb.Close() }
