// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JayJamieson/steier/internal/provider"
)

// ErrLocked reports that another run holds the stage's lock.
var ErrLocked = provider.Errorf("E_LOCKED", "another run holds the stage lock")

// Lock is a held stage lock. With the local state file it is a flock on
// .steier/stages/<stage>/lock, which the system releases if the process
// dies. With a state store it is a Lease in the state document, which a
// goroutine renews until Close, and which a crashed run leaves to expire.
type Lock struct {
	stage *Stage
	f     *os.File // the local lock

	// A shared store's lease, held by st.
	st   *State
	stop chan struct{}
	done chan struct{}
	once sync.Once
	err  error

	// Replaced is the expired lease of an earlier run that this one took
	// over, or nil. That run may have made a change it never recorded.
	Replaced *Lease
}

// Lock takes the stage's lock without waiting. Apply, destroy, refresh
// --write and stage rm hold it, so two runs never write one state. st is the
// state the run saves through, as Load returned it: on a shared store the
// lock is a lease in it, taken, renewed and released by writes of st. A
// local lock only clears the abort marker left by an earlier run.
func (s *Stage) Lock(ctx context.Context, st *State) (*Lock, error) {
	if !s.shared() {
		return s.flock()
	}
	times := s.ws.LeaseTimes.orDefault()
	prior, err := st.takeLease(ctx, times)
	if errors.Is(err, ErrLocked) {
		return nil, fmt.Errorf("%w: stage %s is in use by %s, whose lease runs until %s. Wait for it to finish, or run steier abort --stage %s to stop it. If it crashed, the next run after then takes the lock over",
			ErrLocked, s.Name, prior, stamp(prior.Expires), s.Name)
	}
	if err != nil {
		return nil, err
	}
	l := &Lock{stage: s, st: st, stop: make(chan struct{}), done: make(chan struct{}), Replaced: prior}
	go l.tend(context.WithoutCancel(ctx), times.Check)
	return l, nil
}

// tend keeps the lease until Close, or until it is lost.
func (l *Lock) tend(ctx context.Context, every time.Duration) {
	defer close(l.done)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-tick.C:
			if !l.st.tendLease(ctx) {
				return
			}
		}
	}
}

func (s *Stage) shared() bool { return s.ws.Project.State != nil }

func (s *Stage) flock() (*Lock, error) {
	f, held, err := s.openLockFile()
	if err != nil {
		return nil, err
	}
	if held != nil {
		return nil, fmt.Errorf("%w: stage %s is in use by %s since %s. Wait for it to finish, or run steier abort --stage %s to stop it",
			ErrLocked, s.Name, held, stamp(held.Acquired), s.Name)
	}
	host, _ := os.Hostname()
	b, _ := json.Marshal(Lease{Holder: newHolder(), PID: os.Getpid(), Host: host, Acquired: now()})
	_ = f.Truncate(0)
	_, _ = f.WriteAt(append(b, '\n'), 0)
	_ = os.Remove(s.abortFile())
	return &Lock{stage: s, f: f}, nil
}

// openLockFile takes the flock on the stage's lock file. When another
// process holds it, it returns that process's lease and no file.
func (s *Stage) openLockFile() (*os.File, *Lease, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, nil, err
	}
	if err := flock(f); err != nil {
		b, _ := os.ReadFile(f.Name())
		f.Close()
		if errors.Is(err, ErrLocked) {
			return nil, lockFileLease(b), nil
		}
		return nil, nil, err
	}
	return f, nil, nil
}

// lockFileLease reads the lock file's lease, or the bare process ID an
// older steier wrote there.
func lockFileLease(b []byte) *Lease {
	var l Lease
	if json.Unmarshal(b, &l) == nil {
		return &l
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	host, _ := os.Hostname()
	return &Lease{PID: pid, Host: host, Holder: "unknown"}
}

// Close releases the lock. A local lock clears any abort marker aimed at
// this run. A lease stops being renewed and is cleared from the state
// document, unless another run took it over. Close may be called again.
func (l *Lock) Close() error {
	l.once.Do(func() {
		if l.f != nil {
			_ = os.Remove(l.stage.abortFile())
			l.err = l.f.Close()
			return
		}
		close(l.stop)
		<-l.done
		l.err = l.st.releaseLease(context.Background())
	})
	return l.err
}

// AbortRequested reports whether steier abort asked the holder to stop. A
// lease hears it when its holder next saves, renews or checks.
func (l *Lock) AbortRequested() bool {
	if l.f != nil {
		_, err := os.Stat(l.stage.abortFile())
		return err == nil
	}
	return l.st.leaseAbort()
}

// Lost returns why the run no longer holds the lock: another run took its
// lease over, or it could not renew the lease before it expired. It is
// always nil for a local lock. A run that lost its lock must stop
// dispatching, and its saves fail with the same error.
func (l *Lock) Lost() error {
	if l.f != nil {
		return nil
	}
	return l.st.leaseLost()
}

// Check reads a shared store for steier abort or a takeover now, rather
// than at the next renewal, and renews the lease if it is due. The runner
// calls it before it dispatches. A local lock has nothing to check.
func (l *Lock) Check(ctx context.Context) {
	if l.f == nil {
		l.st.tendLease(ctx)
	}
}

func (s *Stage) abortFile() string { return filepath.Join(s.dir, "abort") }

// Holder returns the lease of the run holding the stage's lock, or nil when
// no run holds it. The lease a shared store holds may have expired, which
// Live tells: its run crashed or lost touch, and the next run takes it over.
func (s *Stage) Holder(ctx context.Context) (*Lease, error) {
	if s.shared() {
		store, err := s.store()
		if err != nil {
			return nil, err
		}
		b, _, err := store.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("reading the state: %w", err)
		}
		return storedLease(b)
	}
	f, held, err := s.openLockFile()
	if f != nil {
		f.Close()
	}
	return held, err
}

// Locked reports whether a run holds the stage's lock now.
func (s *Stage) Locked(ctx context.Context) (bool, error) {
	l, err := s.Holder(ctx)
	return l != nil && l.Live(now()), err
}

// RequestAbort asks the run holding the lock to stop dispatching. It reports
// false, and leaves nothing behind, when no run holds the lock. On a shared
// store it sets the lease's abort flag, from any machine.
func (s *Stage) RequestAbort(ctx context.Context) (bool, error) {
	if s.shared() {
		store, err := s.store()
		if err != nil {
			return false, err
		}
		ok, err := abortLease(ctx, store)
		if err != nil {
			return false, fmt.Errorf("asking the run to stop: %w", err)
		}
		return ok, nil
	}
	if locked, err := s.Locked(ctx); !locked || err != nil {
		return false, err
	}
	return true, os.WriteFile(s.abortFile(), []byte("abort\n"), 0o644)
}
