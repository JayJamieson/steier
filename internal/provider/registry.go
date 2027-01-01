// SPDX-License-Identifier: MIT

package provider

import (
	"fmt"
	"sort"
)

// Registry holds the providers one run uses, by name, with the folder each
// was loaded from.
type Registry struct {
	byName map[string]entry
}

type entry struct {
	p   Provider
	dir string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string]entry{}} }

// Register adds p, loaded from dir, under its schema's name. Registering the
// same name from the same dir again does nothing. Two folders with one name
// are an error.
func (r *Registry) Register(p Provider, dir string) error {
	s := p.Schema()
	if err := s.Check(); err != nil {
		return err
	}
	if have, ok := r.byName[s.Name]; ok {
		if have.dir == dir {
			return nil
		}
		return fmt.Errorf("two providers are named %s: %s and %s", s.Name, have.dir, dir)
	}
	r.byName[s.Name] = entry{p, dir}
	return nil
}

// Lookup returns the provider registered under name.
func (r *Registry) Lookup(name string) (Provider, bool) {
	e, ok := r.byName[name]
	return e.p, ok
}

// Dir returns the folder the named provider was loaded from.
func (r *Registry) Dir(name string) string { return r.byName[name].dir }

// Names returns the registered names, sorted.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.byName))
	for n := range r.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Schemas returns every provider's schema by name.
func (r *Registry) Schemas() map[string]Schema {
	out := make(map[string]Schema, len(r.byName))
	for n, e := range r.byName {
		out[n] = e.p.Schema()
	}
	return out
}
