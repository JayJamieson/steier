// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/JayJamieson/steier/internal/provider"
)

// ErrLockLost reports that a run no longer holds the stage lock it took.
var ErrLockLost = provider.Errorf("E_LOCK_LOST", "this run no longer holds the stage lock")

// Lease is who holds a stage's lock. On a shared store it lives in the state
// document, so taking, renewing and releasing it are compare-and-swap writes
// of that document, and steier abort from any machine is one more. The local
// lock file holds one too, without Expires, to name its holder.
type Lease struct {
	// Holder names the run. Every Lock takes a new one.
	Holder   string    `json:"holder"`
	PID      int       `json:"pid"`
	Host     string    `json:"host"`
	Acquired time.Time `json:"acquired"`
	// Expires is when another run may take the lease over, by the holder's
	// clock. It is zero for a local lock, which the system releases when
	// the process dies.
	Expires time.Time `json:"expires,omitzero"`
	// Abort is set by steier abort. The holder stops dispatching once it
	// reads it.
	Abort bool `json:"abort,omitempty"`
}

// Live reports whether the lease still holds the lock at now.
func (l *Lease) Live(now time.Time) bool { return l.Expires.IsZero() || now.Before(l.Expires) }

func (l *Lease) String() string {
	return fmt.Sprintf("process %d on %s (run %s)", l.PID, l.Host, l.Holder)
}

// LeaseTimes is how a run keeps the lease of a shared store. A zero field
// takes its value from DefaultLeaseTimes.
type LeaseTimes struct {
	// TTL is how long a lease lasts past its last write. A crashed run's
	// stage stays locked this long.
	TTL time.Duration
	// Renew is how long after a write the holder writes the lease again.
	// Every save of the state renews it as well.
	Renew time.Duration
	// Check is how often the holder reads the store for steier abort or a
	// takeover between writes.
	Check time.Duration
}

// DefaultLeaseTimes lets a holder miss three renewals before its lease
// expires, and hears steier abort within about 15 seconds.
var DefaultLeaseTimes = LeaseTimes{TTL: 5 * time.Minute, Renew: time.Minute, Check: 15 * time.Second}

func (t LeaseTimes) orDefault() LeaseTimes {
	if t.TTL <= 0 {
		t.TTL = DefaultLeaseTimes.TTL
	}
	if t.Renew <= 0 {
		t.Renew = DefaultLeaseTimes.Renew
	}
	if t.Check <= 0 {
		t.Check = DefaultLeaseTimes.Check
	}
	return t
}

// leaseRun is what a State knows about the lease it took. It is guarded by
// the State's mutex, as the document and its version are.
type leaseRun struct {
	// holder is the Holder of the lease this State took, or "".
	holder string
	times  LeaseTimes
	// lost is why this State no longer holds the lease. Every later save
	// fails with it.
	lost error
	// doc is the document as stored at the State's version. tried is the
	// last document whose write failed without a conflict, which may have
	// been stored all the same.
	doc, tried []byte
}

// maxWrites bounds the writes of one save: steier abort can move the version
// between a read and the write after it, but not forever.
const maxWrites = 5

// now is UTC, so a lease reads the same in every time zone.
func now() time.Time { return time.Now().UTC() }

func (s *State) holding() bool {
	return s.lease.holder != "" && s.Lease != nil && s.Lease.Holder == s.lease.holder
}

// writeLocked stores the document at the State's version. While the State
// holds a lease, every write renews it, and a conflict is rebased: when the
// stored document is this run's last one but for the abort flag, or the one
// a failed write stored all the same, the write is made again on top of it.
// Any other conflict fails, and one whose stored lease is not this run's
// loses the lease.
func (s *State) writeLocked(ctx context.Context) error {
	if s.lease.lost != nil {
		return s.lease.lost
	}
	ctx = context.WithoutCancel(ctx)
	// Expires stays what the store holds until a write stores a later one,
	// so a holder whose renewals fail knows when its lease runs out.
	var stored time.Time
	if s.holding() {
		stored = s.Lease.Expires
	}
	fail := func(err error) error {
		if s.holding() {
			s.Lease.Expires = stored
		}
		return err
	}
	for try := 1; ; try++ {
		if s.holding() {
			s.Lease.Expires = now().Add(s.lease.times.TTL)
		}
		b, _ := json.MarshalIndent(s, "", "  ")
		version, err := s.store.Write(ctx, b, s.stored)
		if err == nil {
			s.stored, s.lease.doc, s.lease.tried = version, b, nil
			return nil
		}
		if !errors.Is(err, ErrConflict) {
			s.lease.tried = b
			return fail(err)
		}
		if s.lease.holder == "" || try == maxWrites {
			return fail(err)
		}
		cur, v, rerr := s.store.Read(ctx)
		if rerr != nil {
			return fail(fmt.Errorf("%w, and reading it again failed: %v", err, rerr))
		}
		if err := s.rebaseLocked(cur, v); err != nil {
			return fail(err)
		}
	}
}

// rebaseLocked takes cur, stored at version, as the State's document if it
// differs from this run's own only by steier abort.
func (s *State) rebaseLocked(cur []byte, version string) error {
	var t struct {
		Lease *Lease `json:"lease"`
	}
	if err := json.Unmarshal(cur, &t); err != nil {
		return fmt.Errorf("reading the state again: %w", err)
	}
	if t.Lease == nil || t.Lease.Holder != s.lease.holder {
		s.lease.lost = lostTo(t.Lease, s.Lease)
		return s.lease.lost
	}
	if !sameButAbort(cur, s.lease.doc) && !sameButAbort(cur, s.lease.tried) {
		return fmt.Errorf("%w: something other than a steier run changed it, and kept this run's lease", ErrConflict)
	}
	s.stored, s.lease.doc, s.lease.tried = version, cur, nil
	if t.Lease.Abort && s.Lease != nil {
		s.Lease.Abort = true
	}
	return nil
}

func lostTo(other, mine *Lease) error {
	until := ""
	if mine != nil {
		until = fmt.Sprintf(", and this run's lease ran until %s by its own clock", stamp(mine.Expires))
	}
	if other == nil {
		return fmt.Errorf("%w: the stored state no longer holds this run's lease%s", ErrLockLost, until)
	}
	return fmt.Errorf("%w: %s took it over at %s%s", ErrLockLost, other, stamp(other.Acquired), until)
}

// sameButAbort reports whether the documents a and b hold the same state
// and lease, whatever the lease's abort flag.
func sameButAbort(a, b []byte) bool {
	if a == nil || b == nil {
		return false
	}
	var x, y State
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	if x.Lease != nil && y.Lease != nil {
		x.Lease.Abort = y.Lease.Abort
	}
	xb, _ := json.Marshal(&x)
	yb, _ := json.Marshal(&y)
	return bytes.Equal(xb, yb)
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// takeLease writes a new lease into the document when it has none, or the
// one it has expired. It returns the expired lease it replaced. A live lease
// of another run returns that lease with ErrLocked.
func (s *State) takeLease(ctx context.Context, times LeaseTimes) (*Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prior := s.Lease
	at := now()
	if prior != nil && prior.Live(at) {
		return prior, ErrLocked
	}
	host, _ := os.Hostname()
	s.Lease = &Lease{Holder: newHolder(), PID: os.Getpid(), Host: host, Acquired: at, Expires: at.Add(times.TTL)}
	// With no holder set yet, a conflict is not rebased.
	s.lease = leaseRun{times: times, doc: s.lease.doc}
	if err := s.writeLocked(ctx); err != nil {
		s.Lease = prior
		if !errors.Is(err, ErrConflict) {
			return nil, fmt.Errorf("taking the stage lock: %w", err)
		}
		// Another run wrote since this one read the state. It may have
		// taken the lock.
		if cur, _, rerr := s.store.Read(ctx); rerr == nil {
			var t struct {
				Lease *Lease `json:"lease"`
			}
			if json.Unmarshal(cur, &t) == nil && t.Lease != nil && t.Lease.Live(now()) {
				return t.Lease, ErrLocked
			}
		}
		return nil, fmt.Errorf("taking the stage lock: %w. Run the command again", err)
	}
	s.lease.holder = s.Lease.Holder
	return prior, nil
}

func newHolder() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// tendLease renews the lease once Renew has passed since its last write,
// and otherwise reads the store for steier abort or a takeover. A renewal
// that keeps failing loses the lease once it expires. It reports whether
// the State still holds the lease.
func (s *State) tendLease(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.holding() || s.lease.lost != nil {
		return false
	}
	var err error
	if time.Until(s.Lease.Expires) <= s.lease.times.TTL-s.lease.times.Renew {
		err = s.writeLocked(ctx)
	} else {
		var cur []byte
		var version string
		cur, version, err = s.store.Read(context.WithoutCancel(ctx))
		if err == nil && version != s.stored {
			err = s.rebaseLocked(cur, version)
		}
	}
	if err != nil && s.lease.lost == nil && !now().Before(s.Lease.Expires) {
		s.lease.lost = fmt.Errorf("%w: its lease expired at %s before this run could renew it: %v", ErrLockLost, stamp(s.Lease.Expires), err)
	}
	return s.lease.lost == nil
}

// releaseLease clears the lease from the document, unless it was lost.
func (s *State) releaseLease(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.holding() {
		return nil
	}
	defer func() { s.lease.holder = "" }()
	if s.lease.lost != nil {
		return s.lease.lost
	}
	prior := s.Lease
	s.Lease = nil
	if err := s.writeLocked(ctx); err != nil {
		s.Lease = prior
		return fmt.Errorf("releasing the stage lock: %w", err)
	}
	return nil
}

func (s *State) leaseAbort() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holding() && s.Lease.Abort
}

func (s *State) leaseLost() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lease.lost
}

// abortLease sets the abort flag of the live lease stored in store. It
// changes nothing else in the document, and keeps fields this steier does
// not know. It reports false when no live lease is stored.
func abortLease(ctx context.Context, store Store) (bool, error) {
	for try := 1; ; try++ {
		b, version, err := store.Read(ctx)
		if err != nil {
			return false, err
		}
		l, err := storedLease(b)
		if err != nil || l == nil || !l.Live(now()) {
			return false, err
		}
		if l.Abort {
			return true, nil
		}
		var doc, lease map[string]json.RawMessage
		if err := json.Unmarshal(b, &doc); err != nil {
			return false, err
		}
		if err := json.Unmarshal(doc["lease"], &lease); err != nil {
			return false, err
		}
		lease["abort"] = json.RawMessage("true")
		doc["lease"], _ = json.Marshal(lease)
		out, _ := json.MarshalIndent(doc, "", "  ")
		_, err = store.Write(ctx, out, version)
		if errors.Is(err, ErrConflict) && try < maxWrites {
			// The holder renewed or saved in between.
			continue
		}
		return err == nil, err
	}
}

// storedLease returns the lease in the document b, or nil.
func storedLease(b []byte) (*Lease, error) {
	if b == nil {
		return nil, nil
	}
	var t struct {
		Lease *Lease `json:"lease"`
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("reading the state: %w", err)
	}
	return t.Lease, nil
}
