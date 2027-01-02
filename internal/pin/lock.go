// SPDX-License-Identifier: MIT

package pin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/JayJamieson/steier/internal/provider"
)

// LockFile is the committed file, beside steier.json, that pins every
// remote source the program names.
const LockFile = "steier.lock"

// Lock is what steier.lock holds: a pin for each remote source, by the
// source as Source.String writes it. Local folders are not pinned: they
// are versioned with the program.
type Lock struct {
	Version   int              `json:"version"`
	Providers map[string]Entry `json:"providers"`
}

// Entry pins one remote source.
type Entry struct {
	// Name is the provider's name, from its schema.json.
	Name string `json:"name"`
	// Commit is a GitHub source's commit. An archive has none.
	Commit string `json:"commit,omitempty"`
	// SHA256 is the provider folder's Digest.
	SHA256 string `json:"sha256"`
}

// Origin is where a provider loaded from source at this pin came from.
func (e Entry) Origin(source string) provider.Origin {
	return provider.Origin{Source: source, Commit: e.Commit, SHA256: e.SHA256}
}

// ReadLock reads dir's steier.lock. A project without one has no pins.
func ReadLock(dir string) (*Lock, error) {
	b, err := os.ReadFile(filepath.Join(dir, LockFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Lock{Version: 1, Providers: map[string]Entry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", LockFile, err)
	}
	if l.Version != 1 {
		return nil, fmt.Errorf("%s has version %d, and this steier reads version 1", LockFile, l.Version)
	}
	if l.Providers == nil {
		l.Providers = map[string]Entry{}
	}
	for source, e := range l.Providers {
		src, err := provider.ParseSource(source, "")
		if err != nil || !src.Remote() || src.String() != source {
			return nil, fmt.Errorf("%s: %q is not a remote provider source", LockFile, source)
		}
		if !digestRE.MatchString(e.SHA256) || (src.Kind == provider.GitHub) != commitRE.MatchString(e.Commit) {
			return nil, fmt.Errorf("%s: the pin of %s needs a sha256 digest, and a commit exactly when it is a GitHub source", LockFile, source)
		}
	}
	return &l, nil
}

// Write writes the lock to dir's steier.lock, atomically.
func (l *Lock) Write(dir string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(l); err != nil {
		return err
	}
	path := filepath.Join(dir, LockFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Change is what steier lock did to one source's pin.
type Change struct {
	Source string `json:"source"`
	// Action is "pinned" for a source new to the lock, "kept", "updated"
	// when --update moved it, or "dropped" for a pin no source names.
	Action string `json:"action"`
	Pin    Entry  `json:"pin"`
	Was    *Entry `json:"was,omitempty"`
}

// Lock pins every remote source in sources. A source the old lock pins
// keeps its pin, unless update, and its folder is fetched again when the
// cache lacks it. A source without a pin, or every source with update, is
// resolved as it is now. Pins of sources not in sources are dropped.
func (f *Fetcher) Lock(ctx context.Context, old *Lock, sources []provider.Source, update bool) (*Lock, []Change, error) {
	next := &Lock{Version: 1, Providers: map[string]Entry{}}
	var changes []Change
	names := map[string]bool{}
	var remote []provider.Source
	for _, src := range sources {
		if src.Remote() && !names[src.String()] {
			names[src.String()] = true
			remote = append(remote, src)
		}
	}
	sort.Slice(remote, func(i, j int) bool { return remote[i].String() < remote[j].String() })
	for _, src := range remote {
		key := src.String()
		have, pinned := old.Providers[key]
		if pinned && !update {
			if _, err := f.Folder(ctx, src, have); err != nil {
				return nil, nil, err
			}
			next.Providers[key] = have
			changes = append(changes, Change{Source: key, Action: "kept", Pin: have})
			continue
		}
		e, _, err := f.Resolve(ctx, src)
		if err != nil {
			return nil, nil, err
		}
		next.Providers[key] = e
		switch {
		case !pinned:
			changes = append(changes, Change{Source: key, Action: "pinned", Pin: e})
		case have != e:
			changes = append(changes, Change{Source: key, Action: "updated", Pin: e, Was: &have})
		default:
			changes = append(changes, Change{Source: key, Action: "kept", Pin: e})
		}
	}
	var dropped []string
	for key := range old.Providers {
		if !names[key] {
			dropped = append(dropped, key)
		}
	}
	sort.Strings(dropped)
	for _, key := range dropped {
		changes = append(changes, Change{Source: key, Action: "dropped", Pin: old.Providers[key]})
	}
	return next, changes, nil
}

// Pinned loads remote sources by their pins in Lock.
type Pinned struct {
	Lock    *Lock
	Fetcher *Fetcher
}

// Locate returns the folder of a remote source at its pin, and its origin.
// A source without a pin is E_PROVIDER_UNLOCKED.
func (p *Pinned) Locate(ctx context.Context, src provider.Source) (string, provider.Origin, error) {
	e, ok := p.Lock.Providers[src.String()]
	if !ok {
		return "", provider.Origin{}, provider.Errorf("E_PROVIDER_UNLOCKED", "%s has no pin in %s: run steier lock", src, LockFile)
	}
	dir, err := p.Fetcher.Folder(ctx, src, e)
	return dir, e.Origin(src.String()), err
}

// Recorded returns the folder of a remote provider the state recorded, at
// the pin it was applied with. The program may no longer name it.
func (p *Pinned) Recorded(ctx context.Context, o provider.Origin) (string, error) {
	src, err := provider.ParseSource(o.Source, "")
	if err != nil {
		return "", err
	}
	return p.Fetcher.Folder(ctx, src, Entry{Commit: o.Commit, SHA256: o.SHA256})
}

// LockDir is steier lock in the project dir: it pins sources, as Lock
// does, against dir's steier.lock, and writes the result there. A project
// with no remote source and no steier.lock gets none.
func (f *Fetcher) LockDir(ctx context.Context, dir string, sources []provider.Source, update bool) ([]Change, error) {
	old, err := ReadLock(dir)
	if err != nil {
		return nil, err
	}
	next, changes, err := f.Lock(ctx, old, sources, update)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, LockFile)); errors.Is(err, fs.ErrNotExist) && len(next.Providers) == 0 {
		return changes, nil
	}
	return changes, next.Write(dir)
}
