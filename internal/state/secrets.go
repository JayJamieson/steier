// SPDX-License-Identifier: MIT

package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/JayJamieson/steier/internal/provider"
)

// SecretEnvPrefix starts the environment variable that supplies a secret:
// STEIER_SECRET_API_TOKEN for steier.secret("api_token").
const SecretEnvPrefix = "STEIER_SECRET_"

var validSecret = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// SecretEnv returns the environment variable that supplies the secret name.
func SecretEnv(name string) string {
	return SecretEnvPrefix + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name))
}

func (s *Stage) secretsFile() string { return filepath.Join(s.dir, "secrets.json") }

// SetSecret stores a secret in the stage's local store, a file only the
// user can read.
func (s *Stage) SetSecret(name, value string) error {
	if !validSecret.MatchString(name) {
		return fmt.Errorf("secret name %q must be letters, digits, '_', '.' and '-'", name)
	}
	if value == "" {
		return fmt.Errorf("secret %s: the value is empty", name)
	}
	store, err := readStore(s.secretsFile())
	if err != nil {
		return err
	}
	store[name] = value
	b, _ := json.MarshalIndent(store, "", "  ")
	if err := writeFileAtomic(s.secretsFile(), b, 0o600); err != nil {
		return err
	}
	return os.Chmod(s.secretsFile(), 0o600)
}

func readStore(path string) (map[string]string, error) {
	store := map[string]string{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	return store, json.Unmarshal(b, &store)
}

// Secrets returns the stage's secret resolver: STEIER_SECRET_<NAME> first,
// then the local store.
func (s *Stage) Secrets() provider.SecretResolver { return &resolver{stage: s} }

type resolver struct {
	stage *Stage
	once  sync.Once
	store map[string]string
	err   error
}

func (r *resolver) load() {
	r.once.Do(func() { r.store, r.err = readStore(r.stage.secretsFile()) })
}

func (r *resolver) Resolve(name string) (string, error) {
	if v, ok := os.LookupEnv(SecretEnv(name)); ok {
		return v, nil
	}
	r.load()
	if r.err != nil {
		return "", r.err
	}
	if v, ok := r.store[name]; ok {
		return v, nil
	}
	return "", provider.Errorf("E_SECRET_MISSING", "secret %s is not set: export %s, or run steier secret set %s --stage %s",
		name, SecretEnv(name), name, r.stage.Name)
}

func (r *resolver) Redact(text string) string {
	r.load()
	all := map[string]string{}
	for k, v := range r.store {
		all["store:"+k] = v
	}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, SecretEnvPrefix) {
			all["env:"+k] = v
		}
	}
	return provider.RedactValues(text, all)
}
