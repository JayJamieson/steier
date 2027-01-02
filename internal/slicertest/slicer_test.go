// SPDX-License-Identifier: MIT

package slicertest_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/jsdriver"
	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/slicertest"
)

// TestSlicerProvider drives providers/slicer, the real driver, over the
// wire protocol against the fake daemon.
func TestSlicerProvider(t *testing.T) {
	leakcheck.Check(t)
	fake := slicertest.Start(t, "tok-123")
	p, err := jsdriver.Load(filepath.Join("..", "..", "providers", "slicer"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx := context.Background()
	env := provider.Env{Project: "lab", Stage: "dev", Dir: dir, Secrets: provider.StaticSecrets{"slicer_token": "tok-123", "tok": "t0ps3cret"}}
	config := json.RawMessage(`{"url":"` + fake.Socket + `","token":{"$secret":"secret:slicer_token"},"group":"vm"}`)
	apply := func(typ, key, props string) provider.ApplyResult {
		t.Helper()
		res, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: typ, Key: key, Config: config, Props: json.RawMessage(props)})
		if err != nil {
			t.Fatalf("apply %s: %v", key, err)
		}
		return res
	}

	vm := apply("slicer.vm.VM", "slicer.vm.VM:web", `{"cpus":1,"tags":["role=web"]}`)
	if vm.Physical != "vm-1" || string(vm.Outputs) != `{"hostname":"vm-1","ip":"192.168.137.2","group":"vm"}` {
		t.Errorf("vm = %+v %s", vm, vm.Outputs)
	}
	if got := fake.VMs()["vm-1"].Tags; strings.Join(got, ",") != "steier=lab/dev/slicer.vm.VM:web,role=web" {
		t.Errorf("tags = %v", got)
	}
	// A create after a crash that lost the state adopts the tagged VM.
	if again := apply("slicer.vm.VM", "slicer.vm.VM:web", `{"cpus":1}`); again.Physical != "vm-1" || len(fake.VMs()) != 1 {
		t.Errorf("a second create made %d VMs", len(fake.VMs()))
	}

	file := apply("slicer.vm.File", "slicer.vm.File:secret", `{"vm":"vm-1","path":"/etc/s","content":{"$join":["TOKEN=",{"$secret":"secret:tok"}]}}`)
	if got := fake.VMs()["vm-1"].Files["/etc/s"]; got != "TOKEN=t0ps3cret" {
		t.Errorf("file content = %q", got)
	}
	cat := apply("slicer.vm.Exec", "slicer.vm.Exec:cat", `{"vm":"vm-1","run":"cat /etc/s","env":{"A":"1","T":{"$secret":"secret:tok"}}}`)
	if !strings.Contains(string(cat.Outputs), `"stdout":"TOKEN=***"`) {
		t.Errorf("a command printing the secret returned %s", cat.Outputs)
	}
	if env := fake.VMs()["vm-1"].Env; strings.Join(env[len(env)-1], ",") != "A=1,T=t0ps3cret" {
		t.Errorf("exec env = %v", env)
	}

	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	apply("slicer.vm.File", "slicer.vm.File:page", `{"vm":"vm-1","path":"/var/www/index.html","source":{"path":"page.html","hash":"x"}}`)
	dl := apply("slicer.vm.Download", "slicer.vm.Download:page", `{"vm":"vm-1","path":"/var/www/index.html","dest":"out/page.html"}`)
	if b, _ := os.ReadFile(filepath.Join(dir, "out", "page.html")); string(b) != "<h1>hi</h1>" || !strings.Contains(string(dl.Outputs), `"bytes":11`) {
		t.Errorf("download = %s, file %q", dl.Outputs, b)
	}
	_, err = p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "slicer.vm.Download", Key: "k", Config: config, Props: json.RawMessage(`{"vm":"vm-1","path":"/var/www/index.html","dest":"../escape"}`)})
	if err == nil || !strings.Contains(err.Error(), "not a path inside the project") {
		t.Errorf("a download outside the project = %v", err)
	}
	_, err = p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "slicer.vm.Exec", Key: "k", Config: config, Props: json.RawMessage(`{"vm":"vm-1","run":"exit 1"}`)})
	if err == nil || !strings.Contains(err.Error(), "exit 1: fake failure") {
		t.Errorf("a failing command = %v", err)
	}

	fprior := provider.Prior{Physical: file.Physical, Config: config, Props: json.RawMessage(`{"vm":"vm-1","path":"/etc/s"}`), Outputs: file.Outputs}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.File", Prior: fprior}); err != nil || !r.Exists || len(r.Drift) != 0 {
		t.Errorf("refresh of an untouched file = %+v, %v", r, err)
	}
	fake.SetFile("vm-1", "/etc/s", "tampered")
	if r, _ := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.File", Prior: fprior}); len(r.Drift) != 1 {
		t.Errorf("refresh of a tampered file = %+v", r)
	}
	for range 2 {
		if err := p.Delete(ctx, provider.DeleteRequest{Env: env, Type: "slicer.vm.File", Prior: fprior}); err != nil {
			t.Errorf("file delete: %v", err)
		}
	}
	if _, ok := fake.VMs()["vm-1"].Files["/etc/s"]; ok {
		t.Error("delete left the file")
	}

	vprior := provider.Prior{Physical: vm.Physical, Config: config, Outputs: vm.Outputs}
	for range 2 {
		if err := p.Delete(ctx, provider.DeleteRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Prior: vprior}); err != nil {
			t.Errorf("a delete of a VM that is gone should succeed: %v", err)
		}
	}
	if r, _ := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Prior: vprior}); r.Exists {
		t.Error("refresh found a deleted VM")
	}

	g, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Config: config, Args: json.RawMessage(`{"name":"vm"}`)})
	if err != nil || string(g) != `{"name":"vm","cpus":2,"ramGb":4,"count":0}` {
		t.Errorf("read = %s, %v", g, err)
	}
	bad := json.RawMessage(`{"url":"` + fake.Socket + `","token":"wrong"}`)
	if _, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Config: bad, Args: json.RawMessage(`{"name":"vm"}`)}); provider.Code(err) != "E_SLICER_API" || !strings.Contains(err.Error(), "401") {
		t.Errorf("a wrong token = %v", err)
	}
	if _, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "slicer.groups.getGroup", Config: config, Args: json.RawMessage(`{"name":"gpu"}`)}); provider.Code(err) != "E_NOT_FOUND" || err.Error() != "no host group gpu; there are vm" {
		t.Errorf("a missing group = %q (%s)", err, provider.Code(err))
	}
}

// TestSlicerImport adopts a VM steier did not create, by its hostname.
func TestSlicerImport(t *testing.T) {
	leakcheck.Check(t)
	fake := slicertest.Start(t, "tok-123")
	p, err := jsdriver.Load(filepath.Join("..", "..", "providers", "slicer"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	env := provider.Env{Project: "lab", Stage: "dev", Dir: t.TempDir(), Secrets: provider.StaticSecrets{"slicer_token": "tok-123"}}
	config := json.RawMessage(`{"url":"` + fake.Socket + `","token":{"$secret":"secret:slicer_token"}}`)
	host := fake.AddVM("vm", "role=db", "steier=other/dev/slicer.vm.VM:db")
	imp := func(typ, physical string) (provider.ImportResult, error) {
		return p.Import(ctx, provider.ImportRequest{Env: env, Type: typ, Key: typ + ":db", Config: config, Physical: physical})
	}
	got, err := imp("slicer.vm.VM", host)
	if err != nil || got.Physical != host || string(got.Props) != `{"tags":["role=db"]}` || string(got.Outputs) != `{"hostname":"vm-1","ip":"192.168.137.2","group":"vm"}` {
		t.Errorf("import = %+v %s %s, %v", got, got.Props, got.Outputs, err)
	}
	if _, err := imp("slicer.vm.VM", "vm-9"); provider.Code(err) != "E_NOT_FOUND" {
		t.Errorf("import of no VM = %v", err)
	}
	if _, err := imp("slicer.vm.File", host+":/etc/hosts"); provider.Code(err) != "E_NO_IMPORT" {
		t.Errorf("import of a file = %v", err)
	}

	// The adopted VM has no tag of this stage, so refresh and an update find
	// it by its hostname.
	prior := provider.Prior{Physical: host, Config: config, Props: got.Props, Outputs: got.Outputs}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:db", Prior: prior}); err != nil || !r.Exists || len(r.Drift) != 0 {
		t.Errorf("refresh of the adopted VM = %+v, %v", r, err)
	}
	res, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Update, Type: "slicer.vm.VM", Key: "slicer.vm.VM:db", Config: config, Props: got.Props, Prior: &prior})
	if err != nil || res.Physical != host || len(fake.VMs()) != 1 {
		t.Errorf("an update of the adopted VM = %+v, %v, VMs %v", res, err, fake.VMs())
	}

	// Another resource of this stage now has the hostname, so it is not the
	// adopted VM.
	fake.SetTags(host, "steier=lab/dev/slicer.vm.VM:other")
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:db", Prior: prior}); err != nil || r.Exists {
		t.Errorf("refresh found a reused hostname = %+v, %v", r, err)
	}
}

// TestSlicerContradictions: an update whose VM is gone is E_RESOURCE_GONE,
// and one whose hostname Slicer gave to another resource's VM is E_OWNED.
// Neither makes a VM.
func TestSlicerContradictions(t *testing.T) {
	leakcheck.Check(t)
	fake := slicertest.Start(t, "tok-123")
	p, err := jsdriver.Load(filepath.Join("..", "..", "providers", "slicer"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	env := provider.Env{Project: "lab", Stage: "dev", Dir: t.TempDir(), Secrets: provider.StaticSecrets{"slicer_token": "tok-123"}}
	config := json.RawMessage(`{"url":"` + fake.Socket + `","token":{"$secret":"secret:slicer_token"},"group":"vm"}`)
	update := func(typ, key, props string, prior provider.Prior) error {
		prior.Config = config
		_, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Update, Type: typ, Key: key, Config: config, Props: json.RawMessage(props), Prior: &prior})
		return err
	}
	vmPrior := provider.Prior{Physical: "vm-1", Props: json.RawMessage(`{}`), Outputs: json.RawMessage(`{"hostname":"vm-1","ip":"192.168.137.2","group":"vm"}`)}

	err = update("slicer.vm.VM", "slicer.vm.VM:web", `{}`, vmPrior)
	if provider.Code(err) != "E_RESOURCE_GONE" || len(fake.VMs()) != 0 {
		t.Errorf("an update of a VM that is gone = %v, VMs %v", err, fake.VMs())
	}
	filePrior := provider.Prior{Physical: "vm-1:/etc/a", Props: json.RawMessage(`{"vm":"vm-1","path":"/etc/a"}`)}
	for typ, props := range map[string]string{
		"slicer.vm.File":     `{"vm":"vm-1","path":"/etc/a","content":"x"}`,
		"slicer.vm.Exec":     `{"vm":"vm-1","run":"true"}`,
		"slicer.vm.Download": `{"vm":"vm-1","path":"/etc/a","dest":"out/a"}`,
	} {
		if err := update(typ, typ+":a", props, filePrior); provider.Code(err) != "E_RESOURCE_GONE" {
			t.Errorf("an update of a %s on a VM that is gone = %v", typ, err)
		}
	}

	// Slicer gave vm-1 to the VM of another resource of this stage.
	fake.AddVM("vm", "steier=lab/dev/slicer.vm.VM:other")
	err = update("slicer.vm.VM", "slicer.vm.VM:web", `{}`, vmPrior)
	if provider.Code(err) != "E_OWNED" || !strings.Contains(err.Error(), "slicer.vm.VM:other") || !strings.Contains(provider.Fix(err), "steier refresh --write --stage dev") || len(fake.VMs()) != 1 {
		t.Errorf("an update of a VM whose hostname another resource has = %v, fix %q, VMs %v", err, provider.Fix(err), fake.VMs())
	}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Prior: provider.Prior{Physical: "vm-1", Config: config, Outputs: vmPrior.Outputs}}); err != nil || r.Exists {
		t.Errorf("refresh, which the fix runs, = %+v, %v: it should find the VM gone", r, err)
	}
}

// TestSlicerFolder copies a folder asset to a VM as slicer cp -r does, in
// tar mode, and checks, updates and deletes only the files it copied.
func TestSlicerFolder(t *testing.T) {
	leakcheck.Check(t)
	fake := slicertest.Start(t, "tok-123")
	p, err := jsdriver.Load(filepath.Join("..", "..", "providers", "slicer"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx := context.Background()
	env := provider.Env{Project: "lab", Stage: "dev", Dir: dir, Secrets: provider.StaticSecrets{"slicer_token": "tok-123"}}
	config := json.RawMessage(`{"url":"` + fake.Socket + `","token":{"$secret":"secret:slicer_token"},"group":"vm"}`)
	if _, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "slicer.vm.VM", Key: "slicer.vm.VM:web", Config: config, Props: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("site/index.html", "<h1>hi</h1>")
	write("site/css/a.css", "p{}")
	write("site/it's.txt", "quoted")
	fake.SetFile("vm-1", "/srv/site/other.txt", "not ours")
	hash := func() string {
		t.Helper()
		root, _ := os.OpenRoot(dir)
		defer root.Close()
		h, err := provider.AssetHash(root, "site")
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	props := `{"vm":"vm-1","path":"/srv/site/","source":{"path":"site","hash":"x"}}`
	apply := func(prior *provider.Prior) (provider.ApplyResult, error) {
		op := provider.Create
		if prior != nil {
			op = provider.Update
		}
		return p.Apply(ctx, provider.ApplyRequest{Env: env, Op: op, Type: "slicer.vm.File", Key: "slicer.vm.File:site", Config: config, Props: json.RawMessage(props), Prior: prior})
	}

	res, err := apply(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"path":"/srv/site/","sha256":"` + hash() + `","files":["css/a.css","index.html","it's.txt"]}`
	if string(res.Outputs) != want {
		t.Errorf("outputs = %s\nwant      %s", res.Outputs, want)
	}
	files := fake.VMs()["vm-1"].Files
	if files["/srv/site/index.html"] != "<h1>hi</h1>" || files["/srv/site/css/a.css"] != "p{}" || files["/srv/site/it's.txt"] != "quoted" {
		t.Errorf("files on the VM = %v", files)
	}

	prior := provider.Prior{Physical: res.Physical, Config: config, Props: json.RawMessage(props), Outputs: res.Outputs}
	refresh := func() provider.RefreshResult {
		t.Helper()
		r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Type: "slicer.vm.File", Prior: prior})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A file in the folder on the VM that steier did not copy is not drift.
	if r := refresh(); !r.Exists || len(r.Drift) != 0 {
		t.Errorf("refresh of an untouched folder = %+v", r)
	}
	fake.SetFile("vm-1", "/srv/site/css/a.css", "tampered")
	if r := refresh(); len(r.Drift) != 1 {
		t.Errorf("refresh of a tampered folder = %+v", r)
	}

	// An update copies the folder again and removes what left it.
	_ = os.Remove(filepath.Join(dir, "site", "it's.txt"))
	res, err = apply(&prior)
	if err != nil {
		t.Fatal(err)
	}
	files = fake.VMs()["vm-1"].Files
	if _, ok := files["/srv/site/it's.txt"]; ok || files["/srv/site/css/a.css"] != "p{}" || !strings.Contains(string(res.Outputs), hash()) {
		t.Errorf("after the update, files on the VM = %v, outputs %s", files, res.Outputs)
	}

	props = `{"vm":"vm-1","path":"/srv/site/","source":{"path":"site","hash":"x"},"mode":"0755"}`
	if _, err := apply(nil); provider.Code(err) != "E_SLICER_FILE" {
		t.Errorf("mode with a folder = %v (%s)", err, provider.Code(err))
	}

	prior = provider.Prior{Physical: res.Physical, Config: config, Props: json.RawMessage(props), Outputs: res.Outputs}
	if err := p.Delete(ctx, provider.DeleteRequest{Env: env, Type: "slicer.vm.File", Prior: prior}); err != nil {
		t.Fatal(err)
	}
	files = fake.VMs()["vm-1"].Files
	if len(files) != 1 || files["/srv/site/other.txt"] != "not ours" {
		t.Errorf("delete left %v, want only the file steier did not copy", files)
	}
}
