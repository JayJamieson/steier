// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrLocked reports that another run holds the stage's lock.
var ErrLocked = errors.New("another run holds the stage lock")

// Lock is a held stage lock. The operating system releases it if the
// process dies, so a crash never leaves a stage locked.
type Lock struct {
	f     *os.File
	stage *Stage
}

// Lock takes the stage's lock without waiting. Apply, destroy, refresh
// --write and stage rm hold it, so two runs never write one state. Taking it
// clears an abort marker left by an earlier run.
func (s *Stage) Lock() (*Lock, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		b, _ := os.ReadFile(f.Name())
		f.Close()
		if errors.Is(err, ErrLocked) {
			holder := strings.TrimSpace(string(b))
			return nil, fmt.Errorf("%w: stage %s is in use by process %s. Wait for it to finish, or run steier abort --stage %s to stop it", ErrLocked, s.Name, holder, s.Name)
		}
		return nil, err
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	_ = os.Remove(s.abortFile())
	return &Lock{f: f, stage: s}, nil
}

// Close releases the lock and clears any abort marker aimed at this run.
func (l *Lock) Close() error {
	_ = os.Remove(l.stage.abortFile())
	return l.f.Close()
}

func (s *Stage) abortFile() string { return filepath.Join(s.dir, "abort") }

// Locked reports whether a run holds the stage's lock now.
func (s *Stage) Locked() bool {
	l, err := s.Lock()
	if err != nil {
		return errors.Is(err, ErrLocked)
	}
	l.f.Close()
	return false
}

// RequestAbort asks the run holding the lock to stop dispatching. It reports
// false, and leaves nothing behind, when no run holds the lock.
func (s *Stage) RequestAbort() (bool, error) {
	if !s.Locked() {
		return false, nil
	}
	return true, os.WriteFile(s.abortFile(), []byte("abort\n"), 0o644)
}

// AbortRequested reports whether steier abort asked the holder to stop.
func (l *Lock) AbortRequested() bool {
	_, err := os.Stat(l.stage.abortFile())
	return err == nil
}
