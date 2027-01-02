// SPDX-License-Identifier: MIT

package provider

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// A secret pin is a fingerprint of a secret's value, so a row or a saved
// plan can tell whether the secret changed without holding it: an
// HMAC-SHA256 of the value keyed by a random salt, written
// "hmac-sha256:<salt>:<mac>" in hex. Each pin has its own salt, so two
// pins of one value differ, and no pin says whether two secrets, or one
// secret in two plans, are the same. Only Go computes one, at the moment
// it compares.
const pinScheme = "hmac-sha256"

// PinSecret returns a new pin of value.
func PinSecret(value string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return pinWith(salt, value)
}

func pinWith(salt []byte, value string) string {
	m := hmac.New(sha256.New, salt)
	m.Write([]byte(value))
	return pinScheme + ":" + hex.EncodeToString(salt) + ":" + hex.EncodeToString(m.Sum(nil))
}

// PinMatches reports whether pin is a pin of value.
func PinMatches(pin, value string) bool {
	scheme, rest, _ := strings.Cut(pin, ":")
	s, _, _ := strings.Cut(rest, ":")
	salt, err := hex.DecodeString(s)
	if scheme != pinScheme || err != nil {
		return false
	}
	return hmac.Equal([]byte(pinWith(salt, value)), []byte(pin))
}

// PinSecrets pins each secret of names that r resolves, keeping a pin of
// old that still matches, so pinning again what has not changed writes
// the same pins. A secret r cannot resolve has no pin. It returns nil when
// nothing is pinned.
func PinSecrets(names []string, r SecretResolver, old map[string]string) map[string]string {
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
			out[n] = PinSecret(v)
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
