// SPDX-License-Identifier: MIT

// Package fakeprovider is a Go provider that keeps its resources in memory.
// The planner scenarios plan against its schema, and the apply tests drive
// it through the whole loop. It shows that provider.Provider fits a provider
// written directly in Go.
package fakeprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/JayJamieson/steier/internal/provider"
)

var schema = provider.Schema{
	Name:      "fake",
	Transient: []string{"E_RATE_LIMITED"},
	Config: provider.Fields{
		{Name: "region", Type: provider.String},
		{Name: "apiKey", Type: provider.String, Secret: true},
	},
	Types: map[string]provider.Type{
		"s3.Bucket": {
			Stateful: true,
			Props: provider.Fields{
				{Name: "name", Type: provider.String},
				{Name: "versioning", Type: provider.Boolean},
				{Name: "tags", Type: provider.List},
				{Name: "location", Type: provider.String, Replace: true},
			},
			Outputs: provider.Fields{
				{Name: "arn", Type: provider.String},
				{Name: "name", Type: provider.String, Echo: "name"},
				{Name: "region", Type: provider.String},
				{Name: "port", Type: provider.Number},
				{Name: "tags", Type: provider.List, Of: &provider.Field{Type: provider.String}},
				{Name: "endpoint", Type: provider.Object, Fields: provider.Fields{
					{Name: "host", Type: provider.String},
					{Name: "port", Type: provider.Number},
				}},
			},
		},
		"lambda.Function": {
			Props: provider.Fields{
				{Name: "code", Type: provider.String},
				{Name: "env", Type: provider.Map},
				{Name: "bucket", Type: provider.String},
				{Name: "dbUrl", Type: provider.String, Secret: true, WriteOnly: true},
				{Name: "config", Type: provider.String},
				{Name: "size", Type: provider.Number},
				{Name: "policy", Type: provider.Any},
			},
			Outputs: provider.Fields{
				{Name: "arn", Type: provider.String},
				{Name: "url", Type: provider.String},
			},
		},
		"dns.Record": {
			Props: provider.Fields{
				{Name: "name", Type: provider.String, Required: true},
				{Name: "value", Type: provider.String, Required: true},
			},
			Outputs: provider.Fields{
				{Name: "fqdn", Type: provider.String},
			},
		},
	},
	Reads: map[string]provider.Read{
		// s3.findBucket finds a live bucket by its name, and is null when
		// there is none.
		"s3.findBucket": {
			Args: provider.Fields{{Name: "name", Type: provider.String}},
			Result: &provider.Field{Type: provider.Object, Fields: provider.Fields{
				{Name: "arn", Type: provider.String},
				{Name: "region", Type: provider.String},
				{Name: "port", Type: provider.Number},
				{Name: "tags", Type: provider.List, Of: &provider.Field{Type: provider.String}},
			}},
		},
	},
}

// Resource is what the fake holds for one live resource.
type Resource struct {
	Type    string
	Tag     string
	Props   json.RawMessage
	Outputs map[string]any
	// Secret is the resolved dbUrl of a lambda.Function, which a real
	// provider would hand to its cloud. Tests check it arrived here and
	// nowhere else.
	Secret string
}

// Provider is the in-memory fake. The zero value is not ready; use New.
type Provider struct {
	schema  provider.Schema
	mu      sync.Mutex
	live    map[string]*Resource // by physical id
	next    int
	calls   []string
	stalled map[string]bool
	failing map[string]failure
}

type failure struct {
	code  string
	times int
}

// New returns an empty fake.
func New() *Provider {
	return &Provider{schema: schema, live: map[string]*Resource{}, stalled: map[string]bool{}, failing: map[string]failure{}}
}

func (p *Provider) Schema() provider.Schema { return p.schema }

// SetTimeouts gives the type typ, such as "fake.s3.Bucket", timeouts in the
// schema. Call it before steier reads the schema.
func (p *Provider) SetTimeouts(typ string, t provider.Timeouts) {
	types := maps.Clone(p.schema.Types)
	name := strings.TrimPrefix(typ, "fake.")
	ty := types[name]
	ty.Timeouts = t
	types[name] = ty
	p.schema.Types = types
}

// Stall makes each Apply and Delete of key wait until its context ends, as
// a call that runs past its timeout does, or lets them run again when on is
// false.
func (p *Provider) Stall(key string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stalled[key] = on
}

// Fail makes the next times calls of Apply and Delete of key fail with
// code. The fake's schema declares E_RATE_LIMITED transient.
func (p *Provider) Fail(key, code string, times int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failing[key] = failure{code, times}
}

// failed returns the error Fail set up for this call of key, if any. The
// caller holds p.mu.
func (p *Provider) failed(key string) error {
	f := p.failing[key]
	if f.times == 0 {
		return nil
	}
	f.times--
	p.failing[key] = f
	return provider.Errorf(f.code, "fake: %s fails with %s", key, f.code)
}

// stall waits out a stalled call of key, and reports whether it did.
func (p *Provider) stall(ctx context.Context, key string) (bool, error) {
	p.mu.Lock()
	on := p.stalled[key]
	p.mu.Unlock()
	if !on {
		return false, nil
	}
	<-ctx.Done()
	return true, ctx.Err()
}

func (p *Provider) record(call string) { p.calls = append(p.calls, call) }

func (p *Provider) Apply(ctx context.Context, req provider.ApplyRequest) (provider.ApplyResult, error) {
	if ok, err := p.stall(ctx, req.Key); ok {
		return provider.ApplyResult{}, err
	}
	var props struct {
		Name  string         `json:"name"`
		Tags  []string       `json:"tags"`
		DBURL *provider.Text `json:"dbUrl"`
	}
	if err := json.Unmarshal(req.Props, &props); err != nil {
		return provider.ApplyResult{}, err
	}
	var secret string
	if props.DBURL != nil {
		var err error
		if secret, err = props.DBURL.Resolve(req.Env.Secrets); err != nil {
			return provider.ApplyResult{}, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.record(string(req.Op) + " " + req.Key)
	if err := p.failed(req.Key); err != nil {
		return provider.ApplyResult{}, err
	}
	tag := req.Env.Tag(req.Key)
	id := ""
	if req.Prior != nil {
		id = req.Prior.Physical
	}
	// An update finds its thing by the row's physical ID, and one gone
	// since is E_RESOURCE_GONE: the plan showed an update, not a create.
	if id != "" && p.live[id] == nil {
		return provider.ApplyResult{}, provider.Errorf("E_RESOURCE_GONE", "fake: %s %s is gone", req.Type, id)
	}
	for pid, r := range p.live {
		if id == "" && r.Tag == tag {
			id = pid
		}
	}
	// A create finds what an earlier try made by its tag. One of its name
	// that no resource of the stage made is someone else's: E_OWNED.
	if id == "" && props.Name != "" {
		ours := req.Env.Tag("")
		for _, pid := range slices.Sorted(maps.Keys(p.live)) {
			r := p.live[pid]
			var live struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(r.Props, &live)
			if r.Type == req.Type && !strings.HasPrefix(r.Tag, ours) && live.Name == props.Name {
				return provider.ApplyResult{}, provider.WithFix(
					provider.Errorf("E_OWNED", "fake: a %s named %s exists as %s, and this stack did not make it", req.Type, props.Name, pid),
					fmt.Sprintf("adopt it with { adopt: %q }, or give this one another name", pid))
			}
		}
	}
	if p.live[id] == nil {
		p.next++
		id = fmt.Sprintf("fake-%d", p.next)
	}
	name := req.Key[strings.LastIndexByte(req.Key, ':')+1:]
	out, err := outputsOf(req.Type, id, name, props.Name, props.Tags)
	if err != nil {
		return provider.ApplyResult{}, err
	}
	p.live[id] = &Resource{Type: req.Type, Tag: tag, Props: req.Props, Outputs: out, Secret: secret}
	b, _ := json.Marshal(out)
	return provider.ApplyResult{Physical: id, Outputs: b}, nil
}

func outputsOf(typ, id, name, propName string, tags []string) (map[string]any, error) {
	out := map[string]any{"arn": "arn:fake:" + id}
	switch typ {
	case "fake.s3.Bucket":
		if tags == nil {
			tags = []string{}
		}
		out["name"], out["region"], out["port"], out["tags"] = propName, "us-east-1", 443, tags
		out["endpoint"] = map[string]any{"host": name + ".s3.fake", "port": 443}
	case "fake.lambda.Function":
		out["url"] = "https://" + name + ".fn.fake/"
	case "fake.dns.Record":
		out = map[string]any{"fqdn": propName + ".fake."}
	default:
		return nil, fmt.Errorf("fake: no type %s", typ)
	}
	return out, nil
}

// Add makes a resource of the type typ, such as "fake.s3.Bucket", with
// props under the physical ID id, as something steier did not make.
func (p *Provider) Add(id, typ, props string) {
	var in struct {
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(props), &in); err != nil {
		panic(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out, err := outputsOf(typ, id, id, in.Name, in.Tags)
	if err != nil {
		panic(err)
	}
	p.live[id] = &Resource{Type: typ, Props: json.RawMessage(props), Outputs: out}
}

// Import reports what is live under req.Physical, with its props but those
// the schema marks writeOnly, as a platform that never gives them back
// would.
func (p *Provider) Import(ctx context.Context, req provider.ImportRequest) (provider.ImportResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.record("import " + req.Key)
	r := p.live[req.Physical]
	if r == nil || r.Type != req.Type {
		return provider.ImportResult{}, provider.Errorf("E_NOT_FOUND", "fake: no %s %s", req.Type, req.Physical)
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(r.Props, &props); err != nil {
		return provider.ImportResult{}, err
	}
	t, _ := p.schema.TypeOf(req.Type)
	for _, f := range t.Props {
		if f.WriteOnly {
			delete(props, f.Name)
		}
	}
	pb, _ := json.Marshal(props)
	ob, _ := json.Marshal(r.Outputs)
	return provider.ImportResult{Physical: req.Physical, Props: pb, Outputs: ob}, nil
}

func (p *Provider) Refresh(ctx context.Context, req provider.RefreshRequest) (provider.RefreshResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.live[req.Prior.Physical]
	if r == nil {
		return provider.RefreshResult{}, nil
	}
	live, _ := json.Marshal(r.Outputs)
	var recorded map[string]any
	_ = json.Unmarshal(req.Prior.Outputs, &recorded)
	rec, _ := json.Marshal(recorded)
	var drift []string
	if string(live) != string(rec) {
		drift = append(drift, fmt.Sprintf("outputs are %s, state has %s", live, rec))
	}
	return provider.RefreshResult{Exists: true, Drift: drift, Outputs: live}, nil
}

func (p *Provider) Delete(ctx context.Context, req provider.DeleteRequest) error {
	if ok, err := p.stall(ctx, req.Key); ok {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.record("delete " + req.Key)
	if err := p.failed(req.Key); err != nil {
		return err
	}
	delete(p.live, req.Prior.Physical)
	return nil
}

func (p *Provider) Read(ctx context.Context, req provider.ReadRequest) (json.RawMessage, error) {
	if req.Type != "fake.s3.findBucket" {
		return nil, fmt.Errorf("fake: no read %s", req.Type)
	}
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(req.Args, &args); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(p.live)) {
		r := p.live[id]
		if r.Type == "fake.s3.Bucket" && r.Outputs["name"] == args.Name {
			return json.Marshal(map[string]any{"arn": r.Outputs["arn"], "region": r.Outputs["region"], "port": r.Outputs["port"], "tags": r.Outputs["tags"]})
		}
	}
	return json.RawMessage("null"), nil
}

// Live returns a copy of what is live, by physical id.
func (p *Provider) Live() map[string]Resource {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]Resource{}
	for id, r := range p.live {
		out[id] = *r
	}
	return out
}

// Tamper changes a live resource's output behind steier's back, or removes
// the resource when value is nil.
func (p *Provider) Tamper(physical, output string, value any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if value == nil {
		delete(p.live, physical)
		return
	}
	p.live[physical].Outputs[output] = value
}

// Calls returns the Apply, Delete and Import calls made so far, as "op
// key", in the order they ran, failed ones included.
func (p *Provider) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// Physicals returns the live ids, sorted.
func (p *Provider) Physicals() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.live))
	for id := range p.live {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
