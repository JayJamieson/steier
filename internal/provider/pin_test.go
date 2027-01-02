// SPDX-License-Identifier: MIT

package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSecretPins(t *testing.T) {
	a, b := PinSecret("hunter2"), PinSecret("hunter2")
	if a == b || !PinMatches(a, "hunter2") || !PinMatches(b, "hunter2") || PinMatches(a, "hunter3") {
		t.Errorf("pins %s and %s of one value", a, b)
	}
	if strings.Contains(a, "hunter2") || PinMatches("sha256:00:00", "hunter2") || PinMatches("junk", "") {
		t.Errorf("a pin holds the value, or a malformed pin matched")
	}
	names := SecretNames(json.RawMessage(`{"a":{"$secret":"secret:db"},"b":{"$join":["x",{"$secret":"secret:api"}]},"c":[{"$secret":"secret:db"}]}`), json.RawMessage(`"plain"`))
	if strings.Join(names, ",") != "api,db" {
		t.Errorf("SecretNames = %v", names)
	}
	r := StaticSecrets{"db": "one"}
	pins := PinSecrets([]string{"api", "db"}, r, nil)
	if len(pins) != 1 || !PinMatches(pins["db"], "one") {
		t.Errorf("PinSecrets = %v: api is not set, db is", pins)
	}
	if again := PinSecrets([]string{"db"}, r, pins); again["db"] != pins["db"] {
		t.Errorf("pinning an unchanged secret again made a new pin")
	}
	if moved := PinSecrets([]string{"db"}, StaticSecrets{"db": "two"}, pins); moved["db"] == pins["db"] || !PinMatches(moved["db"], "two") {
		t.Errorf("pinning a changed secret kept the old pin")
	}
}
