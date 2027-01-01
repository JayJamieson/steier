// SPDX-License-Identifier: MIT

// Package state keeps what steier knows between runs: the project file, and
// for each stage the state of what was applied, a lock, an abort marker and
// the local secret store. Everything but steier.json lives under .steier/,
// which is git-ignored.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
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
}

// State is one stage's rows, saved to disk after every change so an
// interrupted run loses at most the operation in flight. It is safe for
// concurrent use.
type State struct {
	mu      sync.Mutex
	path    string
	Version int             `json:"version"`
	LastGen int64           `json:"lastGen"`
	Rows    map[string]*Row `json:"rows"`
	// Providers maps each provider's name to the folder it was loaded from,
	// relative to the project, so refresh, destroy and the deletion of rows
	// the program dropped can load it without the program.
	Providers map[string]string `json:"providers,omitempty"`
}

func loadState(path string) (*State, error) {
	s := &State{path: path, Version: 1, Rows: map[string]*Row{}, Providers: map[string]string{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Rows == nil {
		s.Rows = map[string]*Row{}
	}
	if s.Providers == nil {
		s.Providers = map[string]string{}
	}
	return s, nil
}

func (s *State) saveLocked() error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return writeFileAtomic(s.path, b, 0o644)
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
// from providerDir. It keeps the prior row's Gen, or takes a new one when
// key has no row, and notes each dependency's current Gen.
func (s *State) Record(key string, r *Row, providerDir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Providers[r.Provider] = providerDir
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
	return s.saveLocked()
}

// Put stores r for key as it is.
func (s *State) Put(key string, r *Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Rows[key] = r
	return s.saveLocked()
}

// Drop forgets key.
func (s *State) Drop(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Rows, key)
	return s.saveLocked()
}

// ProviderDirs returns each recorded provider's folder, by name.
func (s *State) ProviderDirs() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.Providers))
	for k, v := range s.Providers {
		out[k] = v
	}
	return out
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
