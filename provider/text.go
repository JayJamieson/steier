// SPDX-License-Identifier: MIT

package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// SecretResolver turns a secret's name into its value, in Go, at the moment
// a provider uses it. steier's resolver reads STEIER_SECRET_<NAME> first and
// then the stage's local store, which `steier secret set` writes.
type SecretResolver interface {
	// Resolve returns the value of the secret a program named with
	// steier.secret(name). A missing secret is an error with code
	// E_SECRET_MISSING.
	Resolve(name string) (string, error)
	// Redact replaces every secret value the resolver can produce with ***.
	// A provider passes anything it returns to JavaScript or to steier
	// through it, such as command output or an error message.
	Redact(s string) string
}

// Text is a string prop that may carry secrets. It decodes from a plain
// string, a secret handle {"$secret": "secret:<name>"}, or a join
// {"$join": [part, ...]} of strings and handles, and it holds the handles,
// never a value. Resolve produces the value.
type Text struct {
	parts []textPart
}

type textPart struct {
	text   string
	secret string // a secret's name, when set
}

// PlainText returns a Text holding s.
func PlainText(s string) Text { return Text{parts: []textPart{{text: s}}} }

// HasSecret reports whether the text holds a secret handle.
func (t Text) HasSecret() bool {
	for _, p := range t.parts {
		if p.secret != "" {
			return true
		}
	}
	return false
}

// Resolve returns the text with every secret handle replaced by its value.
func (t Text) Resolve(r SecretResolver) (string, error) {
	var b strings.Builder
	for _, p := range t.parts {
		if p.secret == "" {
			b.WriteString(p.text)
			continue
		}
		if r == nil {
			return "", Errorf("E_SECRET_MISSING", "secret %s: no secret resolver", p.secret)
		}
		v, err := r.Resolve(p.secret)
		if err != nil {
			return "", err
		}
		b.WriteString(v)
	}
	return b.String(), nil
}

func (t *Text) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	parts, err := textParts(v, nil)
	if err != nil {
		return err
	}
	t.parts = parts
	return nil
}

// MarshalJSON writes the handles back, never a value.
func (t Text) MarshalJSON() ([]byte, error) {
	if len(t.parts) == 1 && t.parts[0].secret == "" {
		return json.Marshal(t.parts[0].text)
	}
	out := make([]any, len(t.parts))
	for i, p := range t.parts {
		if p.secret != "" {
			out[i] = map[string]string{"$secret": "secret:" + p.secret}
		} else {
			out[i] = p.text
		}
	}
	return json.Marshal(map[string]any{"$join": out})
}

func textParts(v any, parts []textPart) ([]textPart, error) {
	switch t := v.(type) {
	case nil:
		return parts, nil
	case string:
		return append(parts, textPart{text: t}), nil
	case json.Number:
		return append(parts, textPart{text: t.String()}), nil
	case bool:
		return append(parts, textPart{text: fmt.Sprint(t)}), nil
	case map[string]any:
		if ref, ok := t["$secret"].(string); ok && len(t) == 1 {
			name, ok := strings.CutPrefix(ref, "secret:")
			if !ok || name == "" {
				return nil, fmt.Errorf("malformed secret handle %q", ref)
			}
			return append(parts, textPart{secret: name}), nil
		}
		if list, ok := t["$join"].([]any); ok && len(t) == 1 {
			for _, p := range list {
				var err error
				if parts, err = textParts(p, parts); err != nil {
					return nil, err
				}
			}
			return parts, nil
		}
		if _, ok := t["$pending"]; ok {
			return nil, fmt.Errorf("a value known only after apply reached a provider")
		}
	}
	return nil, fmt.Errorf("expected text or a secret handle, got %T", v)
}

// StaticSecrets is a SecretResolver over a fixed map, for tests and tools.
type StaticSecrets map[string]string

func (s StaticSecrets) Resolve(name string) (string, error) {
	v, ok := s[name]
	if !ok {
		return "", Errorf("E_SECRET_MISSING", "secret %s is not set", name)
	}
	return v, nil
}

func (s StaticSecrets) Redact(text string) string {
	return RedactValues(text, s)
}

// RedactValues replaces each non-empty value of secrets in text with ***,
// longest first, so a secret that contains another is hidden whole.
func RedactValues(text string, secrets map[string]string) string {
	vals := make([]string, 0, len(secrets))
	for _, v := range secrets {
		if v != "" {
			vals = append(vals, v)
		}
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, v := range vals {
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}
