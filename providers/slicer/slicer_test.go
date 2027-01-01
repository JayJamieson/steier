// SPDX-License-Identifier: MIT

package slicer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

func TestSlicerOverTheFake(t *testing.T) {
	leakcheck.Check(t)
	dir := t.TempDir()
	fake, err := loadFake(filepath.Join(dir, FakeFile))
	if err != nil {
		t.Fatal(err)
	}
	p := NewWithBackend(fake)
	ctx := context.Background()
	env := provider.Env{Project: "lab", Stage: "dev", Dir: dir, Secrets: provider.StaticSecrets{"tok": "t0ps3cret"}}
	apply := func(typ, key, props string, prior *provider.Prior) provider.ApplyResult {
		t.Helper()
		op := provider.Create
		if prior != nil {
			op = provider.Update
		}
		res, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: op, Type: typ, Key: key, Config: json.RawMessage(`{"group":"vm"}`), Props: json.RawMessage(props), Prior: prior})
		if err != nil {
			t.Fatalf("apply %s: %v", key, err)
		}
		return res
	}

	vm := apply("slicer.vm.VM", "slicer.vm.VM:web", `{"cpus":1}`, nil)
	if vm.Physical != "vm-1" || string(vm.Outputs) != `{"hostname":"vm-1","ip":"192.168.137.2","group":"vm"}` {
		t.Errorf("vm = %+v %s", vm, vm.Outputs)
	}
	if got := fake.VMs["vm-1"].Tags; len(got) != 1 || got[0] != "steier=lab/dev/slicer.vm.VM:web" {
		t.Errorf("tags = %v", got)
	}
	// A create after a crash that lost the state adopts the tagged VM.
	if again := apply("slicer.vm.VM", "slicer.vm.VM:web", `{"cpus":1}`, nil); again.Physical != "vm-1" || len(fake.VMs) != 1 {
		t.Errorf("a second create made %d VMs", len(fake.VMs))
	}

	file := apply("slicer.vm.File", "slicer.vm.File:secret", `{"vm":"vm-1","path":"/etc/s","content":{"$join":["TOKEN=",{"$secret":"secret:tok"}]}}`, nil)
	if fake.VMs["vm-1"].Files["/etc/s"] != "TOKEN=t0ps3cret" {
		t.Errorf("file content = %q", fake.VMs["vm-1"].Files["/etc/s"])
	}
	cat := apply("slicer.vm.Exec", "slicer.vm.Exec:cat", `{"vm":"vm-1","run":"cat /etc/s"}`, nil)
	if !strings.Contains(string(cat.Outputs), `"stdout":"TOKEN=***"`) {
		t.Errorf("a command printing the secret returned %s", cat.Outputs)
	}

	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	apply("slicer.vm.File", "slicer.vm.File:page", `{"vm":"vm-1","path":"/var/www/index.html","source":{"path":"page.html","hash":"x"}}`, nil)
	dl := apply("slicer.vm.Download", "slicer.vm.Download:page", `{"vm":"vm-1","path":"/var/www/index.html","dest":"out/page.html"}`, nil)
	if b, _ := os.ReadFile(filepath.Join(dir, "out", "page.html")); string(b) != "<h1>hi</h1>" || !strings.Contains(string(dl.Outputs), `"bytes":11`) {
		t.Errorf("download = %s, file %q", dl.Outputs, b)
	}
	if _, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "slicer.vm.Download", Key: "k", Props: json.RawMessage(`{"vm":"vm-1","path":"/x","dest":"../escape"}`)}); err == nil || !strings.Contains(err.Error(), "not a path inside the project") {
		t.Errorf("a download outside the project = %v", err)
	}
	if _, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "slicer.vm.Exec", Key: "k", Props: json.RawMessage(`{"vm":"vm-1","run":"exit 1"}`)}); err == nil || !strings.Contains(err.Error(), "exit 1: fake failure") {
		t.Errorf("a failing command = %v", err)
	}

	fprior := provider.Prior{Physical: file.Physical, Props: json.RawMessage(`{"vm":"vm-1","path":"/etc/s"}`), Outputs: file.Outputs}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.File", Prior: fprior}); err != nil || !r.Exists || len(r.Drift) != 0 {
		t.Errorf("refresh of an untouched file = %+v, %v", r, err)
	}
	fake.VMs["vm-1"].Files["/etc/s"] = "tampered"
	if r, _ := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.File", Prior: fprior}); len(r.Drift) != 1 {
		t.Errorf("refresh of a tampered file = %+v", r)
	}

	vprior := provider.Prior{Physical: vm.Physical, Outputs: vm.Outputs}
	for range 2 {
		if err := p.Delete(ctx, provider.DeleteRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Prior: vprior}); err != nil {
			t.Errorf("delete: %v", err)
		}
	}
	if r, _ := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Prior: vprior}); r.Exists {
		t.Error("refresh found a deleted VM")
	}

	g, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Args: json.RawMessage(`{"name":"vm"}`)})
	if err != nil || !strings.Contains(string(g), `"name":"vm"`) {
		t.Errorf("read = %s, %v", g, err)
	}
	saved, _ := os.ReadFile(filepath.Join(dir, FakeFile))
	if !strings.Contains(string(saved), `"vms": {}`) {
		t.Errorf("the fake did not persist the delete:\n%s", saved)
	}
}

func TestBackendFromEnv(t *testing.T) {
	leakcheck.Check(t)
	t.Setenv("SLICER_URL", "")
	env := provider.Env{Project: "p", Stage: "dev", Dir: t.TempDir()}
	_, err := New().Read(context.Background(), provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Args: json.RawMessage(`{"name":"vm"}`)})
	if err == nil || !strings.Contains(err.Error(), "SLICER_URL=fake") {
		t.Errorf("with no SLICER_URL = %v", err)
	}
	t.Setenv("SLICER_URL", "fake")
	if _, err := New().Read(context.Background(), provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Args: json.RawMessage(`{"name":"vm"}`)}); err != nil {
		t.Errorf("with SLICER_URL=fake = %v", err)
	}
}
