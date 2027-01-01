// SPDX-License-Identifier: MIT

package slicer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	slicer "github.com/slicervm/sdk"
)

type VM struct {
	Hostname string   `json:"hostname"`
	IP       string   `json:"ip"`
	Group    string   `json:"group"`
	Tags     []string `json:"tags"`
}

type CreateVM struct {
	Group    string   `json:"group"`
	CPUs     int      `json:"cpus"`
	RamGB    int      `json:"ramGb"`
	Tags     []string `json:"tags"`
	Userdata string   `json:"userdata"`
}

type ExecResult struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

type Group struct {
	Name  string `json:"name"`
	CPUs  int    `json:"cpus"`
	RamGB int    `json:"ramGb"`
	Count int    `json:"count"`
}

// Backend is what the app:slicer host module needs from Slicer. Local paths
// are absolute and already confined to the project directory. DeleteVM and
// Remove succeed when the VM or file is already gone.
type Backend interface {
	Groups(ctx context.Context) ([]Group, error)
	FindVM(ctx context.Context, tag string) (*VM, error)
	ListVMs(ctx context.Context) ([]VM, error)
	CreateVM(ctx context.Context, req CreateVM) (VM, error)
	DeleteVM(ctx context.Context, group, hostname string) error
	Exec(ctx context.Context, hostname, command string, uid uint32, cwd string, env []string) (ExecResult, error)
	WriteFile(ctx context.Context, hostname, path string, data []byte, uid uint32, mode string) error
	CopyIn(ctx context.Context, hostname, local, path string, uid uint32, mode string) error
	CopyOut(ctx context.Context, hostname, path, local string) error
	Remove(ctx context.Context, hostname, path string) error
}

type sdkBackend struct{ c *slicer.SlicerClient }

func (b *sdkBackend) Groups(ctx context.Context) ([]Group, error) {
	gs, err := b.c.GetHostGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(gs))
	for _, g := range gs {
		out = append(out, Group{Name: g.Name, CPUs: g.CPUs, RamGB: int(g.RamBytes >> 30), Count: g.Count})
	}
	return out, nil
}

func fromNode(hostname, ip, group string, tags []string) VM {
	if i := strings.IndexByte(ip, '/'); i >= 0 {
		ip = ip[:i]
	}
	return VM{Hostname: hostname, IP: ip, Group: group, Tags: tags}
}

func (b *sdkBackend) FindVM(ctx context.Context, tag string) (*VM, error) {
	nodes, err := b.c.ListVMs(ctx, slicer.ListOptions{Tag: tag})
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if slices.Contains(n.Tags, tag) {
			vm := fromNode(n.Hostname, n.IP, n.HostGroup, n.Tags)
			return &vm, nil
		}
	}
	return nil, nil
}

func (b *sdkBackend) ListVMs(ctx context.Context) ([]VM, error) {
	nodes, err := b.c.ListVMs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]VM, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, fromNode(n.Hostname, n.IP, n.HostGroup, n.Tags))
	}
	return out, nil
}

func (b *sdkBackend) CreateVM(ctx context.Context, req CreateVM) (VM, error) {
	r := slicer.SlicerCreateNodeRequest{CPUs: req.CPUs, RamBytes: int64(req.RamGB) << 30, Tags: req.Tags, Userdata: req.Userdata, Persistent: true}
	wait := slicer.SlicerCreateNodeWaitAgent
	if req.Userdata != "" {
		wait = slicer.SlicerCreateNodeWaitUserdata
	}
	res, err := b.c.CreateVMWithOptions(ctx, req.Group, r, slicer.SlicerCreateNodeOptions{Wait: wait, Timeout: 10 * time.Minute})
	if err != nil {
		return VM{}, err
	}
	group := res.HostGroup
	if group == "" {
		group = req.Group
	}
	return fromNode(res.Hostname, res.IP, group, req.Tags), nil
}

func (b *sdkBackend) DeleteVM(ctx context.Context, group, hostname string) error {
	_, err := b.c.DeleteVM(ctx, group, hostname)
	var apiErr *slicer.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == 404 {
		return nil
	}
	return err
}

func (b *sdkBackend) Exec(ctx context.Context, hostname, command string, uid uint32, cwd string, env []string) (ExecResult, error) {
	r, err := b.c.ExecBuffered(ctx, hostname, slicer.SlicerExecRequest{Command: command, Shell: "/bin/bash", UID: uid, GID: uid, Cwd: cwd, Env: env, Stdout: true, Stderr: true})
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{ExitCode: r.ExitCode, Stdout: r.Stdout, Stderr: r.Stderr}, nil
}

func (b *sdkBackend) WriteFile(ctx context.Context, hostname, path string, data []byte, uid uint32, mode string) error {
	return b.c.WriteFile(ctx, hostname, path, data, uid, uid, mode)
}

func (b *sdkBackend) CopyIn(ctx context.Context, hostname, local, path string, uid uint32, mode string) error {
	return b.c.CpToVM(ctx, hostname, local, path, uid, uid, mode, "binary")
}

func (b *sdkBackend) CopyOut(ctx context.Context, hostname, path, local string) error {
	return b.c.CpFromVM(ctx, hostname, path, local, "", "binary")
}

func (b *sdkBackend) Remove(ctx context.Context, hostname, path string) error {
	nodes, err := b.c.ListVMs(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(nodes, func(n slicer.SlicerNode) bool { return n.Hostname == hostname }) {
		return nil
	}
	ok, err := b.c.Exists(ctx, hostname, path)
	if err != nil || !ok {
		return err
	}
	return b.c.Remove(ctx, hostname, path, false)
}

type fakeVM struct {
	VM
	Files map[string]string `json:"files"`
	Ran   []string          `json:"ran"`
}

type fakeBackend struct {
	mu   sync.Mutex
	path string
	Next int                `json:"next"`
	VMs  map[string]*fakeVM `json:"vms"`
}

func loadFake(path string) (*fakeBackend, error) {
	f := &fakeBackend{path: path, VMs: map[string]*fakeVM{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return f, json.Unmarshal(b, f)
}

// saveLocked persists the fake after a change, so the next steier process,
// or a test tampering with it, sees what this one did.
func (f *fakeBackend) saveLocked() error {
	b, _ := json.MarshalIndent(f, "", "  ")
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *fakeBackend) vm(hostname string) (*fakeVM, error) {
	v := f.VMs[hostname]
	if v == nil {
		return nil, fmt.Errorf("fake: no VM %s", hostname)
	}
	return v, nil
}

func (f *fakeBackend) Groups(ctx context.Context) ([]Group, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []Group{{Name: "vm", CPUs: 2, RamGB: 4, Count: len(f.VMs)}}, nil
}

func (f *fakeBackend) FindVM(ctx context.Context, tag string) (*VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.VMs {
		if slices.Contains(v.Tags, tag) {
			vm := v.VM
			return &vm, nil
		}
	}
	return nil, nil
}

func (f *fakeBackend) ListVMs(ctx context.Context) ([]VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []VM{}
	for _, v := range f.VMs {
		out = append(out, v.VM)
	}
	return out, nil
}

func (f *fakeBackend) CreateVM(ctx context.Context, req CreateVM) (VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Next++
	group := req.Group
	if group == "" {
		group = "vm"
	}
	v := &fakeVM{VM: VM{Hostname: fmt.Sprintf("%s-%d", group, f.Next), IP: fmt.Sprintf("192.168.137.%d", f.Next+1), Group: group, Tags: req.Tags}, Files: map[string]string{}}
	f.VMs[v.Hostname] = v
	return v.VM, f.saveLocked()
}

func (f *fakeBackend) DeleteVM(ctx context.Context, group, hostname string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.VMs, hostname)
	return f.saveLocked()
}

func (f *fakeBackend) Exec(ctx context.Context, hostname, command string, uid uint32, cwd string, env []string) (ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.vm(hostname)
	if err != nil {
		return ExecResult{}, err
	}
	v.Ran = append(v.Ran, command)
	if p, ok := strings.CutPrefix(command, "cat "); ok {
		return ExecResult{Stdout: v.Files[p]}, nil
	}
	if rest, ok := strings.CutPrefix(command, "sha256sum "); ok {
		path := strings.Trim(strings.Fields(rest)[0], `"`)
		data, ok := v.Files[path]
		if !ok {
			return ExecResult{ExitCode: 1, Stderr: "no such file"}, nil
		}
		sum := sha256.Sum256([]byte(data))
		return ExecResult{Stdout: hex.EncodeToString(sum[:]) + "\n"}, nil
	}
	if i := strings.Index(command, "| tee "); i >= 0 {
		out := "fake output of: " + strings.TrimSpace(command[:i]) + "\n"
		v.Files[strings.Fields(command[i+len("| tee "):])[0]] = out
		return ExecResult{Stdout: out}, f.saveLocked()
	}
	if strings.HasPrefix(command, "exit ") {
		return ExecResult{ExitCode: 1, Stderr: "fake failure"}, nil
	}
	return ExecResult{Stdout: "fake: ran " + command + "\n"}, nil
}

func (f *fakeBackend) WriteFile(ctx context.Context, hostname, path string, data []byte, uid uint32, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.vm(hostname)
	if err != nil {
		return err
	}
	v.Files[path] = string(data)
	return f.saveLocked()
}

func (f *fakeBackend) CopyIn(ctx context.Context, hostname, local, path string, uid uint32, mode string) error {
	b, err := os.ReadFile(local)
	if err != nil {
		return err
	}
	return f.WriteFile(ctx, hostname, path, b, uid, mode)
}

func (f *fakeBackend) CopyOut(ctx context.Context, hostname, path, local string) error {
	f.mu.Lock()
	v, err := f.vm(hostname)
	var data string
	var ok bool
	if err == nil {
		data, ok = v.Files[path]
	}
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("fake: %s has no file %s", hostname, path)
	}
	return os.WriteFile(local, []byte(data), 0o644)
}

func (f *fakeBackend) Remove(ctx context.Context, hostname, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.VMs[hostname]; v != nil {
		delete(v.Files, path)
	}
	return f.saveLocked()
}

func sha256File(path string) (string, int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), int64(len(b)), nil
}
