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
	// The provider's fix names the ID to adopt.
	if d := res.Diagnostics; len(d) != 1 || d[0].Key != "fake.s3.Bucket:assets" || d[0].At != "steier.js:1" || !strings.Contains(d[0].Fix, `{ adopt: "fake-9" }`) {
		t.Errorf("diagnostics = %+v", d)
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
	if d := res.Diagnostics; len(d) != 1 || d[0].Fix != "run steier refresh --write --stage dev, then plan again" {
		t.Errorf("diagnostics = %+v", d)
	}
	if _, err := f.runner.Refresh(ctx, true); err != nil {
		t.Fatal(err)
	}
	res = f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "create fake.s3.Bucket:assets" {
		t.Errorf("after refresh --write, apply changed %s", got)
	}
}

// A stateful thing that leaves the program while an identical one is
// created under another key is a rename without renamedFrom: plan and
// apply fail with E_RECREATE_AMBIGUOUS and delete nothing. renamedFrom
// moves it, and a thing that holds no data is deleted and made again.
func TestRecreateOfAStatefulThingIsAmbiguous(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets" })
fake.dns.Record("www", { name: "www", value: "1" })
`)
	f.mustConverge()
	live := f.fake.Physicals()
	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("files", { name: "assets" })
fake.dns.Record("www", { name: "www", value: "1" })
`)
	v := f.runner.Plan(ctx, f.project())
	if !v.Failed() || v.Stop.Code != "E_RECREATE_AMBIGUOUS" || v.Stop.At != "steier.js:2" || !strings.Contains(v.Stop.Fix, `renamedFrom: "fake.s3.Bucket:assets"`) {
		t.Fatalf("plan = %+v", v.Stop)
	}
	res := f.apply(nil)
	if res.Status != Failed || res.Code != "E_RECREATE_AMBIGUOUS" || res.At != "steier.js:2" || res.Fix != v.Stop.Fix || strings.Join(f.fake.Physicals(), ",") != strings.Join(live, ",") {
		t.Fatalf("apply = %+v, live %v", res, f.fake.Physicals())
	}

	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("files", { name: "assets" }, { renamedFrom: "fake.s3.Bucket:assets" })
fake.dns.Record("api", { name: "www", value: "1" })
`)
	res = f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "move fake.s3.Bucket:assets,create fake.dns.Record:api,delete fake.dns.Record:www" {
		t.Errorf("a rename with renamedFrom, and of a record, changed %s", got)
	}
}
