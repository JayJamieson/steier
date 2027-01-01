// SPDX-License-Identifier: MIT

package provider

import (
	"fmt"
	"regexp"
	"sort"
)

// Registry holds the providers a steier binary offers, by name.
type Registry struct {
	byName map[string]Provider
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string]Provider{}} }

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Register adds p under name, the first part of every type name it owns. It
// panics if name is taken or is not a lowercase identifier, since both are
// mistakes in the program that builds the registry.
func (r *Registry) Register(name string, p Provider) {
	if !validName.MatchString(name) {
		panic(fmt.Sprintf("provider: invalid name %q", name))
	}
	if _, dup := r.byName[name]; dup {
		panic(fmt.Sprintf("provider: %s registered twice", name))
	}
	if err := p.Schema().Check(); err != nil {
		panic(fmt.Sprintf("provider: %s: %v", name, err))
	}
	r.byName[name] = p
}

// Lookup returns the provider registered under name.
func (r *Registry) Lookup(name string) (Provider, bool) {
	p, ok := r.byName[name]
	return p, ok
}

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
	for n, p := range r.byName {
		out[n] = p.Schema()
	}
	return out
}
