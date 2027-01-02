// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

// sharedStages opens the stage dev of one project from two workspaces, as
// two machines would, with one store between them.
func sharedStages(t *testing.T, times LeaseTimes) (a, b *Stage, store *memStore) {
	t.Helper()
	w := initProject(t)
	w.Project.State = &StateConfig{Store: "./stores/mem"}
	if err := w.save(); err != nil {
		t.Fatal(err)
	}
	store = &memStore{}
	open := func() *Stage {
		ws, err := Open(w.Dir)
		if err != nil {
			t.Fatal(err)
		}
		ws.LoadStore = func(string, json.RawMessage, provider.Env) (Store, error) { return store, nil }
		ws.LeaseTimes = times
		st, _ := ws.Stage("dev")
		return st
	}
	return open(), open(), store
}

func load(t *testing.T, st *Stage) *State {
	t.Helper()
	s, err := st.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLeaseLocksAndAborts(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	a, b, store := sharedStages(t, LeaseTimes{})
	if ok, err := b.RequestAbort(ctx); ok || err != nil {
		t.Errorf("RequestAbort with no run = %v, %v", ok, err)
	}
	sa := load(t, a)
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()
	holder := sa.Lease.Holder
	if la.Replaced != nil || !strings.Contains(string(store.data), holder) {
		t.Fatalf("the store holds %s, replaced %v", store.data, la.Replaced)
	}

	if _, err := b.Lock(ctx, load(t, b)); !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "run "+holder) || !strings.Contains(err.Error(), "steier abort") {
		t.Errorf("a second Lock = %v", err)
	}
	if h, err := b.Holder(ctx); err != nil || h == nil || h.Holder != holder || !h.Live(time.Now()) {
		t.Errorf("Holder = %+v, %v", h, err)
	}
	if locked, err := b.Locked(ctx); !locked || err != nil {
		t.Errorf("Locked = %v, %v", locked, err)
	}

	// The abort from b moves the version. a's next save rebases on it.
	if ok, err := b.RequestAbort(ctx); !ok || err != nil {
		t.Fatalf("RequestAbort = %v, %v", ok, err)
	}
	if la.AbortRequested() {
		t.Error("the holder saw the abort before it touched the store")
	}
	if err := sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatalf("a save after an abort = %v", err)
	}
	if !la.AbortRequested() {
		t.Error("the save did not bring the abort")
	}
	if ok, err := b.RequestAbort(ctx); !ok || err != nil {
		t.Errorf("RequestAbort again = %v, %v", ok, err)
	}

	if err := la.Close(); err != nil {
		t.Fatal(err)
	}
	if err := la.Close(); err != nil {
		t.Errorf("a second Close = %v", err)
	}
	if strings.Contains(string(store.data), `"lease"`) || !strings.Contains(string(store.data), `"a"`) {
		t.Errorf("release left %s", store.data)
	}
	lb, err := b.Lock(ctx, load(t, b))
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()
	if lb.AbortRequested() {
		t.Error("an abort aimed at an earlier run reached the next one")
	}
}

// TestLeaseConflictsOverARow changes a row under a run that holds its
// lease: the save conflicts, and the run keeps the lease. merge_test.go
// tests the rest of the rule.
func TestLeaseConflictsOverARow(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	a, _, store := sharedStages(t, LeaseTimes{})
	sa := load(t, a)
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()
	store.edit(func(doc map[string]any) { doc["rows"] = map[string]any{"other": map[string]any{}} })
	err = sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x"))
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "changed more than its consumers and lease.abort") {
		t.Errorf("a save over a foreign change = %v", err)
	}
	if la.Lost() != nil {
		t.Errorf("a foreign change lost the lease: %v", la.Lost())
	}
}

func TestLeaseTakenOver(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	// a's lease expires at once and is never renewed: a run that stalled.
	a, b, store := sharedStages(t, LeaseTimes{TTL: time.Millisecond, Renew: time.Hour, Check: time.Hour})
	sa := load(t, a)
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()
	first := sa.Lease.Holder
	time.Sleep(5 * time.Millisecond)
	if ok, _ := b.RequestAbort(ctx); ok {
		t.Error("RequestAbort reached an expired lease")
	}

	b.ws.LeaseTimes = LeaseTimes{}
	sb := load(t, b)
	lb, err := b.Lock(ctx, sb)
	if err != nil {
		t.Fatalf("taking over an expired lease = %v", err)
	}
	defer lb.Close()
	if lb.Replaced == nil || lb.Replaced.Holder != first {
		t.Errorf("Replaced = %+v, want the lease of %s", lb.Replaced, first)
	}

	err = sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x"))
	if !errors.Is(err, ErrLockLost) || provider.Code(err) != "E_LOCK_LOST" || !strings.Contains(err.Error(), "run "+sb.Lease.Holder+") took it over") {
		t.Errorf("a save after the takeover = %v", err)
	}
	if !errors.Is(la.Lost(), ErrLockLost) {
		t.Errorf("Lost = %v", la.Lost())
	}
	if err := la.Close(); !errors.Is(err, ErrLockLost) {
		t.Errorf("Close of a lost lease = %v", err)
	}
	if !strings.Contains(string(store.data), sb.Lease.Holder) || strings.Contains(string(store.data), `"a"`) {
		t.Errorf("the lost run changed the store: %s", store.data)
	}
}

func TestTendLease(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	a, b, store := sharedStages(t, LeaseTimes{TTL: time.Hour, Renew: time.Hour, Check: time.Hour})
	sa := load(t, a)
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()

	// Before the renewal is due, tending only reads, and hears an abort.
	version := store.version
	la.Check(ctx)
	if store.version != version {
		t.Error("a check before the renewal is due wrote")
	}
	if ok, err := b.RequestAbort(ctx); !ok || err != nil {
		t.Fatal(err)
	}
	la.Check(ctx)
	if !la.AbortRequested() {
		t.Error("the check did not hear the abort")
	}

	// Once due, it writes the lease with a later expiry.
	expires := sa.Lease.Expires
	sa.mu.Lock()
	sa.lease.times.Renew = time.Nanosecond
	sa.mu.Unlock()
	la.Check(ctx)
	if !sa.Lease.Expires.After(expires) || !strings.Contains(string(store.data), `"abort": true`) {
		t.Errorf("the renewal stored %s", store.data)
	}

	// A renewal that fails past the expiry loses the lease.
	store.setFail(errors.New("the store is down"))
	sa.mu.Lock()
	sa.Lease.Expires = time.Now().Add(-time.Second)
	sa.mu.Unlock()
	la.Check(ctx)
	if err := la.Lost(); !errors.Is(err, ErrLockLost) || !strings.Contains(err.Error(), "the store is down") {
		t.Errorf("Lost after failed renewals = %v", err)
	}
	if err := sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); !errors.Is(err, ErrLockLost) {
		t.Errorf("a save after the lease was lost = %v", err)
	}
	store.setFail(nil)
}
