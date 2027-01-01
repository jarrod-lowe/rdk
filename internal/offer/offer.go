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
	"strings"

	"github.com/jarrod-lowe/rdk/internal/perm"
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
	// Several says that a consumer may have more than one entry for the target, each
	// with other settings.
	Several bool
}

// reservedSettings are names no offer may use: a connection entry shares its
// names with the offer's settings. The first is kept for documentation that
// the author writes on the entry, and nothing accepts it yet. The others say
// which data the connection carries (DD-78), and parse takes them out of the entry.
var reservedSettings = []string{"description", schema.DataClassification, schema.ClassificationReason, schema.LoweredFrom}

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
		case slices.Contains(reservedSettings, f.Name):
			return fmt.Errorf("setting %q is reserved, as every connection can have it", f.Name)
		case seen[f.Name]:
			return fmt.Errorf("duplicate setting %q", f.Name)
		case f.Description == "":
			return fmt.Errorf("setting %q has no description", f.Name)
		case f.Example == "":
			return fmt.Errorf("setting %q has no example", f.Name)
		case f.Required && f.Default != nil:
			return fmt.Errorf("setting %q is required and has a default, which can never apply", f.Name)
		case f.InLimit && !freeText(f) && !(f.Type == schema.ListType && f.Item != nil && freeText(*f.Item)):
			return fmt.Errorf("setting %q may hold a caller's value in a limit, so it has to be a free text, or a list of them", f.Name)
		}
		seen[f.Name] = true
	}
	return nil
}

func freeText(f schema.Field) bool { return f.Type == schema.StringType && len(f.Choices) == 0 }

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
	// Service: the consumer can have an AWS service act for it (a schedule, an
	// API), and has an output that holds the ARN the service acts for.
	Service Capability = "service"
	// TestLogin: the consumer is tests, which can log in as an app of their own (DD-49). A
	// function never has it, also where it connects to a user pool for something else (DD-56).
	TestLogin Capability = "test-login"
	// DomainName: the consumer can be reached under a name of the project's own (DD-55). It makes
	// the certificate for it, and says which records the name needs.
	DomainName Capability = "domain-name"
	// VisitsSite: the consumer is tests that open a site: in a browser (DD-63), or by asking for its front
	// page (DD-82). How is the consumer's business. What a site gives is its address, which nothing else
	// needs from a connection.
	VisitsSite Capability = "visits-site"
	// Secret: the consumer's code can read a secret's value itself, while it runs (DD-61). Tests of
	// a deployment never have it, as they run in the pipeline, and nor does a module of the user's,
	// which could put the value in Terraform's state.
	Secret Capability = "secret"
	// SendsEvents: the consumer has what sends events to a bus as a definition describes them
	// (DD-64). A function has not, as its own code would send.
	SendsEvents Capability = "sends-events"
	// WritesEvents: the consumer writes each event that it sends itself, and a connection says only which events it may
	// send, as for the steps of a step function (DD-80).
	WritesEvents Capability = "writes-events"
	// CallsFunctions: the consumer has what calls a function, and settings of its own for how
	// (DD-71). What the function may be asked for is then the consumer's to say, and not the function's.
	CallsFunctions Capability = "calls-functions"
	// SendsMessage: the consumer has no code, and sends one message that its definition says (DD-70). So the
	// connection has the message (MessageSetting), and a target that takes messages asks it for nothing else.
	SendsMessage Capability = "sends-message"
	// GetsEvents: the consumer can be what a bus gives events to, as a queue or a step function can (DD-64).
	GetsEvents Capability = "gets-events"
	// ServesFiles: the consumer shows a bucket's files to everyone, as a CDN does. It has no IAM principal: the
	// bucket's own policy lets it in.
	ServesFiles Capability = "serves-files"
)

// MessageSetting is the setting of an offer to a consumer that SendsMessage. It is of the type FreeType. What may
// be in the message is the consumer's to check.
const MessageSetting = "message"

// Valid reports an error unless c is one of the defined capabilities.
func (c Capability) Valid() error {
	switch c {
	case Principal, KeyValue, Service, TestLogin, DomainName, VisitsSite, Secret, SendsEvents, WritesEvents, CallsFunctions, SendsMessage, GetsEvents, ServesFiles:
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
	// Condition is IAM's, as it is: its values cannot refer to an output.
	Condition []perm.Operator
}

// Length bounds how long a delivered value is, in bytes (the unit a
// consumer's quota is in). Each bound is a number or explicitly unknown: a
// reference's text is unknown until Terraform runs, and a target that cannot
// say how long it will be says so rather than guessing. The zero Length knows
// neither bound.
type Length struct {
	min, max           int
	minKnown, maxKnown bool
	projects           int // see PlusProject
}

// Exactly is a value of exactly n bytes.
func Exactly(n int) Length { return Length{min: n, max: n, minKnown: true, maxKnown: true} }

// Between is a value of at least min and at most max bytes.
func Between(min, max int) Length { return Length{min: min, max: max, minKnown: true, maxKnown: true} }

// AtMost is a value of at most max bytes, with no known minimum.
func AtMost(max int) Length { return Length{max: max, maxKnown: true} }

// AtLeast is a value of at least min bytes, with no known maximum.
func AtLeast(min int) Length { return Length{min: min, minKnown: true} }

// UnknownLength is a value whose length is not known at all.
func UnknownLength() Length { return Length{} }

// PlusProject is l for a value that also has the project's name in it, n times. A kind does not
// know that name, so the bounds are without it until Rendered.WithProject adds it.
func (l Length) PlusProject(n int) Length {
	l.projects += n
	return l
}

// withProject adds the project's name to the bounds that are known.
func (l Length) withProject(project string) Length {
	n := l.projects * len(project)
	l.projects = 0
	if l.minKnown {
		l.min += n
	}
	if l.maxKnown {
		l.max += n
	}
	return l
}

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

// ServicePermission lets an AWS service call the target, for one source: a
// statement in the target's own policy, which rdk creates.
type ServicePermission struct {
	// Output is the target's output with the ARN of what is called.
	Output string
	// Action is what the service may do, such as lambda:InvokeFunction.
	Action string
	// Service is the principal, such as events.amazonaws.com.
	Service string
	// Source refers to an output of the consumer (not of the target, as every
	// other reference in an effect does) that holds the ARN the service calls
	// for.
	Source Value
	// SourceAccount also holds the source to the deployment's own account, for
	// an ARN that does not name one.
	SourceAccount bool
	// First makes the consumer wait for the permission: Output reaches it only
	// once the permission exists.
	First bool
}

// PolicyDocument is a whole policy for the consumer's IAM role that the target's own module
// writes, as JSON, in one of its outputs. It is for what IdentityPolicy cannot say, such as
// a list of resources that only AWS knows, or a condition on an output. Use IdentityPolicy
// where it is enough: rdk can say more about that.
type PolicyDocument struct {
	// Output is the target's output that holds the policy.
	Output string
	// Actions are what the policy allows. rdk cannot read them from the module, so a test
	// of the kind has to compare the two.
	Actions []string
	// Size is about the most characters that the policy has, which count towards IAM's
	// limit on a role.
	Size int
	// InLimits says that every one of the consumer's limits (DD-37) lets the whole of this
	// through, without naming it. It is for what is the same whoever the caller is, as what
	// it reaches holds nothing of one caller's. A limit then allows the actions on anything,
	// as what the consumer's role has says on what. So each action is written out.
	InLimits bool
}

// Effect is one thing a connection does. Exactly one member is set; build
// with Policy, Pair, Permission, Access or Document, and call Valid on anything that crosses a
// boundary.
type Effect struct {
	policy     *IdentityPolicy
	pair       *KeyValuePair
	permission *ServicePermission
	access     []perm.Statement
	document   *PolicyDocument
	domain     *Domain
}

// members is how many of an effect's members are set: a valid one has one.
func (e Effect) members() int {
	return setCount(e.policy != nil, e.pair != nil, e.permission != nil, e.access != nil, e.document != nil, e.domain != nil)
}

func setCount(set ...bool) int {
	n := 0
	for _, s := range set {
		if s {
			n++
		}
	}
	return n
}

// Permission is a service permission effect.
func Permission(p ServicePermission) Effect { return Effect{permission: &p} }

// Permission returns the service permission, if that is the member set.
func (e Effect) Permission() (ServicePermission, bool) {
	if e.permission == nil {
		return ServicePermission{}, false
	}
	return *e.permission, true
}

// Access is what the consumer's role may do, as statements of a module's `access`,
// whose resources name outputs of the target. Unlike for Policy, the consumer gets it as one finished policy: see AccessPolicy.
func Access(statements []perm.Statement) Effect { return Effect{access: slices.Clone(statements)} }

// Access returns the statements, if that is the member set.
func (e Effect) Access() ([]perm.Statement, bool) { return slices.Clone(e.access), e.access != nil }

// Document is a policy that the target's module writes. As for Access, the consumer gets it as one
// finished policy: see AccessPolicy.
func Document(d PolicyDocument) Effect {
	d.Actions = slices.Clone(d.Actions)
	return Effect{document: &d}
}

// Document returns the module's policy, if that is the member set.
func (e Effect) Document() (PolicyDocument, bool) {
	if e.document == nil {
		return PolicyDocument{}, false
	}
	d := *e.document
	d.Actions = slices.Clone(d.Actions)
	return d, true
}

// Domain is a domain name for the consumer (DD-55).
type Domain struct {
	// Name is the full name. It is empty where the environment has no domain, and the consumer
	// then makes nothing for it.
	Name Value
	// Proof is the name of the record that proves a certificate for Name, once that record is
	// there. A certificate can only be waited for after it.
	Proof Value
	// Sites is there once every site of the same zone has its address record. What AWS refuses until
	// the name above it has an address waits for this (DomainUse.AddressAbove). Its value means nothing.
	Sites Value
}

// DomainUse is what a full name has to be for a kind that can have one.
type DomainUse struct {
	What      string // what the name is for, in words: a login name
	MaxLength int    // the longest full name
	Partition string // the only partition of AWS where it can be made, or empty for any
	// Site is whether people open the name itself, as a site. It then has an address for IPv6 too,
	// and a name inside it that needs an address above it waits for the record.
	Site bool
	// IPv6 is whether a name that is no site has an address for IPv6 too. The consumer's module has to
	// answer there before it gives the zone the address.
	IPv6 bool
	// AddressAbove is whether AWS refuses the name until the name above it has an A record.
	AddressAbove bool
}

// DomainEffect is a domain name for the consumer.
func DomainEffect(d Domain) Effect { return Effect{domain: &d} }

// Domain returns the domain name, if that is the member set.
func (e Effect) Domain() (Domain, bool) {
	if e.domain == nil {
		return Domain{}, false
	}
	return *e.domain, true
}

// Policy is an identity policy statement effect.
func Policy(effect string, actions []string, resources []Value) Effect {
	return Effect{policy: &IdentityPolicy{Effect: effect, Actions: slices.Clone(actions), Resources: slices.Clone(resources)}}
}

// PolicyWith is Policy for a statement that may have a condition.
func PolicyWith(p IdentityPolicy) Effect {
	e := Policy(p.Effect, p.Actions, p.Resources)
	e.policy.Condition = slices.Clone(p.Condition)
	return e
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
	p.Actions, p.Resources, p.Condition = slices.Clone(p.Actions), slices.Clone(p.Resources), slices.Clone(p.Condition)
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
	case e.members() != 1:
		return ""
	case e.policy != nil, e.access != nil, e.document != nil:
		return Principal
	case e.pair != nil:
		return KeyValue
	case e.domain != nil:
		return DomainName
	}
	return Service
}

// Valid reports an error unless exactly one member is set and well formed.
func (e Effect) Valid() error {
	switch {
	case e.members() == 0:
		return errors.New("effect has no member set")
	case e.members() > 1:
		return errors.New("effect has more than one member set")
	case e.permission != nil:
		return e.permission.valid()
	case e.access != nil:
		if len(e.access) == 0 {
			return errors.New("access has no statements")
		}
		return nil
	case e.domain != nil:
		if err := e.domain.Name.Valid(); err != nil {
			return fmt.Errorf("domain name: %w", err)
		}
		if err := e.domain.Sites.Valid(); err != nil {
			return fmt.Errorf("domain name, what to wait for: %w", err)
		}
		if err := e.domain.Proof.Valid(); err != nil {
			return fmt.Errorf("proof of a domain name: %w", err)
		}
		return nil
	case e.document != nil:
		if e.document.Output == "" || len(e.document.Actions) == 0 || e.document.Size <= 0 {
			return errors.New("policy document names no output, no actions or no size")
		}
		if e.document.InLimits && slices.ContainsFunc(e.document.Actions, func(a string) bool { return strings.ContainsAny(a, "*?") }) {
			return errors.New("policy document is let through limits, and has a wildcard in an action")
		}
		return nil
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
		for _, op := range p.Condition {
			if op.Name == "" || len(op.Keys) == 0 || slices.ContainsFunc(op.Keys, func(k perm.Key) bool { return k.Name == "" || len(k.Values) == 0 }) {
				return errors.New("policy condition has no operator, key or value")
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

func (p ServicePermission) valid() error {
	switch {
	case p.Output == "":
		return errors.New("permission names no output of the target")
	case p.Service == "" || p.Action == "":
		return errors.New("permission names no service or no action")
	case !p.Source.IsRef():
		return errors.New("permission's source is not a reference to an output of the consumer")
	}
	return p.Source.Valid()
}

// Render resolves every Value with refFn, so a consumer sees plain strings
// and never needs to know about references. It fails for a permission, which
// also refers to the consumer: see RenderWith.
func (e Effect) Render(refFn func(output, suffix string) string) (Rendered, error) {
	return e.RenderWith(refFn, nil)
}

// RenderWith is Render for any effect: consumer renders a reference to an
// output of the consumer, as refFn does to one of the target.
func (e Effect) RenderWith(refFn, consumer func(output, suffix string) string) (Rendered, error) {
	if err := e.Valid(); err != nil {
		return Rendered{}, err
	}
	if p := e.permission; p != nil {
		if consumer == nil {
			return Rendered{}, errors.New("a permission refers to the consumer, which was not given")
		}
		return Rendered{permission: &RenderedPermission{Output: p.Output, TargetARN: refFn(p.Output, ""), Action: p.Action, Service: p.Service,
			Source: p.Source.Render(consumer), SourceAccount: p.SourceAccount, First: p.First}}, nil
	}
	if e.access != nil {
		return Rendered{access: slices.Clone(e.access)}, nil
	}
	if d, ok := e.Domain(); ok {
		return Rendered{domain: &RenderedDomain{Name: d.Name.Render(refFn), Proof: d.Proof.Render(refFn), Sites: d.Sites.Render(refFn)}}, nil
	}
	if d, ok := e.Document(); ok {
		return Rendered{document: &RenderedDocument{JSON: refFn(d.Output, ""), Actions: d.Actions, Size: d.Size}}, nil
	}
	if e.policy != nil {
		rp := &RenderedPolicy{Effect: e.policy.Effect, Actions: append([]string(nil), e.policy.Actions...), Condition: slices.Clone(e.policy.Condition)}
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
	Condition []perm.Operator
}

// RenderedDocument is PolicyDocument with its output as a Terraform expression.
type RenderedDocument struct {
	JSON    string
	Actions []string
	Size    int
}

// RenderedDomain is Domain with plain strings.
type RenderedDomain struct{ Name, Proof, Sites string }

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

// RenderedPermission is ServicePermission with its references as Terraform
// expressions.
type RenderedPermission struct {
	Output        string // the target's output, by name
	TargetARN     string // and as an expression
	Action        string
	Service       string
	Source        string
	SourceAccount bool
	First         bool
}

// Source is what the effect came from: for a connection, its target. Empty if
// not set.
func (r Rendered) Source() string { return r.source }

// Permission returns the rendered permission, if that is the member set.
func (r Rendered) Permission() (RenderedPermission, bool) {
	if r.permission == nil {
		return RenderedPermission{}, false
	}
	return *r.permission, true
}

// WithKey returns r with its pair, if any, under another key: the name the
// consumer receives it by.
func (r Rendered) WithKey(key string) Rendered {
	if r.pair != nil {
		p := *r.pair
		p.Key = key
		r.pair = &p
	}
	return r
}

// WithSource returns r marked as coming from source, its pair, if any, too.
func (r Rendered) WithSource(source string) Rendered {
	r.source = source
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
	policy     *RenderedPolicy
	pair       *RenderedPair
	permission *RenderedPermission
	access     []perm.Statement
	document   *RenderedDocument
	domain     *RenderedDomain
	source     string
	project    string
}

// Access reports whether the consumer gets this as a finished policy, which AccessPolicy
// gives. The statements are those of a module's `access`, as the definition has them. For a
// policy that the target's module writes there are none: see Document.
func (r Rendered) Access() ([]perm.Statement, bool) {
	return slices.Clone(r.access), r.access != nil || r.document != nil
}

// Document returns the policy that the target's module writes, if that is the member set.
func (r Rendered) Document() (RenderedDocument, bool) {
	if r.document == nil {
		return RenderedDocument{}, false
	}
	d := *r.document
	d.Actions = slices.Clone(d.Actions)
	return d, true
}

// Domain returns the domain name, if that is the member set.
func (r Rendered) Domain() (RenderedDomain, bool) {
	if r.domain == nil {
		return RenderedDomain{}, false
	}
	return *r.domain, true
}

// WithProject returns r with the project's name, which the text of `access` may need, and the
// length of a pair's value (Length.PlusProject).
func (r Rendered) WithProject(project string) Rendered {
	r.project = project
	if r.pair != nil {
		p := *r.pair
		p.ValueLength = p.ValueLength.withProject(project)
		r.pair = &p
	}
	return r
}

// AccessPolicy is the one policy that the connections to target give, as a Terraform
// expression in ${}, or "" if they give none.
func AccessPolicy(target string, effects []Rendered) (string, error) {
	var statements []perm.Statement
	project, document := "", ""
	for _, e := range effects {
		if e.source == target {
			if d, ok := e.Document(); ok {
				if document != "" && document != d.JSON {
					return "", fmt.Errorf("%q gives two finished policies, and a consumer takes one", target)
				}
				document = d.JSON
			}
			statements = append(statements, e.access...)
			if e.access != nil {
				project = e.project
			}
		}
	}
	if len(statements) == 0 {
		return document, nil
	}
	if document != "" {
		return "", fmt.Errorf("%q gives statements and a finished policy, and a consumer takes one policy", target)
	}
	policy, err := perm.ConsumerPolicy(statements)
	if err != nil {
		return "", err
	}
	text, err := perm.Terraform(policy, target, project)
	return "${" + text + "}", err
}

// Policy returns the rendered policy, if that is the member set.
func (r Rendered) Policy() (RenderedPolicy, bool) {
	if r.policy == nil {
		return RenderedPolicy{}, false
	}
	p := *r.policy
	p.Actions, p.Resources, p.Condition = slices.Clone(p.Actions), slices.Clone(p.Resources), slices.Clone(p.Condition)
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
	if setCount(r.policy != nil, r.pair != nil, r.permission != nil, r.access != nil, r.document != nil, r.domain != nil) != 1 {
		return errors.New("rendered effect must have exactly one member set")
	}
	return nil
}
