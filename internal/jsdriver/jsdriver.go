// SPDX-License-Identifier: MIT

// Package jsdriver loads the JavaScript folders steier runs in ajar
// sandboxes with its platform modules: a provider folder, with a schema.json
// and an ES module driver.js, and a state store folder, with store.js (see
// store.go). A provider with no types and no reads needs no driver.js: it
// offers only components, which the engine runs in the plan sandbox.
//
// Every call runs in a fresh sandbox that is closed before the call returns,
// so no state leaks from one resource to the next. The driver exports four
// async functions, each taking one object, and may export a fifth:
//
//	apply({ op, type, key, tag, project, stage, config, props, prior })
//	    → { physical, outputs }
//	refresh({ type, key, tag, project, stage, prior }) → { exists, drift, outputs }
//	destroy({ type, key, tag, project, stage, prior }) → anything
//	read({ type, project, stage, config, args }) → any JSON value
//	import({ type, key, tag, project, stage, config, physical })
//	    → { physical, props, outputs }
//
// prior is { physical, config, props, outputs } as the state recorded it,
// or null for a create. destroy is named for JavaScript, where delete is a
// reserved word. import is one too, so a driver exports it with
// export { importThing as import }. A driver without it cannot adopt. The driver reaches the world through steier:http and
// steier:fs, whose Go functions run off the sandbox's owner goroutine and
// resolve promises.
//
// Config and props reach the driver with secret handles in place. The
// driver passes them on to steier:http, which resolves them in Go at send
// time, so a secret's value never enters the driver's VM.
//
// With STEIER_JOURNAL_DIR set, each call writes an ajar journal of
// everything that crossed into and out of the VM to that directory.
package jsdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/JayJamieson/ajar/platform"
	"github.com/JayJamieson/ajar/sandbox"
	"github.com/JayJamieson/ajar/source"

	"github.com/JayJamieson/steier/internal/provider"
)

// JournalEnv names the directory that receives a journal per driver call.
const JournalEnv = "STEIER_JOURNAL_DIR"

// SchemaFile and DriverFile are what make a folder a provider.
const (
	SchemaFile = "schema.json"
	DriverFile = "driver.js"
)

// CallTimeout bounds one driver call whose context has no deadline. A
// deadline on the context bounds the call instead, so a timeout longer
// than this one holds.
const CallTimeout = provider.DefaultTimeout

// folder is a folder of JavaScript modules that steier calls into: a
// provider's driver or a state store.
type folder struct {
	dir   string
	kind  string // "provider" or "store", for log lines
	name  string
	entry string
}

type driver struct {
	folder
	schema provider.Schema
}

// Load opens the provider folder dir. The driver may import other modules
// in the folder, and nothing outside it.
func Load(dir string) (provider.Provider, error) {
	b, err := os.ReadFile(filepath.Join(dir, SchemaFile))
	if err != nil {
		return nil, fmt.Errorf("no provider in %s: %w", dir, err)
	}
	s, err := provider.ParseSchema(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, SchemaFile), err)
	}
	// A provider with no types and no reads has nothing for a driver to do:
	// it offers only components, which run in the plan sandbox.
	if _, err := os.Stat(filepath.Join(dir, DriverFile)); err != nil && !s.ComponentsOnly() {
		return nil, fmt.Errorf("provider %s has no %s: %w", s.Name, DriverFile, err)
	}
	return &driver{folder: folder{dir: dir, kind: "provider", name: s.Name, entry: DriverFile}, schema: s}, nil
}

func (d *driver) Schema() provider.Schema { return d.schema }

type where struct {
	Project string `json:"project"`
	Stage   string `json:"stage"`
}

func at(env provider.Env) where { return where{env.Project, env.Stage} }

type resourceInput struct {
	where
	Type  string          `json:"type"`
	Key   string          `json:"key"`
	Tag   string          `json:"tag"`
	Prior *provider.Prior `json:"prior"`
}

func (d *driver) Apply(ctx context.Context, req provider.ApplyRequest) (provider.ApplyResult, error) {
	in := struct {
		resourceInput
		Op     provider.Op     `json:"op"`
		Config json.RawMessage `json:"config"`
		Props  json.RawMessage `json:"props"`
	}{resourceInput{at(req.Env), req.Type, req.Key, req.Env.Tag(req.Key), req.Prior}, req.Op, req.Config, req.Props}
	var out provider.ApplyResult
	err := d.call(ctx, req.Env, "apply", in, &out)
	return out, err
}

func (d *driver) Refresh(ctx context.Context, req provider.RefreshRequest) (provider.RefreshResult, error) {
	in := resourceInput{at(req.Env), req.Type, req.Key, req.Env.Tag(req.Key), &req.Prior}
	var out provider.RefreshResult
	err := d.call(ctx, req.Env, "refresh", in, &out)
	return out, err
}

func (d *driver) Delete(ctx context.Context, req provider.DeleteRequest) error {
	in := resourceInput{at(req.Env), req.Type, req.Key, req.Env.Tag(req.Key), &req.Prior}
	return d.call(ctx, req.Env, "destroy", in, nil)
}

func (d *driver) Read(ctx context.Context, req provider.ReadRequest) (json.RawMessage, error) {
	in := struct {
		where
		Type   string          `json:"type"`
		Config json.RawMessage `json:"config"`
		Args   json.RawMessage `json:"args"`
	}{at(req.Env), req.Type, req.Config, req.Args}
	var out json.RawMessage
	err := d.call(ctx, req.Env, "read", in, &out)
	return out, err
}

func (d *driver) Import(ctx context.Context, req provider.ImportRequest) (provider.ImportResult, error) {
	in := struct {
		where
		Type     string          `json:"type"`
		Key      string          `json:"key"`
		Tag      string          `json:"tag"`
		Config   json.RawMessage `json:"config"`
		Physical string          `json:"physical"`
	}{at(req.Env), req.Type, req.Key, req.Env.Tag(req.Key), req.Config, req.Physical}
	var out provider.ImportResult
	if err := d.call(ctx, req.Env, "import", in, &out); err != nil {
		// ajar says an export is missing only in its message.
		if strings.Contains(err.Error(), `has no exported function "import"`) {
			return out, provider.Errorf("E_NO_IMPORT", "provider %s cannot adopt: its driver exports no import", d.name)
		}
		return out, err
	}
	if out.Physical == "" {
		out.Physical = req.Physical
	}
	return out, nil
}

// call runs fn from the folder's entry module in a fresh sandbox, closed
// before call returns.
func (f *folder) call(ctx context.Context, env provider.Env, fn string, input, output any) (err error) {
	if env.Secrets == nil {
		env.Secrets = provider.StaticSecrets{}
	}
	globals := []sandbox.Installer{platform.Core(), httpModule(env), fsModule(env)}
	log := env.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cfg := sandbox.Config{
		Source:      source.Dir(f.dir),
		Globals:     globals,
		CallTimeout: CallTimeout,
		Log:         log.With(f.kind, f.name),
		Name:        f.name + "." + fn,
	}
	// ajar ends a call at the earlier of ctx's deadline and CallTimeout.
	// A caller that sets a deadline has chosen the limit.
	if _, ok := ctx.Deadline(); ok {
		cfg.CallTimeout = 0
	}
	if dir := os.Getenv(JournalEnv); dir != "" {
		j, err := os.CreateTemp(dir, f.name+"-"+fn+"-*.jsonl")
		if err != nil {
			return err
		}
		defer j.Close()
		cfg.Journal = j
	}
	sb, err := sandbox.New(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := sb.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()
	if err := sb.Load(ctx, f.entry); err != nil {
		return callError(fn, err)
	}
	in, err := json.Marshal(input)
	if err != nil {
		return err
	}
	out, err := sb.Call(ctx, fn, in)
	if err != nil {
		return callError(fn, err)
	}
	if output == nil {
		return nil
	}
	if err := json.Unmarshal(out, output); err != nil {
		return fmt.Errorf("%s returned %s: %w", fn, out, err)
	}
	return nil
}

var codeName = regexp.MustCompile(`^E_[A-Z0-9_]+$`)

// callError is the error of a call to fn: E_TIMEOUT when it ran past its
// deadline, or what scriptError makes of it.
func callError(fn string, err error) error {
	if errors.Is(err, sandbox.ErrDeadline) {
		return provider.Errorf("E_TIMEOUT", "%s ran past its time limit", fn)
	}
	return scriptError(err)
}

// FixLine starts the last line of a thrown error's message that gives its
// fix, the concrete next step, such as "fix: adopt it with { adopt: "vm-3" }".
const FixLine = "\nfix: "

// scriptError keeps what the driver threw and drops the JavaScript stack.
// An error named with an E_ code carries that code, and a message whose
// last line starts with "fix: " carries that fix.
func scriptError(err error) error {
	var se *sandbox.ScriptError
	if !errors.As(err, &se) {
		return err
	}
	switch {
	case codeName.MatchString(se.Name):
		msg, fix := se.Message, ""
		if i := strings.LastIndex(msg, FixLine); i >= 0 {
			msg, fix = msg[:i], strings.TrimSpace(msg[i+len(FixLine):])
		}
		return provider.WithFix(provider.Errorf(se.Name, "%s", msg), fix)
	case se.Name == "" || se.Name == "Error":
		return errors.New(se.Message)
	default:
		return fmt.Errorf("%s: %s", se.Name, se.Message)
	}
}
