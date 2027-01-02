// SPDX-License-Identifier: MIT

// Package state keeps what steier knows between runs: the project file, and
// for each stage the state of what was applied, a lock, an abort marker and
// the local secret store. Everything but steier.json lives under .steier/,
// which is git-ignored.
package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/JayJamieson/steier/internal/provider"
)

// Row is what steier recorded about one applied resource. A Row is never
// changed once stored. Updates store a new one.
type Row struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Config   json.RawMessage `json:"config"`
	Props    json.RawMessage `json:"props"`
	Outputs  json.RawMessage `json:"outputs"`
	Deps     []string        `json:"deps"`
	Physical string          `json:"physical"`
	// Gen changes only when the thing itself is new: a create or a replace.
	// DepGens holds each dependency's Gen when this row was applied, so a
	// dependency recreated under the same name and values still reaches it.
	Gen     int64            `json:"gen"`
	DepGens map[string]int64 `json:"depGens,omitempty"`
	// Drifted is set by refresh --write when what is live differs from what
	// the row recorded, so the next plan updates it even though the program
	// did not change.
	Drifted bool `json:"drifted,omitempty"`
	// Protect is the protect option as last applied. It still guards the
	// row after the program stops declaring it.
	Protect bool `json:"protect,omitempty"`
	// Retain is the retain option as last applied: when the row leaves the
	// program, or on destroy, steier drops it and deletes nothing.
	Retain bool `json:"retain,omitempty"`
	// Timeouts is the timeouts option as last applied, so a delete after
	// the program drops the resource still keeps to it.
	Timeouts provider.Timeouts `json:"timeouts,omitzero"`
	// Attempts is the retry option's attempts as last applied, or zero for
	// one try.
	Attempts int `json:"attempts,omitempty"`
	// Secrets pins each secret the props take, by its name, as last
	// applied: a fingerprint, never the value (provider.PinSecret). A
	// secret whose value no longer matches its pin makes the next plan
	// update the row.
	Secrets map[string]string `json:"secrets,omitempty"`
}

// Version is the state document's version. Version 1 had no outputs,
// reads or consumers, and loads as a stage that recorded none.
const Version = 2

// State is one stage's rows, saved to its Store after every change so an
// interrupted run loses at most the operation in flight. It is safe for
// concurrent use. One mutex guards the rows, the store's version and the
// lease, so the renewals of a lease and the saves of the run holding it take
// turns and never conflict with each other.
type State struct {
	mu    sync.Mutex
	store Store
	// stored is the store's version of the document this State last read
	// or wrote, and last is that document. tried is the last document whose
	// write failed without a conflict, which may have been stored all the
	// same. See merge.go.
	stored      string
	last, tried []byte
	Version     int             `json:"version"`
	LastGen     int64           `json:"lastGen"`
	Rows        map[string]*Row `json:"rows"`
	// Providers maps each provider's name to where it was loaded from: a
	// folder of the project, or a remote source and its pin. Refresh,
	// destroy and the deletion of rows the program dropped load it from
	// there without the program.
	Providers map[string]provider.Origin `json:"providers,omitempty"`
	// Outputs are the program's exports as of its last converged apply,
	// for other stacks to read. nil means nothing is deployed: never
	// applied, or destroyed.
	Outputs json.RawMessage `json:"outputs,omitempty"`
	// Reads are the other stacks this stage may hold a consumer record in.
	// An apply adds to them before it records itself as a consumer, and
	// sets them to what the program read once it converges.
	Reads []StackRead `json:"reads,omitempty"`
	// Consumers are the other stacks that read this one, by ConsumerKey.
	// Their applies write it, through this stage's store. This stage's
	// own runs never change it.
	Consumers map[string]Consumer `json:"consumers,omitempty"`
	// Lease is the stage lock of a run on a shared store, and nil when no
	// run holds one. See lease.go.
	Lease *Lease `json:"lease,omitempty"`
	lease leaseRun
}

func loadState(ctx context.Context, store Store) (*State, error) {
	s := &State{store: store, Version: Version, Rows: map[string]*Row{}, Providers: map[string]provider.Origin{}}
	b, version, err := store.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the state: %w", err)
	}
	s.stored, s.last = version, b
	if b == nil {
		return s, nil
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("reading the state: %w", err)
	}
	if s.Version > Version {
		return nil, fmt.Errorf("reading the state: it is version %d, written by a newer steier. This one reads up to version %d", s.Version, Version)
	}
	if s.Rows == nil {
		s.Rows = map[string]*Row{}
	}
	if s.Providers == nil {
		s.Providers = map[string]provider.Origin{}
	}
	return s, nil
}

func (s *State) saveLocked(ctx context.Context) error {
	// The change being saved has already happened. A run interrupted now
	// still records it, or the next run would not know it exists, so the
	// write ignores ctx's cancellation.
	s.Version = Version
	if err := s.writeLocked(ctx); err != nil {
		return fmt.Errorf("saving the state: %w", err)
	}
	return nil
}

// Get returns the row for key, or nil.
func (s *State) Get(key string) *Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Rows[key]
}

// Keys returns every key, sorted.
func (s *State) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.Rows))
	for k := range s.Rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Len returns the number of rows.
func (s *State) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Rows)
}

// Snapshot returns a copy of the row map. The rows are shared and must not
// be changed.
func (s *State) Snapshot() map[string]*Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]*Row, len(s.Rows))
	for k, r := range s.Rows {
		out[k] = r
	}
	return out
}

// Record stores r as the row just applied for key, by the provider loaded
// from origin. It keeps the prior row's Gen, or takes a new one when key
// has no row, and notes each dependency's current Gen.
func (s *State) Record(ctx context.Context, key string, r *Row, origin provider.Origin) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Providers[r.Provider] = origin
	if prior := s.Rows[key]; prior != nil {
		r.Gen = prior.Gen
	} else {
		s.LastGen++
		r.Gen = s.LastGen
	}
	r.DepGens = map[string]int64{}
	for _, dep := range r.Deps {
		if dr := s.Rows[dep]; dr != nil {
			r.DepGens[dep] = dr.Gen
		}
	}
	s.Rows[key] = r
	return s.saveLocked(ctx)
}

// Put stores r for key as it is.
func (s *State) Put(ctx context.Context, key string, r *Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Rows[key] = r
	return s.saveLocked(ctx)
}

// Move gives the row at from the key to, keeping its Gen, and renames from
// to in every other row's Deps and DepGens, so what depended on it finds
// it unchanged.
func (s *State) Move(ctx context.Context, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.Rows[from]
	if r == nil || s.Rows[to] != nil {
		return fmt.Errorf("cannot move %s to %s: the first must have a row and the second none", from, to)
	}
	delete(s.Rows, from)
	s.Rows[to] = r
	for k, row := range s.Rows {
		_, hasGen := row.DepGens[from]
		if !hasGen && !slices.Contains(row.Deps, from) {
			continue
		}
		next := *row
		next.Deps = slices.Clone(row.Deps)
		for i, d := range next.Deps {
			if d == from {
				next.Deps[i] = to
			}
		}
		next.DepGens = maps.Clone(row.DepGens)
		if hasGen {
			next.DepGens[to] = next.DepGens[from]
			delete(next.DepGens, from)
		}
		s.Rows[k] = &next
	}
	return s.saveLocked(ctx)
}

// Drop forgets key.
func (s *State) Drop(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Rows, key)
	return s.saveLocked(ctx)
}

// clear forgets every row.
func (s *State) clear(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Rows = map[string]*Row{}
	s.Outputs, s.Reads, s.Consumers = nil, nil, nil
	return s.saveLocked(ctx)
}

// ProviderOrigins returns where each recorded provider came from, by name.
func (s *State) ProviderOrigins() map[string]provider.Origin {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.Providers)
}

// JSON returns the rows as the planner reads them.
func (s *State) JSON() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.Rows)
	return b
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
