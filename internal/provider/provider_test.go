// SPDX-License-Identifier: MIT

package provider

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTextResolvesHandlesOnlyInGo(t *testing.T) {
	var v struct {
		Cmd Text `json:"cmd"`
	}
	in := `{"cmd":{"$join":["psql postgres://app:",{"$secret":"secret:db"},"@db/", 5432]}}`
	if err := json.Unmarshal([]byte(in), &v); err != nil {
		t.Fatal(err)
	}
	if !v.Cmd.HasSecret() {
		t.Error("HasSecret = false for a join holding a handle")
	}
	back, _ := json.Marshal(v.Cmd)
	if want := `{"$join":["psql postgres://app:",{"$secret":"secret:db"},"@db/","5432"]}`; string(back) != want {
		t.Errorf("encoding a Text wrote %s, want the handles back: %s", back, want)
	}
	secrets := StaticSecrets{"db": "hunter2"}
	got, err := v.Cmd.Resolve(secrets)
	if err != nil || got != "psql postgres://app:hunter2@db/5432" {
		t.Errorf("Resolve = %q, %v", got, err)
	}
	if _, err := v.Cmd.Resolve(StaticSecrets{}); Code(err) != "E_SECRET_MISSING" {
		t.Errorf("a missing secret should fail with E_SECRET_MISSING, got %v", err)
	}
	if r := secrets.Redact("echo hunter2 done"); r != "echo *** done" {
		t.Errorf("Redact = %q", r)
	}
}

func TestTextRefusesPending(t *testing.T) {
	var x Text
	if err := json.Unmarshal([]byte(`{"$pending":"a.b"}`), &x); err == nil {
		t.Error("a pending marker decoded as text")
	}
}

func TestSchemaKeepsFieldOrder(t *testing.T) {
	in := `{"name":"fake","types":{"s3.Bucket":{"props":{"name":{"type":"string"}},"outputs":{"region":{"type":"string"},"arn":{"type":"string"},"name":{"type":"string","echo":"name"}}}}}`
	s, err := ParseSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(s)
	if string(out) != in {
		t.Errorf("round trip changed the schema:\n%s\nwant\n%s", out, in)
	}
	bad := `{"name":"fake","types":{"a.B":{"props":{},"outputs":{"x":{"type":"string","echo":"nope"}}}}}`
	if _, err := ParseSchema([]byte(bad)); err == nil {
		t.Error("an echo of a missing prop passed Check")
	}
}

func TestEnvLocalStaysInsideTheProject(t *testing.T) {
	env := Env{Dir: "/p"}
	if p, err := env.Local("out/x.html"); err != nil || p != "/p/out/x.html" {
		t.Errorf("Local(out/x.html) = %q, %v", p, err)
	}
	for _, bad := range []string{"../x", "/etc/passwd", ""} {
		if _, err := env.Local(bad); Code(err) != "E_PATH" {
			t.Errorf("Local(%q) should fail with E_PATH, got %v", bad, err)
		}
	}
	if tag := (Env{Project: "lab", Stage: "dev"}).Tag("slicer.vm.VM:web"); tag != "steier=lab/dev/slicer.vm.VM:web" {
		t.Errorf("Tag = %q", tag)
	}
}

func TestDurations(t *testing.T) {
	for s, want := range map[string]time.Duration{"30m": 30 * time.Minute, "1h30m": 90 * time.Minute, "1500ms": 1500 * time.Millisecond, "2h0m5s": 2*time.Hour + 5*time.Second} {
		if d, err := ParseDuration(s); err != nil || d != want {
			t.Errorf("ParseDuration(%q) = %v, %v", s, d, err)
		}
	}
	for _, s := range []string{"", "30", "1.5h", "-5m", "0s", "10us", "5d", " 5m", "5 m"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("ParseDuration(%q) passed", s)
		}
	}
}

func TestSchemaTimeouts(t *testing.T) {
	in := `{"name":"fake","types":{"a.B":{"props":{},"outputs":{},"timeouts":{"create":"30m","delete":"1h"}}}}`
	s, err := ParseSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Types["a.B"].Timeouts; got.Create != "30m" || got.Delete != "1h" || got.For("update") != "" {
		t.Errorf("timeouts = %+v", got)
	}
	bad := `{"name":"fake","types":{"a.B":{"props":{},"outputs":{},"timeouts":{"create":"forever"}}}}`
	if _, err := ParseSchema([]byte(bad)); err == nil || !strings.Contains(err.Error(), "a.B timeouts create") {
		t.Errorf("a bad timeout passed Check: %v", err)
	}
	unknown := `{"name":"fake","types":{"a.B":{"props":{},"outputs":{},"timeouts":{"read":"1m"}}}}`
	if _, err := ParseSchema([]byte(unknown)); err == nil {
		t.Error("a timeout for an operation there is not passed")
	}
}

func TestSchemaTransient(t *testing.T) {
	in := `{"name":"fake","transient":["E_RATE_LIMITED"],"types":{"a.B":{"props":{},"outputs":{},"transient":["E_BUSY"]},"a.C":{"props":{},"outputs":{}}}}`
	s, err := ParseSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		typ, code string
		want      bool
	}{{"fake.a.B", "E_RATE_LIMITED", true}, {"fake.a.B", "E_BUSY", true}, {"fake.a.C", "E_BUSY", false}, {"fake.a.C", "E_RATE_LIMITED", true}, {"fake.a.B", "", false}, {"fake.a.B", "E_NOT_FOUND", false}} {
		if got := s.IsTransient(c.typ, c.code); got != c.want {
			t.Errorf("IsTransient(%s, %q) = %v", c.typ, c.code, got)
		}
	}
	for _, bad := range []string{`{"name":"fake","transient":["busy"],"types":{}}`, `{"name":"fake","types":{"a.B":{"props":{},"outputs":{},"transient":["E_busy"]}}}`} {
		if _, err := ParseSchema([]byte(bad)); err == nil {
			t.Errorf("%s passed Check", bad)
		}
	}
}

func TestSchemaWriteOnly(t *testing.T) {
	ok := `{"name":"fake","types":{"a.B":{"props":{"password":{"type":"string","secret":true,"writeOnly":true}},"outputs":{}}}}`
	s, err := ParseSchema([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if f, _ := s.Types["a.B"].Props.Get("password"); !f.WriteOnly {
		t.Error("writeOnly did not decode")
	}
	bad := `{"name":"fake","types":{"a.B":{"props":{},"outputs":{"x":{"type":"string","writeOnly":true}}}}}`
	if _, err := ParseSchema([]byte(bad)); err == nil {
		t.Error("a writeOnly output passed Check")
	}
}

func TestSchemaComponentsOnlyAndRequired(t *testing.T) {
	s, err := ParseSchema([]byte(`{"name":"site"}`))
	if err != nil || !s.ComponentsOnly() {
		t.Fatalf("a schema with only a name = %+v, %v", s, err)
	}
	s, err = ParseSchema([]byte(`{"name":"fake","config":{"url":{"type":"string","required":true}},"types":{"a.B":{"props":{},"outputs":{}}}}`))
	if err != nil || s.ComponentsOnly() {
		t.Fatalf("a schema with a required config field = %+v, %v", s, err)
	}
	if f, _ := s.Config.Get("url"); !f.Required {
		t.Error("required did not decode")
	}
	s, err = ParseSchema([]byte(`{"name":"fake","types":{"a.B":{"props":{"p":{"type":"string","required":true}},"outputs":{}}}}`))
	if err != nil {
		t.Fatalf("a schema with a required prop: %v", err)
	}
	if f, _ := s.Types["a.B"].Props.Get("p"); !f.Required {
		t.Error("a prop's required did not decode")
	}
	for bad, msg := range map[string]string{
		`{"name":"site","config":{"url":{"type":"string"}}}`:                                             "no types or reads",
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"o":{"type":"string","required":true}}}}}`: "only a config field or a prop",
		`{"name":"fake","types":{},"reads":{"a.b":{"args":{"x":{"type":"string","required":true}}}}}`:    "only a config field or a prop",
	} {
		if _, err := ParseSchema([]byte(bad)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", bad, err, msg)
		}
	}
}

func TestSchemaKinds(t *testing.T) {
	if _, err := ParseSchema([]byte(`{"name":"fake","config":{"c":{"type":"any"}},"types":{"a.B":{"props":{"p":{"type":"any"}},"outputs":{}}},"reads":{"a.r":{"args":{"x":{"type":"any"}}}}}`)); err != nil {
		t.Errorf("any on a prop, a config key and a read argument: %v", err)
	}
	for bad, msg := range map[string]string{
		`{"name":"fake","types":{"a.B":{"props":{"p":{"type":"strng"}},"outputs":{}}}}`:                                "a.B.props.p has type \"strng\"",
		`{"name":"fake","config":{"c":{"type":"text"}},"types":{"a.B":{"props":{},"outputs":{}}}}`:                     "config.c has type \"text\"",
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"o":{"type":"list","of":{"type":"int"}}}}}}`:             "a.B.outputs.o[] has type \"int\"",
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"o":{"type":"any"}}}}}`:                                  "a.B.outputs.o is any",
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"o":{"type":"list","of":{"type":"any"}}}}}}`:             "a.B.outputs.o[] is any",
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"o":{"type":"object","fields":{"m":{"type":"str"}}}}}}}`: "a.B.outputs.o.m has type \"str\"",
	} {
		if _, err := ParseSchema([]byte(bad)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", bad, err, msg)
		}
	}
}

func TestSchemaEcho(t *testing.T) {
	ok := `{"name":"fake","types":{"a.B":{"props":{"s":{"type":"string"},"l":{"type":"list"},"m":{"type":"map"},"n":{"type":"number"},"t":{"type":"string","secretOk":true}},` +
		`"outputs":{"s":{"type":"string","echo":"s"},"l":{"type":"list","of":{"type":"string"},"echo":"l"},"m":{"type":"object","echo":"m"},"n":{"type":"number","echo":"n"},"t":{"type":"string","echo":"t"}}}}}`
	if _, err := ParseSchema([]byte(ok)); err != nil {
		t.Errorf("an echo of a prop of each type: %v", err)
	}
	for bad, msg := range map[string]string{
		`{"name":"fake","types":{"a.B":{"props":{},"outputs":{"x":{"type":"string","echo":"nope"}}}}}`:                                 "echoes nope, which is not a prop",
		`{"name":"fake","types":{"a.B":{"props":{"p":{"type":"list"}},"outputs":{"x":{"type":"string","echo":"p"}}}}}`:                 "a.B output x, of type string, echoes p, a prop of type list",
		`{"name":"fake","types":{"a.B":{"props":{"p":{"type":"any"}},"outputs":{"x":{"type":"string","echo":"p"}}}}}`:                  "echoes p, a prop of type any",
		`{"name":"fake","types":{"a.B":{"props":{"p":{"type":"string","secret":true}},"outputs":{"x":{"type":"string","echo":"p"}}}}}`: "echoes p, a secret prop",
	} {
		if _, err := ParseSchema([]byte(bad)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", bad, err, msg)
		}
	}
}

func TestSchemaReadResult(t *testing.T) {
	ok := `{"name":"fake","types":{},"reads":{"a.find":{"result":{"type":"object","fields":{"name":{"type":"string"},"version":{"type":"any"},"tags":{"type":"list","of":{"type":"any"}}}}},"a.raw":{}}}`
	s, err := ParseSchema([]byte(ok))
	if err != nil {
		t.Fatalf("a result with any in it: %v", err)
	}
	for bad, msg := range map[string]string{
		`{"name":"fake","types":{},"reads":{"a.find":{"result":{"type":"int"}}}}`:                                       "a.find.result has type \"int\"",
		`{"name":"fake","types":{},"reads":{"a.find":{"result":{"type":"object","fields":{"n":{}}}}}}`:                  "a.find.result.n has type \"\"",
		`{"name":"fake","types":{},"reads":{"a.find":{"result":{"type":"list","of":{"type":"string","stable":true}}}}}`: "a.find.result[] has a flag",
	} {
		if _, err := ParseSchema([]byte(bad)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", bad, err, msg)
		}
	}
	r, _ := s.ReadOf("fake.a.find")
	for v, msg := range map[string]string{
		`{"name":"x","version":[1],"tags":[1,"a"],"extra":true}`: "",
		`null`:                        "",
		`{"name":null}`:               "",
		`{}`:                          "",
		`[]`:                          "result is a list, and the schema says object",
		`{"name":1}`:                  "result.name is a number, and the schema says string",
		`{"name":"x","tags":{"a":1}}`: "result.tags is an object, and the schema says list",
	} {
		err := r.Result.CheckResult(json.RawMessage(v))
		if msg == "" && err != nil || msg != "" && (err == nil || err.Error() != msg) {
			t.Errorf("CheckResult(%s) = %v, want %q", v, err, msg)
		}
	}
	if _, ok := s.ReadOf("other.a.find"); ok {
		t.Error("ReadOf found a read of another provider")
	}
}
