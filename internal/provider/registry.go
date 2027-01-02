// SPDX-License-Identifier: MIT

package provider

import (
	"sort"
)

// Registry holds the providers one run uses, by name, with the folder each
// was loaded from and where that folder came from.
type Registry struct {
	byName map[string]entry
}

type entry struct {
	p      Provider
	dir    string
	origin Origin
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string]entry{}} }

// Register adds p, loaded from the folder dir, which came from origin,
// under its schema's name. Registering the same name from the same origin
// again does nothing. Two origins of one name are two versions of it, and
// E_PROVIDER_VERSION_CONFLICT.
func (r *Registry) Register(p Provider, dir string, origin Origin) error {
	s := p.Schema()
	if err := s.Check(); err != nil {
		return err
	}
	if have, ok := r.byName[s.Name]; ok {
		if have.origin.Key() == origin.Key() {
			return nil
		}
		return Errorf("E_PROVIDER_VERSION_CONFLICT", "two versions of provider %s: %s and %s. Name one source for it everywhere in the stage", s.Name, have.origin, origin)
	}
	r.byName[s.Name] = entry{p, dir, origin}
	return nil
}

// Lookup returns the provider registered under name.
func (r *Registry) Lookup(name string) (Provider, bool) {
	e, ok := r.byName[name]
	return e.p, ok
}

// Dir returns the folder the named provider was loaded from.
func (r *Registry) Dir(name string) string { return r.byName[name].dir }

// Origin returns where the named provider's folder came from.
func (r *Registry) Origin(name string) Origin { return r.byName[name].origin }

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
