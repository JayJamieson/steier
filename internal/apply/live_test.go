// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"strings"
	"testing"
)

// A create that finds a thing of its name another made fails with
// E_OWNED, naming the ID to adopt, and makes nothing. Adopting it by that
// ID converges.
func TestCreateOfAThingAnotherMadeIsOwned(t *testing.T) {
	f := newFixture(t)
	f.fake.Add("fake-9", "fake.s3.Bucket", `{"name":"assets"}`)
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" })` + "\n")
	res := f.apply(nil)
	if res.Status != Failed || res.Code != "E_OWNED" || !strings.Contains(res.Message, "fake-9") {
		t.Fatalf("apply = %+v", res)
	}
	if f.runner.State.Get("fake.s3.Bucket:assets") != nil || len(f.fake.Physicals()) != 1 {
		t.Errorf("E_OWNED recorded a row or made a bucket: live %v", f.fake.Physicals())
	}
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { adopt: "fake-9" })` + "\n")
	f.mustConverge()
	if row := f.runner.State.Get("fake.s3.Bucket:assets"); row == nil || row.Physical != "fake-9" {
		t.Errorf("after adopting, the row is %+v", row)
	}
}

// An update that finds its thing gone fails with E_RESOURCE_GONE rather
// than making it again. refresh --write drops the row, and the next apply
// creates it.
func TestUpdateOfAGoneThingIsResourceGone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" })` + "\n")
	f.mustConverge()
	f.fake.Tamper(f.runner.State.Get("fake.s3.Bucket:assets").Physical, "", nil)
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets", versioning: true })` + "\n")
	res := f.apply(nil)
	if res.Status != Failed || res.Code != "E_RESOURCE_GONE" || len(f.fake.Physicals()) != 0 {
		t.Fatalf("apply = %+v, live %v", res, f.fake.Physicals())
	}
	if _, err := f.runner.Refresh(ctx, true); err != nil {
		t.Fatal(err)
	}
	res = f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "create fake.s3.Bucket:assets" {
		t.Errorf("after refresh --write, apply changed %s", got)
	}
}
