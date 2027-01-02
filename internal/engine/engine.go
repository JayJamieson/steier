// SPDX-License-Identifier: MIT

// Package engine runs a steier program to find out what it declares.
//
// One pass runs the rewritten program once in a fresh ajar sandbox with the
// prelude installed. Outputs already in state are known values, and outputs
// of resources not yet applied are pending. A pass ends early at a cut: a
// decision on a pending value (boolean), any other use of one (plain), or a
// read or asset the engine has not served yet. Plan runs passes, serving
// reads and assets, and previews both answers of a boolean cut.
package engine

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing/fstest"
	"time"

	"github.com/JayJamieson/ajar/sandbox"
	"github.com/JayJamieson/ajar/source"
	"github.com/hajimehoshi/ekuma"

	"github.com/JayJamieson/steier/internal/pin"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
)

//go:embed prelude.js
var prelude string

// EntryFile is the program's entry module in the project directory.
const EntryFile = "steier.js"

// Action is what applying a change would do. The set is closed: a plan,
// a saved plan's branches and the apply loop know only these.
type Action string

const (
	Same    Action = "same"
	Create  Action = "create"
	Update  Action = "update"
	Replace Action = "replace"
	Delete  Action = "delete"
	// Mark records a change of protect or retain on the row, with no
	// provider call.
	Mark Action = "mark"
	// Forget drops a retained row that left the program, with no provider
	// call. What it recorded stays live.
	Forget Action = "forget"
	// Move gives a row a new key, the declaration's renamedFrom, with no
	// provider call. A change of it is keyed by the old key.
	Move Action = "move"
	// Adopt records a row for what a declaration's adopt option found
	// live, with no provider call. An update or replace may follow it.
	Adopt Action = "adopt"
)

// Options are what a declaration's third argument says, besides dependsOn,
// which becomes Deps.
type Options struct {
	// Protect fails a plan or destroy that would delete or replace it.
	Protect bool `json:"protect,omitempty"`
	// Retain forgets it, deleting nothing, when it leaves the program or
	// on destroy.
	Retain bool `json:"retain,omitempty"`
	// RenamedFrom is the key the resource had before: its row moves to the
	// new key.
	RenamedFrom string `json:"renamedFrom,omitempty"`
	// Timeouts bound each create, update and delete, over the type's own.
	Timeouts provider.Timeouts `json:"timeouts,omitzero"`
	// Retry is how many times a create, update or delete is tried when it
	// fails with an error its provider declares transient.
	Retry Retry `json:"retry,omitzero"`
	// Adopt is the physical ID of a thing to take over when the key has
	// no row.
	Adopt string `json:"adopt,omitempty"`
}

// Retry is the retry option. Zero attempts is the default, one try.
type Retry struct {
	Attempts int `json:"attempts"`
}

// Decl is one resource the program declared in a pass.
type Decl struct {
	Key      string          `json:"key"`
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Config   json.RawMessage `json:"config"`
	Action   Action          `json:"action"`
	Props    json.RawMessage `json:"props"`
	Deps     []string        `json:"deps"`
	Options  Options         `json:"options"`
	// MoveFrom is set while the row the declaration was planned against
	// still has its old key, Options.RenamedFrom. Action is what applying
	// the declaration does once that row has moved.
	MoveFrom string `json:"moveFrom,omitempty"`
	// Adopt is set while the key has no row and Options.Adopt found a
	// thing live. Action is what applying the declaration does once the
	// adoption has recorded it.
	Adopt *Adoption `json:"adopt,omitempty"`
	At    string    `json:"at"`
}

// Adoption is the row an adopt records: what the import found, with the
// program's value for each writeOnly prop, which Uncompared names.
type Adoption struct {
	Physical   string          `json:"physical"`
	Props      json.RawMessage `json:"props"`
	Outputs    json.RawMessage `json:"outputs"`
	Uncompared []string        `json:"uncompared,omitempty"`
}

// Resolved reports whether the declaration holds no pending value, so it can
// be applied.
func (d Decl) Resolved() bool {
	return !strings.Contains(string(d.Props)+string(d.Config), `"$pending"`)
}

// ReadReq is a read the program asked for.
type ReadReq struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Config   json.RawMessage `json:"config"`
	Args     json.RawMessage `json:"args"`
	Key      string          `json:"key"`
}

// ImportReq is what an adopt asks the provider to import. Lookup is its
// key in Lookups.Imports.
type ImportReq struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Key      string          `json:"key"`
	Config   json.RawMessage `json:"config"`
	Physical string          `json:"physical"`
	Lookup   string          `json:"lookup"`
}

// StopKind says why a pass ended early.
type StopKind string

const (
	StopBoolean StopKind = "boolean" // a decision on a pending value
	StopPlain   StopKind = "plain"   // any other use of a pending value
	StopRead    StopKind = "read"    // a read the engine has not served
	StopAsset   StopKind = "asset"   // an asset the engine has not hashed
	StopImport  StopKind = "import"  // an adopt the engine has not imported
	StopStack   StopKind = "stack"   // another stack's outputs the engine has not read
	StopError   StopKind = "error"   // the program broke a rule, with Code
)

// Stop is where and why a pass ended early.
type Stop struct {
	Kind    StopKind   `json:"kind"`
	Code    string     `json:"code,omitempty"`
	Key     string     `json:"key,omitempty"`
	Why     string     `json:"why,omitempty"`
	Message string     `json:"message,omitempty"`
	At      string     `json:"at"`
	Refs    []string   `json:"refs,omitempty"`
	Read    *ReadReq   `json:"read,omitempty"`
	Import  *ImportReq `json:"import,omitempty"`
	Stack   *StackReq  `json:"stack,omitempty"`
	Path    string     `json:"path,omitempty"`
}

// StackReq is a steier.outputs call: the other project's directory from
// this one's, as the program wrote it, and the stage. Key is its key in
// Lookups.Stacks, "<path>@<stage>".
type StackReq struct {
	Path  string `json:"path"`
	Stage string `json:"stage"`
	Key   string `json:"key"`
}

// Use is an output of another stack the program used: the stack's key in
// Lookups.Stacks and the output's name.
type Use struct {
	Stack  string `json:"stack"`
	Output string `json:"output"`
}

// Pass is the result of running the program once.
type Pass struct {
	Decls   []Decl
	Outputs json.RawMessage
	// Uses are the other stacks' outputs the pass used, each once.
	Uses []Use
	Stop *Stop
	Err  error
}

// Complete reports whether the program ran to its end.
func (p Pass) Complete() bool { return p.Err == nil && p.Stop == nil }

var errStop = errors.New("steier: pass ended by the host")

// Failure is a read or asset that failed, as the program sees it.
type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ReadResult is a served read.
type ReadResult struct {
	Value json.RawMessage `json:"value,omitempty"`
	Error *Failure        `json:"error,omitempty"`
}

// AssetResult is a hashed asset.
type AssetResult struct {
	Hash  string   `json:"hash,omitempty"`
	Error *Failure `json:"error,omitempty"`
}

// ImportResult is a served import.
type ImportResult struct {
	Physical string          `json:"physical,omitempty"`
	Props    json.RawMessage `json:"props,omitempty"`
	Outputs  json.RawMessage `json:"outputs,omitempty"`
	Error    *Failure        `json:"error,omitempty"`
}

// StackResult is another stack's outputs as of its last apply, and the
// name of its project.
type StackResult struct {
	Project string          `json:"project,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
	Error   *Failure        `json:"error,omitempty"`
}

// Lookups holds what the engine has served to the program: reads by their
// key, assets by path, imports by their lookup and other stacks' outputs
// by "<path>@<stage>". Reusing one across passes serves each once.
type Lookups struct {
	Reads   map[string]ReadResult
	Assets  map[string]AssetResult
	Imports map[string]ImportResult
	Stacks  map[string]StackResult
}

// NewLookups returns empty lookups.
func NewLookups() *Lookups {
	return &Lookups{Reads: map[string]ReadResult{}, Assets: map[string]AssetResult{}, Imports: map[string]ImportResult{}, Stacks: map[string]StackResult{}}
}

// Stacks reads other stacks' outputs for the stage being planned. path is
// the other project's directory from this one's, as the program wrote it.
// An error's code is the program's, such as E_STACK_GONE or
// E_STACK_CYCLE. One without a code is E_READ.
type Stacks interface {
	Outputs(ctx context.Context, path, stage string) (project string, outputs json.RawMessage, err error)
}

// Project is a loaded program: every .js file rewritten, in memory, and
// the providers its steier.provider calls name.
type Project struct {
	Dir       string
	Stage     string
	FS        fs.FS
	Providers *provider.Registry
	Schema    json.RawMessage
	// Digest hashes every file in the provider folders, so a saved plan
	// goes stale when a provider changes.
	Digest string
	// names maps each steier.provider call, by where it is, to the name
	// of the provider its source names in the stage.
	names map[string]string
}

// Opener loads the provider in a folder.
type Opener func(dir string) (provider.Provider, error)

// Remote finds the folder of a remote source at its pin in steier.lock. A
// source with no pin is E_PROVIDER_UNLOCKED.
type Remote interface {
	Locate(ctx context.Context, src provider.Source) (dir string, origin provider.Origin, err error)
}

// Engine runs programs.
type Engine struct {
	Rewriter *rewrite.Rewriter
	Open     Opener
	// Remote locates remote sources. Without it every remote source is
	// E_PROVIDER_UNLOCKED.
	Remote Remote
	// Env is lent to providers that serve reads.
	Env provider.Env
	// Stacks serves steier.outputs. Without it, every other stack is
	// E_STACK_GONE.
	Stacks Stacks
}

// call is a steier.provider call in a program file.
type call struct {
	file string
	rewrite.ProviderRef
}

// Load reads and rewrites every .js file under dir, skipping hidden
// directories, out, node_modules and provider folders, and opens the
// provider each steier.provider call names in stage: a folder relative to
// its file, or a remote source at its pin.
func (e *Engine) Load(ctx context.Context, dir, stage string) (*Project, error) {
	m, calls, err := e.rewriteAll(ctx, dir)
	if err != nil {
		return nil, err
	}
	proj := &Project{Dir: dir, Stage: stage, FS: m, Providers: provider.NewRegistry(), names: map[string]string{}}
	type loaded struct {
		p      provider.Provider
		dir    string
		origin provider.Origin
	}
	opened := map[provider.Source]loaded{}
	first := map[string]string{} // where each provider name was first loaded
	for _, c := range calls {
		src, err := stageSource(c, stage)
		if err != nil {
			return nil, err
		}
		l, ok := opened[src]
		if !ok {
			if src.Remote() {
				if e.Remote == nil {
					return nil, provider.Errorf("E_PROVIDER_UNLOCKED", "%s: %s has no pin: run steier lock", c.At, src)
				}
				if l.dir, l.origin, err = e.Remote.Locate(ctx, src); err != nil {
					return nil, fmt.Errorf("%s: %w", c.At, err)
				}
			} else {
				l.dir, l.origin = filepath.Join(dir, filepath.FromSlash(src.Dir)), provider.LocalOrigin(src.Dir)
			}
			if l.p, err = e.Open(l.dir); err != nil {
				return nil, provider.Errorf("E_PROVIDER_LOAD", "%s: provider %s: %v", c.At, src, err)
			}
			opened[src] = l
		}
		name := l.p.Schema().Name
		if err := proj.Providers.Register(l.p, l.dir, l.origin); err != nil {
			return nil, fmt.Errorf("%s: %w. %s names the other", c.At, err, first[name])
		}
		if _, ok := first[name]; !ok {
			first[name] = c.At
		}
		proj.names[c.At] = name
	}
	if proj.Schema, err = json.Marshal(proj.Providers.Schemas()); err != nil {
		return nil, err
	}
	proj.Digest = digest(proj.Providers)
	return proj, nil
}

// Sources returns every source the program's steier.provider calls name,
// in every stage, each once, in the order found. steier lock pins the
// remote ones.
func (e *Engine) Sources(ctx context.Context, dir string) ([]provider.Source, error) {
	_, calls, err := e.rewriteAll(ctx, dir)
	if err != nil {
		return nil, err
	}
	var out []provider.Source
	seen := map[provider.Source]bool{}
	for _, c := range calls {
		for _, v := range c.Source.Values() {
			src, err := provider.ParseSource(v, c.file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.At, err)
			}
			if !seen[src] {
				seen[src] = true
				out = append(out, src)
			}
		}
	}
	return out, nil
}

// rewriteAll rewrites every program file under dir, in memory, and lists
// the steier.provider calls in them.
func (e *Engine) rewriteAll(ctx context.Context, dir string) (fstest.MapFS, []call, error) {
	if _, err := os.Stat(filepath.Join(dir, EntryFile)); err != nil {
		return nil, nil, fmt.Errorf("no %s in %s: run steier init", EntryFile, dir)
	}
	m := fstest.MapFS{}
	var calls []call
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "out" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, SchemaFile)); err == nil && path != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".js") {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		res, err := e.Rewriter.Rewrite(ctx, string(b), rel)
		if err != nil {
			return err
		}
		m[rel] = &fstest.MapFile{Data: []byte(res.Code)}
		for _, p := range res.Providers {
			calls = append(calls, call{rel, p})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	m["__entry.js"] = &fstest.MapFile{Data: []byte(`import * as ns from "./` + EntryFile + `"; __steierOutputs(ns);`)}
	return m, calls, nil
}

// stageSource parses every source a call may name, so a mistake in one
// stage's source shows in every stage, and returns the one it names in
// stage.
func stageSource(c call, stage string) (provider.Source, error) {
	for _, v := range c.Source.Values() {
		if _, err := provider.ParseSource(v, c.file); err != nil {
			return provider.Source{}, fmt.Errorf("%s: %w", c.At, err)
		}
	}
	return provider.ParseSource(c.Source.In(stage), c.file)
}

// SchemaFile marks a provider folder.
const SchemaFile = "schema.json"

// digest covers each provider's origin, pin included, and the files of its
// folder, so a saved plan goes stale when either changes.
func digest(reg *provider.Registry) string {
	h := sha256.New()
	for _, name := range reg.Names() {
		sum, err := pin.Digest(reg.Dir(name))
		if err != nil {
			sum = "unreadable: " + err.Error()
		}
		fmt.Fprintf(h, "provider %s\x00%s\x00%s\x00", name, reg.Origin(name).Key(), sum)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func assetHash(dir, rel string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	st, err := root.Stat(rel)
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return "", fmt.Errorf("asset %s: %v", rel, pe.Err)
	} else if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("asset %s is a directory", rel)
	}
	b, err := root.ReadFile(rel)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// fail is a rule broken at at, as __fail reports one.
func fail(code, at, message string) string {
	b, _ := json.Marshal(Stop{Kind: StopError, Code: code, At: at, Message: message})
	return string(b)
}

func (e *Engine) runPass(ctx context.Context, proj *Project, assume map[string]bool, state json.RawMessage, lk *Lookups) Pass {
	var p Pass
	if state == nil {
		state = json.RawMessage("{}")
	}
	if assume == nil {
		assume = map[string]bool{}
	}
	aj, _ := json.Marshal(assume)
	rj, _ := json.Marshal(lk.Reads)
	asj, _ := json.Marshal(lk.Assets)
	ij, _ := json.Marshal(lk.Imports)
	sj, _ := json.Marshal(lk.Stacks)
	used := map[Use]bool{}
	stage, _ := json.Marshal(proj.Stage)
	names, _ := json.Marshal(proj.names)
	install := sandbox.InstallerFunc(func(h sandbox.Host) error {
		vm := h.VM()
		g := vm.Global()
		stop := func(s string) {
			var st Stop
			_ = json.Unmarshal([]byte(s), &st)
			if st.Kind == "" {
				st.Kind = StopError
			}
			p.Stop = &st
			// A panic poisons the sandbox, so no try/catch in the program
			// can swallow the cut.
			panic(errStop)
		}
		natives := map[string]func(string){
			"__emit": func(s string) {
				var d Decl
				if err := json.Unmarshal([]byte(s), &d); err != nil {
					stop(fail("E_PROGRAM", "", fmt.Sprintf("a declaration did not decode: %v", err)))
				}
				if err := d.Options.Timeouts.Check(); err != nil {
					stop(fail("E_OPTION", d.At, fmt.Sprintf("timeouts of %s: %v", d.Key, err)))
				}
				p.Decls = append(p.Decls, d)
			},
			"__outputs": func(s string) { p.Outputs = json.RawMessage(s) },
			"__use": func(s string) {
				var u Use
				if json.Unmarshal([]byte(s), &u) == nil && !used[u] {
					used[u] = true
					p.Uses = append(p.Uses, u)
				}
			},
			"__cut":  stop,
			"__fail": stop,
		}
		for name, f := range natives {
			err := g.Set(ctx, name, vm.FuncOf(name, func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
				f(args[0].String())
				return nil, nil
			}))
			if err != nil {
				return err
			}
		}
		for name, v := range map[string]string{"__ASSUME": string(aj), "__STATE": string(state), "__SCHEMA": string(proj.Schema), "__READS": string(rj), "__ASSETS": string(asj), "__IMPORTS": string(ij), "__STACKS": string(sj), "__STAGE": string(stage), "__PROVIDER_NAMES": string(names)} {
			if err := g.Set(ctx, name, v); err != nil {
				return err
			}
		}
		s, err := vm.ParseScript(ctx, "steier:prelude", prelude)
		if err != nil {
			return err
		}
		_, err = s.Evaluate(ctx)
		return err
	})
	sb, err := sandbox.New(sandbox.Config{Source: source.FS(proj.FS), Globals: []sandbox.Installer{install}, CallTimeout: 10 * time.Second, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		p.Err = err
		return p
	}
	err = sb.Load(ctx, "__entry.js")
	_ = sb.Close()
	if err != nil && p.Stop == nil {
		p.Err = err
	}
	return p
}

// Pass runs the program, serving the reads, assets, imports and other
// stacks' outputs it asks for until it gets past them. Each is served off the sandbox, between passes.
func (e *Engine) Pass(ctx context.Context, proj *Project, assume map[string]bool, state json.RawMessage, lk *Lookups) Pass {
	for {
		p := e.runPass(ctx, proj, assume, state, lk)
		switch {
		case p.Stop != nil && p.Stop.Kind == StopRead:
			r := p.Stop.Read
			lk.Reads[r.Key] = e.read(ctx, proj, *r)
		case p.Stop != nil && p.Stop.Kind == StopImport:
			r := p.Stop.Import
			lk.Imports[r.Lookup] = e.importThing(ctx, proj, *r)
		case p.Stop != nil && p.Stop.Kind == StopStack:
			r := p.Stop.Stack
			lk.Stacks[r.Key] = e.ReadStack(ctx, r.Path, r.Stage)
		case p.Stop != nil && p.Stop.Kind == StopAsset:
			var res AssetResult
			hash, err := assetHash(proj.Dir, p.Stop.Path)
			if err != nil {
				res.Error = &Failure{"E_ASSET_MISSING", err.Error()}
			}
			res.Hash = hash
			lk.Assets[p.Stop.Path] = res
		default:
			return p
		}
	}
}

func (e *Engine) read(ctx context.Context, proj *Project, r ReadReq) ReadResult {
	p, ok := proj.Providers.Lookup(r.Provider)
	if !ok {
		return ReadResult{Error: &Failure{"E_UNKNOWN_PROVIDER", "no provider " + r.Provider}}
	}
	val, err := p.Read(ctx, provider.ReadRequest{Env: e.Env, Type: r.Type, Config: r.Config, Args: r.Args})
	if err != nil {
		code := provider.Code(err)
		if code == "" {
			code = "E_READ"
		}
		return ReadResult{Error: &Failure{code, err.Error()}}
	}
	return ReadResult{Value: val}
}

// ReadStack reads another stack's outputs, as steier.outputs(path, {
// stage }) gets them.
func (e *Engine) ReadStack(ctx context.Context, path, stage string) StackResult {
	if e.Stacks == nil {
		return StackResult{Error: &Failure{"E_STACK_GONE", fmt.Sprintf("%s@%s: nothing can read another stack here", path, stage)}}
	}
	project, outputs, err := e.Stacks.Outputs(ctx, path, stage)
	if err != nil {
		code := provider.Code(err)
		if code == "" {
			code = "E_READ"
		}
		return StackResult{Error: &Failure{code, err.Error()}}
	}
	return StackResult{Project: project, Outputs: outputs}
}

func (e *Engine) importThing(ctx context.Context, proj *Project, r ImportReq) ImportResult {
	p, ok := proj.Providers.Lookup(r.Provider)
	if !ok {
		return ImportResult{Error: &Failure{"E_UNKNOWN_PROVIDER", "no provider " + r.Provider}}
	}
	res, err := p.Import(ctx, provider.ImportRequest{Env: e.Env, Type: r.Type, Key: r.Key, Config: r.Config, Physical: r.Physical})
	if err != nil {
		code := provider.Code(err)
		if code == "" {
			code = "E_IMPORT"
		}
		return ImportResult{Error: &Failure{code, fmt.Sprintf("adopt %s of %s: %v", r.Physical, r.Key, err)}}
	}
	return ImportResult{Physical: res.Physical, Props: res.Props, Outputs: res.Outputs}
}

// Plan is a pass and, when it ended at a boolean cut, a preview of each
// answer. Previews nest up to two decisions deep.
type Plan struct {
	Assume   map[string]bool
	Pass     Pass
	Previews []*Plan
}

// Plan runs the program against state and previews its decisions.
func (e *Engine) Plan(ctx context.Context, proj *Project, state json.RawMessage, lk *Lookups, assume map[string]bool) *Plan {
	if assume == nil {
		assume = map[string]bool{}
	}
	pl := &Plan{Assume: assume, Pass: e.Pass(ctx, proj, assume, state, lk)}
	st := pl.Pass.Stop
	if st != nil && st.Kind == StopBoolean && len(assume) < 2 {
		for _, ans := range []bool{true, false} {
			next := map[string]bool{}
			for k, v := range assume {
				next[k] = v
			}
			next[st.Key] = ans
			pl.Previews = append(pl.Previews, e.Plan(ctx, proj, state, lk, next))
		}
	}
	return pl
}
