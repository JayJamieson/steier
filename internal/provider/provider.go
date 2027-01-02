// SPDX-License-Identifier: MIT

// Package provider is the seam between steier's engine and the things it
// manages.
//
// A provider owns a set of resource types and reads. It publishes them in a
// Schema, and steier calls Apply, Refresh, Delete and Read with requests the
// planner has already checked against that schema. Providers are folders
// loaded at runtime (see internal/jsdriver and docs/providers.md). This
// interface is internal: the folder contract is the public extension point.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
)

// Provider manages the resource types its Schema declares.
//
// steier calls a Provider from several goroutines at once, one per resource
// being applied in a round, so implementations must be safe for concurrent
// use. Each call must converge regardless of what an earlier, interrupted
// call left behind: Apply adopts a resource that already exists under
// Env.Tag(key), and Delete succeeds when the resource is already gone.
type Provider interface {
	// Schema describes the provider's types, reads and config. steier reads
	// it once per command, and it must not change while steier runs.
	Schema() Schema
	// Apply creates or updates one resource so that it matches req.Props.
	// steier turns a replace into Delete followed by an Apply with Op Create.
	Apply(ctx context.Context, req ApplyRequest) (ApplyResult, error)
	// Refresh reports whether the resource state recorded still exists and
	// how it differs from what is live.
	Refresh(ctx context.Context, req RefreshRequest) (RefreshResult, error)
	// Delete removes the resource state recorded.
	Delete(ctx context.Context, req DeleteRequest) error
	// Read answers a read the program made during planning, such as a
	// lookup of something steier does not manage. The result is plain JSON
	// and becomes a known value in the program.
	Read(ctx context.Context, req ReadRequest) (json.RawMessage, error)
	// Import describes a thing that already exists, by its physical ID,
	// so a resource with the adopt option can take it over. It changes
	// nothing. A provider that cannot import a type fails with
	// E_NO_IMPORT.
	Import(ctx context.Context, req ImportRequest) (ImportResult, error)
}

// Env is where a call runs: which project and stage, and the services
// steier lends the provider.
type Env struct {
	Project string
	Stage   string
	// Dir is the absolute project directory. Resolve program-supplied paths
	// with Local, never by joining them to Dir yourself.
	Dir     string
	Secrets SecretResolver
	Log     *slog.Logger
}

// Tag is the marker a provider attaches to what it creates for key, so a
// later Apply can find and adopt it when the state lost track of it, as
// after a crash between creating the resource and saving the state.
func (e Env) Tag(key string) string {
	return fmt.Sprintf("steier=%s/%s/%s", e.Project, e.Stage, key)
}

// Local maps a slash-separated path from the program to an absolute path
// inside the project directory, and refuses one that would leave it.
func (e Env) Local(rel string) (string, error) {
	p := filepath.FromSlash(rel)
	if !filepath.IsLocal(p) {
		return "", Errorf("E_PATH", "%q is not a path inside the project directory", rel)
	}
	return filepath.Join(e.Dir, p), nil
}

// Op says what Apply is asked to do.
type Op string

const (
	Create Op = "create" // nothing in state: create it, or adopt one tagged with Env.Tag(key)
	Update Op = "update" // state has it: change it in place to match the props
)

// Prior is what the state recorded for a resource when it was last applied.
type Prior struct {
	Physical string          `json:"physical"`
	Config   json.RawMessage `json:"config"`
	Props    json.RawMessage `json:"props"`
	Outputs  json.RawMessage `json:"outputs"`
}

// ApplyRequest asks for one resource to match Props.
//
// Type is the full type name, such as "slicer.vm.VM", and Key is the
// resource's stable name in the program, such as "slicer.vm.VM:web". Props
// and Config are JSON that matches the schema. A string prop may hold a
// secret handle ({"$secret": ...}) or a join ({"$join": [...]}) where the
// schema allows it. Decode such props into Text and resolve them at the
// moment of use.
type ApplyRequest struct {
	Env    Env
	Op     Op
	Type   string
	Key    string
	Config json.RawMessage
	Props  json.RawMessage
	Prior  *Prior // nil for Create
}

// ApplyResult is what steier records for the resource. Physical is the
// provider's own identifier for it, such as a hostname. Outputs must match
// the type's outputs in the schema.
type ApplyResult struct {
	Physical string          `json:"physical"`
	Outputs  json.RawMessage `json:"outputs"`
}

// RefreshRequest asks how the recorded resource compares with what is live.
type RefreshRequest struct {
	Env   Env
	Type  string
	Key   string
	Prior Prior
}

// RefreshResult reports what Refresh found. Exists false means the resource
// is gone. Drift holds one human-readable line per difference. Outputs, if
// set, replaces the recorded outputs when the drift is written to state.
type RefreshResult struct {
	Exists  bool            `json:"exists"`
	Drift   []string        `json:"drift"`
	Outputs json.RawMessage `json:"outputs"`
}

// DeleteRequest asks for the recorded resource to be removed.
type DeleteRequest struct {
	Env   Env
	Type  string
	Key   string
	Prior Prior
}

// ReadRequest carries a read the program made. Type is the full read name,
// such as "slicer.groups.getGroup", and Args matches its args in the schema.
type ReadRequest struct {
	Env    Env
	Type   string
	Config json.RawMessage
	Args   json.RawMessage
}

// ImportRequest asks what is live under Physical, for the resource Key of
// Type to take over.
type ImportRequest struct {
	Env      Env
	Type     string
	Key      string
	Config   json.RawMessage
	Physical string
}

// ImportResult is the thing as the resource would have recorded it, had
// steier made it. Props are in the shape the program declares them, with
// none of the props the schema marks writeOnly. Physical may put the ID
// the way the provider records it.
type ImportResult struct {
	Physical string          `json:"physical"`
	Props    json.RawMessage `json:"props"`
	Outputs  json.RawMessage `json:"outputs"`
}

// codedError carries a stable code that steier prints and that reaches
// JavaScript as HostError.code.
type codedError struct {
	code string
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Code() string  { return e.code }
func (e *codedError) Unwrap() error { return e.err }

// Errorf returns an error with a stable code, such as "E_PATH".
func Errorf(code, format string, args ...any) error {
	return &codedError{code, fmt.Errorf(format, args...)}
}

// WithCode attaches a code to err. It returns nil for a nil err.
func WithCode(code string, err error) error {
	if err == nil {
		return nil
	}
	return &codedError{code, err}
}

// fixedError carries the concrete next step for an error, such as the
// option to add or the command to run.
type fixedError struct {
	fix string
	err error
}

func (e *fixedError) Error() string { return e.err.Error() }
func (e *fixedError) Fix() string   { return e.fix }
func (e *fixedError) Unwrap() error { return e.err }

// WithFix attaches the next step to take to err. It returns err when err is
// nil or fix is empty.
func WithFix(err error, fix string) error {
	if err == nil || fix == "" {
		return err
	}
	return &fixedError{fix, err}
}

// Fix returns the fix of the first error in err's chain that has one, or
// the empty string.
func Fix(err error) string {
	var f interface{ Fix() string }
	if errors.As(err, &f) {
		return f.Fix()
	}
	return ""
}

// locatedError carries where in the program an error is, as a file and
// line, such as "steier.js:5".
type locatedError struct {
	at  string
	err error
}

func (e *locatedError) Error() string { return e.err.Error() }
func (e *locatedError) At() string    { return e.at }
func (e *locatedError) Unwrap() error { return e.err }

// WithAt attaches where in the program err is, a file and line from the
// project. A location the rewriter writes, file:line:column, keeps its
// file and line. It returns err when err is nil or at is empty.
func WithAt(err error, at string) error {
	if err == nil || at == "" {
		return err
	}
	return &locatedError{FileLine(at), err}
}

// At returns the location of the first error in err's chain that has one,
// or the empty string.
func At(err error) string {
	var l interface{ At() string }
	if errors.As(err, &l) {
		return l.At()
	}
	return ""
}

// FileLine drops the column of a location, file:line:column, and returns
// any other location as it is.
func FileLine(at string) string { return withColumn.ReplaceAllString(at, "$1") }

var withColumn = regexp.MustCompile(`^(.*:\d+):\d+$`)

// Code returns the code of the first error in err's chain that has one, or
// the empty string.
func Code(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}
