// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/JayJamieson/ajar/host"
	"github.com/JayJamieson/ajar/sandbox"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

const schema = `{"types":{"kv.Entry":{"props":{"value":{"type":"string","secretOk":true}},"outputs":{"echo":{"type":"string"}}}},
"reads":{"kv.get":{"args":{"key":{"type":"string"}}}}}`

const driverJS = `import * as kv from "app:kv";
export async function apply({ op, tag, props, prior }) {
  const echo = await kv.put({ tag, value: props.value });
  return { physical: tag, outputs: { echo, op, hadPrior: prior !== null } };
}
export async function refresh({ prior }) {
  return { exists: await kv.has({ tag: prior.physical }), drift: [] };
}
export async function destroy({ prior }) { await kv.del({ tag: prior.physical }); }
export async function read({ args }) {
  if (args.key === "boom") throw new TypeError("no such key");
  return { key: args.key, stage: "x" };
}
`

type store struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *store) modules(ctx context.Context, env provider.Env) ([]sandbox.Installer, error) {
	type putArgs struct {
		Tag   string        `json:"tag"`
		Value provider.Text `json:"value"`
	}
	type tagArgs struct {
		Tag string `json:"tag"`
	}
	m := host.NewModule("app:kv").
		Func("put", host.Fn(func(ctx context.Context, a putArgs) (string, error) {
			v, err := a.Value.Resolve(env.Secrets)
			if err != nil {
				return "", err
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.m[a.Tag] = v
			return env.Secrets.Redact("stored " + v), nil
		})).
		Func("has", host.Fn(func(ctx context.Context, a tagArgs) (bool, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			_, ok := s.m[a.Tag]
			return ok, nil
		})).
		Func("del", host.Fn(func(ctx context.Context, a tagArgs) (struct{}, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.m, a.Tag)
			return struct{}{}, nil
		}))
	return []sandbox.Installer{m}, nil
}

func TestDriverRoundTrip(t *testing.T) {
	leakcheck.Check(t)
	journals := t.TempDir()
	t.Setenv(JournalEnv, journals)
	s := &store{m: map[string]string{}}
	p, err := New(Config{Name: "kv", Schema: []byte(schema), Source: fstest.MapFS{"driver.js": {Data: []byte(driverJS)}}, Modules: s.modules})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	env := provider.Env{Project: "p", Stage: "dev", Secrets: provider.StaticSecrets{"pw": "hunter2"}}
	props := json.RawMessage(`{"value":{"$join":["pw=",{"$secret":"secret:pw"}]}}`)
	res, err := p.Apply(ctx, provider.ApplyRequest{Env: env, Op: provider.Create, Type: "kv.kv.Entry", Key: "kv.kv.Entry:a", Props: props})
	if err != nil {
		t.Fatal(err)
	}
	if res.Physical != "steier=p/dev/kv.kv.Entry:a" || string(res.Outputs) != `{"echo":"stored pw=***","op":"create","hadPrior":false}` {
		t.Errorf("apply = %+v %s", res, res.Outputs)
	}
	if s.m[res.Physical] != "pw=hunter2" {
		t.Errorf("the host module stored %q", s.m[res.Physical])
	}
	prior := provider.Prior{Physical: res.Physical, Outputs: res.Outputs}
	if r, err := p.Refresh(ctx, provider.RefreshRequest{Env: env, Prior: prior}); err != nil || !r.Exists {
		t.Errorf("refresh = %+v, %v", r, err)
	}
	if err := p.Delete(ctx, provider.DeleteRequest{Env: env, Prior: prior}); err != nil || len(s.m) != 0 {
		t.Errorf("delete = %v, left %v", err, s.m)
	}
	if v, err := p.Read(ctx, provider.ReadRequest{Env: env, Type: "kv.kv.get", Args: json.RawMessage(`{"key":"k"}`)}); err != nil || string(v) != `{"key":"k","stage":"x"}` {
		t.Errorf("read = %s, %v", v, err)
	}
	if _, err := p.Read(ctx, provider.ReadRequest{Env: env, Args: json.RawMessage(`{"key":"boom"}`)}); err == nil || err.Error() != "TypeError: no such key" {
		t.Errorf("a thrown error = %v", err)
	}

	files, _ := filepath.Glob(filepath.Join(journals, "*.jsonl"))
	if len(files) != 5 {
		t.Errorf("%d journals, want one per call", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "hunter2") {
			t.Errorf("%s holds the secret's value", f)
		}
	}
}

func TestNewChecksTheSchemaAndEntry(t *testing.T) {
	if _, err := New(Config{Name: "x", Schema: []byte(`{"types":{"a.B":{"props":{"p":{}},"outputs":{}}}}`), Source: fstest.MapFS{"driver.js": {}}}); err == nil {
		t.Error("a field with no type passed")
	}
	if _, err := New(Config{Name: "x", Schema: []byte(schema), Source: fstest.MapFS{}}); err == nil {
		t.Error("a missing driver.js passed")
	}
}
