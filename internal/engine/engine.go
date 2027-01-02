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
	"path"
	"path/filepath"
	"slices"
	"sort"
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
	// Stateful is the type's flag: its thing holds data a delete loses.
	Stateful bool `json:"stateful,omitempty"`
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
	Kind StopKind `json:"kind"`
	Code string   `json:"code,omitempty"`
	// Key is a boolean cut's question as text, which its assumption is
	// keyed by. Question is the question itself.
	Key      string    `json:"key,omitempty"`
	Question *Question `json:"question,omitempty"`
	Why      string    `json:"why,omitempty"`
	Message  string    `json:"message,omitempty"`
	// Fix is the next step for an error, when the site that found it knows
	// one better than its code's.
	Fix    string     `json:"fix,omitempty"`
	At     string     `json:"at"`
	Refs   []string   `json:"refs,omitempty"`
	Read   *ReadReq   `json:"read,omitempty"`
	Import *ImportReq `json:"import,omitempty"`
	Stack  *StackReq  `json:"stack,omitempty"`
	Path   string     `json:"path,omitempty"`
}

// Question is what a boolean cut asks of a value known only after apply,
// and the identity of the assumption a preview makes. Every decision that
// asks the same question of the same value shares one assumption, whatever
// its syntax: if (x), !x and x ? a : b all ask truthy of x. What an
// assumption settles, such as x === "prod" settling x !== "", is answered
// without another one.
type Question struct {
	// Value is the ref of the value asked about, such as
	// "fake.s3.Bucket:assets.region".
	Value string `json:"value"`
	// Ask is truthy, eq, lt, le, gt, ge, in, or startsWith, endsWith or
	// includes of text.
	Ask string `json:"ask"`
	// Operand is the known value Value is compared with, a list of them
	// for in, or {"$pending": ref} for another value known only after
	// apply. truthy has none.
	Operand json.RawMessage `json:"operand,omitempty"`
}

// Assumption is one answer a preview assumes. Key is the question as the
// prelude writes it.
type Assumption struct {
	Key      string   `json:"key"`
	Question Question `json:"question"`
	Answer   bool     `json:"answer"`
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
	// Components are what each provider's components.js offers, by the
	// provider's name. A provider without one is not in it.
	Components map[string]Components
	// names maps each steier.provider call, by where it is, to the name
	// of the provider its source names in the stage.
	names map[string]string
	// mounts maps where each provider's component modules are in FS to
	// how locations name them.
	mounts map[string]string
}

// Components are what a provider's components.js offers a program.
type Components struct {
	// File is components.js as locations name it.
	File string `json:"file"`
	// Names are its exports, sorted. Each is a component, called on an
	// instance of the provider.
	Names []string `json:"names"`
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
	proj := &Project{Dir: dir, Stage: stage, FS: m, Providers: provider.NewRegistry(), Components: map[string]Components{}, names: map[string]string{}, mounts: map[string]string{}}
	type loaded struct {
		p      provider.Provider
		dir    string
		origin provider.Origin
	}
	opened := map[provider.Source]loaded{}
	first := map[string]string{}            // where each provider name was first loaded
	sources := map[string]provider.Source{} // the source each name was loaded from
	for _, c := range calls {
		src, err := stageSource(c, stage)
		if err != nil {
			return nil, err
		}
		l, ok := opened[src]
		if !ok {
			if src.Remote() {
				if e.Remote == nil {
					return nil, errorAt("E_PROVIDER_UNLOCKED", c.At, "%s has no pin: run steier lock", src)
				}
				if l.dir, l.origin, err = e.Remote.Locate(ctx, src); err != nil {
					return nil, wrapAt(c.At, err)
				}
			} else {
				l.dir, l.origin = filepath.Join(dir, filepath.FromSlash(src.Dir)), provider.LocalOrigin(src.Dir)
			}
			if l.p, err = e.Open(l.dir); err != nil {
				return nil, errorAt("E_PROVIDER_LOAD", c.At, "provider %s: %v", src, err)
			}
			opened[src] = l
		}
		name := l.p.Schema().Name
		if err := proj.Providers.Register(l.p, l.dir, l.origin); err != nil {
			return nil, provider.WithAt(fmt.Errorf("%s: %w. %s names the other", c.At, err, first[name]), c.At)
		}
		if _, ok := first[name]; !ok {
			first[name] = c.At
			sources[name] = src
		}
		proj.names[c.At] = name
	}
	for _, name := range proj.Providers.Names() {
		if err := e.loadComponents(ctx, proj, name, sources[name]); err != nil {
			return nil, err
		}
	}
	if len(proj.Components) > 0 {
		entry := `import "./__components.js"; ` + string(m["__entry.js"].Data)
		m["__entry.js"] = &fstest.MapFile{Data: []byte(entry)}
		m["__components.js"] = &fstest.MapFile{Data: []byte(componentsModule(proj))}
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
				return nil, wrapAt(c.At, err)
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
	imports := map[string][]rewrite.Import{} // each file's, as written
	var defaultAt string                     // where the entry's default export is
	folders := []string{componentMount}
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if file != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "out" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(file, SchemaFile)); err == nil && file != dir {
				rel, _ := filepath.Rel(dir, file)
				folders = append(folders, filepath.ToSlash(rel)+"/")
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".js") {
			return nil
		}
		rel, _ := filepath.Rel(dir, file)
		rel = filepath.ToSlash(rel)
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		res, err := e.Rewriter.Rewrite(ctx, string(b), rel)
		if err != nil {
			return err
		}
		if rel == EntryFile {
			defaultAt = res.DefaultAt
		}
		imports[rel] = res.Imports
		m[rel] = &fstest.MapFile{Data: []byte(res.Code)}
		for _, p := range res.Providers {
			calls = append(calls, call{rel, p})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if err := checkImports(m, imports, folders); err != nil {
		return nil, nil, err
	}
	at, _ := json.Marshal(defaultAt)
	m["__entry.js"] = &fstest.MapFile{Data: []byte(`import * as ns from "./` + EntryFile + `"; __steierOutputs(ns, ` + string(at) + `);`)}
	return m, calls, nil
}

// checkImports follows the program's static imports from its entry, so
// each module the plan sandbox loads is a file of the project it read. A
// file nothing imports may import anything. A provider's modules are not
// the program's: its components are called on an instance.
func checkImports(m fstest.MapFS, imports map[string][]rewrite.Import, folders []string) error {
	seen := map[string]bool{EntryFile: true}
	queue := []string{EntryFile}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		for _, imp := range imports[rel] {
			if imp.Dynamic {
				continue
			}
			if !strings.HasPrefix(imp.Spec, "./") && !strings.HasPrefix(imp.Spec, "../") {
				return errorAt("E_IMPORT", imp.At, "%s is not a file of the project. A program imports its own modules by a path starting with ./ or ../, and a provider with steier.provider", imp.Spec)
			}
			name := path.Join(path.Dir(rel), imp.Spec)
			for _, f := range folders {
				if strings.HasPrefix(name, f) {
					return errorAt("E_IMPORT", imp.At, "%s is in a provider folder, not a module of the program. Call a provider's components on an instance of it", name)
				}
			}
			if m[name] == nil {
				return errorAt("E_IMPORT", imp.At, "%s is not a module of the program: the project has no %s, outside hidden folders, out and node_modules", imp.Spec, name)
			}
			if !seen[name] {
				seen[name] = true
				queue = append(queue, name)
			}
		}
	}
	return nil
}

// stageSource parses every source a call may name, so a mistake in one
// stage's source shows in every stage, and returns the one it names in
// stage.
func stageSource(c call, stage string) (provider.Source, error) {
	for _, v := range c.Source.Values() {
		if _, err := provider.ParseSource(v, c.file); err != nil {
			return provider.Source{}, wrapAt(c.At, err)
		}
	}
	return provider.ParseSource(c.Source.In(stage), c.file)
}

// SchemaFile marks a provider folder.
const SchemaFile = "schema.json"

// ComponentsFile is the module of a provider folder whose exports are the
// provider's components.
const ComponentsFile = "components.js"

// componentMount is the folder of the plan sandbox's module FS that holds
// each provider's component modules, under the provider's name. It is
// hidden, so no program file is read into it.
const componentMount = ".providers/"

// loadComponents rewrites the provider's components.js and the modules it
// imports, as program files are, into the project's FS under
// componentMount. An import must name a module of the provider's folder,
// and a steier.provider call is refused: a component uses the instances
// its caller passes it.
func (e *Engine) loadComponents(ctx context.Context, proj *Project, name string, src provider.Source) error {
	dir := proj.Providers.Dir(name)
	p, _ := proj.Providers.Lookup(name)
	sc := p.Schema()
	if _, err := os.Lstat(filepath.Join(dir, ComponentsFile)); errors.Is(err, fs.ErrNotExist) {
		if sc.ComponentsOnly() {
			return provider.Errorf("E_PROVIDER_LOAD", "provider %s from %s has no types, no reads and no %s: it offers nothing", name, src, ComponentsFile)
		}
		return nil
	}
	// The root keeps every read, through a symlink too, inside the folder.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return provider.Errorf("E_PROVIDER_LOAD", "provider %s: %v", name, err)
	}
	defer root.Close()
	shown := locationPrefix(src)
	mount := componentMount + name + "/"
	m := proj.FS.(fstest.MapFS)
	files := map[string]rewrite.Result{}
	queue := []string{ComponentsFile}
	from := map[string]string{} // where each module was first imported
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if _, ok := files[rel]; ok {
			continue
		}
		b, err := root.ReadFile(rel)
		if err != nil {
			if at, ok := from[rel]; ok {
				return errorAt("E_IMPORT", at, "provider %s has no module %s", name, rel)
			}
			return provider.Errorf("E_PROVIDER_LOAD", "provider %s: %v", name, err)
		}
		res, err := e.Rewriter.Rewrite(ctx, string(b), shown+rel)
		if err != nil {
			return err
		}
		if len(res.Providers) > 0 {
			return errorAt("E_PROVIDER_SOURCE", res.Providers[0].At, "a provider's components load no provider. Pass the instances a component uses in its arguments")
		}
		for _, imp := range res.Imports {
			next, err := confine(rel, imp)
			if err != nil {
				return err
			}
			if _, ok := from[next]; !ok {
				from[next] = imp.At
			}
			queue = append(queue, next)
		}
		files[rel] = res
		m[mount+rel] = &fstest.MapFile{Data: []byte(res.Code)}
	}
	file := shown + ComponentsFile
	services := map[string]string{}
	for t := range sc.Types {
		svc, _, _ := strings.Cut(t, ".")
		services[svc] = name + "." + t
	}
	for r := range sc.Reads {
		svc, _, _ := strings.Cut(r, ".")
		services[svc] = name + "." + r
	}
	names := exportNames(files, ComponentsFile, map[string]bool{})
	for _, n := range names {
		switch {
		case n == "default":
			return provider.Errorf("E_PROVIDER_LOAD", "%s: a component is called by its name, so export it by one, such as export function StaticSite(id, args, self), not as the default", file)
		case n == "then":
			return provider.Errorf("E_PROVIDER_LOAD", "%s: a component cannot be named then, which would make every instance of %s look like a promise", file, name)
		case services[n] != "":
			return provider.Errorf("E_PROVIDER_LOAD", "%s: the component %s.%s has the name of a service of %s, as in %s. Give one of them another name", file, name, n, name, services[n])
		}
	}
	proj.Components[name] = Components{File: file, Names: names}
	proj.mounts[mount] = shown
	return nil
}

// confine returns the module of the provider's folder that the import in
// the module rel names. It must be a path starting with ./ or ../ that
// stays inside the folder, named in a static import.
func confine(rel string, imp rewrite.Import) (string, error) {
	if imp.Dynamic {
		return "", errorAt("E_IMPORT", imp.At, "a component imports its modules with import declarations, not import()")
	}
	if !strings.HasPrefix(imp.Spec, "./") && !strings.HasPrefix(imp.Spec, "../") {
		return "", errorAt("E_IMPORT", imp.At, "%s is not a module of the provider's folder. A component imports only the folder's own modules, by a path starting with ./ or ../", imp.Spec)
	}
	next := path.Join(path.Dir(rel), imp.Spec)
	if !fs.ValidPath(next) || strings.Contains(imp.Spec, "\\") {
		return "", errorAt("E_IMPORT", imp.At, "%s is outside the provider's folder. A component imports only the folder's own modules", imp.Spec)
	}
	return next, nil
}

// exportNames returns what the module rel exports, with what it
// re-exports with export * from, which leaves out a default, sorted.
func exportNames(files map[string]rewrite.Result, rel string, seen map[string]bool) []string {
	if seen[rel] {
		return nil
	}
	seen[rel] = true
	res := files[rel]
	set := map[string]bool{}
	for _, n := range res.Exports {
		set[n] = true
	}
	for _, spec := range res.ExportAll {
		for _, n := range exportNames(files, path.Join(path.Dir(rel), spec), seen) {
			if n != "default" {
				set[n] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// locationPrefix is how locations name the provider folder of src: a
// folder of the project by its path from the project, and any other by its
// source, so a component's file reads the same on every machine.
func locationPrefix(src provider.Source) string {
	s := src.String()
	if src.Kind == provider.Local && src.Dir == "." {
		return ""
	}
	return strings.TrimPrefix(s, "./") + "/"
}

// componentsModule registers each provider's components with the prelude.
// The entry imports it before the program, so the components are in
// place when the program runs.
func componentsModule(proj *Project) string {
	var b strings.Builder
	names := make([]string, 0, len(proj.Components))
	for n := range proj.Components {
		names = append(names, n)
	}
	sort.Strings(names)
	for i, n := range names {
		fmt.Fprintf(&b, "import * as c%d from %q;\n", i, "./"+componentMount+n+"/"+ComponentsFile)
	}
	for i, n := range names {
		file, _ := json.Marshal(proj.Components[n].File)
		fmt.Fprintf(&b, "__steierComponents(%q, c%d, %s);\n", n, i, file)
	}
	return b.String()
}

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

// assetHash is the hash of the file or folder rel names in the project
// dir, as provider.AssetHash makes it.
func assetHash(dir, rel string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	sum, err := provider.AssetHash(root, rel)
	if err != nil {
		return "", provider.WithCode(provider.Code(err), fmt.Errorf("asset %w", err))
	}
	return sum, nil
}

// errorAt is a load error at at, a location the rewriter writes: its
// message leads with at, and it carries at's file and line.
func errorAt(code, at, format string, args ...any) error {
	return provider.WithAt(provider.Errorf(code, "%s: %s", at, fmt.Sprintf(format, args...)), at)
}

// wrapAt is err, keeping its code, at at, as errorAt places one.
func wrapAt(at string, err error) error {
	return provider.WithAt(fmt.Errorf("%s: %w", at, err), at)
}

// fail is a rule broken at at, as __fail reports one.
func fail(code, at, message string) string {
	b, _ := json.Marshal(Stop{Kind: StopError, Code: code, At: at, Message: message})
	return string(b)
}

func (e *Engine) runPass(ctx context.Context, proj *Project, assume []Assumption, state json.RawMessage, lk *Lookups) Pass {
	var p Pass
	if state == nil {
		state = json.RawMessage("{}")
	}
	if assume == nil {
		assume = []Assumption{}
	}
	aj, _ := json.Marshal(assume)
	rj, _ := json.Marshal(lk.Reads)
	asj, _ := json.Marshal(lk.Assets)
	ij, _ := json.Marshal(lk.Imports)
	sj, _ := json.Marshal(lk.Stacks)
	used := map[Use]bool{}
	stage, _ := json.Marshal(proj.Stage)
	names, _ := json.Marshal(proj.names)
	mounts, _ := json.Marshal(proj.mounts)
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
		for name, v := range map[string]string{"__ASSUME": string(aj), "__STATE": string(state), "__SCHEMA": string(proj.Schema), "__READS": string(rj), "__ASSETS": string(asj), "__IMPORTS": string(ij), "__STACKS": string(sj), "__STAGE": string(stage), "__PROVIDER_NAMES": string(names), "__MOUNTS": string(mounts)} {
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
		if se, ok := errors.AsType[*sandbox.ScriptError](err); ok {
			p.Stop = thrown(se, proj.mounts)
		} else {
			p.Err = err
		}
	}
	return p
}

// Pass runs the program, serving the reads, assets, imports and other
// stacks' outputs it asks for until it gets past them. Each is served off the sandbox, between passes.
func (e *Engine) Pass(ctx context.Context, proj *Project, assume []Assumption, state json.RawMessage, lk *Lookups) Pass {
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
				code := provider.Code(err)
				if code == "" {
					code = "E_ASSET_MISSING"
				}
				res.Error = &Failure{code, err.Error()}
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
	// The planner typed the result by the schema while it was pending, so
	// the result has to fit it.
	if rs, ok := p.Schema().ReadOf(r.Type); ok && rs.Result != nil {
		if err := rs.Result.CheckResult(val); err != nil {
			return ReadResult{Error: &Failure{"E_READ", fmt.Sprintf("%s returned a result its schema does not describe: %v", r.Type, err)}}
		}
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

// MaxPreviews is how many combinations of assumptions a plan previews.
// A decision that would make more is a plain cut.
const MaxPreviews = 4

// Plan is a pass and, when it ended at a boolean cut, a preview of each
// answer: the rest of the program run with that answer assumed. Assume
// holds the answers, in the order they were assumed.
type Plan struct {
	Assume   []Assumption
	Pass     Pass
	Previews []*Plan
}

// Plan runs the program against state and previews its decisions, up to
// MaxPreviews combinations of assumptions. A decision inside a preview
// adds a combination, as one preview becomes two. Decisions are previewed
// in the order the passes reach them, the earlier assumptions first, so
// a decision that would make a fifth combination ends its preview at a
// plain cut.
func (e *Engine) Plan(ctx context.Context, proj *Project, state json.RawMessage, lk *Lookups) *Plan {
	root := &Plan{Pass: e.Pass(ctx, proj, nil, state, lk)}
	combinations := 1
	queue := []*Plan{root}
	for len(queue) > 0 {
		pl := queue[0]
		queue = queue[1:]
		st := pl.Pass.Stop
		if st == nil || st.Kind != StopBoolean || st.Question == nil {
			continue
		}
		if combinations+1 > MaxPreviews {
			st.Kind = StopPlain
			st.Why = fmt.Sprintf("a decision past %d combinations of assumptions (%s)", MaxPreviews, st.Key)
			continue
		}
		combinations++
		for _, ans := range []bool{true, false} {
			next := append(slices.Clone(pl.Assume), Assumption{Key: st.Key, Question: *st.Question, Answer: ans})
			pv := &Plan{Assume: next, Pass: e.Pass(ctx, proj, next, state, lk)}
			pl.Previews = append(pl.Previews, pv)
			queue = append(queue, pv)
		}
	}
	return root
}
