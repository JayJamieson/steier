// SPDX-License-Identifier: MIT

package slicer

import (
	"context"
	"os"
	"path/filepath"

	"github.com/JayJamieson/ajar/host"

	"github.com/JayJamieson/steier/internal/provider"
)

// slicerError reaches the driver as a HostError with code SLICER and the
// error's text, with secrets redacted.
type slicerError struct {
	code, msg string
}

func (e *slicerError) Error() string { return e.msg }
func (e *slicerError) Code() string  { return e.code }

type hostFile struct {
	Hostname string        `json:"hostname"`
	Path     string        `json:"path"`
	Local    string        `json:"local"`
	Content  provider.Text `json:"content"`
	UID      uint32        `json:"uid"`
	Mode     string        `json:"mode"`
}

type hostExec struct {
	Hostname string                   `json:"hostname"`
	Command  provider.Text            `json:"command"`
	UID      uint32                   `json:"uid"`
	Cwd      string                   `json:"cwd"`
	Env      map[string]provider.Text `json:"env"`
}

type copied struct {
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// module is app:slicer for one driver call. Each function runs on its own
// goroutine, so a slow Slicer call never blocks the driver's VM. Secret
// handles in a file's content or a command resolve here, and every result
// and error passes through env.Secrets.Redact before it reaches the driver.
func module(b Backend, env provider.Env) *host.Module {
	if env.Secrets == nil {
		env.Secrets = provider.StaticSecrets{}
	}
	fail := func(err error) error {
		if err == nil {
			return nil
		}
		code := provider.Code(err)
		if code == "" {
			code = "SLICER"
		}
		return &slicerError{code, env.Secrets.Redact(err.Error())}
	}
	resolve := func(t provider.Text) (string, error) { return t.Resolve(env.Secrets) }
	return host.NewModule("app:slicer").
		Func("groups", host.Fn(func(ctx context.Context, _ struct{}) ([]Group, error) {
			g, err := b.Groups(ctx)
			return g, fail(err)
		})).
		Func("findVM", host.Fn(func(ctx context.Context, a struct {
			Tag string `json:"tag"`
		}) (*VM, error) {
			v, err := b.FindVM(ctx, a.Tag)
			return v, fail(err)
		})).
		Func("listVMs", host.Fn(func(ctx context.Context, _ struct{}) ([]VM, error) {
			v, err := b.ListVMs(ctx)
			return v, fail(err)
		})).
		Func("createVM", host.Fn(func(ctx context.Context, a CreateVM) (VM, error) {
			v, err := b.CreateVM(ctx, a)
			return v, fail(err)
		})).
		Func("deleteVM", host.Fn(func(ctx context.Context, a VM) (struct{}, error) {
			return struct{}{}, fail(b.DeleteVM(ctx, a.Group, a.Hostname))
		})).
		Func("exec", host.Fn(func(ctx context.Context, a hostExec) (ExecResult, error) {
			cmd, err := resolve(a.Command)
			if err != nil {
				return ExecResult{}, fail(err)
			}
			vars := make([]string, 0, len(a.Env))
			for k, v := range a.Env {
				s, err := resolve(v)
				if err != nil {
					return ExecResult{}, fail(err)
				}
				vars = append(vars, k+"="+s)
			}
			r, err := b.Exec(ctx, a.Hostname, cmd, a.UID, a.Cwd, vars)
			r.Stdout, r.Stderr = env.Secrets.Redact(r.Stdout), env.Secrets.Redact(r.Stderr)
			return r, fail(err)
		})).
		Func("writeFile", host.Fn(func(ctx context.Context, a hostFile) (struct{}, error) {
			content, err := resolve(a.Content)
			if err != nil {
				return struct{}{}, fail(err)
			}
			return struct{}{}, fail(b.WriteFile(ctx, a.Hostname, a.Path, []byte(content), a.UID, a.Mode))
		})).
		Func("copyIn", host.Fn(func(ctx context.Context, a hostFile) (struct{}, error) {
			local, err := env.Local(a.Local)
			if err != nil {
				return struct{}{}, fail(err)
			}
			return struct{}{}, fail(b.CopyIn(ctx, a.Hostname, local, a.Path, a.UID, a.Mode))
		})).
		Func("copyOut", host.Fn(func(ctx context.Context, a hostFile) (copied, error) {
			local, err := env.Local(a.Local)
			if err != nil {
				return copied{}, fail(err)
			}
			if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
				return copied{}, fail(err)
			}
			if err := b.CopyOut(ctx, a.Hostname, a.Path, local); err != nil {
				return copied{}, fail(err)
			}
			sum, n, err := sha256File(local)
			return copied{sum, n}, fail(err)
		})).
		Func("remove", host.Fn(func(ctx context.Context, a hostFile) (struct{}, error) {
			return struct{}{}, fail(b.Remove(ctx, a.Hostname, a.Path))
		}))
}
