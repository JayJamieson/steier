// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/JayJamieson/steier/internal/apply"
	"github.com/JayJamieson/steier/internal/engine"
)

var sigil = map[engine.Action]string{
	engine.Create: "+", engine.Update: "~", engine.Replace: "-/+", engine.Delete: "-", engine.Same: "=",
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
	keys := make([]string, 0, len(v.Assume))
	for k := range v.Assume {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "%spreview assuming %s = %v\n", indent, k, v.Assume[k])
	}
	if v.Error != "" {
		fmt.Fprintf(w, "%serror: %s\n", indent, v.Error)
		return
	}
	if st := v.Stop; st != nil && st.Kind == engine.StopError {
		fmt.Fprintf(w, "%s%s at %s: %s\n", indent, st.Code, st.At, st.Message)
		return
	}
	for _, ch := range v.Changes {
		if ch.At != "" {
			fmt.Fprintf(w, "%s  %-3s %s  (%s)\n", indent, sigil[ch.Action], ch.Key, ch.At)
		} else {
			fmt.Fprintf(w, "%s  %-3s %s\n", indent, sigil[ch.Action], ch.Key)
		}
		if ch.Action != engine.Delete {
			fmt.Fprintf(w, "%s        %s\n", indent, compact(ch.Props))
		}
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

func writeEvent(w io.Writer, e apply.Event) {
	switch e.Kind {
	case apply.EventRound:
		fmt.Fprintf(w, "round %d: %d ready, %d waiting\n", e.Round, e.Ready, e.Waiting)
	case apply.EventDone:
		fmt.Fprintf(w, "  %-3s %s  done\n", sigil[e.Action], e.Key)
	case apply.EventFailed:
		fmt.Fprintf(w, "  %-3s %s  failed: %s\n", sigil[e.Action], e.Key, e.Err)
	}
}
