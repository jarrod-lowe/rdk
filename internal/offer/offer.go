// Package offer holds the types a target kind uses to describe what it offers
// to consumers, and what a connection does as a result. It is a leaf package
// (it imports only schema) because kind names these types in its interfaces
// and connect, which imports kind, builds on them; defining them in either
// would be an import cycle.
package offer

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Offer is a target kind's public face for connections: the settings a
// consumer may give, documented so authoring aids can project them (DD-13).
// What those settings do is the kind's Effects function, not this type, so
// that the schema can be read without computing anything.
type Offer struct {
	Description string
	// Requires lists the capabilities a consumer must have for this offer to
	// mean anything. Capabilities not listed are optional: an offer that
	// supports key-value data but does not require it simply emits none for a
	// consumer that cannot receive it.
	Requires []Capability
	Settings []schema.Field
}

// Validate reports the first way the offer is unfinished: a missing
// description or example (DD-13), or two settings with one name.
func (o Offer) Validate() error {
	if o.Description == "" {
		return errors.New("offer has no description")
	}
	var reqs []Capability
	for _, c := range o.Requires {
		if err := c.Valid(); err != nil {
			return fmt.Errorf("requires: %w", err)
		}
		if Has(reqs, c) {
			return fmt.Errorf("requires: duplicate capability %q", string(c))
		}
		reqs = append(reqs, c)
	}
	seen := map[string]bool{}
	for _, f := range o.Settings {
		switch {
		case f.Name == "":
			return errors.New("setting with no name")
		case seen[f.Name]:
			return fmt.Errorf("duplicate setting %q", f.Name)
		case f.Description == "":
			return fmt.Errorf("setting %q has no description", f.Name)
		case f.Example == "":
			return fmt.Errorf("setting %q has no example", f.Name)
		case f.Required && f.Default != nil:
			return fmt.Errorf("setting %q is required and has a default, which can never apply", f.Name)
		}
		seen[f.Name] = true
	}
	return nil
}

// Has reports whether caps includes c.
func Has(caps []Capability, c Capability) bool {
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}

// Capability is something a consumer kind can receive. It is a closed set
// because every capability needs code on the consumer side; an unknown one is
// a programming error, caught by Valid.
type Capability string

const (
	// Principal: the consumer has an IAM principal that policies can attach to.
	Principal Capability = "principal"
	// KeyValue: the consumer accepts short key-value data. How it delivers
	// them (a Lambda uses environment variables) is the consumer's business.
	KeyValue Capability = "key-value"
)

// Valid reports an error unless c is one of the defined capabilities.
func (c Capability) Valid() error {
	switch c {
	case Principal, KeyValue:
		return nil
	}
	return fmt.Errorf("unknown capability %q", string(c))
}

type valueForm int

const (
	formNone valueForm = iota // the zero Value, deliberately invalid
	formLiteral
	formRef
)

// Value is either a literal string or a reference to an output a target
// declares (DD-12). It has unexported fields so that "both" and "neither"
// cannot be built from outside; use Literal or RefTo.
type Value struct {
	form    valueForm
	literal string
	output  string
	suffix  string
}

// Literal is a fixed string.
func Literal(s string) Value { return Value{form: formLiteral, literal: s} }

// RefTo refers to the target's declared output, with a suffix appended after
// it (for example RefTo("arn", "/*") for every object in a bucket). The
// resolver turns it into a Terraform reference once the target's module name
// is known.
func RefTo(output, suffix string) Value {
	return Value{form: formRef, output: output, suffix: suffix}
}

// IsRef reports whether v refers to a target output rather than being literal.
func (v Value) IsRef() bool { return v.form == formRef }

// Literal returns the literal string, if v is one.
func (v Value) Literal() (string, bool) { return v.literal, v.form == formLiteral }

// Ref returns the output name and suffix, if v is a reference.
func (v Value) Ref() (output, suffix string, ok bool) { return v.output, v.suffix, v.form == formRef }

// Phase is when a value becomes known to rdk.
type Phase int

const (
	// PhaseUnknown is the zero Phase: what KnownAt reports for the zero Value,
	// which is neither a literal nor a reference.
	PhaseUnknown Phase = iota
	// GenerateTime: known when rdk generates files (literals, and every key).
	// Such a value can go anywhere, including generated code and the README.
	GenerateTime
	// DeployTime: known only once Terraform has applied (a reference to a
	// target's output). Fit for module inputs, environment variables and
	// policies, never for generated code or the README.
	DeployTime
	// RunTime: known only to the running function (a secret it fetches; rdk
	// would deliver a pointer). Reserved for the future: no Value can be built
	// with it yet.
	RunTime
)

// KnownAt reports when v becomes known: GenerateTime for a literal, DeployTime
// for a reference. The zero Value returns PhaseUnknown.
func (v Value) KnownAt() Phase {
	switch v.form {
	case formLiteral:
		return GenerateTime
	case formRef:
		return DeployTime
	}
	return PhaseUnknown
}

// Valid reports an error for the zero Value or a reference with no output.
func (v Value) Valid() error {
	switch v.form {
	case formLiteral:
		return nil
	case formRef:
		if v.output == "" {
			return errors.New("reference names no output")
		}
		return nil
	}
	return errors.New("value is neither a literal nor a reference")
}

// Render turns v into a plain string; refFn renders a reference.
func (v Value) Render(refFn func(output, suffix string) string) string {
	if v.form == formRef {
		return refFn(v.output, v.suffix)
	}
	return v.literal
}

// IdentityPolicy is a statement for the consumer's IAM role.
type IdentityPolicy struct {
	Effect    string // "Allow" or "Deny"
	Actions   []string
	Resources []Value
}

// Length bounds how long a delivered value is, in bytes (the unit a
// consumer's quota is in). Each bound is a number or explicitly unknown: a
// reference's text is unknown until Terraform runs, and a target that cannot
// say how long it will be says so rather than guessing. The zero Length knows
// neither bound.
type Length struct {
	min, max           int
	minKnown, maxKnown bool
}

// Exactly is a value of exactly n bytes.
func Exactly(n int) Length { return Length{n, n, true, true} }

// Between is a value of at least min and at most max bytes.
func Between(min, max int) Length { return Length{min, max, true, true} }

// AtMost is a value of at most max bytes, with no known minimum.
func AtMost(max int) Length { return Length{max: max, maxKnown: true} }

// AtLeast is a value of at least min bytes, with no known maximum.
func AtLeast(min int) Length { return Length{min: min, minKnown: true} }

// UnknownLength is a value whose length is not known at all.
func UnknownLength() Length { return Length{} }

// Min returns the shortest the value can be, if known.
func (l Length) Min() (int, bool) { return l.min, l.minKnown }

// Max returns the longest the value can be, if known.
func (l Length) Max() (int, bool) { return l.max, l.maxKnown }

// Valid reports an error for a negative bound or a known min above a known max.
func (l Length) Valid() error {
	if l.minKnown && l.min < 0 {
		return fmt.Errorf("minimum length %d is negative", l.min)
	}
	if l.maxKnown && l.max < 0 {
		return fmt.Errorf("maximum length %d is negative", l.max)
	}
	if l.minKnown && l.maxKnown && l.min > l.max {
		return fmt.Errorf("minimum length %d is above maximum %d", l.min, l.max)
	}
	return nil
}

// KeyValuePair is a short string the consumer receives. ValueLength bounds the
// value in bytes so a consumer can check its quota before anything is
// generated. A literal Value is always exactly its own length: whatever length
// was declared for it is replaced, since rdk can count it.
type KeyValuePair struct {
	Key         string
	Value       Value
	ValueLength Length
}

// Effect is one thing a connection does. Exactly one member is set; build
// with Policy or Pair, and call Valid on anything that crosses a boundary.
type Effect struct {
	policy *IdentityPolicy
	pair   *KeyValuePair
}

// Policy is an identity policy statement effect.
func Policy(effect string, actions []string, resources []Value) Effect {
	return Effect{policy: &IdentityPolicy{Effect: effect, Actions: slices.Clone(actions), Resources: slices.Clone(resources)}}
}

// Pair is a key-value effect.
func Pair(key string, value Value, length Length) Effect {
	return Effect{pair: &KeyValuePair{Key: key, Value: value, ValueLength: length}}
}

// Policy returns the identity policy, if that is the member set.
func (e Effect) Policy() (IdentityPolicy, bool) {
	if e.policy == nil {
		return IdentityPolicy{}, false
	}
	p := *e.policy
	p.Actions, p.Resources = slices.Clone(p.Actions), slices.Clone(p.Resources)
	return p, true
}

// Pair returns the key-value pair, if that is the member set.
func (e Effect) Pair() (KeyValuePair, bool) {
	if e.pair == nil {
		return KeyValuePair{}, false
	}
	return *e.pair, true
}

// Needs is the capability the consumer must have for this effect to apply.
// An invalid Effect needs nothing (the empty Capability).
func (e Effect) Needs() Capability {
	switch {
	case e.policy != nil && e.pair == nil:
		return Principal
	case e.pair != nil && e.policy == nil:
		return KeyValue
	}
	return ""
}

// Valid reports an error unless exactly one member is set and well formed.
func (e Effect) Valid() error {
	switch {
	case e.policy == nil && e.pair == nil:
		return errors.New("effect has no member set")
	case e.policy != nil && e.pair != nil:
		return errors.New("effect has more than one member set")
	case e.policy != nil:
		p := e.policy
		if p.Effect != "Allow" && p.Effect != "Deny" {
			return fmt.Errorf("policy effect %q is not Allow or Deny", p.Effect)
		}
		if len(p.Actions) == 0 {
			return errors.New("policy has no actions")
		}
		if len(p.Resources) == 0 {
			return errors.New("policy has no resources")
		}
		for _, r := range p.Resources {
			if err := r.Valid(); err != nil {
				return fmt.Errorf("policy resource: %w", err)
			}
		}
		return nil
	}
	kv := e.pair
	if kv.Key == "" {
		return errors.New("key-value pair has no key")
	}
	if err := kv.Value.Valid(); err != nil {
		return fmt.Errorf("key-value %q: %w", kv.Key, err)
	}
	if err := kv.ValueLength.Valid(); err != nil {
		return fmt.Errorf("key-value %q: %w", kv.Key, err)
	}
	return nil
}

// Render resolves every Value with refFn, so a consumer sees plain strings
// and never needs to know about references.
func (e Effect) Render(refFn func(output, suffix string) string) (Rendered, error) {
	if err := e.Valid(); err != nil {
		return Rendered{}, err
	}
	if e.policy != nil {
		rp := &RenderedPolicy{Effect: e.policy.Effect, Actions: append([]string(nil), e.policy.Actions...)}
		for _, r := range e.policy.Resources {
			rp.Resources = append(rp.Resources, r.Render(refFn))
		}
		return Rendered{policy: rp}, nil
	}
	length := e.pair.ValueLength
	if lit, ok := e.pair.Value.Literal(); ok {
		length = Exactly(len(lit)) // rdk can count a literal
	}
	return Rendered{pair: &RenderedPair{Key: e.pair.Key, Value: e.pair.Value.Render(refFn), ValueLength: length}}, nil
}

// RenderedPolicy is IdentityPolicy with every resource a plain string
// (a Terraform expression or a literal).
type RenderedPolicy struct {
	Effect    string
	Actions   []string
	Resources []string
}

// RenderedPair is KeyValuePair with a plain string value. ValueLength is kept:
// the size check runs on the unrendered text's declared bounds, since a
// reference's real text exists only once Terraform has run.
type RenderedPair struct {
	Key         string
	Value       string
	ValueLength Length
	// Source names what produced the pair (for a connection, its target), so a
	// consumer can say where its data came from. Empty if not set.
	Source string
}

// Size is the bounds on the bytes a set of pairs occupies when delivered as
// name=value data. Min counts every key and each known minimum (an unknown
// minimum counts 0). Max counts every key and each known maximum, and is only
// a bound if MaxKnown; otherwise Unknown names the sources (the key, for a
// pair with no source) whose maximum is not known, sorted.
type Size struct {
	Min, Max int
	MaxKnown bool
	Unknown  []string
}

// EnvironmentSize adds up pairs. It counts no separator between key and value.
func EnvironmentSize(pairs []RenderedPair) Size {
	s := Size{MaxKnown: true}
	unknown := map[string]bool{}
	for _, p := range pairs {
		s.Min += len(p.Key)
		s.Max += len(p.Key)
		if n, ok := p.ValueLength.Min(); ok {
			s.Min += n
		}
		if n, ok := p.ValueLength.Max(); ok {
			s.Max += n
		} else {
			s.MaxKnown = false
			who := p.Source
			if who == "" {
				who = p.Key
			}
			unknown[who] = true
		}
	}
	s.Unknown = slices.Sorted(maps.Keys(unknown))
	return s
}

// WithSource returns r with its pair, if any, marked as coming from source.
func (r Rendered) WithSource(source string) Rendered {
	if r.pair != nil {
		p := *r.pair
		p.Source = source
		r.pair = &p
	}
	return r
}

// Rendered is an Effect after rendering, and what Consumer.ConnectionInputs
// receives. Exactly one member is set, as for Effect.
type Rendered struct {
	policy *RenderedPolicy
	pair   *RenderedPair
}

// Policy returns the rendered policy, if that is the member set.
func (r Rendered) Policy() (RenderedPolicy, bool) {
	if r.policy == nil {
		return RenderedPolicy{}, false
	}
	p := *r.policy
	p.Actions, p.Resources = slices.Clone(p.Actions), slices.Clone(p.Resources)
	return p, true
}

// Pair returns the rendered pair, if that is the member set.
func (r Rendered) Pair() (RenderedPair, bool) {
	if r.pair == nil {
		return RenderedPair{}, false
	}
	return *r.pair, true
}

// Valid reports an error unless exactly one member is set.
func (r Rendered) Valid() error {
	if (r.policy == nil) == (r.pair == nil) {
		return errors.New("rendered effect must have exactly one member set")
	}
	return nil
}
