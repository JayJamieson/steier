// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/jsdriver"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
	"github.com/JayJamieson/steier/internal/storetest"
)

// shareState moves the fixture's stage onto the example HTTP store, and
// returns a way to open the same stage from another checkout, as a second
// machine would. The fixture's run keeps its lease with times.
func (f *fixture) shareState(times state.LeaseTimes) (other func() *state.Stage, srv *storetest.Server) {
	f.t.Helper()
	srv = storetest.New("tok")
	hs := httptest.NewServer(srv)
	f.t.Cleanup(hs.Close)
	project := `{"name": "proj", "stages": ["dev"], "state": {"store": "./stores/http", "config": {"url": "` + hs.URL + `", "token": "tok"}}}`
	open := func(dir string, times state.LeaseTimes) *state.Stage {
		if err := os.CopyFS(filepath.Join(dir, "stores", "http"), os.DirFS(filepath.Join("..", "..", "docs", "example-store", "http"))); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, state.ProjectFile), []byte(project), 0o644); err != nil {
			f.t.Fatal(err)
		}
		ws, err := state.Open(dir)
		if err != nil {
			f.t.Fatal(err)
		}
		ws.LoadStore = func(dir string, config json.RawMessage, env provider.Env) (state.Store, error) {
			return jsdriver.LoadStore(dir, config, env)
		}
		ws.LeaseTimes = times
		st, err := ws.Stage("dev")
		if err != nil {
			f.t.Fatal(err)
		}
		return st
	}
	f.stage = open(f.dir, times)
	s, err := f.stage.Load(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	f.runner.State = s
	return func() *state.Stage { return open(filepath.Join(f.t.TempDir(), "proj"), state.LeaseTimes{}) }, srv
}

func (f *fixture) lock() *state.Lock {
	f.t.Helper()
	l, err := f.stage.Lock(context.Background(), f.runner.State)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { l.Close() })
	f.runner.Lock = l
	return l
}

// TestAbortFromAnotherMachine runs steier abort from a second checkout of
// a shared store. The run hears it before its next round.
func TestAbortFromAnotherMachine(t *testing.T) {
	f := newFixture(t)
	other, srv := f.shareState(state.LeaseTimes{})
	lock := f.lock()
	aborter := other()
	n := 0
	f.runner.Progress = func(e Event) {
		if e.Kind == EventDone && n == 0 {
			n++
			if ok, err := aborter.RequestAbort(context.Background()); !ok || err != nil {
				t.Errorf("RequestAbort = %v, %v", ok, err)
			}
		}
	}
	res := f.apply(nil)
	if res.Status != Aborted || res.Message != "stopped by steier abort before round 2" || f.runner.State.Len() != 1 {
		t.Errorf("apply after abort = %+v, state %v", res, f.runner.State.Keys())
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if doc, _ := srv.Doc("/proj/dev"); strings.Contains(doc, `"lease"`) || !strings.Contains(doc, "fake.s3.Bucket:assets") {
		t.Errorf("after release the store holds %s", doc)
	}
}

// TestLostLeaseStopsTheRun lets a run's lease expire mid-apply and another
// checkout take it over. The run stops before its next round and says why.
func TestLostLeaseStopsTheRun(t *testing.T) {
	f := newFixture(t)
	// Never renewed between saves, and expired soon after each.
	other, srv := f.shareState(state.LeaseTimes{TTL: 20 * time.Millisecond, Renew: time.Hour, Check: time.Hour})
	lock := f.lock()
	var taker *state.Lock
	f.runner.Progress = func(e Event) {
		if e.Kind == EventDone && taker == nil {
			time.Sleep(30 * time.Millisecond)
			st := other()
			s, err := st.Load(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if taker, err = st.Lock(context.Background(), s); err != nil {
				t.Fatalf("taking over the expired lease = %v", err)
			}
			t.Cleanup(func() { taker.Close() })
		}
	}
	res := f.apply(nil)
	if res.Status != Failed || res.Code != "E_LOCK_LOST" || !strings.Contains(res.Message, "took it over") || !strings.Contains(res.Message, "stopped before round 2") {
		t.Errorf("apply after a takeover = %+v", res)
	}
	if lock.Lost() == nil {
		t.Error("the lock does not know it was lost")
	}
	if err := lock.Close(); err == nil {
		t.Error("closing a lost lock reported nothing")
	}
	if doc, _ := srv.Doc("/proj/dev"); !strings.Contains(doc, `"lease"`) {
		t.Errorf("the lost run released the new holder's lease: %s", doc)
	}
}
