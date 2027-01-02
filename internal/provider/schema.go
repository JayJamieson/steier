// SPDX-License-Identifier: MIT

package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Schema is what a provider offers a program. Type and read names are
// relative to the provider, such as "vm.VM", and a program reaches them as
// steier.provider("./providers/slicer").vm.VM(...), whose full name is
// "slicer.vm.VM" when the schema's name is "slicer".
//
// It encodes as a provider folder's schema.json:
//
//	{
//	  "name": "slicer",
//	  "config": { "group": { "type": "string" } },
//	  "types": { "vm.VM": { "props": {...}, "outputs": {...} } },
//	  "reads": { "groups.getGroup": { "args": {...} } }
//	}
type Schema struct {
	// Name is the provider's name, the first part of every type and read
	// name and of every resource key.
	Name   string          `json:"name"`
	Config Fields          `json:"config,omitempty"`
	Types  map[string]Type `json:"types"`
	Reads  map[string]Read `json:"reads,omitempty"`
	// Transient are the error codes, such as "E_RATE_LIMITED", that may
	// pass if the call is tried again. A resource's retry option tries
	// again only these, and its type's own.
	Transient []string `json:"transient,omitempty"`
}

// ComponentsOnly reports whether the provider offers no types and no
// reads, so a program loads it only for its components, without config.
func (s Schema) ComponentsOnly() bool { return len(s.Types) == 0 && len(s.Reads) == 0 }

// IsTransient reports whether code is transient for the type with the full
// name typ: the provider's or the type's Transient lists it.
func (s Schema) IsTransient(typ, code string) bool {
	if code == "" {
		return false
	}
	t, _ := s.TypeOf(typ)
	return slices.Contains(s.Transient, code) || slices.Contains(t.Transient, code)
}

// Type is one resource type.
type Type struct {
	Props   Fields `json:"props"`
	Outputs Fields `json:"outputs"`
	// Timeouts are how long each operation on the type may take, unless a
	// resource's timeouts option says otherwise.
	Timeouts Timeouts `json:"timeouts,omitzero"`
	// Transient adds error codes the type's calls may pass on a retry to
	// the provider's.
	Transient []string `json:"transient,omitempty"`
	// Stateful marks a type whose thing holds data a delete loses, such as
	// a database or a VM's disk. A plan that deletes one and creates an
	// identical one under another key is E_RECREATE_AMBIGUOUS.
	Stateful bool `json:"stateful,omitempty"`
}

// DefaultTimeout bounds one provider call that no timeout names.
const DefaultTimeout = 20 * time.Minute

// Timeouts are how long a create, an update and a delete may take, each a
// duration such as "30m" or "1h30m". An empty one is not set.
type Timeouts struct {
	Create string `json:"create,omitempty"`
	Update string `json:"update,omitempty"`
	Delete string `json:"delete,omitempty"`
}

// For returns the timeout of op, "create", "update" or "delete", or the
// empty string.
func (t Timeouts) For(op string) string {
	switch op {
	case "create":
		return t.Create
	case "update":
		return t.Update
	case "delete":
		return t.Delete
	}
	return ""
}

// UnmarshalJSON refuses an operation other than create, update and delete.
func (t *Timeouts) UnmarshalJSON(data []byte) error {
	type plain Timeouts
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p plain
	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("timeouts take create, update and delete: %w", err)
	}
	*t = Timeouts(p)
	return nil
}

// Check reports the first timeout that is not a duration.
func (t Timeouts) Check() error {
	for _, op := range []string{"create", "update", "delete"} {
		if s := t.For(op); s != "" {
			if _, err := ParseDuration(s); err != nil {
				return fmt.Errorf("%s: %w", op, err)
			}
		}
	}
	return nil
}

var durationForm = regexp.MustCompile(`^([0-9]+(h|ms|m|s))+$`)

// ParseDuration reads a timeout: whole numbers with units h, m, s or ms,
// such as "30m" or "1h30m", adding up to more than zero.
func ParseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || !durationForm.MatchString(s) || d <= 0 {
		return 0, fmt.Errorf("%q is not a duration: write whole numbers with units h, m, s or ms, such as \"30m\" or \"1h30m\"", s)
	}
	return d, nil
}

// TypeOf returns the type with the full name full, such as "slicer.vm.VM".
func (s Schema) TypeOf(full string) (Type, bool) {
	rest, ok := strings.CutPrefix(full, s.Name+".")
	if !ok {
		return Type{}, false
	}
	t, ok := s.Types[rest]
	return t, ok
}

// ReadOf returns the read with the full name full, such as
// "slicer.groups.getGroup".
func (s Schema) ReadOf(full string) (Read, bool) {
	rest, ok := strings.CutPrefix(full, s.Name+".")
	if !ok {
		return Read{}, false
	}
	r, ok := s.Reads[rest]
	return r, ok
}

// Read is one read. Its result is the JSON Provider.Read returns.
type Read struct {
	Args Fields `json:"args,omitempty"`
	// Result, when set, is the type of what the read returns, as an
	// output's: a type, with of and fields. The planner then knows the
	// type of a result that is pending, and of each of its fields, and a
	// field the result does not declare is E_NO_SUCH_ATTR. Any part of it
	// may be any, which the planner does not check. Without it, a result
	// may be anything.
	Result *Field `json:"result,omitempty"`
}

// checkResult reports a read's result type, or an element or member of
// it, with no type, a type of no kind or a flag, which a result does not
// take.
func checkResult(where string, f Field) error {
	if !slices.Contains(kinds, f.Type) {
		return fmt.Errorf("schema: %s has type %q, which is none of string, number, boolean, list, map, object and any", where, f.Type)
	}
	if f.Replace || f.Secret || f.SecretOK || f.Required || f.WriteOnly || f.Echo != "" || f.Stable {
		return fmt.Errorf("schema: %s has a flag, and a read's result takes only type, of and fields", where)
	}
	if f.Of != nil {
		if err := checkResult(where+"[]", *f.Of); err != nil {
			return err
		}
	}
	for _, m := range f.Fields {
		if err := checkResult(where+"."+m.Name, m); err != nil {
			return err
		}
	}
	return nil
}

// CheckResult reports where the JSON value v, a read's result, does not
// fit the result type f. null fits any type, since a read may find
// nothing, and so does a member left out. A member f does not declare, or
// a part typed any, is not checked.
func (f Field) CheckResult(v json.RawMessage) error {
	var x any
	if err := json.Unmarshal(v, &x); err != nil {
		return err
	}
	return fitsResult("result", f, x)
}

func fitsResult(where string, f Field, v any) error {
	if v == nil || f.Type == Any {
		return nil
	}
	ok := false
	switch f.Type {
	case String:
		_, ok = v.(string)
	case Number:
		_, ok = v.(float64)
	case Boolean:
		_, ok = v.(bool)
	case List:
		var l []any
		if l, ok = v.([]any); ok && f.Of != nil {
			for i, e := range l {
				if err := fitsResult(fmt.Sprintf("%s[%d]", where, i), *f.Of, e); err != nil {
					return err
				}
			}
		}
	case Map, Object:
		var m map[string]any
		if m, ok = v.(map[string]any); ok {
			for _, mf := range f.Fields {
				if err := fitsResult(where+"."+mf.Name, mf, m[mf.Name]); err != nil {
					return err
				}
			}
		}
	}
	if !ok {
		return fmt.Errorf("%s is %s, and the schema says %s", where, jsonKind(v), f.Type)
	}
	return nil
}

// jsonKind names the kind of a decoded JSON value.
func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return "a string"
	case float64:
		return "a number"
	case bool:
		return "a boolean"
	case []any:
		return "a list"
	}
	return "an object"
}

// Kind is a field's value type.
type Kind string

const (
	String  Kind = "string"
	Number  Kind = "number"
	Boolean Kind = "boolean"
	List    Kind = "list"
	Map     Kind = "map"
	Object  Kind = "object"
	// Any (props, config, read arguments) takes any JSON value. An output
	// has a kind the planner can reason on, so it is never Any.
	Any Kind = "any"
)

// kinds are the types a field may have.
var kinds = []Kind{String, Number, Boolean, List, Map, Object, Any}

// Field describes one prop, output, config key or read argument. The flags
// other than Type apply only where their comment says.
type Field struct {
	Name string `json:"-"`
	Type Kind   `json:"type"`
	// Replace (props): a change to this prop recreates the resource.
	Replace bool `json:"replace,omitempty"`
	// Secret (props): the prop takes a secret handle and refuses a literal.
	Secret bool `json:"secret,omitempty"`
	// SecretOK (props): the prop may hold a secret handle, alone or joined
	// with text. Decode it into Text. Any other prop refuses one.
	SecretOK bool `json:"secretOk,omitempty"`
	// Required (config, props): a type or read of an instance whose config
	// lacks the field is E_PROVIDER_NEEDS_CONFIG, and the instance's
	// components still work without it. A declaration without the prop is
	// E_MISSING_PROP.
	Required bool `json:"required,omitempty"`
	// WriteOnly (props): the platform takes the prop and never gives it
	// back, so an import cannot report it. An adoption takes the
	// program's value for it.
	WriteOnly bool `json:"writeOnly,omitempty"`
	// Echo (outputs): the output equals the named prop, of the output's
	// type, so it is known at plan time when the prop's value is.
	Echo string `json:"echo,omitempty"`
	// Stable (outputs): an update leaves the output unchanged, so it stays
	// known while its resource is updated.
	Stable bool `json:"stable,omitempty"`
	// Of (list outputs): the type of each element, so a program can index
	// into a list that is not known yet.
	Of *Field `json:"of,omitempty"`
	// Fields (object outputs): the object's members, so a program can read
	// a member of an object that is not known yet.
	Fields Fields `json:"fields,omitempty"`
}

// Fields is an ordered set of named fields. It encodes as a JSON object in
// order, because the planner lists names in the order the schema gives them.
type Fields []Field

// Get returns the field named name.
func (fs Fields) Get(name string) (Field, bool) {
	for _, f := range fs {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

func (fs Fields) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fs {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(f.Name)
		v, err := json.Marshal(f)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (fs *Fields) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("schema: fields must be a JSON object")
	}
	out := Fields{}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		name := t.(string)
		if seen[name] {
			return fmt.Errorf("schema: field %s is listed twice", name)
		}
		seen[name] = true
		var f Field
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("schema: field %s: %w", name, err)
		}
		f.Name = name
		out = append(out, f)
	}
	*fs = out
	return nil
}

// ParseSchema decodes a schema.json and checks that it is well formed.
func ParseSchema(data []byte) (Schema, error) {
	var s Schema
	if err := json.Unmarshal(data, &s); err != nil {
		return Schema{}, err
	}
	return s, s.Check()
}

var (
	validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	codeName  = regexp.MustCompile(`^E_[A-Z0-9_]+$`)
)

// checkKind reports a field, or an element or member it describes, whose
// type is not one of the kinds. An element or a member, which only an
// output describes, is not any either.
func checkKind(where string, f Field) error {
	if !slices.Contains(kinds, f.Type) {
		return fmt.Errorf("schema: %s has type %q, which is none of string, number, boolean, list, map, object and any", where, f.Type)
	}
	if f.Of != nil && f.Of.Type == Any {
		return fmt.Errorf("schema: %s[] is any, which an output cannot be: the planner reasons on an output's type", where)
	}
	for _, m := range f.Fields {
		if m.Type == Any {
			return fmt.Errorf("schema: %s.%s is any, which an output cannot be: the planner reasons on an output's type", where, m.Name)
		}
	}
	if f.Of != nil && f.Of.Type != "" {
		if err := checkKind(where+"[]", *f.Of); err != nil {
			return err
		}
	}
	for _, m := range f.Fields {
		if m.Type == "" {
			continue
		}
		if err := checkKind(where+"."+m.Name, m); err != nil {
			return err
		}
	}
	return nil
}

// checkEcho reports an output o of the type name that echoes what it
// cannot: no prop, a prop of another type, or a secret prop, whose handle
// an output cannot hold. A map and an object are one JSON type.
func checkEcho(name string, props Fields, o Field) error {
	if o.Echo == "" {
		return nil
	}
	p, ok := props.Get(o.Echo)
	switch {
	case !ok:
		return fmt.Errorf("schema: %s output %s echoes %s, which is not a prop", name, o.Name, o.Echo)
	case p.Secret:
		return fmt.Errorf("schema: %s output %s echoes %s, a secret prop: an output cannot hold a secret handle", name, o.Name, o.Echo)
	case p.Type != o.Type && !(slices.Contains([]Kind{Map, Object}, p.Type) && slices.Contains([]Kind{Map, Object}, o.Type)):
		return fmt.Errorf("schema: %s output %s, of type %s, echoes %s, a prop of type %s", name, o.Name, o.Type, o.Echo, p.Type)
	}
	return nil
}

// Check reports the first problem with the schema: a name that is not a
// lowercase identifier, a field with no type or one of no kind, an echo of
// no prop, of a secret prop or of a prop of another type, a timeout that is not a duration, a transient code that is not an
// E_ code, writeOnly on a field that is not a prop, required on a field
// that is neither config nor a prop, or config on a provider with no types
// and no reads.
func (s Schema) Check() error {
	if !validName.MatchString(s.Name) {
		return fmt.Errorf("schema: name %q must be a lowercase identifier, such as \"slicer\"", s.Name)
	}
	if s.ComponentsOnly() && len(s.Config) > 0 {
		return fmt.Errorf("schema: %s has config but no types or reads to use it", s.Name)
	}
	check := func(where string, fs Fields) error {
		for _, f := range fs {
			if f.Type == "" {
				return fmt.Errorf("schema: %s.%s has no type", where, f.Name)
			}
			if err := checkKind(where+"."+f.Name, f); err != nil {
				return err
			}
			if f.Type == Any && strings.HasSuffix(where, ".outputs") {
				return fmt.Errorf("schema: %s.%s is any, which an output cannot be: the planner reasons on an output's type", where, f.Name)
			}
			if f.WriteOnly && !strings.HasSuffix(where, ".props") {
				return fmt.Errorf("schema: %s.%s is writeOnly, which only a prop can be", where, f.Name)
			}
			if f.Required && where != "config" && !strings.HasSuffix(where, ".props") {
				return fmt.Errorf("schema: %s.%s is required, which only a config field or a prop can be", where, f.Name)
			}
		}
		return nil
	}
	if err := check("config", s.Config); err != nil {
		return err
	}
	codes := func(where string, list []string) error {
		for _, c := range list {
			if !codeName.MatchString(c) {
				return fmt.Errorf("schema: %stransient code %q is not an error code: E_ and then capital letters, digits and underscores", where, c)
			}
		}
		return nil
	}
	if err := codes("", s.Transient); err != nil {
		return err
	}
	for name, t := range s.Types {
		if err := check(name+".props", t.Props); err != nil {
			return err
		}
		if err := check(name+".outputs", t.Outputs); err != nil {
			return err
		}
		if err := codes(name+" ", t.Transient); err != nil {
			return err
		}
		if err := t.Timeouts.Check(); err != nil {
			return fmt.Errorf("schema: %s timeouts %w", name, err)
		}
		for _, o := range t.Outputs {
			if err := checkEcho(name, t.Props, o); err != nil {
				return err
			}
		}
	}
	for name, r := range s.Reads {
		if err := check(name+".args", r.Args); err != nil {
			return err
		}
		if r.Result != nil {
			if err := checkResult(name+".result", *r.Result); err != nil {
				return err
			}
		}
	}
	return nil
}
