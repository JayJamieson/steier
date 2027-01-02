// SPDX-License-Identifier: MIT

package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSecretPins(t *testing.T) {
	a := PinSecret("lab/dev", "db", "hunter2")
	if a != PinSecret("lab/dev", "db", "hunter2") || !PinMatches(a, "hunter2") || PinMatches(a, "hunter3") {
		t.Errorf("the pin %s of one secret in one stage is not stable, or matched another value", a)
	}
	for _, other := range []string{PinSecret("lab/prod", "db", "hunter2"), PinSecret("lab/dev", "api", "hunter2"), PinSecret("web/dev", "db", "hunter2")} {
		if other == a || !PinMatches(other, "hunter2") {
			t.Errorf("a pin of the same value in another stage, name or project is %s, the same as %s", other, a)
		}
	}
	if !strings.HasPrefix(a, "pbkdf2-sha256:100000:") || strings.Contains(a, "hunter2") {
		t.Errorf("pin %s is not a PBKDF2 pin, or holds the value", a)
	}
	for _, bad := range []string{"sha256:00:00", "junk", "pbkdf2-sha256:0:00:00", "pbkdf2-sha256:99999999:00:00", ""} {
		if PinMatches(bad, "hunter2") {
			t.Errorf("the malformed pin %q matched", bad)
		}
	}
	names := SecretNames(json.RawMessage(`{"a":{"$secret":"secret:db"},"b":{"$join":["x",{"$secret":"secret:api"}]},"c":[{"$secret":"secret:db"}]}`), json.RawMessage(`"plain"`))
	if strings.Join(names, ",") != "api,db" {
		t.Errorf("SecretNames = %v", names)
	}
	r := StaticSecrets{"db": "one"}
	pins := PinSecrets("lab/dev", []string{"api", "db"}, r, nil)
	if len(pins) != 1 || !PinMatches(pins["db"], "one") {
		t.Errorf("PinSecrets = %v: api is not set, db is", pins)
	}
	if again := PinSecrets("lab/dev", []string{"db"}, r, pins); again["db"] != pins["db"] {
		t.Errorf("pinning an unchanged secret again made a new pin")
	}
	if moved := PinSecrets("lab/dev", []string{"db"}, StaticSecrets{"db": "two"}, pins); moved["db"] == pins["db"] || !PinMatches(moved["db"], "two") {
		t.Errorf("pinning a changed secret kept the old pin")
	}
}

func BenchmarkPinSecret(b *testing.B) {
	for b.Loop() {
		pinMatches(PinSecret("lab/dev", "db", "hunter2"), "hunter2")
	}
}
