// SPDX-License-Identifier: MIT

// Package jsdriver turns a schema, an ES module driver and the ajar host
// modules the driver imports into a provider.Provider.
//
// Every call runs in a fresh ajar sandbox that is closed before the call
// returns, so no state leaks from one resource to the next. The driver
// exports four async functions, each taking one object:
//
//	apply({ op, type, key, tag, project, stage, config, props, prior })
//	    → { physical, outputs }
//	refresh({ type, key, tag, project, stage, prior }) → { exists, drift, outputs }
//	destroy({ type, key, tag, project, stage, prior }) → anything
//	read({ type, project, stage, config, args }) → any JSON value
//
// prior is { physical, config, props, outputs } as the state recorded it,
// or null for a create. destroy is named for JavaScript, where delete is a
// reserved word. The driver does its I/O through the host modules, whose Go
// functions run off the sandbox's owner goroutine and resolve promises.
//
// Props reach the driver with secret handles in place. The driver passes
// them on to a host module, which decodes them into provider.Text and
// resolves them in Go, so a secret's value never enters the driver's VM.
//
// With STEIER_JOURNAL_DIR set, each call writes an ajar journal of
// everything that crossed into and out of the VM to that directory.
package jsdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/JayJamieson/ajar/platform"
	"github.com/JayJamieson/ajar/sandbox"
	"github.com/JayJamieson/ajar/source"

	"github.com/JayJamieson/steier/internal/provider"
)

// JournalEnv names the directory that receives a journal per driver call.
const JournalEnv = "STEIER_JOURNAL_DIR"

// Config describes a JavaScript provider.
type Config struct {
	// Name is the provider's registered name, used in journal file names.
	Name string
	// Schema is the provider's schema.json.
	Schema []byte
	// Source holds Entry and every module it imports.
	Source fs.FS
	// Entry is the driver module, "driver.js" if empty.
	Entry string
	// Modules returns the host modules for one call, bound to its Env, such
	// as a module that resolves secrets with env.Secrets. It runs once per
	// call. platform.Core() is always installed first.
	Modules func(ctx context.Context, env provider.Env) ([]sandbox.Installer, error)
	// CallTimeout bounds one call, 20 minutes if zero.
	CallTimeout time.Duration
}

type driver struct {
	cfg    Config
	schema provider.Schema
}

// New checks the schema and returns the provider.
func New(cfg Config) (provider.Provider, error) {
	s, err := provider.ParseSchema(cfg.Schema)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", cfg.Name, err)
	}
	if cfg.Entry == "" {
		cfg.Entry = "driver.js"
	}
	if cfg.CallTimeout == 0 {
		cfg.CallTimeout = 20 * time.Minute
	}
	if _, err := fs.Stat(cfg.Source, cfg.Entry); err != nil {
		return nil, fmt.Errorf("provider %s: %w", cfg.Name, err)
	}
	return &driver{cfg: cfg, schema: s}, nil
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

func (d *driver) call(ctx context.Context, env provider.Env, fn string, input, output any) (err error) {
	globals := []sandbox.Installer{platform.Core()}
	if d.cfg.Modules != nil {
		mods, err := d.cfg.Modules(ctx, env)
		if err != nil {
			return err
		}
		globals = append(globals, mods...)
	}
	log := env.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cfg := sandbox.Config{
		Source:      source.FS(d.cfg.Source),
		Globals:     globals,
		CallTimeout: d.cfg.CallTimeout,
		Log:         log.With("provider", d.cfg.Name),
		Name:        d.cfg.Name + "." + fn,
	}
	if dir := os.Getenv(JournalEnv); dir != "" {
		f, err := os.CreateTemp(dir, d.cfg.Name+"-"+fn+"-*.jsonl")
		if err != nil {
			return err
		}
		defer f.Close()
		cfg.Journal = f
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
	if err := sb.Load(ctx, d.cfg.Entry); err != nil {
		return scriptError(err)
	}
	in, err := json.Marshal(input)
	if err != nil {
		return err
	}
	out, err := sb.Call(ctx, fn, in)
	if err != nil {
		return scriptError(err)
	}
	if output == nil {
		return nil
	}
	if err := json.Unmarshal(out, output); err != nil {
		return fmt.Errorf("%s returned %s: %w", fn, out, err)
	}
	return nil
}

// scriptError keeps what the driver threw and drops the JavaScript stack.
func scriptError(err error) error {
	var se *sandbox.ScriptError
	if errors.As(err, &se) {
		if se.Name == "" || se.Name == "Error" {
			return errors.New(se.Message)
		}
		return fmt.Errorf("%s: %s", se.Name, se.Message)
	}
	return err
}
