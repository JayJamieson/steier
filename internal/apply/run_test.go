// SPDX-License-Identifier: MIT

package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/JayJamieson/steier/internal/engine"
	"github.com/JayJamieson/steier/internal/fakeprovider"
	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/rewrite"
	"github.com/JayJamieson/steier/internal/state"
)

const program = `const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const fn = fake.lambda.Function("api", { bucket: b.arn, dbUrl: steier.secret("db") })
fake.dns.Record("api", { name: "api", value: fn.url })
export const url = fn.url
`

type fixture struct {
	t      *testing.T
	dir    string
	fake   *fakeprovider.Provider
	runner *Runner
	stage  *state.Stage
}

func newFixture(t *testing.T) *fixture {
	leakcheck.Check(t)
	ctx := context.Background()
	w, err := state.Init(filepath.Join(t.TempDir(), "proj"))
	if err != nil {
		t.Fatal(err)
	}
	rw, err := rewrite.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	fake := fakeprovider.New()
	stage, _ := w.Stage("dev")
	st, _ := stage.Load(ctx)
	env := provider.Env{Project: "proj", Stage: "dev", Dir: w.Dir, Secrets: provider.StaticSecrets{"db": "s3cr3t-value"}}
	f := &fixture{t: t, dir: w.Dir, fake: fake, stage: stage,
		runner: &Runner{Engine: &engine.Engine{Rewriter: rw, Env: env, Open: func(string) (provider.Provider, error) { return fake, nil }}, State: st}}
	f.write(program)
	return f
}

func (f *fixture) write(src string) {
	if err := os.WriteFile(filepath.Join(f.dir, "steier.js"), []byte(src), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) project() *engine.Project {
	proj, err := f.runner.Engine.Load(context.Background(), f.dir, "dev")
	if err != nil {
		f.t.Fatal(err)
	}
	f.runner.Providers = proj.Providers
	return proj
}

func (f *fixture) apply(approved *Saved) Result {
	f.t.Helper()
	return f.runner.Apply(context.Background(), f.project(), approved)
}

func (f *fixture) mustConverge() Result {
	f.t.Helper()
	res := f.apply(nil)
	if res.Status != Converged {
		f.t.Fatalf("apply = %+v", res)
	}
	return res
}

func changed(res Result) []string {
	var out []string
	for _, e := range res.Events {
		if e.Kind == EventDone {
			out = append(out, string(e.Action)+" "+e.Key)
		}
	}
	return out
}

func TestApplyConvergesAndIsIdempotent(t *testing.T) {
	f := newFixture(t)
	res := f.mustConverge()
	if res.Rounds != 4 || len(changed(res)) != 3 {
		t.Errorf("first apply: %d rounds, changes %v", res.Rounds, changed(res))
	}
	if string(res.Outputs) != `{"url":"https://api.fn.fake/"}` {
		t.Errorf("outputs = %s", res.Outputs)
	}
	statePath := filepath.Join(f.dir, ".steier", "stages", "dev", "state.json")
	first, _ := os.ReadFile(statePath)
	if got := string(f.runner.State.StackOutputs()); got != `{"url":"https://api.fn.fake/"}` {
		t.Errorf("the state recorded outputs %s", got)
	}
	again := f.mustConverge()
	if again.Rounds != 1 || len(changed(again)) != 0 {
		t.Errorf("a second apply changed %v in %d rounds", changed(again), again.Rounds)
	}
	if second, _ := os.ReadFile(statePath); string(second) != string(first) {
		t.Errorf("a second apply wrote the state:\n%s\nthen\n%s", first, second)
	}

	found := false
	for _, r := range f.fake.Live() {
		if r.Type == "fake.lambda.Function" {
			found = true
			if r.Secret != "s3cr3t-value" {
				t.Errorf("the provider got secret %q", r.Secret)
			}
		}
	}
	if !found {
		t.Error("no function is live")
	}
	b, _ := os.ReadFile(filepath.Join(f.dir, ".steier", "stages", "dev", "state.json"))
	if strings.Contains(string(b), "s3cr3t-value") || !strings.Contains(string(b), `"$secret": "secret:db"`) {
		t.Errorf("state should hold the secret handle and never the value:\n%s", b)
	}
}

func TestRecreatedDependencyReachesDependents(t *testing.T) {
	f := newFixture(t)
	// The record's props are the same whichever bucket it follows, so only
	// the generations can tell it the bucket was recreated.
	f.write(program + `fake.dns.Record("region", { name: "region", value: b.region })` + "\n")
	f.mustConverge()
	bucket := f.runner.State.Get("fake.s3.Bucket:assets")
	f.fake.Tamper(bucket.Physical, "", nil)

	health, err := f.runner.Refresh(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	gone := 0
	for _, h := range health {
		if h.Health == Gone {
			gone++
		}
	}
	if gone != 1 || f.runner.State.Get("fake.s3.Bucket:assets") != nil {
		t.Fatalf("refresh --write = %+v", health)
	}
	res := f.mustConverge()
	want := "create fake.s3.Bucket:assets,update fake.dns.Record:region,update fake.lambda.Function:api"
	got := changed(res)
	sort.Strings(got)
	if strings.Join(got, ",") != want {
		t.Errorf("changes after the bucket vanished = %v, want %s", got, want)
	}
}

func TestRefreshFindsAndRepairsDrift(t *testing.T) {
	f := newFixture(t)
	f.mustConverge()
	rec := f.runner.State.Get("fake.dns.Record:api")
	f.fake.Tamper(rec.Physical, "fqdn", "evil.example.")
	health, _ := f.runner.Refresh(context.Background(), false)
	if health[0].Health != Drifted || f.runner.State.Get("fake.dns.Record:api").Drifted {
		t.Fatalf("refresh without write = %+v", health)
	}
	if _, err := f.runner.Refresh(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	res := f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "update fake.dns.Record:api" {
		t.Errorf("repair changed %s", got)
	}
	health, _ = f.runner.Refresh(context.Background(), false)
	for _, h := range health {
		if h.Health != Clean {
			t.Errorf("after repair %s is %s", h.Key, h.Health)
		}
	}
}

func TestSavedPlanHoldsTheRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	proj := f.project()
	saved := NewSaved(f.runner.Plan(ctx, proj), proj, f.runner.State)
	if !saved.Complete || len(saved.Branches) != 1 {
		t.Errorf("saved = %+v", saved)
	}

	f.write(program + `fake.dns.Record("extra", { name: "extra", value: "x" })` + "\n")
	if res := f.apply(saved); res.Code != "E_PLAN_STALE" {
		t.Errorf("apply of a stale plan = %+v", res)
	}

	f.write(program)
	proj = f.project()
	onlyBucket := &Saved{Stage: "dev", Fingerprint: Fingerprint(proj, f.runner.State, nil),
		Branches: []map[string]engine.Action{{"fake.s3.Bucket:assets": engine.Create}}}
	res := f.runner.Apply(ctx, proj, onlyBucket)
	if res.Status != Incomplete || !strings.Contains(res.Message, "create fake.lambda.Function:api") || res.Next == nil {
		t.Errorf("apply past the approved plan = %+v", res)
	}
	if got := f.runner.State.Keys(); len(got) != 1 {
		t.Errorf("it applied beyond the approval: %v", got)
	}
}

func TestOrphansAndDestroy(t *testing.T) {
	f := newFixture(t)
	f.mustConverge()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" })` + "\n")
	v := f.runner.Plan(context.Background(), f.project())
	var dels []string
	for _, c := range v.Changes {
		dels = append(dels, string(c.Action)+" "+c.Key)
	}
	if got := strings.Join(dels, ","); got != "delete fake.dns.Record:api,delete fake.lambda.Function:api" {
		t.Errorf("plan = %s", got)
	}
	f.mustConverge()
	if f.runner.State.StackOutputs() == nil {
		t.Error("the apply recorded no outputs")
	}
	if res := f.runner.Destroy(context.Background()); res.Status != Converged || f.runner.State.Len() != 0 || len(f.fake.Physicals()) != 0 {
		t.Errorf("destroy = %+v, state %v, live %v", res, f.runner.State.Keys(), f.fake.Physicals())
	}
	if out := f.runner.State.StackOutputs(); out != nil {
		t.Errorf("destroy left the outputs %s", out)
	}
}

func TestAbortStopsDispatching(t *testing.T) {
	f := newFixture(t)
	lock, err := f.stage.Lock(context.Background(), f.runner.State)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	f.runner.Lock = lock
	n := 0
	f.runner.Progress = func(e Event) {
		if e.Kind == EventDone && n == 0 {
			n++
			if ok, err := f.stage.RequestAbort(context.Background()); !ok || err != nil {
				t.Errorf("RequestAbort = %v, %v", ok, err)
			}
		}
	}
	res := f.apply(nil)
	if res.Status != Aborted || f.runner.State.Len() != 1 {
		t.Errorf("apply after abort = %+v, state %v", res, f.runner.State.Keys())
	}
}

const buckets = `const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets", location: "eu" }, { protect: true })
fake.s3.Bucket("logs", { name: "logs" })
`

func (f *fixture) calls(since int) []string { return f.fake.Calls()[since:] }

func TestProtectBlocksDeleteReplaceAndDestroy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(buckets)
	f.mustConverge()
	if !f.runner.State.Get("fake.s3.Bucket:assets").Protect {
		t.Fatal("the row does not record protect")
	}
	n := len(f.fake.Calls())

	// Dropped from the program.
	f.write(`steier.provider("./fake").s3.Bucket("logs", { name: "logs" })` + "\n")
	if v := f.runner.Plan(ctx, f.project()); !v.Failed() || v.Stop.Code != "E_PROTECTED" {
		t.Errorf("plan of an orphan delete = %+v", v.Stop)
	}
	if res := f.apply(nil); res.Code != "E_PROTECTED" {
		t.Errorf("apply of an orphan delete = %+v", res)
	}

	// Replaced, while taking protect off in the same run.
	f.write(strings.Replace(buckets, `location: "eu" }, { protect: true }`, `location: "us" }`, 1))
	if res := f.apply(nil); res.Code != "E_PROTECTED" {
		t.Errorf("apply of a replace = %+v", res)
	}

	if _, err := f.runner.DestroyPlan(); provider.Code(err) != "E_PROTECTED" {
		t.Errorf("DestroyPlan = %v", err)
	}
	if res := f.runner.Destroy(ctx); res.Code != "E_PROTECTED" || f.runner.State.Len() != 2 {
		t.Errorf("destroy = %+v, state %v", res, f.runner.State.Keys())
	}
	if got := f.calls(n); len(got) != 0 {
		t.Errorf("protect let through provider calls %v", got)
	}

	// Taking protect off is a deploy of its own: a mark, with no provider
	// call. Then the delete goes through.
	f.write(strings.Replace(buckets, `, { protect: true }`, "", 1))
	res := f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "mark fake.s3.Bucket:assets" || len(f.calls(n)) != 0 {
		t.Errorf("taking protect off changed %s with calls %v", got, f.calls(n))
	}
	if f.runner.State.Get("fake.s3.Bucket:assets").Protect {
		t.Error("the row still records protect")
	}
	f.write(`steier.provider("./fake").s3.Bucket("logs", { name: "logs" })` + "\n")
	res = f.mustConverge()
	if got := strings.Join(changed(res), ","); got != "delete fake.s3.Bucket:assets" {
		t.Errorf("the delete after protect came off changed %s", got)
	}
}

func TestSavedPlanApprovesAMark(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(strings.Replace(buckets, `, { protect: true }`, "", 1))
	f.mustConverge()
	f.write(buckets)
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	if len(v.Changes) != 1 || v.Changes[0].Action != engine.Mark || !v.Changes[0].Options.Protect {
		t.Fatalf("plan = %+v", v.Changes)
	}
	res := f.runner.Apply(ctx, proj, NewSaved(v, proj, f.runner.State))
	if res.Status != Converged || !f.runner.State.Get("fake.s3.Bucket:assets").Protect {
		t.Errorf("apply of the saved plan = %+v", res)
	}
}

func TestRetainForgetsWithoutDeleting(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets" }, { retain: true })
fake.s3.Bucket("logs", { name: "logs" }, { retain: true })
fake.s3.Bucket("tmp", { name: "tmp" })
`)
	f.mustConverge()
	assets := f.runner.State.Get("fake.s3.Bucket:assets").Physical
	n := len(f.fake.Calls())

	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("logs", { name: "logs" }, { retain: true })
fake.s3.Bucket("tmp", { name: "tmp" })
`)
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	if len(v.Changes) != 1 || v.Changes[0].Action != engine.Forget || v.Changes[0].Physical != assets {
		t.Fatalf("plan = %+v", v.Changes)
	}
	res := f.runner.Apply(ctx, proj, NewSaved(v, proj, f.runner.State))
	if res.Status != Converged || len(res.Events) != 1 || res.Events[0].Action != engine.Forget || res.Events[0].Physical != assets {
		t.Errorf("apply of the saved plan = %+v", res)
	}
	if f.runner.State.Get("fake.s3.Bucket:assets") != nil || len(f.calls(n)) != 0 {
		t.Errorf("the forget left the row, or called the provider: %v", f.calls(n))
	}
	if _, live := f.fake.Live()[assets]; !live {
		t.Error("the forget deleted the bucket")
	}

	res = f.runner.Destroy(ctx)
	if res.Status != Converged || f.runner.State.Len() != 0 || strings.Join(f.calls(n), ",") != "delete fake.s3.Bucket:tmp" {
		t.Errorf("destroy = %+v with calls %v", res, f.calls(n))
	}
	if len(f.fake.Physicals()) != 2 {
		t.Errorf("destroy left %v live, want both retained buckets", f.fake.Physicals())
	}
}

func TestProtectComesBeforeRetain(t *testing.T) {
	f := newFixture(t)
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retain: true, protect: true })` + "\n")
	f.mustConverge()
	f.write(`steier.provider("./fake")` + "\n")
	if res := f.apply(nil); res.Code != "E_PROTECTED" || f.runner.State.Len() != 1 {
		t.Errorf("apply = %+v", res)
	}
	if res := f.runner.Destroy(context.Background()); res.Code != "E_PROTECTED" || f.runner.State.Len() != 1 {
		t.Errorf("destroy = %+v", res)
	}
}

func TestRenamedFromMovesTheRow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
fake.dns.Record("www", { name: "www", value: b.arn })
`)
	f.mustConverge()
	old := *f.runner.State.Get("fake.s3.Bucket:assets")
	n := len(f.fake.Calls())

	f.write(`const fake = steier.provider("./fake")
const b = steier.component("web", () => fake.s3.Bucket("media", { name: "assets" }, { renamedFrom: "fake.s3.Bucket:assets" }))
fake.dns.Record("www", { name: "www", value: b.arn })
`)
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	if len(v.Changes) != 1 || v.Changes[0].Action != engine.Move || v.Changes[0].Key != "fake.s3.Bucket:assets" || v.Changes[0].To != "fake.s3.Bucket:web/media" {
		t.Fatalf("plan = %+v", v.Changes)
	}
	res := f.runner.Apply(ctx, proj, NewSaved(v, proj, f.runner.State))
	if res.Status != Converged || strings.Join(changed(res), ",") != "move fake.s3.Bucket:assets" {
		t.Errorf("apply = %+v", res)
	}
	if got := f.calls(n); len(got) != 0 {
		t.Errorf("the move called the provider: %v", got)
	}
	moved := f.runner.State.Get("fake.s3.Bucket:web/media")
	www := f.runner.State.Get("fake.dns.Record:www")
	if f.runner.State.Get("fake.s3.Bucket:assets") != nil || moved == nil || moved.Gen != old.Gen || moved.Physical != old.Physical {
		t.Errorf("moved row = %+v, was %+v", moved, old)
	}
	if strings.Join(www.Deps, ",") != "fake.s3.Bucket:web/media" || www.DepGens["fake.s3.Bucket:web/media"] != old.Gen {
		t.Errorf("the dependent still names the old key: %+v", www)
	}
	again := f.mustConverge()
	if again.Rounds != 1 || len(changed(again)) != 0 || len(f.calls(n)) != 0 {
		t.Errorf("a second apply changed %v in %d rounds, calls %v", changed(again), again.Rounds, f.calls(n))
	}
}

func TestRenamedFromOnANewStageCreates(t *testing.T) {
	f := newFixture(t)
	f.write(`steier.provider("./fake").s3.Bucket("media", { name: "media" }, { renamedFrom: "fake.s3.Bucket:assets" })` + "\n")
	res := f.mustConverge()
	if strings.Join(changed(res), ",") != "create fake.s3.Bucket:media" || f.runner.State.Get("fake.s3.Bucket:media") == nil {
		t.Fatalf("apply = %+v", res)
	}
	again := f.mustConverge()
	if len(changed(again)) != 0 {
		t.Errorf("a second apply changed %v", changed(again))
	}
}

func TestSavedPlanApprovesAMoveAndAnUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" })` + "\n")
	f.mustConverge()
	n := len(f.fake.Calls())
	f.write(`steier.provider("./fake").s3.Bucket("media", { name: "media" }, { renamedFrom: "fake.s3.Bucket:assets" })` + "\n")
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	var got []string
	for _, c := range v.Changes {
		got = append(got, string(c.Action)+" "+c.Key)
	}
	if strings.Join(got, ",") != "move fake.s3.Bucket:assets,update fake.s3.Bucket:media" {
		t.Fatalf("plan = %v", got)
	}
	res := f.runner.Apply(ctx, proj, NewSaved(v, proj, f.runner.State))
	if res.Status != Converged || strings.Join(f.calls(n), ",") != "update fake.s3.Bucket:media" {
		t.Errorf("apply = %+v, calls %v", res, f.calls(n))
	}

	// A plan approving only the move stops before the update.
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { renamedFrom: "fake.s3.Bucket:media" })` + "\n")
	proj = f.project()
	onlyMove := &Saved{Stage: "dev", Fingerprint: Fingerprint(proj, f.runner.State, nil),
		Branches: []map[string]engine.Action{{"fake.s3.Bucket:media": engine.Move}}}
	res = f.runner.Apply(ctx, proj, onlyMove)
	if res.Status != Incomplete || !strings.Contains(res.Message, "update fake.s3.Bucket:assets") || f.runner.State.Get("fake.s3.Bucket:assets") == nil {
		t.Errorf("apply past the approved move = %+v", res)
	}
}

func TestTimeouts(t *testing.T) {
	f := newFixture(t)
	f.fake.SetTimeouts("fake.s3.Bucket", provider.Timeouts{Create: "200ms", Delete: "200ms"})
	f.fake.Stall("fake.s3.Bucket:slow", true)
	timedOut := func(src, limit string) {
		t.Helper()
		f.write(src)
		start := time.Now()
		res := f.apply(nil)
		if res.Code != "E_TIMEOUT" || !strings.Contains(res.Message, "timeout of "+limit) || time.Since(start) > 3*time.Second {
			t.Errorf("apply of a stalled call = %+v after %v, want E_TIMEOUT at %s", res, time.Since(start), limit)
		}
	}
	// The type's own timeout, then the option over it, shorter and longer.
	timedOut(`steier.provider("./fake").s3.Bucket("slow", { name: "slow" })`+"\n", "200ms")
	timedOut(`steier.provider("./fake").s3.Bucket("slow", { name: "slow" }, { timeouts: { create: "50ms" } })`+"\n", "50ms")
	start := time.Now()
	timedOut(`steier.provider("./fake").s3.Bucket("slow", { name: "slow" }, { timeouts: { create: "400ms" } })`+"\n", "400ms")
	if time.Since(start) < 400*time.Millisecond {
		t.Errorf("the option's longer timeout ended the call after %v", time.Since(start))
	}
	if f.runner.State.Len() != 0 {
		t.Errorf("a timed-out create left a row: %v", f.runner.State.Keys())
	}

	// The row keeps the option, so the delete of a resource the program
	// dropped keeps to it.
	f.fake.Stall("fake.s3.Bucket:slow", false)
	f.write(`steier.provider("./fake").s3.Bucket("slow", { name: "slow" }, { timeouts: { delete: "50ms" } })` + "\n")
	f.mustConverge()
	if got := f.runner.State.Get("fake.s3.Bucket:slow").Timeouts; got.Delete != "50ms" {
		t.Fatalf("the row keeps timeouts %+v", got)
	}
	f.fake.Stall("fake.s3.Bucket:slow", true)
	timedOut(`steier.provider("./fake")`+"\n", "50ms")
	if f.runner.State.Get("fake.s3.Bucket:slow") == nil {
		t.Error("a timed-out delete dropped the row")
	}
	f.fake.Stall("fake.s3.Bucket:slow", false)
	f.mustConverge()
}

// sleeps records the waits between tries, and waits for none of them.
func (f *fixture) sleeps() *[]time.Duration {
	var got []time.Duration
	f.runner.Sleep = func(ctx context.Context, d time.Duration) error {
		got = append(got, d)
		return nil
	}
	return &got
}

func (f *fixture) count(call string) int {
	n := 0
	for _, c := range f.fake.Calls() {
		if c == call {
			n++
		}
	}
	return n
}

func TestRetryTriesATransientErrorAgain(t *testing.T) {
	f := newFixture(t)
	sleeps := f.sleeps()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retry: { attempts: 4 } })` + "\n")
	f.fake.Fail("fake.s3.Bucket:assets", "E_RATE_LIMITED", 3)
	f.mustConverge()
	if n := f.count("create fake.s3.Bucket:assets"); n != 4 {
		t.Errorf("the create was tried %d times, want 4", n)
	}
	if got := fmt.Sprint(*sleeps); got != "[1s 2s 4s]" {
		t.Errorf("the waits between tries were %s", got)
	}
	if f.runner.State.Get("fake.s3.Bucket:assets").Attempts != 4 {
		t.Error("the row does not keep the retry option")
	}

	// More failures than tries: it fails with the provider's code and says
	// how many tries it made.
	f.write(`steier.provider("./fake").s3.Bucket("logs", { name: "logs" }, { retry: 3 })` + "\n")
	f.fake.Fail("fake.s3.Bucket:logs", "E_RATE_LIMITED", 5)
	res := f.apply(nil)
	if res.Code != "E_RATE_LIMITED" || !strings.Contains(res.Message, "after 3 tries") || f.count("create fake.s3.Bucket:logs") != 3 {
		t.Errorf("apply past the last try = %+v, calls %v", res, f.fake.Calls())
	}

	// Without the option, one try.
	f.write(`steier.provider("./fake").s3.Bucket("tmp", { name: "tmp" })` + "\n")
	f.fake.Fail("fake.s3.Bucket:tmp", "E_RATE_LIMITED", 1)
	if res := f.apply(nil); res.Code != "E_RATE_LIMITED" || f.count("create fake.s3.Bucket:tmp") != 1 || strings.Contains(res.Message, "tries") {
		t.Errorf("apply without retry = %+v", res)
	}
}

func TestRetryLeavesOtherErrorsAlone(t *testing.T) {
	f := newFixture(t)
	sleeps := f.sleeps()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retry: 5 })` + "\n")
	f.fake.Fail("fake.s3.Bucket:assets", "E_INVALID", 1)
	if res := f.apply(nil); res.Code != "E_INVALID" || f.count("create fake.s3.Bucket:assets") != 1 || len(*sleeps) != 0 {
		t.Errorf("apply of an error that is not transient = %+v, waits %v", res, *sleeps)
	}
	// A timeout is not tried again either.
	f.fake.SetTimeouts("fake.s3.Bucket", provider.Timeouts{Create: "50ms"})
	f.fake.Stall("fake.s3.Bucket:assets", true)
	if res := f.apply(nil); res.Code != "E_TIMEOUT" || len(*sleeps) != 0 {
		t.Errorf("apply of a call past its timeout = %+v, waits %v", res, *sleeps)
	}
}

func TestRetryDeletesAndStops(t *testing.T) {
	f := newFixture(t)
	sleeps := f.sleeps()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retry: 5 })` + "\n")
	f.mustConverge()

	// The row keeps the option, so the delete of a dropped resource
	// retries as well.
	f.write(`steier.provider("./fake")` + "\n")
	f.fake.Fail("fake.s3.Bucket:assets", "E_RATE_LIMITED", 1)
	f.mustConverge()
	if n := f.count("delete fake.s3.Bucket:assets"); n != 2 || len(*sleeps) != 1 {
		t.Errorf("the delete was tried %d times, with waits %v", n, *sleeps)
	}

	// steier abort during a wait stops the retries.
	lock, err := f.stage.Lock(context.Background(), f.runner.State)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	f.runner.Lock = lock
	f.runner.Sleep = func(ctx context.Context, d time.Duration) error {
		if ok, err := f.stage.RequestAbort(context.Background()); !ok || err != nil {
			t.Errorf("RequestAbort = %v, %v", ok, err)
		}
		return nil
	}
	f.write(`steier.provider("./fake").s3.Bucket("logs", { name: "logs" }, { retry: 5 })` + "\n")
	f.fake.Fail("fake.s3.Bucket:logs", "E_RATE_LIMITED", 5)
	res := f.apply(nil)
	if res.Code != "E_RATE_LIMITED" || !strings.Contains(res.Message, "after 1 of 5 tries: steier abort stopped the retries") || f.count("create fake.s3.Bucket:logs") != 1 {
		t.Errorf("apply aborted in a retry = %+v", res)
	}
	lock.Close()
	f.runner.Lock = nil

	// So does cancelling the run.
	ctx, cancel := context.WithCancel(context.Background())
	f.runner.Sleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return ctx.Err()
	}
	f.fake.Fail("fake.s3.Bucket:logs", "E_RATE_LIMITED", 5)
	res = f.runner.Apply(ctx, f.project(), nil)
	if !strings.Contains(res.Message, "after 1 of 5 tries: the run was cancelled") || f.count("create fake.s3.Bucket:logs") != 2 {
		t.Errorf("apply cancelled in a retry = %+v", res)
	}
}

func planned(v *View) string {
	var out []string
	for _, c := range v.Changes {
		out = append(out, string(c.Action)+" "+c.Key)
	}
	return strings.Join(out, ",")
}

func (f *fixture) appliedSaved() (*View, Result) {
	f.t.Helper()
	ctx := context.Background()
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	return v, f.runner.Apply(ctx, proj, NewSaved(v, proj, f.runner.State))
}

func TestAdoptTakesOverWithNoProviderCall(t *testing.T) {
	f := newFixture(t)
	f.fake.Add("bucket-7", "fake.s3.Bucket", `{"name":"assets"}`)
	f.write(`const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" }, { adopt: "bucket-7" })
fake.dns.Record("www", { name: "www", value: b.arn })
`)
	v, res := f.appliedSaved()
	if got := planned(v); got != "adopt fake.s3.Bucket:assets,create fake.dns.Record:www" || v.Changes[0].Physical != "bucket-7" {
		t.Fatalf("plan = %s", got)
	}
	// The record's value is known from the import, so it is ready in the
	// first round, and waits for the adoption only to record its gen.
	if string(v.Changes[1].Props) != `{"name":"www","value":"arn:fake:bucket-7"}` {
		t.Errorf("the record's props = %s", v.Changes[1].Props)
	}
	if res.Status != Converged || strings.Join(changed(res), ",") != "adopt fake.s3.Bucket:assets,create fake.dns.Record:www" {
		t.Fatalf("apply = %+v", res)
	}
	for _, c := range f.fake.Calls() {
		if strings.HasSuffix(c, "fake.s3.Bucket:assets") && !strings.HasPrefix(c, "import ") {
			t.Errorf("the adoption called the provider: %v", f.fake.Calls())
		}
	}
	row := f.runner.State.Get("fake.s3.Bucket:assets")
	www := f.runner.State.Get("fake.dns.Record:www")
	if row.Physical != "bucket-7" || row.Gen == 0 || string(row.Props) != `{"name":"assets"}` || www.DepGens["fake.s3.Bucket:assets"] != row.Gen {
		t.Errorf("rows = %+v and %+v", row, www)
	}
	// The option can stay: with a row, adopt does nothing.
	n := len(f.fake.Calls())
	if again := f.mustConverge(); len(changed(again)) != 0 || len(f.calls(n)) != 0 {
		t.Errorf("a second apply changed %v, calls %v", changed(again), f.calls(n))
	}
}

func TestAdoptThenUpdateOrReplace(t *testing.T) {
	f := newFixture(t)
	f.fake.Add("bucket-7", "fake.s3.Bucket", `{"name":"assets","location":"eu"}`)
	f.fake.Add("bucket-8", "fake.s3.Bucket", `{"name":"logs","location":"eu"}`)
	f.write(`const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets", location: "eu", versioning: true }, { adopt: "bucket-7" })
fake.s3.Bucket("logs", { name: "logs", location: "us" }, { adopt: "bucket-8" })
`)
	n := len(f.fake.Calls())
	v, res := f.appliedSaved()
	if got := planned(v); got != "adopt fake.s3.Bucket:assets,update fake.s3.Bucket:assets,adopt fake.s3.Bucket:logs,replace fake.s3.Bucket:logs" {
		t.Fatalf("plan = %s", got)
	}
	if res.Status != Converged {
		t.Fatalf("apply = %+v", res)
	}
	var calls []string
	for _, c := range f.calls(n) {
		if !strings.HasPrefix(c, "import ") {
			calls = append(calls, c)
		}
	}
	sort.Strings(calls)
	if got := strings.Join(calls, ","); got != "create fake.s3.Bucket:logs,delete fake.s3.Bucket:logs,update fake.s3.Bucket:assets" {
		t.Errorf("calls = %s", got)
	}
	live := f.fake.Live()
	if string(live["bucket-7"].Props) != `{"name":"assets","location":"eu","versioning":true}` {
		t.Errorf("the update did not reach the adopted bucket: %+v", live["bucket-7"])
	}
	if _, ok := live["bucket-8"]; ok || f.runner.State.Get("fake.s3.Bucket:logs").Physical == "bucket-8" {
		t.Errorf("the replace kept the adopted bucket")
	}
	if again := f.mustConverge(); len(changed(again)) != 0 {
		t.Errorf("a second apply changed %v", changed(again))
	}
}

func TestAdoptTakesWriteOnlyPropsFromTheProgram(t *testing.T) {
	f := newFixture(t)
	f.fake.Add("fn-1", "fake.lambda.Function", `{"code":"v1","dbUrl":{"$secret":"secret:other"}}`)
	f.write(`steier.provider("./fake").lambda.Function("api", { code: "v1", dbUrl: steier.secret("db") }, { adopt: "fn-1" })` + "\n")
	n := len(f.fake.Calls())
	v, res := f.appliedSaved()
	if got := planned(v); got != "adopt fake.lambda.Function:api" || strings.Join(v.Changes[0].Uncompared, ",") != "dbUrl" {
		t.Fatalf("plan = %s, uncompared %v", got, v.Changes[0].Uncompared)
	}
	if res.Status != Converged || strings.Join(f.calls(n), ",") != "import fake.lambda.Function:api,import fake.lambda.Function:api" {
		t.Fatalf("apply = %+v, calls %v", res, f.calls(n))
	}
	if row := f.runner.State.Get("fake.lambda.Function:api"); string(row.Props) != `{"code":"v1","dbUrl":{"$secret":"secret:db"}}` {
		t.Errorf("the row holds %s, want the program's dbUrl", row.Props)
	}
	// From then on the row holds it, so a change of it updates.
	f.write(`steier.provider("./fake").lambda.Function("api", { code: "v1", dbUrl: steier.secret("db2") }, { adopt: "fn-1" })` + "\n")
	if v := f.runner.Plan(context.Background(), f.project()); planned(v) != "update fake.lambda.Function:api" {
		t.Errorf("plan after a change of dbUrl = %s", planned(v))
	}
}

func TestSavedPlanHoldsAnAdoption(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.fake.Add("bucket-7", "fake.s3.Bucket", `{"name":"assets"}`)
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { adopt: "bucket-7" })` + "\n")
	proj := f.project()
	v := f.runner.Plan(ctx, proj)
	saved := NewSaved(v, proj, f.runner.State)
	if len(saved.Branches) != 1 || saved.Branches[0]["fake.s3.Bucket:assets@bucket-7"] != engine.Adopt {
		t.Fatalf("branches = %v", saved.Branches)
	}
	// What is live changed since the plan: the import at apply finds an
	// update the plan did not approve.
	f.fake.Add("bucket-7", "fake.s3.Bucket", `{"name":"renamed"}`)
	res := f.runner.Apply(ctx, proj, saved)
	if res.Status != Incomplete || !strings.Contains(res.Message, "update fake.s3.Bucket:assets") || f.runner.State.Len() != 0 {
		t.Errorf("apply past the approved adoption = %+v", res)
	}
	// A plan that approves only the update, with no adoption, stops before
	// the adoption.
	onlyUpdate := &Saved{Stage: "dev", Fingerprint: Fingerprint(proj, f.runner.State, nil),
		Branches: []map[string]engine.Action{{"fake.s3.Bucket:assets": engine.Update}}}
	if res := f.runner.Apply(ctx, proj, onlyUpdate); res.Status != Incomplete || !strings.Contains(res.Message, "adopt fake.s3.Bucket:assets@bucket-7") {
		t.Errorf("apply of an unapproved adoption = %+v", res)
	}
	if _, res := f.appliedSaved(); res.Status != Converged || strings.Join(changed(res), ",") != "adopt fake.s3.Bucket:assets,update fake.s3.Bucket:assets" {
		t.Errorf("apply of a fresh plan = %+v", res)
	}
}

func TestRetainThenAdopt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retain: true })` + "\n")
	f.mustConverge()
	gen := f.runner.State.Get("fake.s3.Bucket:assets").Gen

	// Leaving the program forgets it, and the plan names what it leaves
	// live.
	f.write(`steier.provider("./fake")` + "\n")
	v, res := f.appliedSaved()
	if len(v.Changes) != 1 || v.Changes[0].Action != engine.Forget || res.Status != Converged {
		t.Fatalf("plan = %+v, apply = %+v", v.Changes, res)
	}
	physical := v.Changes[0].Physical

	// adopt takes it back by that ID, with no provider call but the import.
	n := len(f.fake.Calls())
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets" }, { retain: true, adopt: "` + physical + `" })` + "\n")
	v, res = f.appliedSaved()
	if planned(v) != "adopt fake.s3.Bucket:assets" || res.Status != Converged {
		t.Fatalf("plan = %s, apply = %+v", planned(v), res)
	}
	row := f.runner.State.Get("fake.s3.Bucket:assets")
	if row.Physical != physical || !row.Retain || row.Gen == gen || strings.Join(f.calls(n), ",") != "import fake.s3.Bucket:assets,import fake.s3.Bucket:assets" {
		t.Errorf("row = %+v (gen was %d), calls %v", row, gen, f.calls(n))
	}
	if len(f.fake.Physicals()) != 1 {
		t.Errorf("live = %v, want the one bucket", f.fake.Physicals())
	}
	if again := f.runner.Plan(ctx, f.project()); len(again.Changes) != 0 {
		t.Errorf("plan after the adoption = %s", planned(again))
	}
}

func TestPauseEndsEarly(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := f.runner.pause(ctx, time.Hour); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("a pause past its context = %v after %v", err, time.Since(start))
	}
	lock, err := f.stage.Lock(context.Background(), f.runner.State)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	f.runner.Lock = lock
	if ok, err := f.stage.RequestAbort(context.Background()); !ok || err != nil {
		t.Fatalf("RequestAbort = %v, %v", ok, err)
	}
	start = time.Now()
	if err := f.runner.pause(context.Background(), time.Hour); err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("a pause after steier abort = %v after %v", err, time.Since(start))
	}
}

// TestFingerprintCoversComponents shows that a saved plan goes stale when
// a provider's components.js, or a module it imports, changes.
func TestFingerprintCoversComponents(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	files := map[string]string{
		"fake/schema.json":    `{"name":"fake"}`,
		"fake/components.js":  `import { value } from "./lib/value.js"; export function Site(id, args, self) { self.dns.Record("r", { name: id, value }) }`,
		"fake/lib/value.js":   `export const value = "1"`,
		"fake/lib/unused.txt": "notes",
	}
	write := func(name, body string) {
		p := filepath.Join(f.dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		write(name, body)
	}
	f.write(`steier.provider("./fake").Site("a", {})` + "\n")
	proj := f.project()
	saved := NewSaved(f.runner.Plan(ctx, proj), proj, f.runner.State)
	if !saved.Complete || saved.Branches[0]["fake.dns.Record:a/r"] != engine.Create {
		t.Fatalf("saved = %+v", saved)
	}
	for name, body := range map[string]string{
		"fake/components.js":  files["fake/components.js"] + "\n// edited\n",
		"fake/lib/value.js":   `export const value = "2"`,
		"fake/lib/unused.txt": "more notes",
	} {
		write(name, body)
		if fp := Fingerprint(f.project(), f.runner.State, nil); fp == saved.Fingerprint {
			t.Errorf("an edit of %s left the fingerprint as it was", name)
		}
		if res := f.apply(saved); res.Code != "E_PLAN_STALE" {
			t.Errorf("after an edit of %s, apply of the saved plan = %+v", name, res)
		}
		write(name, files[name])
	}
	if res := f.apply(saved); res.Status != Converged {
		t.Errorf("apply of the saved plan with the files restored = %+v", res)
	}
}

// TestPlanJSONSaysCompleteAndSummary: a plan's JSON says whether its pass
// ran to the end, and counts its changes by action.
func TestPlanJSONSaysCompleteAndSummary(t *testing.T) {
	f := newFixture(t)
	read := func(v *View) map[string]any {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := read(f.runner.Plan(context.Background(), f.project()))
	if s, _ := json.Marshal(got["summary"]); got["complete"] != true || string(s) != `{"create":3}` {
		t.Errorf("a new stage's plan: complete %v, summary %s", got["complete"], s)
	}
	f.mustConverge()
	f.write(`steier.provider("./fake").s3.Bucket("assets", { name: "assets", versioning: true })` + "\n")
	got = read(f.runner.Plan(context.Background(), f.project()))
	if s, _ := json.Marshal(got["summary"]); got["complete"] != true || string(s) != `{"delete":2,"update":1}` {
		t.Errorf("an update and two deletes: complete %v, summary %s", got["complete"], s)
	}
	// A pass that stops at a cut is not complete, and the summary counts
	// the changes before it. So does each preview's.
	f.write(`const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const c = fake.s3.Bucket("cache", { name: "cache" })
fake.s3.Bucket("logs", { name: c.arn.slice(0, 3) })
`)
	got = read(f.runner.Plan(context.Background(), f.project()))
	if s, _ := json.Marshal(got["summary"]); got["complete"] != false || string(s) != `{"create":1}` {
		t.Errorf("a plan cut short: complete %v, summary %s", got["complete"], s)
	}
	f.write(`steier.provider("./fake")
`)
	got = read(f.runner.Plan(context.Background(), f.project()))
	if s, _ := json.Marshal(got["summary"]); got["complete"] != true || string(s) != `{"delete":3}` {
		t.Errorf("a plan with no declarations: complete %v, summary %s", got["complete"], s)
	}
}

// TestFailureNamesWhatItBlocked: a change that fails names the changes
// left undone because they wait on it, directly or through one another.
func TestFailureNamesWhatItBlocked(t *testing.T) {
	f := newFixture(t)
	f.write(program + `fake.s3.Bucket("logs", { name: "logs" })
`)
	f.fake.Fail("fake.s3.Bucket:assets", "E_INVALID", 1)
	res := f.apply(nil)
	if len(res.Diagnostics) != 1 {
		t.Fatalf("apply = %+v", res)
	}
	d := res.Diagnostics[0]
	if d.Key != "fake.s3.Bucket:assets" || strings.Join(d.Blocked, ",") != "fake.dns.Record:api,fake.lambda.Function:api" {
		t.Errorf("the failure = %+v", d)
	}
	// One that holds nothing up says so.
	f.fake.Fail("fake.s3.Bucket:tmp", "E_INVALID", 1)
	f.write(`steier.provider("./fake").s3.Bucket("tmp", { name: "tmp" })` + "\n")
	res = f.apply(nil)
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Key != "fake.s3.Bucket:tmp" || res.Diagnostics[0].Blocked == nil || len(res.Diagnostics[0].Blocked) != 0 {
		t.Errorf("a failure that blocks nothing = %+v", res.Diagnostics)
	}
	b, _ := json.Marshal(res.Diagnostics[0])
	if !strings.Contains(string(b), `"blocked":[]`) {
		t.Errorf("a failure that blocks nothing says so: %s", b)
	}

	// A delete that fails holds up what the row depends on: those go
	// only after it.
	f.write(program)
	f.mustConverge()
	f.fake.Fail("fake.dns.Record:api", "E_INVALID", 1)
	res = f.runner.Destroy(context.Background())
	if res.Status != Failed || len(res.Diagnostics) != 1 {
		t.Fatalf("destroy = %+v", res)
	}
	d = res.Diagnostics[0]
	if d.Key != "fake.dns.Record:api" || strings.Join(d.Blocked, ",") != "fake.lambda.Function:api,fake.s3.Bucket:assets" {
		t.Errorf("the failed delete = %+v", d)
	}
}
