// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/JayJamieson/steier/internal/apply"
	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/engine"
)

var sigil = map[engine.Action]string{
	engine.Create: "+", engine.Update: "~", engine.Replace: "-/+", engine.Delete: "-", engine.Same: "=",
	engine.Mark: "*", engine.Forget: "/", engine.Move: ">", engine.Adopt: "<",
}

func compact(b json.RawMessage) string {
	s := string(b)
	if s == "" {
		s = "{}"
	}
	if len(s) > 220 {
		s = s[:217] + "..."
	}
	return s
}

func writeView(w io.Writer, v *apply.View, indent string) {
	for _, a := range v.Assume {
		fmt.Fprintf(w, "%spreview assuming %s = %v\n", indent, a.Key, a.Answer)
	}
	if v.Error != "" {
		fmt.Fprintf(w, "%serror: %s\n", indent, v.Error)
		fmt.Fprintf(w, "%s  fix: %s\n", indent, diag.FixFor("E_PROGRAM", diag.Context{}))
		return
	}
	if st := v.Stop; st != nil && st.Kind == engine.StopError {
		if st.At != "" {
			fmt.Fprintf(w, "%s%s at %s: %s\n", indent, st.Code, st.At, st.Message)
		} else {
			fmt.Fprintf(w, "%s%s: %s\n", indent, st.Code, st.Message)
		}
		if st.Fix != "" {
			fmt.Fprintf(w, "%s  fix: %s\n", indent, st.Fix)
		}
		return
	}
	stacks := make([]string, 0, len(v.Pins))
	for k := range v.Pins {
		stacks = append(stacks, k)
	}
	sort.Strings(stacks)
	for _, k := range stacks {
		names := make([]string, 0, len(v.Pins[k]))
		for n := range v.Pins[k] {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(w, "%s  reads %s: %s\n", indent, k, strings.Join(names, ", "))
	}
	for _, ch := range v.Changes {
		writeChange(w, ch, indent)
	}
	switch st := v.Stop; {
	case st != nil && st.Kind == engine.StopPlain:
		fmt.Fprintf(w, "%s  cut at %s: %s. The rest is planned after apply.\n", indent, st.At, st.Why)
	case st != nil && st.Kind == engine.StopBoolean:
		fmt.Fprintf(w, "%s  decision at %s on a value known after apply (%s):\n", indent, st.At, st.Key)
		for _, pv := range v.Previews {
			writeView(w, pv, indent+"    ")
		}
	default:
		fmt.Fprintf(w, "%s  %d change(s). outputs %s\n", indent, len(v.Changes), compact(v.Outputs))
	}
}

func writeChange(w io.Writer, ch apply.Change, indent string) {
	if ch.At != "" {
		fmt.Fprintf(w, "%s  %-3s %s  (%s)\n", indent, sigil[ch.Action], ch.Key, ch.At)
	} else {
		fmt.Fprintf(w, "%s  %-3s %s\n", indent, sigil[ch.Action], ch.Key)
	}
	switch ch.Action {
	case engine.Create, engine.Update, engine.Replace:
		fmt.Fprintf(w, "%s        %s\n", indent, compact(ch.Props))
	case engine.Mark:
		fmt.Fprintf(w, "%s        %s\n", indent, optionsText(ch.Options))
	case engine.Forget:
		fmt.Fprintf(w, "%s        retained: forgotten, and left live as %s\n", indent, ch.Physical)
	case engine.Move:
		fmt.Fprintf(w, "%s        moves to %s\n", indent, ch.To)
	case engine.Adopt:
		fmt.Fprintf(w, "%s        takes over %s, changing nothing\n", indent, ch.Physical)
		if len(ch.Uncompared) > 0 {
			fmt.Fprintf(w, "%s        uncompared, taken from the program: %s\n", indent, strings.Join(ch.Uncompared, ", "))
		}
	}
}

// optionsText is what a mark records: the options a row keeps.
func optionsText(o engine.Options) string {
	s := fmt.Sprintf("protect %v, retain %v", o.Protect, o.Retain)
	for _, op := range []string{"create", "update", "delete"} {
		if d := o.Timeouts.For(op); d != "" {
			s += fmt.Sprintf(", %s timeout %s", op, d)
		}
	}
	if n := o.Retry.Attempts; n > 0 {
		s += fmt.Sprintf(", %d attempts", n)
	}
	return s
}

func writeEvent(w io.Writer, e apply.Event) {
	switch e.Kind {
	case apply.EventRound:
		fmt.Fprintf(w, "round %d: %d ready, %d waiting\n", e.Round, e.Ready, e.Waiting)
	case apply.EventDone:
		switch e.Action {
		case engine.Forget:
			fmt.Fprintf(w, "  %-3s %s  forgotten, left live as %s\n", sigil[e.Action], e.Key, e.Physical)
			return
		case engine.Move:
			fmt.Fprintf(w, "  %-3s %s  moved to %s\n", sigil[e.Action], e.Key, e.To)
			return
		case engine.Adopt:
			fmt.Fprintf(w, "  %-3s %s  adopted %s\n", sigil[e.Action], e.Key, e.Physical)
			return
		}
		fmt.Fprintf(w, "  %-3s %s  done\n", sigil[e.Action], e.Key)
	case apply.EventFailed:
		fmt.Fprintf(w, "  %-3s %s  failed: %s\n", sigil[e.Action], e.Key, e.Err)
	}
}
