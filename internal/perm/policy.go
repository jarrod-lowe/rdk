package perm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Asker is a definition that asks for a statement.
type Asker struct {
	Definition string // its name
	File       string
	Label      string // the author's Sid
	Reason     string
	// Profile and Description are of an entry of `access`.
	Profile, Description string
}

// Declared is one definition's statements.
type Declared struct {
	Definition, File string
	Statements       []Statement
}

// Grant is one statement that the deployment needs, with everyone who asks for it.
type Grant struct {
	// ID is what the statement asks for: its service and a SHA-256. The deployed
	// stack lists the ids that it has, and everything that decides compares these.
	// It leaves out the reason, the label and the definition.
	ID        string
	Statement Statement
	Askers    []Asker
	Limit     Limit
	Tried     bool // the limit was tested in AWS, for this service and sort of resource
	// Opens is the sort of API whose stages it opens, or "". Such a statement is
	// not in the policy: it takes a denial out of it.
	Opens string
	// OpensOn says on whose APIs it lets a stage be made, for the approver.
	OpensOn string
}

// digest is the length of a SHA-256 in an id, and shown what people see of it.
const digest, shown = 64, 8

// Short is an id as people see it, and as the policy's Sid. It is a label only:
// two statements can be made to share one.
func Short(id string) string {
	if len(id) <= digest {
		return id
	}
	return id[:len(id)-digest+shown]
}

// Reaches says whether the statement reaches past the project, or may: nothing
// limits it, or tags alone do where that was never tried. An action can be judged by
// the tags in its own request, or be checked on one thing and work on another.
func (g Grant) Reaches() bool { return g.Limit == Unlimited || g.Limit == Tags && !g.Tried }

// tried says whether the statement's limit was tested in AWS.
func (s Statement) tried() bool {
	if _, ok := s.opens(); ok {
		return true
	}
	return !s.Untagged && !slices.ContainsFunc(s.Resources, func(r string) bool {
		if r == "*" {
			return true
		}
		p := splitARN(r)
		switch p[2] {
		case "sqs":
			return !named(r)
		case "events":
			return !named(r) || !strings.HasPrefix(p[5], "rule/")
		case "apigateway":
			return p[5] != "/apis" && !strings.HasPrefix(p[5], "/apis/")
		}
		return true
	})
}

// Policy is what every definition of a repository asks for: Grants are for the deploy
// role, and Access is for the boundary of the roles that it makes. An administrator
// approves both at once.
type Policy struct {
	Grants []Grant
	Access Access
}

// Empty says that nothing is asked for, so that nothing is generated.
func (p Policy) Empty() bool { return len(p.Grants) == 0 && p.Access.Empty() }

// All is the grants of both sorts, in the order of their ids.
func (p Policy) All() []Grant {
	out := slices.Concat(p.Grants, p.Access.Grants)
	slices.SortFunc(out, func(a, b Grant) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// IDs is the ids of all the grants, sorted.
func (p Policy) IDs() []string {
	var out []string
	for _, g := range p.All() {
		out = append(out, g.ID)
	}
	return out
}

// Build joins what the definitions declare. The same statement from two of them is
// one grant. The result does not depend on the order of anything.
func Build(declared []Declared) (Policy, error) {
	j := joiner{}
	for _, d := range declared {
		for _, s := range d.Statements {
			id, err := s.id()
			if err != nil {
				return Policy{}, err
			}
			if err := j.add(id, s, Asker{Definition: d.Definition, File: d.File, Label: s.Label, Reason: s.Reason}); err != nil {
				return Policy{}, err
			}
		}
	}
	return Policy{Grants: j.grants()}, nil
}

// joiner collects grants by their ids.
type joiner map[string]*Grant

func (j joiner) add(id string, s Statement, by Asker) error {
	g := j[id]
	if g == nil {
		for other := range j {
			if Short(other) == Short(id) {
				// It would need 2^32 tries, on purpose, or a great deal of bad luck.
				return fmt.Errorf("two different permissions have the id %s: %s and %s", Short(id), other, id)
			}
		}
		g = &Grant{ID: id, Statement: s.bare(), Limit: s.Limit(), Tried: s.tried()}
		if f, ok := s.opens(); ok {
			g.Opens, g.OpensOn = f.name, f.open
		}
		j[id] = g
	} else if s.before(g.Statement) {
		g.Statement = s.bare()
	}
	g.Askers = append(g.Askers, by)
	return nil
}

func (j joiner) grants() []Grant {
	var out []Grant
	for _, g := range j {
		slices.SortFunc(g.Askers, func(a, b Asker) int {
			key := func(a Asker) string {
				return strings.Join([]string{a.Definition, a.Profile, a.Reason, a.Label}, "\x00")
			}
			return strings.Compare(key(a), key(b))
		})
		g.Askers = slices.Compact(g.Askers)
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b Grant) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// bare is the statement without what its id leaves out.
func (s Statement) bare() Statement {
	return Statement{Actions: s.Actions, Resources: s.Resources, Condition: s.Condition, Untagged: s.Untagged}
}

// before orders two spellings of one statement, whose letter case differs where
// IAM does not look at it, so that the one kept does not depend on which file was
// read first.
func (s Statement) before(o Statement) bool {
	return fmt.Sprint(s.Actions, s.Condition) < fmt.Sprint(o.Actions, o.Condition)
}

// idForm is raised only if statements with the older form's ids would no longer
// work, as bootstrap.RolesVersion is for the template: every repository with
// permissions would then have to be bootstrapped again. It would change every id of
// `access` too, and block the projects that have it: bootstrap.sh would find every
// deployed role still using an old id, and stop.
const idForm = 1

// form is what a statement asks for, in one way of writing it: lists sorted, and
// without the letter case that IAM ignores.
func (s Statement) form() (string, error) {
	var actions []string
	for _, a := range s.Actions {
		actions = append(actions, strings.ToLower(a))
	}
	conditions := map[string]map[string][]string{}
	for _, op := range s.Condition {
		keys := map[string][]string{}
		for _, k := range op.Keys {
			keys[strings.ToLower(k.Name)] = sortedSet(k.Values)
		}
		conditions[op.Name] = keys
	}
	held := "tags"
	if s.Untagged {
		held = "any"
	}
	text, err := plainJSON([]any{idForm, sortedSet(actions), sortedSet(s.Resources), conditions, held})
	return string(text), err
}

func (s Statement) id() (string, error) {
	form, err := s.form()
	if err != nil {
		return "", err
	}
	name := strings.ReplaceAll(service(s.Actions[0]), "-", "")
	sum := sha256.Sum256([]byte(form))
	return strings.ToUpper(name[:1]) + name[1:] + hex.EncodeToString(sum[:]), nil
}

// Out is one statement of the policy as rdk writes it. Its text holds the
// placeholders.
type Out struct {
	Sid       string
	Deny      bool
	Actions   []string
	NotAction []string // instead of Actions
	Resources []string
	Condition []Operator
	Grant     *Grant // whose it is; nil for rdk's own
	Why       string // what rdk's own statement is for, in one line
}

// PolicyName is the policy's name in the stack. CloudFormation makes its name in
// IAM from the stack's, this, and an ending of its own.
const PolicyName = "Permissions"

// Statements is the whole policy of the deploy role: each grant's statement, then rdk's own.
func (p Policy) Statements() []Out {
	var out []Out
	opened, needsDenial := map[string]bool{}, map[string]bool{}
	changesAPI := false
	var code, all []string
	for i := range p.Grants {
		g := &p.Grants[i]
		s := g.Statement
		if g.Opens != "" {
			opened[g.Opens] = true
			continue
		}
		cond := s.Condition
		if !s.Untagged {
			cond = tagged(cond)
		}
		out = append(out, Out{Sid: Short(g.ID), Actions: s.Actions, Resources: s.Resources, Condition: cond, Grant: g})
		all = append(all, s.Actions...)
		for _, a := range s.Actions {
			code = append(code, startedBy(a)...)
			for _, change := range tagMethods {
				changesAPI = changesAPI || canMatch(a, change)
			}
			changesAPI = changesAPI || canMatch(a, "apigateway:PATCH")
		}
		for _, f := range apiFamilies {
			needsDenial[f.name] = needsDenial[f.name] || s.canDo(createStage, f.pattern())
		}
	}
	const api = "arn:" + phPartition + ":apigateway:*:*:"
	if changesAPI {
		out = append(out, Out{Sid: "ApiTags", Actions: tagMethods, Resources: []string{api + "/tags/*"},
			Why: "An API's tags may be changed. API Gateway checks each change on the API as well, against the statement above."})
	}
	for _, f := range apiFamilies {
		if needsDenial[f.name] && !opened[f.name] {
			out = append(out, Out{Sid: f.denial, Deny: true, Actions: []string{createStage}, Resources: []string{api + f.stages()},
				Condition: []Operator{{"Null", []Key{{"aws:RequestTag/rdk:project", []string{"false"}}}}},
				Why:       "No stage may be made with tags: it would not be held to its API's owner, so it could be on another project's " + f.name + "."})
		}
	}
	out = append(out, mappingDenial(all)...)
	if len(code) > 0 {
		out = append(out, Out{Sid: "NoCode", Deny: true, Actions: sortedSet(code), Resources: []string{"*"},
			Why: "Nothing may start code under another role or get its credentials, though an action above with a * includes that."})
	}
	return append(out, Out{Sid: "KeepPermissions", Deny: true, NotAction: []string{"iam:Get*", "iam:List*"}, Resources: []string{"arn:" + phPartition + ":iam::" + phAccount + ":policy/" + phStack + "-" + PolicyName + "-*"},
		Why: "The apply role may read this policy and never change it."})
}

// tagMethods is how an API's tags are changed.
var tagMethods = []string{"apigateway:DELETE", "apigateway:POST", "apigateway:PUT"}

// plainJSON is v without the escapes that JSON for a web page needs.
func plainJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
