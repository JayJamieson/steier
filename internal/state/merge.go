// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// A stage's state document has one writer that holds the stage lock, the
// run, and two that never take it:
//
//   - steier abort sets lease.abort, from any machine;
//   - another stack's apply writes its record in consumers.
//
// These are the foreign fields. A run's write that loses to one of these
// writers is merged and made again. Any other change under it is a
// conflict, and when the run holds a lease that the store now gives to
// another run, it has lost the lock.

// maxWrites bounds the writes of one save: foreign writers can move the
// version between a read and the write after it, but not forever.
const maxWrites = 5

// writeLocked stores the document at the State's version. While the State
// holds a lease, every write renews it. A conflict is rebased by
// rebaseLocked and the write made again.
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
			s.stored, s.last, s.tried = version, b, nil
			return nil
		}
		if !errors.Is(err, ErrConflict) {
			s.tried = b
			return fail(err)
		}
		if try == maxWrites {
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

// rebaseLocked takes cur, stored at version, as the document the State's
// next write replaces. It does so only when cur differs from the State's
// last document, or from one a failed write stored all the same, in
// nothing but the foreign fields, and then takes cur's consumers, and its
// abort flag when the lease is this State's. When the State holds a lease
// and cur's is another run's, or gone, the lease is lost. Anything else is
// a conflict.
func (s *State) rebaseLocked(cur []byte, version string) error {
	var t struct {
		Lease     *Lease              `json:"lease"`
		Consumers map[string]Consumer `json:"consumers"`
	}
	// A document the store no longer holds is nil: it has no lease, and
	// differs from any this State wrote.
	if cur != nil {
		if err := json.Unmarshal(cur, &t); err != nil {
			return fmt.Errorf("reading the state again: %w", err)
		}
	}
	mine := s.lease.holder != ""
	if mine && (t.Lease == nil || t.Lease.Holder != s.lease.holder) {
		s.lease.lost = lostTo(t.Lease, s.Lease)
		return s.lease.lost
	}
	if !foreignOnly(cur, s.last) && !foreignOnly(cur, s.tried) {
		return fmt.Errorf("%w, and changed more than its consumers and lease.abort", ErrConflict)
	}
	s.stored, s.last, s.tried = version, cur, nil
	s.Consumers = t.Consumers
	if mine && t.Lease.Abort && s.Lease != nil {
		s.Lease.Abort = true
	}
	return nil
}

// foreignOnly reports whether the state documents a and b differ in
// nothing but the foreign fields: consumers, and the lease's abort flag.
// Fields this steier does not know count, so a change to one conflicts.
func foreignOnly(a, b []byte) bool {
	x, ok := withoutForeign(a)
	if !ok {
		return false
	}
	y, ok := withoutForeign(b)
	return ok && bytes.Equal(x, y)
}

// withoutForeign returns the document doc without its foreign fields, in a
// form that does not depend on how its writer laid it out: keys sorted, and
// numbers as written.
func withoutForeign(doc []byte) ([]byte, bool) {
	if doc == nil {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(doc))
	d.UseNumber()
	var m map[string]any
	if d.Decode(&m) != nil {
		return nil, false
	}
	delete(m, "consumers")
	if lease, ok := m["lease"].(map[string]any); ok {
		delete(lease, "abort")
	}
	b, err := json.Marshal(m)
	return b, err == nil
}
