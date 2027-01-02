// SPDX-License-Identifier: MIT

package provider

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// A secret pin is a fingerprint of a secret's value, so a row or a saved
// plan can tell whether the secret changed without holding it. It is
// PBKDF2-HMAC-SHA256 of the value, written
// "pbkdf2-sha256:<iterations>:<salt>:<key>" in hex. Pins sit in the state
// document and in saved plans, which other people and machines read, so
// each guess at a weak secret costs an attacker the iterations. The salt
// comes from the project, the stage and the secret's name, not at random:
// every row that takes one secret then holds one pin, which costs the
// derivation once per process, and no table of guesses serves two stages.
// Only Go computes one.
const (
	pinScheme     = "pbkdf2-sha256"
	pinIterations = 100_000
)

// PinSecret returns the pin of the secret name's value in scope, the
// project and stage that resolve it.
func PinSecret(scope, name, value string) string {
	salt := sha256.Sum256([]byte("steier secret pin\x00" + scope + "\x00" + name))
	return pinWith(pinIterations, salt[:16], value)
}

func pinWith(iter int, salt []byte, value string) string {
	key, _ := pbkdf2.Key(sha256.New, value, salt, iter, 32)
	return pinScheme + ":" + strconv.Itoa(iter) + ":" + hex.EncodeToString(salt) + ":" + hex.EncodeToString(key)
}

// matched remembers each comparison PinMatches made, by pin and a digest
// of the value, for the life of the process, so comparing many rows' pins
// of one secret derives its key once.
var matched sync.Map

// PinMatches reports whether pin is a pin of value.
func PinMatches(pin, value string) bool {
	d := sha256.Sum256([]byte(value))
	memo := pin + "\x00" + hex.EncodeToString(d[:])
	if ok, seen := matched.Load(memo); seen {
		return ok.(bool)
	}
	ok := pinMatches(pin, value)
	matched.Store(memo, ok)
	return ok
}

func pinMatches(pin, value string) bool {
	parts := strings.Split(pin, ":")
	if len(parts) != 4 || parts[0] != pinScheme {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	salt, serr := hex.DecodeString(parts[2])
	if err != nil || serr != nil || iter < 1 || iter > 10*pinIterations {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(pinWith(iter, salt, value)), []byte(pin)) == 1
}

// PinSecrets pins each secret of names that r resolves in scope, keeping a pin of
// old that still matches, so pinning again what has not changed writes
// the same pins. A secret r cannot resolve has no pin. It returns nil when
// nothing is pinned.
func PinSecrets(scope string, names []string, r SecretResolver, old map[string]string) map[string]string {
	var out map[string]string
	for _, n := range names {
		if r == nil {
			break
		}
		v, err := r.Resolve(n)
		if err != nil {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		if p, ok := old[n]; ok && PinMatches(p, v) {
			out[n] = p
		} else {
			out[n] = PinSecret(scope, n, v)
		}
	}
	return out
}

// SecretNames returns the names of the secret handles in the JSON values,
// {"$secret": "secret:<name>"}, sorted, each once.
func SecretNames(values ...json.RawMessage) []string {
	set := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if ref, ok := t["$secret"].(string); ok && len(t) == 1 {
				if name, ok := strings.CutPrefix(ref, "secret:"); ok {
					set[name] = true
				}
				return
			}
			for _, x := range t {
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	for _, b := range values {
		var v any
		if json.Unmarshal(b, &v) == nil {
			walk(v)
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
