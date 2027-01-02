// SPDX-License-Identifier: MIT

package provider

import (
	"encoding/json"
	"testing"
)

func TestParseSource(t *testing.T) {
	for _, c := range []struct {
		raw, file string
		want      Source
		str       string
	}{
		{"./providers/x", "steier.js", Source{Kind: Local, Dir: "providers/x"}, "./providers/x"},
		{"../providers/x", "app/steier.js", Source{Kind: Local, Dir: "providers/x"}, "./providers/x"},
		{"../../x", "app/steier.js", Source{Kind: Local, Dir: "../x"}, "../x"},
		{"github.com/acme/infra", "steier.js", Source{Kind: GitHub, Owner: "acme", Repo: "infra"}, "github.com/acme/infra"},
		{"github.com/acme/infra/providers/notes@v1.2", "steier.js", Source{Kind: GitHub, Owner: "acme", Repo: "infra", Path: "providers/notes", Ref: "v1.2"}, ""},
		{"github.com/acme/infra@feature/x", "steier.js", Source{Kind: GitHub, Owner: "acme", Repo: "infra", Ref: "feature/x"}, ""},
		{"https://example.com/notes-1.0.tgz", "steier.js", Source{Kind: Archive, URL: "https://example.com/notes-1.0.tgz"}, ""},
	} {
		got, err := ParseSource(c.raw, c.file)
		if err != nil || got != c.want {
			t.Errorf("ParseSource(%q, %q) = %+v, %v, want %+v", c.raw, c.file, got, err, c.want)
			continue
		}
		str := c.str
		if str == "" {
			str = c.raw
		}
		if got.String() != str {
			t.Errorf("%q.String() = %q, want %q", c.raw, got.String(), str)
		}
		if got.Remote() != (c.want.Kind != Local) {
			t.Errorf("%q.Remote() = %v", c.raw, got.Remote())
		}
	}
	for _, raw := range []string{
		"slicer", "slicer@v1", "thermite:http", "/abs/path", "providers/x",
		"http://example.com/x.tgz", "https:///x.tgz",
		"github.com/acme", "github.com/acme/infra/", "github.com/acme/infra/../x", "github.com/acme/infra@",
		"github.com/acme/infra@a..b", "github.com/ac me/infra", "github.com/acme/infra//x",
	} {
		if _, err := ParseSource(raw, "steier.js"); Code(err) != "E_PROVIDER_SOURCE" {
			t.Errorf("ParseSource(%q) = %v, want E_PROVIDER_SOURCE", raw, err)
		}
	}
}

func TestOriginReadsTheOldFolderString(t *testing.T) {
	var m map[string]Origin
	if err := json.Unmarshal([]byte(`{"old":"providers/x","new":{"source":"github.com/a/b@v1","commit":"c","sha256":"d"}}`), &m); err != nil {
		t.Fatal(err)
	}
	if m["old"] != (Origin{Dir: "providers/x"}) || m["new"] != (Origin{Source: "github.com/a/b@v1", Commit: "c", SHA256: "d"}) {
		t.Errorf("origins = %+v", m)
	}
	if m["old"].Key() != "./providers/x" || m["old"].Key() == m["new"].Key() {
		t.Errorf("keys = %q, %q", m["old"].Key(), m["new"].Key())
	}
	b, _ := json.Marshal(m["old"])
	if string(b) != `{"dir":"providers/x"}` {
		t.Errorf("an origin is written as %s", b)
	}
}
