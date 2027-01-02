// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
)

// TestForeignWritesMerge holds a lease on a shared store while something
// else writes the state document, then saves: a write that changed only
// the foreign fields, lease.abort and consumers, is merged, and anything
// else stops the save.
func TestForeignWritesMerge(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	abort := func(t *testing.T, other *Stage, _ *memStore) {
		if ok, err := other.RequestAbort(ctx); !ok || err != nil {
			t.Fatalf("RequestAbort = %v, %v", ok, err)
		}
	}
	consumer := func(t *testing.T, other *Stage, _ *memStore) {
		err := other.UpdateConsumers(ctx, true, func(m map[string]Consumer) bool {
			m[ConsumerKey("../app", "dev")] = Consumer{Project: "app", Outputs: []string{"ip"}}
			return true
		})
		if err != nil {
			t.Fatalf("UpdateConsumers = %v", err)
		}
	}
	row := func(t *testing.T, _ *Stage, store *memStore) {
		store.edit(func(doc map[string]any) { doc["rows"].(map[string]any)["other"] = map[string]any{} })
	}
	takeover := func(t *testing.T, _ *Stage, store *memStore) {
		store.edit(func(doc map[string]any) {
			doc["lease"] = map[string]any{"holder": "other", "pid": 1, "host": "elsewhere", "acquired": "2027-01-01T00:00:00Z"}
		})
	}
	for _, tc := range []struct {
		name          string
		edits         []func(*testing.T, *Stage, *memStore)
		code          string // "" merges; otherwise the save's error code
		abort, record bool   // what a merged save keeps
	}{
		{name: "abort", edits: fns(abort), abort: true},
		{name: "consumers", edits: fns(consumer), record: true},
		{name: "abort and consumers", edits: fns(consumer, abort), abort: true, record: true},
		{name: "consumers and a row", edits: fns(consumer, row), code: "E_STATE_CONFLICT"},
		{name: "takeover", edits: fns(consumer, takeover), code: "E_LOCK_LOST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, store := sharedStages(t, LeaseTimes{})
			sa := load(t, a)
			if err := sa.SetStack(ctx, json.RawMessage(`{"ip":"10.0.0.1"}`), nil); err != nil {
				t.Fatal(err)
			}
			la, err := a.Lock(ctx, sa)
			if err != nil {
				t.Fatal(err)
			}
			defer la.Close()
			for _, edit := range tc.edits {
				edit(t, b, store)
			}
			err = sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x"))
			if tc.code != "" {
				if provider.Code(err) != tc.code {
					t.Fatalf("the save = %v, want %s", err, tc.code)
				}
				if lost := la.Lost(); (tc.code == "E_LOCK_LOST") != errors.Is(lost, ErrLockLost) {
					t.Errorf("Lost = %v", lost)
				}
				return
			}
			if err != nil {
				t.Fatalf("the save = %v", err)
			}
			got := load(t, b)
			if got.Get("a") == nil || got.Lease == nil || got.Lease.Holder != sa.Lease.Holder {
				t.Fatalf("the store holds %s", store.data)
			}
			if got.Lease.Abort != tc.abort || la.AbortRequested() != tc.abort {
				t.Errorf("abort stored %v, heard %v, want %v", got.Lease.Abort, la.AbortRequested(), tc.abort)
			}
			if _, ok := got.StackConsumers()["../app@dev"]; ok != tc.record {
				t.Errorf("consumers = %v", got.StackConsumers())
			}
		})
	}
}

func fns(f ...func(*testing.T, *Stage, *memStore)) []func(*testing.T, *Stage, *memStore) {
	return f
}

// TestConsumerKeepsTheLease records a consumer in a stage whose run holds
// its lease. The record takes no lock, and leaves the lease, its abort flag
// and a field this steier does not know as they were.
func TestConsumerKeepsTheLease(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	a, b, store := sharedStages(t, LeaseTimes{})
	sa := load(t, a)
	if err := sa.SetStack(ctx, json.RawMessage(`{"ip":"10.0.0.1"}`), nil); err != nil {
		t.Fatal(err)
	}
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()
	if ok, err := b.RequestAbort(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	store.edit(func(doc map[string]any) { doc["future"] = "kept" })
	before := leaseOf(t, store)

	err = b.UpdateConsumers(ctx, true, func(m map[string]Consumer) bool {
		m[ConsumerKey("../app", "dev")] = Consumer{Project: "app", Outputs: []string{"ip"}}
		return true
	})
	if err != nil {
		t.Fatalf("a consumer record while the run holds the lease = %v", err)
	}
	if after := leaseOf(t, store); after != before {
		t.Errorf("the record changed the lease from %s to %s", before, after)
	}
	var doc map[string]any
	_ = json.Unmarshal(store.data, &doc)
	if doc["future"] != "kept" || doc["consumers"] == nil {
		t.Errorf("the record left %s", store.data)
	}
	if locked, _ := b.Locked(ctx); !locked || la.Lost() != nil {
		t.Errorf("the run lost its lock: %v", la.Lost())
	}
}

func leaseOf(t *testing.T, store *memStore) string {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(store.data, &doc); err != nil {
		t.Fatal(err)
	}
	var c bytes.Buffer
	_ = json.Compact(&c, doc["lease"])
	return c.String()
}

func TestForeignOnly(t *testing.T) {
	base := `{"version":2,"rows":{"a":{"gen":1,"type":"x"}},"lease":{"holder":"h","pid":1}}`
	for _, tc := range []struct {
		other string
		want  bool
	}{
		{"{\n  \"lease\": {\"pid\": 1, \"holder\": \"h\"},\n  \"rows\": {\"a\": {\"type\": \"x\", \"gen\": 1}},\n  \"version\": 2\n}", true},
		{`{"version":2,"rows":{"a":{"gen":1,"type":"x"}},"lease":{"holder":"h","pid":1,"abort":true}}`, true},
		{`{"version":2,"rows":{"a":{"gen":1,"type":"x"}},"lease":{"holder":"h","pid":1},"consumers":{"../b@dev":{"project":"b","outputs":[]}}}`, true},
		{`{"version":2,"rows":{"a":{"gen":2,"type":"x"}},"lease":{"holder":"h","pid":1}}`, false},
		{`{"version":2,"rows":{"a":{"gen":1,"type":"x"}},"lease":{"holder":"g","pid":1}}`, false},
		{`{"version":2,"rows":{"a":{"gen":1,"type":"x"}}}`, false},
		{`{"version":2,"rows":{"a":{"gen":1,"type":"x"}},"lease":{"holder":"h","pid":1},"future":1}`, false},
		{`not json`, false},
	} {
		if got := foreignOnly([]byte(base), []byte(tc.other)); got != tc.want {
			t.Errorf("foreignOnly(%s) = %v, want %v", tc.other, got, tc.want)
		}
	}
	if foreignOnly(nil, []byte(base)) {
		t.Error("a document that was never read matched")
	}
}

// TestDeletedStateConflicts deletes the stored document under a run that
// saves: without a lease it is a conflict, and with one the lock is lost.
func TestDeletedStateConflicts(t *testing.T) {
	leakcheck.Check(t)
	ctx := context.Background()
	local := &memStore{}
	st, _ := loadState(ctx, local)
	if err := st.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatal(err)
	}
	local.mu.Lock()
	local.data, local.version = nil, local.version+"+"
	local.mu.Unlock()
	if err := st.Record(ctx, "b", &Row{}, provider.LocalOrigin("providers/x")); provider.Code(err) != "E_STATE_CONFLICT" {
		t.Errorf("a save over a deleted state = %v", err)
	}

	a, _, store := sharedStages(t, LeaseTimes{})
	sa := load(t, a)
	la, err := a.Lock(ctx, sa)
	if err != nil {
		t.Fatal(err)
	}
	defer la.Close()
	store.mu.Lock()
	store.data, store.version = nil, store.version+"+"
	store.mu.Unlock()
	if err := sa.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); provider.Code(err) != "E_LOCK_LOST" {
		t.Errorf("a save of a lease holder over a deleted state = %v", err)
	}
}
