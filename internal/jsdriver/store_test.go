// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
	"github.com/JayJamieson/steier/internal/storetest"
)

func TestStoreOverHTTP(t *testing.T) {
	leakcheck.Check(t)
	journals := t.TempDir()
	t.Setenv(JournalEnv, journals)
	srv := storetest.New("hunter2")
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)

	project := t.TempDir()
	dir := filepath.Join(project, "stores", "http")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "docs", "example-store", "http"))); err != nil {
		t.Fatal(err)
	}
	env := provider.Env{Project: "p", Stage: "dev", Dir: project, Secrets: provider.StaticSecrets{"tok": "hunter2"}}
	config := json.RawMessage(`{"url":"` + hs.URL + `","token":{"$secret":"secret:tok"}}`)
	s, err := LoadStore(dir, config, env)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if b, v, err := s.Read(ctx); b != nil || v != "" || err != nil {
		t.Fatalf("an empty store read %q, %q, %v", b, v, err)
	}
	v1, err := s.Write(ctx, []byte(`{"rows":{}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if doc, _ := srv.Doc("/p/dev"); doc != `{"rows":{}}` {
		t.Errorf("the server holds %q", doc)
	}
	if b, v, err := s.Read(ctx); string(b) != `{"rows":{}}` || v != v1 || err != nil {
		t.Errorf("read %q, %q, %v, want the write back at %q", b, v, err, v1)
	}
	if _, err := s.Write(ctx, []byte(`{}`), ""); !errors.Is(err, state.ErrConflict) {
		t.Errorf("a create over existing state = %v", err)
	}
	v2, err := s.Write(ctx, []byte(`{"rows":{"a":{}}}`), v1)
	if err != nil || v2 == v1 {
		t.Fatalf("write = %q, %v", v2, err)
	}
	_, err = s.Write(ctx, []byte(`{}`), v1)
	if !errors.Is(err, state.ErrConflict) || provider.Code(err) != "E_STATE_CONFLICT" || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("a write at a stale version = %v", err)
	}

	bad, _ := LoadStore(dir, json.RawMessage(`{"url":"`+hs.URL+`","token":"wrong"}`), env)
	if _, _, err := bad.Read(ctx); err == nil || !strings.Contains(err.Error(), ": 401 unauthorized") {
		t.Errorf("a read with the wrong token = %v", err)
	}
	if _, err := LoadStore(project, config, env); err == nil || !strings.Contains(err.Error(), StoreFile) {
		t.Errorf("a folder with no store.js = %v", err)
	}

	files, _ := filepath.Glob(filepath.Join(journals, "*.jsonl"))
	if len(files) < 6 {
		t.Errorf("%d journals, want one per call", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "hunter2") {
			t.Errorf("%s holds the token's value", filepath.Base(f))
		}
	}
}

// leaseStages opens the stage dev of one project from two checkouts on the
// example store, as two machines would.
func leaseStages(t *testing.T, times state.LeaseTimes) (a, b *state.Stage, srv *storetest.Server) {
	t.Helper()
	srv = storetest.New("tok")
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	project := `{"name": "p", "stages": ["dev"], "state": {"store": "./stores/http", "config": {"url": "` + hs.URL + `", "token": "tok"}}}`
	open := func() *state.Stage {
		dir := filepath.Join(t.TempDir(), "p")
		if err := os.CopyFS(filepath.Join(dir, "stores", "http"), os.DirFS(filepath.Join("..", "..", "docs", "example-store", "http"))); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, state.ProjectFile), []byte(project), 0o644); err != nil {
			t.Fatal(err)
		}
		ws, err := state.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		ws.LoadStore = LoadStore
		ws.LeaseTimes = times
		st, _ := ws.Stage("dev")
		return st
	}
	return open(), open(), srv
}

func lockStage(t *testing.T, st *state.Stage) (*state.Lock, *state.State, error) {
	t.Helper()
	s, err := st.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	l, err := st.Lock(context.Background(), s)
	if err == nil {
		t.Cleanup(func() { l.Close() })
	}
	return l, s, err
}

func storedLease(t *testing.T, srv *storetest.Server) *state.Lease {
	t.Helper()
	doc, _ := srv.Doc("/p/dev")
	var d struct {
		Lease *state.Lease `json:"lease"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatalf("the store holds %q: %v", doc, err)
	}
	return d.Lease
}

func TestStoreLease(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	a, b, srv := leaseStages(t, state.LeaseTimes{})
	la, sa, err := lockStage(t, a)
	if err != nil {
		t.Fatal(err)
	}
	first := storedLease(t, srv)
	if first == nil || first.Holder != sa.Lease.Holder || first.PID != os.Getpid() || first.Expires.Sub(first.Acquired) != state.DefaultLeaseTimes.TTL {
		t.Fatalf("the stored lease is %+v", first)
	}
	if _, _, err := lockStage(t, b); !errors.Is(err, state.ErrLocked) || !strings.Contains(err.Error(), first.String()) {
		t.Errorf("a second checkout's Lock = %v, want it to name %s", err, first)
	}
	if err := sa.Record(ctx, "a", &state.Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatal(err)
	}
	if err := la.Close(); err != nil {
		t.Fatal(err)
	}
	if l := storedLease(t, srv); l != nil {
		t.Errorf("release left the lease %+v", l)
	}
	if doc, _ := srv.Doc("/p/dev"); !strings.Contains(doc, `"a"`) {
		t.Errorf("release lost the rows: %s", doc)
	}
	if _, _, err := lockStage(t, b); err != nil {
		t.Errorf("Lock after release = %v", err)
	}
}

func TestStoreLeaseTakenOverAfterItExpires(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	_, b, srv := leaseStages(t, state.LeaseTimes{})
	// A run that crashed left its lease behind.
	crashed := state.Lease{Holder: "crashed", PID: 1, Host: "elsewhere", Acquired: time.Now().Add(-time.Hour), Expires: time.Now().Add(-time.Minute)}
	doc, _ := json.Marshal(map[string]any{"version": 1, "lastGen": 0, "rows": map[string]any{}, "lease": crashed})
	srv.Set("/p/dev", string(doc))
	if h, err := b.Holder(ctx); err != nil || h == nil || h.Holder != "crashed" || h.Live(time.Now()) {
		t.Errorf("Holder = %+v, %v", h, err)
	}
	if locked, _ := b.Locked(ctx); locked {
		t.Error("an expired lease locks the stage")
	}
	lb, sb, err := lockStage(t, b)
	if err != nil {
		t.Fatalf("Lock over an expired lease = %v", err)
	}
	if lb.Replaced == nil || lb.Replaced.Holder != "crashed" {
		t.Errorf("Replaced = %+v", lb.Replaced)
	}
	if l := storedLease(t, srv); l == nil || l.Holder != sb.Lease.Holder {
		t.Errorf("the store holds the lease %+v", l)
	}
}

// TestStoreLeaseRenewal holds a lease past several TTLs without saving. The
// renewals keep it, and a second checkout cannot take it.
func TestStoreLeaseRenewal(t *testing.T) {
	leakcheck.Check(t)
	ttl := time.Second
	a, b, srv := leaseStages(t, state.LeaseTimes{TTL: ttl, Renew: 100 * time.Millisecond, Check: 20 * time.Millisecond})
	la, _, err := lockStage(t, a)
	if err != nil {
		t.Fatal(err)
	}
	first := storedLease(t, srv)
	deadline := time.Now().Add(20 * time.Second)
	for {
		l := storedLease(t, srv)
		if l.Expires.Sub(first.Acquired) > 2*ttl {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lease was not renewed past %s: %+v", l.Expires, l)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if time.Now().Before(first.Expires) {
		t.Fatal("the test ended before the first lease would have expired")
	}
	if _, _, err := lockStage(t, b); !errors.Is(err, state.ErrLocked) {
		t.Errorf("Lock past the first expiry = %v", err)
	}
	if la.Lost() != nil {
		t.Errorf("renewals lost the lease: %v", la.Lost())
	}
	if err := la.Close(); err != nil {
		t.Fatal(err)
	}
	if storedLease(t, srv) != nil {
		t.Error("Close after renewals left the lease")
	}
}
