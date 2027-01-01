// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// StoreFile is what makes a folder a state store. It exports two async
// functions, each taking one object:
//
//	read({ project, stage, config }) → { data, version }
//	write({ project, stage, config, data, version }) → { version }
//
// data is the state document as a string, or null when the stage has none.
// write stores data only if the stored version still equals version, null
// meaning that nothing may be stored yet, and throws an Error named
// E_STATE_CONFLICT otherwise. Each call runs like a driver call, in a fresh
// sandbox with steier:http and steier:fs.
const StoreFile = "store.js"

type store struct {
	folder
	env    provider.Env
	config json.RawMessage
}

// LoadStore opens the state store folder dir for the project and stage env
// names. config reaches store.js with secret handles in place, and
// steier:http resolves them with env.Secrets.
func LoadStore(dir string, config json.RawMessage, env provider.Env) (state.Store, error) {
	if _, err := os.Stat(filepath.Join(dir, StoreFile)); err != nil {
		return nil, fmt.Errorf("no state store in %s: %w", dir, err)
	}
	return &store{folder: folder{dir: dir, kind: "store", name: filepath.Base(dir), entry: StoreFile}, env: env, config: config}, nil
}

type storeDoc struct {
	Data    *string `json:"data"`
	Version *string `json:"version"`
}

func (s *store) Read(ctx context.Context) ([]byte, string, error) {
	in := struct {
		where
		Config json.RawMessage `json:"config"`
	}{at(s.env), s.config}
	var out storeDoc
	if err := s.call(ctx, s.env, "read", in, &out); err != nil {
		return nil, "", fmt.Errorf("store %s: %w", s.name, err)
	}
	if out.Data == nil {
		return nil, "", nil
	}
	if out.Version == nil || *out.Version == "" {
		return nil, "", fmt.Errorf("store %s: read returned data without a version", s.name)
	}
	return []byte(*out.Data), *out.Version, nil
}

func (s *store) Write(ctx context.Context, data []byte, ifVersion string) (string, error) {
	text := string(data)
	in := struct {
		where
		Config json.RawMessage `json:"config"`
		storeDoc
	}{at(s.env), s.config, storeDoc{Data: &text}}
	if ifVersion != "" {
		in.Version = &ifVersion
	}
	var out struct {
		Version string `json:"version"`
	}
	err := s.call(ctx, s.env, "write", in, &out)
	if provider.Code(err) == "E_STATE_CONFLICT" {
		return "", fmt.Errorf("store %s: %w: %v", s.name, state.ErrConflict, err)
	}
	if err != nil {
		return "", fmt.Errorf("store %s: %w", s.name, err)
	}
	if out.Version == "" {
		return "", fmt.Errorf("store %s: write returned no version", s.name)
	}
	return out.Version, nil
}
