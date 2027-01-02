// SPDX-License-Identifier: MIT

package engine

import (
	"regexp"
	"strings"

	"github.com/JayJamieson/ajar/sandbox"
)

// thrown is the stop for an error the program threw and nothing caught:
// E_PROGRAM at the line of the program, or of a provider's components,
// nearest the top of its stack. mounts maps where component modules are in
// the plan sandbox to how locations name them.
func thrown(se *sandbox.ScriptError, mounts map[string]string) *Stop {
	msg := se.Message
	if se.Name != "" {
		msg = se.Name + ": " + msg
	}
	return &Stop{Kind: StopError, Code: "E_PROGRAM", At: stackAt(se.Stack, mounts), Message: msg}
}

// frame is a line of a stack as Ekuma writes it, "    at steier.js:6:15"
// or "    at g (lib/a.js:4:23)". ajar gives no stack as data, so this is
// the one place steier reads one.
var frame = regexp.MustCompile(`^\s+at (?:.*\()?(.+\.js):(\d+):\d+\)?$`)

// stackAt is the file and line of the topmost frame of stack in a module
// of the program or of a provider's components, as locations name it, or
// "" when no frame is. The modules steier makes, __entry.js and
// __components.js, and the prelude are not the author's.
func stackAt(stack string, mounts map[string]string) string {
	for _, line := range strings.Split(stack, "\n") {
		m := frame.FindStringSubmatch(line)
		if m == nil || m[1] == "__entry.js" || m[1] == "__components.js" {
			continue
		}
		file := m[1]
		for from, shown := range mounts {
			if rest, ok := strings.CutPrefix(file, from); ok {
				file = shown + rest
				break
			}
		}
		return file + ":" + m[2]
	}
	return ""
}
