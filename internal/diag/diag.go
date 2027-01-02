// SPDX-License-Identifier: MIT

// Package diag is steier's error catalog and the shape every error takes
// when steier reports it: { code, at, message, fix }. The catalog holds
// each code's meaning and its fix, the concrete next step. A site that
// knows a better fix, such as the nearest name or the ID to adopt, gives
// its own, and the catalog's is the default.
package diag

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/JayJamieson/steier/internal/provider"
)

// Entry is one code of the catalog.
type Entry struct {
	Code string
	// When says what the code means, for the reference.
	When string
	// Fix is the next step, with {stage} standing for the stage.
	Fix string
	// Provider names the provider whose driver throws the code, or is
	// empty for steier's own.
	Provider string
}

// Unknown is the code of an error that has none.
const Unknown = "E_FAILED"

var byCode = func() map[string]Entry {
	m := map[string]Entry{}
	for _, e := range catalog {
		if _, dup := m[e.Code]; dup {
			panic("diag: " + e.Code + " is in the catalog twice")
		}
		m[e.Code] = e
	}
	return m
}()

// Lookup returns the catalog's entry for code.
func Lookup(code string) (Entry, bool) {
	e, ok := byCode[code]
	return e, ok
}

// Entries returns the catalog, in the reference's order.
func Entries() []Entry { return append([]Entry(nil), catalog...) }

// Context is what a fix may name.
type Context struct {
	Stage string
}

// FixFor is the catalog's fix for code in c. A code the catalog lacks,
// such as one a provider of elsewhere throws, gets the provider's own
// message as its guide.
func FixFor(code string, c Context) string {
	e, ok := byCode[code]
	if !ok {
		return "the provider's message says what to do; fix that and run the command again"
	}
	stage := c.Stage
	if stage == "" {
		stage = "<stage>"
	}
	return strings.ReplaceAll(e.Fix, "{stage}", stage)
}

// Diagnostic is an error as steier reports it. At is a file and line of the
// program, when there is one, and Key the resource it is about. Blocked,
// set on a change that failed, are the keys a run left undone because
// they wait on it, directly or through one another.
type Diagnostic struct {
	Code    string   `json:"code"`
	At      string   `json:"at,omitempty"`
	Key     string   `json:"key,omitempty"`
	Message string   `json:"message"`
	Fix     string   `json:"fix"`
	Blocked []string `json:"blocked,omitzero"`
}

// New returns the diagnostic for code. An empty code is Unknown, and an
// empty fix is the catalog's.
func New(code, at, message, fix string, c Context) Diagnostic {
	if code == "" {
		code = Unknown
	}
	if fix == "" {
		fix = FixFor(code, c)
	}
	return Diagnostic{Code: code, At: at, Message: message, Fix: fix}
}

// FromError is the diagnostic for err: its code, location and fix, when it
// carries them, and its first line as the message.
func FromError(err error, c Context) Diagnostic {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	code := provider.Code(err)
	msg = strings.TrimPrefix(msg, code+": ")
	return New(code, provider.At(err), msg, provider.Fix(err), c)
}

// placeholder is a name a fix leaves to the reader, such as <stage>, which
// the reference shows as code so markdown keeps it.
var placeholder = regexp.MustCompile(`<[A-Za-z]+>`)

// Table is the reference's table of the catalog's codes that provider
// throws, "" for steier's own: each code, when it happens and its fix.
func Table(prov string) string {
	var b strings.Builder
	b.WriteString("| Code | When | Fix |\n| --- | --- | --- |\n")
	for _, e := range catalog {
		if e.Provider != prov {
			continue
		}
		fix := placeholder.ReplaceAllString(strings.ReplaceAll(e.Fix, "{stage}", "<stage>"), "`$0`")
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", e.Code, e.When, fix)
	}
	return b.String()
}
