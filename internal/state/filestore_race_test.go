// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/JayJamieson/steier/internal/provider"
)

// TestFileStoreWritersLoseNothing runs writers that read, change and write
// one file through separate stores, as a stage's run and another stack's
// consumer record do. Every write that succeeded must be in the file.
func TestFileStoreWritersLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	ctx := context.Background()
	const writers, each = 8, 40
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := fileStore{path}
			for done := 0; done < each; {
				b, v, err := s.Read(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				n, _ := strconv.Atoi(string(b))
				_, err = s.Write(ctx, []byte(strconv.Itoa(n+1)), v)
				if errors.Is(err, ErrConflict) {
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				done++
			}
		}()
	}
	wg.Wait()
	b, _, _ := fileStore{path}.Read(ctx)
	if got := string(b); got != strconv.Itoa(writers*each) {
		t.Errorf("the file holds %s after %d successful writes", got, writers*each)
	}
}

// TestLocalStoreForeignWriters holds the stage lock of a local state file,
// a flock on the stage's lock file, while steier abort and another stack's
// consumer record reach the stage. The record writes state.json under the
// state file's own flock, and the run's next save takes it.
func TestLocalStoreForeignWriters(t *testing.T) {
	ctx := context.Background()
	w := initProject(t)
	stage, _ := w.Stage("dev")
	run, err := stage.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.SetStack(ctx, json.RawMessage(`{"ip":"10.0.0.1"}`), nil); err != nil {
		t.Fatal(err)
	}
	lock, err := stage.Lock(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	other, err := Open(w.Dir)
	if err != nil {
		t.Fatal(err)
	}
	theirs, _ := other.Stage("dev")
	if ok, err := theirs.RequestAbort(ctx); !ok || err != nil {
		t.Fatalf("RequestAbort = %v, %v", ok, err)
	}
	err = theirs.UpdateConsumers(ctx, true, func(m map[string]Consumer) bool {
		m[ConsumerKey("../app", "dev")] = Consumer{Project: "app", Outputs: []string{"ip"}}
		return true
	})
	if err != nil {
		t.Fatalf("a consumer record while the run holds the lock = %v", err)
	}
	if err := run.Record(ctx, "a", &Row{}, provider.LocalOrigin("providers/x")); err != nil {
		t.Fatalf("the run's save after the record = %v", err)
	}
	if !lock.AbortRequested() {
		t.Error("the run did not hear the abort")
	}
	if held, err := theirs.Holder(ctx); err != nil || held == nil || held.PID != os.Getpid() {
		t.Errorf("the lock file names %+v, %v", held, err)
	}
	got, _ := theirs.Load(ctx)
	if got.Get("a") == nil || got.StackConsumers()["../app@dev"].Project != "app" || got.Lease != nil {
		t.Errorf("state.json holds rows %v, consumers %v, lease %v", got.Keys(), got.StackConsumers(), got.Lease)
	}
}
