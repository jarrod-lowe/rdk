package perm

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

// Values fill the placeholders in.
type Values struct{ Project, Environment, Account, Region, Partition, Stack, ParameterPath, PublishedPath string }

// Fill writes the values into a text that Parse has checked.
func (v Values) Fill(s string) string {
	return strings.NewReplacer(phPrefix, v.Project+"-"+v.Environment, phProject, v.Project, phEnvironment, v.Environment,
		phAccount, v.Account, phRegion, v.Region, phPartition, v.Partition, phStack, v.Stack, phParameterPath, v.ParameterPath, phPublishedPath, v.PublishedPath).Replace(s)
}

// Longest is the values that make the policy as long as it can be, so that a
// repository's first production account is not where it stops fitting.
var Longest = Values{Project: strings.Repeat("p", 20), Environment: strings.Repeat("e", 8), Account: strings.Repeat("0", 12), Region: strings.Repeat("r", 14), Partition: "aws-us-gov", Stack: strings.Repeat("s", MaxStackName),
	ParameterPath: "/" + strings.Repeat("a", naming.MaxParameterPathLength-2) + "/", PublishedPath: "/" + strings.Repeat("a", naming.MaxPublishedPathLength-2) + "/"}

// MaxStackName is the longest name of a stack from which CloudFormation makes the
// policy's name without cutting it, with room to spare: KeepPermissions depends on
// the name.
const MaxStackName = 90

// MaxSize is the most characters that IAM takes in a managed policy.
const MaxSize = 6144

// object is a JSON object whose keys keep their order. A value is a string, a
// []string or an object.
type object []entry

type entry struct {
	key   string
	value any
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := plainJSON(e.key)
		if err != nil {
			return nil, err
		}
		value, err := plainJSON(e.value)
		if err != nil {
			return nil, err
		}
		b.Write(append(append(key, ':'), value...))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// one is a list as IAM's shorter form has it: a list of one is its item.
func one(in []string, fill func(string) string) any {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = fill(s)
	}
	if len(out) == 1 {
		return out[0]
	}
	return out
}

func same(s string) string { return s }

// statement is one statement as an object, its text put through fill.
func (o Out) statement(fill func(string) string) object {
	effect := "Allow"
	if o.Deny {
		effect = "Deny"
	}
	var out object
	if o.Sid != "" {
		out = append(out, entry{"Sid", o.Sid})
	}
	out = append(out, entry{"Effect", effect})
	if o.NotAction != nil {
		out = append(out, entry{"NotAction", one(o.NotAction, same)})
	} else {
		out = append(out, entry{"Action", one(o.Actions, same)})
	}
	if o.NotResources != nil {
		out = append(out, entry{"NotResource", one(o.NotResources, fill)})
	} else {
		out = append(out, entry{"Resource", one(o.Resources, fill)})
	}
	if len(o.Condition) > 0 {
		var cond object
		for _, op := range o.Condition {
			var keys object
			for _, k := range op.Keys {
				keys = append(keys, entry{k.Name, one(k.Values, fill)})
			}
			cond = append(cond, entry{op.Name, keys})
		}
		out = append(out, entry{"Condition", cond})
	}
	return out
}

// Document is the policy as IAM's JSON, its text put through fill.
func Document(statements []Out, fill func(string) string) ([]byte, error) {
	var list []object
	for _, s := range statements {
		list = append(list, s.statement(fill))
	}
	return plainJSON(struct {
		Version   string
		Statement []object
	}{"2012-10-17", list})
}

// JSON is one statement as IAM's JSON, its text put through fill.
func (o Out) JSON(fill func(string) string) ([]byte, error) { return plainJSON(o.statement(fill)) }

// Template is one statement as an item of a list in a CloudFormation template,
// with indent before the dash. Every text is written as JSON, which YAML reads as
// it is, so no character of a definition's can end it.
func (o Out) Template(indent string) (string, error) {
	var b strings.Builder
	if err := writeTemplate(&b, indent+"  ", o.statement(sub)); err != nil {
		return "", err
	}
	return indent + "- " + strings.TrimPrefix(b.String(), indent+"  "), nil
}

var plainKeys = []string{"Sid", "Effect", "Action", "NotAction", "Resource", "NotResource", "Condition"}

func writeTemplate(b *strings.Builder, indent string, o object) error {
	for _, e := range o {
		key := e.key
		if !slices.Contains(plainKeys, key) {
			text, err := plainJSON(key)
			if err != nil {
				return err
			}
			key = string(text)
		}
		b.WriteString(indent + key + ":")
		switch v := e.value.(type) {
		case object:
			b.WriteString("\n")
			if err := writeTemplate(b, indent+"  ", v); err != nil {
				return err
			}
		case []string:
			b.WriteString("\n")
			for _, s := range v {
				text, err := templateText(s)
				if err != nil {
					return err
				}
				b.WriteString(indent + "  - " + text + "\n")
			}
		case string:
			text, err := templateText(v)
			if err != nil {
				return err
			}
			b.WriteString(" " + text + "\n")
		default:
			return fmt.Errorf("a policy has a %T, which the template cannot", v)
		}
	}
	return nil
}

// subMark begins a text that CloudFormation must fill in. No text of a definition
// has the character.
const subMark = "\x00"

// sub is a text for CloudFormation's Fn::Sub, if it has something to fill in. Sub's
// own form is ${...} too, so IAM's variables are written ${!...}, which it turns
// back.
func sub(s string) string {
	if !slices.ContainsFunc(append([]string{phStack, phPublishedPath}, placeholders...), func(p string) bool { return strings.Contains(s, p) }) {
		return s
	}
	return subMark + bracesPattern.ReplaceAllStringFunc(s, func(m string) string {
		switch m {
		case phPrefix:
			return "${Project}-${Environment}"
		case phProject:
			return "${Project}"
		case phEnvironment:
			return "${Environment}"
		case phAccount:
			return "${AWS::AccountId}"
		case phRegion:
			return "${AWS::Region}"
		case phPartition:
			return "${AWS::Partition}"
		case phStack:
			return "${AWS::StackName}"
		case phParameterPath:
			return "${ParameterPath}"
		case phPublishedPath:
			return "${PublishedPath}"
		}
		return "${!" + m[2:]
	})
}

func templateText(s string) (string, error) {
	s, filled := strings.CutPrefix(s, subMark)
	text, err := plainJSON(s)
	if err != nil {
		return "", err
	}
	if filled {
		return "!Sub " + string(text), nil
	}
	return string(text), nil
}
