// Package rawterraform is the terraform kind: a Terraform module that the user
// writes and owns, in terraform/<name>/ at the repository's root (DD-5, DD-23).
// rdk writes the module's skeleton once and the call to it on every apply. The
// kind has no module of its own, so nothing of it is vendored.
package rawterraform

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Dir is the directory, at the repository's root, that holds one directory for
// each raw definition.
const Dir = "terraform"

// RdkInput is the input that every raw module has: what rdk passes in.
const RdkInput = "rdk"

// statementsAttr is the attribute of a connection's input that holds the policy
// statements the target grants.
const statementsAttr = "policy_statements"

// policyAttr is the attribute that holds a finished policy: what a module's `access`
// gives, or what a target gives with a condition. In statementsAttr a condition would be
// passed over in silence by a module that was written before there were any, and its role
// could then do more than the connection says.
const policyAttr = "policy_json"

// accessField is the definition's field that says what the module offers.
const accessField = "access"

// reservedInputs are the variable names Terraform refuses in a module, because
// they are the module block's own arguments.
var reservedInputs = map[string]bool{
	"source": true, "version": true, "providers": true, "count": true,
	"for_each": true, "lifecycle": true, "depends_on": true, "locals": true,
}

// Kind is the terraform kind.
type Kind struct{}

// New returns the terraform kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "terraform" }

// CodeChecks lists the check for the module that the user writes.
func (Kind) CodeChecks() []codecheck.Name { return []codecheck.Name{codecheck.Terraform} }

const (
	variablePattern = `^[a-z][a-z0-9_]*$`
	variableHint    = "lowercase letters, digits and underscores, starting with a letter"
)

// Schema returns the terraform kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "terraform",
		Description: "A Terraform module that you write, in terraform/<name>/. rdk writes its skeleton once and calls it. " +
			"It may declare `connections:` to other resources, as a lambda does: what it starts, reads or writes. " +
			"Each arrives as one input, named for the target.",
		Validate: validate,
		Data:     schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the name the module is given from it, the module is in terraform/<name>/, and it is the Terraform module label always.",
				Example:     "nightly"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this module is for; feeds generated documentation. rdk cannot see inside the module, so say here what it makes public.",
				Example:     "Runs the report every night"},
			schema.DataClassificationField(),
			{Name: "inputs", Type: schema.MapType,
				Description: "The module's own variables, by name. Each has a value or a ref.",
				Example:     "{ retention_days: { value: 14 } }",
				KeyPattern:  variablePattern, KeyPatternHint: variableHint,
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One variable: exactly one of value and ref.",
					Example:     "{ value: 14 }",
					Fields: []schema.Field{
						{Name: "value", Type: schema.ScalarType, LessSafe: schema.NoneLessSafe,
							Description: "A string, a whole number, or true or false. It is the same in every environment; a module that must differ reads var.rdk.environment_type. Quote a number that starts with 0, or that has a fraction, and give the variable the type number if it is one.",
							Example:     "14"},
						{Name: "ref", Type: schema.StringType, LessSafe: schema.NoneLessSafe,
							Pattern:     `^[a-z]([a-z0-9-]*[a-z0-9])?\.[a-z][a-z0-9_]*$`,
							PatternHint: "a resource's name, a dot, and the name of one of its outputs",
							Description: "Another resource's output, as <resource>.<output>. It carries the value and says nothing of its purpose: use a connection if the module calls, reads or writes the other resource.",
							Example:     "photos.name"},
					}}},
			{Name: "outputs", Type: schema.MapType,
				Description: "The module's outputs that rdk and other definitions may use, by name. Each is also an output of the whole stack, so it may not be sensitive.",
				Example:     "{ rule_arn: { description: ARN of the schedule's rule } }",
				KeyPattern:  variablePattern, KeyPatternHint: variableHint,
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One output.",
					Example:     "{ description: ARN of the schedule's rule }",
					Fields: []schema.Field{
						{Name: "description", Type: schema.StringType, Required: true,
							Description: "What the output holds; rdk cannot work it out.",
							Example:     "ARN of the schedule's rule"},
					}}},
			{Name: accessField, Type: schema.MapType,
				Description: "What functions and modules may do in AWS when they run, as named profiles that their connections ask for. An administrator approves the statements when the roles are deployed. One that nothing connects to is for a role that the module makes itself.",
				Example:     `{ publish: { description: Announce something, statements: [{ Effect: Allow, Action: "sns:Publish", Resource: "${outputs.topic_arn}" }], values: [topic_arn] } }`,
				KeyPattern:  `^[a-z]([a-z0-9-]*[a-z0-9])?$`, KeyPatternHint: "lowercase letters, digits and dashes, starting with a letter",
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One profile: at least one of statements and values.",
					Example:     "{ description: Know where the topic is, values: [topic_arn] }",
					Fields: []schema.Field{
						{Name: "description", Type: schema.StringType, Required: true,
							Description: "What it is for, in one line, such as Announce something. The administrator who approves it reads this.",
							Example:     "Announce something"},
						{Name: "statements", Type: schema.AccessType, LessSafe: schema.LessSafeIfGiven("own-permissions"),
							Description: "What it allows, as IAM policy statements. A Resource is one of the module's outputs, as ${outputs.<name>}, or an ARN. rdk holds each to resources with this project's and environment's tags, unless without_tags says why it cannot.",
							Example:     `[{ Effect: Allow, Action: "sns:Publish", Resource: "${outputs.topic_arn}" }]`},
						{Name: "values", Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true,
							Description: "The declared outputs to pass: a function gets each as an environment variable, and a module as an attribute.",
							Example:     "[topic_arn]",
							Item: &schema.Field{Type: schema.StringType, Pattern: variablePattern, PatternHint: variableHint,
								Description: "The name of one of the module's outputs.",
								Example:     "topic_arn"}},
					}}},
			{Name: perm.Field, Type: schema.StatementsType, LessSafe: schema.LessSafeIfGiven("own-permissions"),
				Description: "What the deployment needs beyond what rdk's roles allow, as IAM policy statements. rdk holds each to resources with this project's and environment's tags, unless without_tags says why it cannot. An administrator approves them when the roles are deployed.",
				Example:     `[{ Effect: Allow, Action: "sqs:*", Resource: "arn:aws:sqs:*:*:${prefix}-*" }]`},
		},
	}
}

// entries is a map field's entries, sorted by name.
func entries(attrs map[string]any, field string) []entry {
	m, _ := attrs[field].(map[string]any)
	out := make([]entry, 0, len(m))
	for _, name := range slices.Sorted(maps.Keys(m)) {
		fields, _ := m[name].(map[string]any)
		out = append(out, entry{name, fields})
	}
	return out
}

type entry struct {
	name   string
	fields map[string]any
}

// validate is the rules that span fields: each input has one of value and ref,
// and a name the module can have.
func validate(attrs map[string]any) *schema.FieldError {
	for _, in := range entries(attrs, "inputs") {
		field := "inputs." + in.name
		if why := reserved(in.name); why != "" {
			return &schema.FieldError{Code: diag.CodeInputNameReserved, Field: field,
				Summary: fmt.Sprintf("an input may not be called %q: %s", in.name, why),
				Hint:    "rename the input, here and in the module"}
		}
		_, hasValue := in.fields["value"]
		_, hasRef := in.fields["ref"]
		if hasValue == hasRef {
			got := "neither"
			if hasValue {
				got = "both"
			}
			return &schema.FieldError{Code: diag.CodeInputValueOrRef, Field: field,
				Summary: fmt.Sprintf("input %q must have exactly one of value and ref, and has %s", in.name, got),
				Hint:    "write { value: 14 } for a value, or { ref: photos.name } for another resource's output"}
		}
	}
	return validateAccess(attrs)
}

// validateAccess is the rules of `access` that need the rest of the definition: each
// profile gives something, and names only declared outputs.
func validateAccess(attrs map[string]any) *schema.FieldError {
	if m, given := attrs[accessField].(map[string]any); given && len(m) == 0 {
		return &schema.FieldError{Code: diag.CodeAccessEmpty, Field: accessField,
			Summary: fmt.Sprintf("%q has no profiles", accessField), Hint: "remove it, or add a profile"}
	}
	outputs := Kind{}.Outputs(attrs)
	declared := func(field, output string) *schema.FieldError {
		if slices.Contains(outputs, output) {
			return nil
		}
		hint := "declare it under outputs"
		if len(outputs) > 0 {
			hint = "the outputs are " + strings.Join(outputs, ", ") + "; declare it there, or name one of them"
		}
		return &schema.FieldError{Code: diag.CodeReferenceOutputUnknown, Field: field,
			Summary: fmt.Sprintf("%q names the output %q, which this definition does not declare", field, output), Hint: hint}
	}
	for _, p := range entries(attrs, accessField) {
		field := accessField + "." + p.name
		description, _ := p.fields["description"].(string)
		for _, problem := range perm.CheckDescription(field+".description", description) {
			return &schema.FieldError{Code: problem.Code, Field: problem.Field, Summary: problem.Summary, Hint: problem.Hint}
		}
		values, _ := p.fields["values"].([]string)
		if _, given := p.fields["statements"]; !given && len(values) == 0 {
			return &schema.FieldError{Code: diag.CodeAccessEmpty, Field: field,
				Summary: fmt.Sprintf("%q gives nothing", field), Hint: "add statements, for what it allows, or values, for the outputs to pass"}
		}
		for i, v := range values {
			at := fmt.Sprintf("%s.values[%d]", field, i)
			if v == policyAttr || v == statementsAttr {
				return &schema.FieldError{Code: diag.CodeInputNameReserved, Field: at,
					Summary: fmt.Sprintf("%q passes the output %q, and rdk passes policies under that name", at, v),
					Hint:    "rename the output, here and in the module"}
			}
			if bad := declared(at, v); bad != nil {
				return bad
			}
		}
		statements, _ := p.fields["statements"].([]perm.Statement)
		for _, use := range perm.Outputs(statements) {
			if bad := declared(use.Field, use.Name); bad != nil {
				return bad
			}
		}
	}
	return nil
}

// reserved says why a module cannot have a variable of this name, or "".
func reserved(name string) string {
	switch {
	case name == RdkInput:
		return "rdk passes its own values to the module under that name"
	case reservedInputs[name]:
		return "Terraform keeps that name for the module block's own arguments"
	}
	return ""
}

// NameInputs lists the names NameNeeds asks for. They are not inputs of their
// own: they are in the `rdk` input, which the spine builds.
func (Kind) NameInputs() []string { return []string{"log_group_name", "name"} }

// maxName is what the module may use as it is for most services: a function's, a
// role's and a queue's limits are 64 or more.
const maxName = 64

// NameNeeds is the names the module is given: one for most things, and one for a
// log group, which is a path and so cannot be made from the first. What the module
// creates with the first is unknown, so it need only differ from the other raw
// modules' names. The second shares the namespace of the functions' log groups.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("terraform-module", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	logs, err := naming.AWS("log-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{
		{Input: "name", Label: "module", Namespace: ns, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxName}},
		{Input: "log_group_name", Label: "log group", Namespace: logs, Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
	}, nil
}

// ModuleDir is where a definition's module is, relative to the repository's
// root. The name follows the resource-name rule, so it is one path component
// and cannot leave Dir.
func (Kind) ModuleDir(name string) string { return path.Join(Dir, name) }

// ModuleCall gives the module the inputs that have a value. Those with a ref
// come from References, and rdk's own from the spine.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, in := range entries(attrs, "inputs") {
		if v, ok := in.fields["value"]; ok {
			out[in.name] = v
		}
	}
	return out, nil
}

// References lists the inputs that take another resource's output, by name.
func (Kind) References(attrs map[string]any) []offer.Reference {
	var out []offer.Reference
	for _, in := range entries(attrs, "inputs") {
		if ref, ok := in.fields["ref"].(string); ok {
			resource, output, _ := strings.Cut(ref, ".") // the schema's pattern has the dot
			out = append(out, offer.Reference{Field: "inputs." + in.name + ".ref", Input: in.name, Resource: resource, Output: output, Carries: offer.CarriesNoData})
		}
	}
	return out
}

// Outputs lists the declared outputs, sorted.
func (Kind) Outputs(attrs map[string]any) []string {
	var out []string
	for _, o := range entries(attrs, "outputs") {
		out = append(out, o.name)
	}
	return out
}

// Publishable is any declared output, as only the author knows which are addresses.
func (Kind) Publishable(map[string]any) offer.Publishable { return offer.Publishable{Chosen: true} }

// Permissions is what the module needs the deployment to be allowed.
func (Kind) Permissions(attrs map[string]any) []perm.Statement {
	s, _ := attrs[perm.Field].([]perm.Statement)
	return s
}

// Access is the declared profiles, sorted by name.
func (Kind) Access(attrs map[string]any) []perm.Profile {
	var out []perm.Profile
	for _, p := range entries(attrs, accessField) {
		profile := perm.Profile{Name: p.name}
		profile.Description, _ = p.fields["description"].(string)
		profile.Statements, _ = p.fields["statements"].([]perm.Statement)
		profile.Values, _ = p.fields["values"].([]string)
		out = append(out, profile)
	}
	return out
}

// DefinitionOffer is the profiles that the definition declares.
func (k Kind) DefinitionOffer(attrs map[string]any) (offer.Offer, bool) {
	var names []string
	for _, p := range k.Access(attrs) {
		names = append(names, p.Name)
	}
	if len(names) == 0 {
		return offer.Offer{}, false
	}
	return offer.Offer{
		Description: "What the module's definition lets others do, and the outputs it passes them.",
		Requires:    []offer.Capability{offer.Principal, offer.KeyValue},
		Several:     true,
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Choices: names,
				Description: "One of the profiles under access in the module's definition.",
				Example:     names[0]},
		},
	}, true
}

func (k Kind) profile(attrs, settings map[string]any) (perm.Profile, error) {
	name, _ := settings["profile"].(string)
	for _, p := range k.Access(attrs) {
		if p.Name == name {
			return p, nil
		}
	}
	return perm.Profile{}, fmt.Errorf("terraform: unknown profile %q (parse should have rejected it)", name)
}

// Edge is the profile, in the author's words. Nothing says which way data goes.
func (k Kind) Edge(attrs, settings map[string]any) offer.Edge {
	p, _ := k.profile(attrs, settings)
	return offer.Edge{Type: p.Name, Description: p.Description, Data: offer.DataNotSaid, Carries: offer.CarriesData}
}

// Effects is the profile's statements and values.
func (k Kind) Effects(_ string, attrs, settings map[string]any, _ []string, _ []offer.Capability) ([]offer.Effect, error) {
	p, err := k.profile(attrs, settings)
	if err != nil {
		return nil, err
	}
	var out []offer.Effect
	if len(p.Statements) > 0 {
		out = append(out, offer.Access(p.Statements))
	}
	for _, v := range p.Values {
		out = append(out, offer.Pair(v, offer.RefTo(v, ""), offer.UnknownLength()))
	}
	return out, nil
}

// OutputDescriptions is what each declared output holds, in the author's words.
func (Kind) OutputDescriptions(attrs map[string]any) map[string]string {
	out := map[string]string{}
	for _, o := range entries(attrs, "outputs") {
		out[o.name], _ = o.fields["description"].(string)
	}
	return out
}

// Capabilities lists what a module can receive: policy statements for a role of
// its own, values, and an AWS service acting for something it creates.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.Principal, offer.KeyValue, offer.Service}
}

// ConnectionInput is the module input that holds the connection to target. Two
// targets cannot share one, as a resource's name has no underscore.
func ConnectionInput(target string) string { return strings.ReplaceAll(target, "-", "_") }

// DeliveredKey names a connection's value as the module reads it.
func (Kind) DeliveredKey(target, key string) string {
	return "var." + ConnectionInput(target) + "." + key
}

// CheckKey refuses an attribute that the module could not read, or that has the name of one
// that holds a policy. The names of external addresses can give both. CheckReceived checks the target's
// name.
func (Kind) CheckKey(key string) error {
	attr := key[strings.LastIndex(key, ".")+1:]
	switch {
	case attr == policyAttr || attr == statementsAttr:
		return fmt.Errorf("rdk passes policies as %q", attr)
	case attr == "" || attr[0] < 'a' || attr[0] > 'z':
		return fmt.Errorf("Terraform can read %q only if it begins with a letter", attr)
	}
	return nil
}

// CheckReceived checks that each connection can have its input.
func (Kind) CheckReceived(attrs map[string]any, effects []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	inputs, _ := attrs["inputs"].(map[string]any)
	var out []schema.FieldError
	for _, target := range targets(effects) {
		name := ConnectionInput(target)
		field := "connections." + target
		if why := reserved(name); why != "" {
			out = append(out, schema.FieldError{Code: diag.CodeInputNameReserved, Field: field,
				Summary: fmt.Sprintf("a connection to %q would be the module's input %q, which it cannot have: %s", target, name, why),
				Hint:    fmt.Sprintf("rename the resource %q", target)})
			continue
		}
		if _, clash := inputs[name]; clash {
			out = append(out, schema.FieldError{Code: diag.CodeInputNameClash, Field: "inputs." + name,
				Summary: fmt.Sprintf("the input %q and the connection to %q would be the same module input", name, target),
				Hint:    "rename the input, here and in the module"})
		}
	}
	return out
}

// targets lists the targets that effects come from, sorted.
func targets(effects []offer.Rendered) []string {
	seen := map[string]bool{}
	for _, e := range effects {
		seen[e.Source()] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// conditional reports whether any statement of the connection to target has a condition, or
// denies. The module gets the connection as a finished policy then: its author writes what is
// made of plain statements, and could leave either out.
func conditional(target string, effects []offer.Rendered) bool {
	return slices.ContainsFunc(effects, func(e offer.Rendered) bool {
		p, _ := e.Policy()
		return e.Source() == target && (len(p.Condition) > 0 || p.Effect == "Deny")
	})
}

// finished is what the connection to target allows as one policy, which Terraform turns
// into JSON. A policy's text as JSON is also an expression of Terraform's, in which the
// references to the target's outputs still count.
func finished(target string, effects []offer.Rendered) (string, error) {
	var statements []perm.Out
	for _, e := range effects {
		if p, ok := e.Policy(); ok && e.Source() == target {
			statements = append(statements, perm.Out{Deny: p.Effect == "Deny", Actions: p.Actions, Resources: p.Resources, Condition: p.Condition})
		}
	}
	doc, err := perm.Document(statements, func(s string) string { return s })
	if err != nil {
		return "", err
	}
	return "${jsonencode(" + string(doc) + ")}", nil
}

// ConnectionInputs gives the module one object for each target, holding the
// target's values and, if it grants any, its policy statements or finished policy. One for each and
// not one for all: Terraform makes whatever uses an input wait for everything in
// it, so a shared one makes cycles that are not real.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	out := map[string]any{}
	for _, target := range targets(effects) {
		object := map[string]any{}
		var statements []map[string]any
		prefix := (Kind{}).DeliveredKey(target, "")
		for _, e := range effects {
			if e.Source() != target {
				continue
			}
			if p, ok := e.Policy(); ok && !conditional(target, effects) {
				statements = append(statements, map[string]any{"effect": p.Effect, "actions": p.Actions, "resources": p.Resources})
			}
			if kv, ok := e.Pair(); ok {
				attr, ours := strings.CutPrefix(kv.Key, prefix)
				if !ours || attr == statementsAttr {
					return nil, fmt.Errorf("terraform: the connection to %q delivers %q, which the module's input cannot hold", target, kv.Key)
				}
				object[attr] = kv.Value
			}
		}
		if len(statements) > 0 {
			object[statementsAttr] = statements
		}
		policy, err := offer.AccessPolicy(target, effects)
		if err != nil {
			return nil, fmt.Errorf("terraform: the access that %q gives: %w", target, err)
		}
		if policy == "" && conditional(target, effects) {
			if policy, err = finished(target, effects); err != nil {
				return nil, fmt.Errorf("terraform: the policy of the connection to %q: %w", target, err)
			}
		}
		if policy != "" {
			object[policyAttr] = policy
		}
		out[ConnectionInput(target)] = object
	}
	return out, nil
}

// DataHandled says that the module is in the environment's Region. rdk cannot look inside it, which the generated README says.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLSUnknown, AtRest: schema.AtRestUnknown}
}
