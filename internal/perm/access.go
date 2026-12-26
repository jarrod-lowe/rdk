package perm

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// The `access` of a raw definition: what a function, or a role of a module's own, may
// be given. The statements have the form of `permissions` and go to two places. The
// boundary of every role in the environment gets them so that an administrator can
// approve them once, and there an output is "*", held by the project's tags. The
// policy of whoever connects names the real thing.

// ParseAccess checks the statements of one profile. field is their path in the
// definition, as in access.publish.statements. Whether the outputs that they name
// exist is for the caller to check, with Outputs.
func ParseAccess(n Node, field string) ([]Statement, []Problem) {
	return parseList(n, field, accessRules)
}

// CheckDescription checks a text that the approver of `access` reads.
func CheckDescription(field, text string) []Problem {
	c := &checker{rules: accessRules}
	c.visible(field, text)
	return c.problems
}

// OutputUse is an output that a statement names.
type OutputUse struct{ Field, Name string }

// Outputs is the outputs that statements name, once for each statement.
func Outputs(statements []Statement) []OutputUse {
	var out []OutputUse
	for _, s := range statements {
		for _, r := range s.Resources {
			if name, ok := output(r); ok {
				use := OutputUse{s.field + ".Resource", name}
				if !slices.Contains(out, use) {
					out = append(out, use)
				}
			}
		}
	}
	return out
}

// bounded is the statement as the boundary has it: an output's ARN is not known to the
// bootstrap, so it is anything, and the tags hold it.
func (s Statement) bounded() Statement {
	if slices.ContainsFunc(s.Resources, func(r string) bool { _, ok := output(r); return ok }) {
		s.Resources = []string{"*"}
	}
	return s
}

// entries is the statement as one for each action. An action more is then an entry
// more, and takes none away.
func (s Statement) entries() []Statement {
	var out []Statement
	for _, a := range s.Actions {
		e := s
		e.Actions = []string{a}
		out = append(out, e)
	}
	return out
}

// accessPrefix begins the id of an entry of the boundary. The rest is as for
// `permissions`.
const accessPrefix = "Access"

func (s Statement) accessID() (string, error) {
	id, err := s.bounded().id()
	return accessPrefix + id, err
}

// Profile is one profile of a definition's `access`.
type Profile struct {
	Definition, File  string
	Name, Description string
	Statements        []Statement
	Values            []string // the outputs that it passes, which need no approval
}

// Access is what the boundary allows for every definition of a repository. Each
// grant is one action.
type Access struct{ Grants []Grant }

// Empty says that nothing is declared, so that nothing is generated.
func (a Access) Empty() bool { return len(a.Grants) == 0 }

// IDs is the entries' ids, sorted.
func (a Access) IDs() []string { return Policy{Access: a}.IDs() }

// BuildAccess joins what the profiles declare. The result does not depend on the order
// of anything, nor on the names of profiles, definitions and outputs.
func BuildAccess(profiles []Profile) (Access, error) {
	j := joiner{}
	for _, p := range profiles {
		for _, s := range p.Statements {
			for _, e := range s.bounded().entries() {
				id, err := e.accessID()
				if err != nil {
					return Access{}, err
				}
				if err := j.add(id, e, Asker{Definition: p.Definition, File: p.File, Label: s.Label, Reason: s.Reason, Profile: p.Name, Description: p.Description}); err != nil {
					return Access{}, err
				}
				j[id].Tried = e.triedInBoundary() // and not what was tried for the deploy role
			}
		}
	}
	return Access{j.grants()}, nil
}

// tagsHeld are the services for which the project's tags were seen to hold a role by
// its boundary, in AWS.
var tagsHeld = lowerSet("dynamodb", "sns", "sqs", "ssm")

// triedInBoundary says whether an entry's limit was tested there. What starts something
// or gives credentials is not limited by the tags of what it is checked on.
func (s Statement) triedInBoundary() bool {
	return !s.Untagged && !slices.ContainsFunc(s.Actions, func(a string) bool {
		return !tagsHeld[service(a)] || len(startedBy(a)) > 0
	})
}

// Statements is what the boundary gets: entries that differ only in the action are in
// one statement, which has the id of the first. Then come rdk's own, whose Grant is nil.
func (a Access) Statements() []Out {
	var out []Out
	var all []string
	at := map[string]int{}
	for i := range a.Grants {
		g := &a.Grants[i]
		s := g.Statement
		all = append(all, s.Actions...)
		cond := s.Condition
		if !s.Untagged {
			cond = tagged(cond)
		}
		// Its text in one way of writing it: only the actions may differ.
		key := fmt.Sprintf("%q %q", s.Resources, cond)
		if n, ok := at[key]; ok {
			out[n].Actions = sortedSet(append(out[n].Actions, s.Actions...))
			continue
		}
		at[key] = len(out)
		out = append(out, Out{Sid: Short(g.ID), Actions: slices.Clone(s.Actions), Resources: s.Resources, Condition: cond, Grant: g})
	}
	return append(out, mappingDenial(all)...)
}

// ConsumerPolicy is the policy of a function or module that connects to profiles with
// these statements. It has one statement for each action, whose Sid is the id of the
// boundary's entry: that is how bootstrap.sh finds who still needs one. A resource
// keeps its ${outputs...}, for Terraform. The tags are only in the boundary.
func ConsumerPolicy(statements []Statement) ([]Out, error) {
	byID := map[string]*Out{}
	var ids []string
	for _, s := range statements {
		for _, e := range s.entries() {
			id, err := e.accessID()
			if err != nil {
				return nil, err
			}
			if o := byID[id]; o != nil {
				o.Resources = sortedSet(append(o.Resources, e.Resources...))
				continue
			}
			byID[id] = &Out{Sid: Short(id), Actions: e.Actions, Resources: slices.Clone(e.Resources), Condition: e.Condition}
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var out []Out
	for _, id := range ids {
		out = append(out, *byID[id])
	}
	return out, nil
}

// MaxInline is the most characters that IAM takes in all of a role's inline policies.
const MaxInline = 10240

// OutputLength is what an output is counted as, in a policy that names it. Its real
// length is not known before the deployment. Most ARNs with rdk's names are shorter.
const OutputLength = 120

// InlineSize is the length of the policy that ConsumerPolicy makes, in the environment
// with the longest names.
func InlineSize(statements []Statement) (int, error) {
	policy, err := ConsumerPolicy(statements)
	if err != nil {
		return 0, err
	}
	doc, err := Document(policy, func(s string) string {
		return Longest.Fill(outputPattern.ReplaceAllString(s, strings.Repeat("x", OutputLength)))
	})
	return utf8.RuneCount(doc), err
}

// More actions of Lambda that start or change code. In startsCode and changesCode they
// would take away what the deploy role can do to the project's own functions, so they are
// only for the words to the approver.
var (
	lambdaStarts  = strings.Fields("lambda:InvokeAsync lambda:InvokeFunction lambda:InvokeFunctionUrl")
	lambdaChanges = strings.Fields("lambda:UpdateAlias lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration")
	lambdaOpens   = strings.Fields("lambda:AddPermission lambda:CreateFunctionUrlConfig lambda:PutFunctionEventInvokeConfig lambda:PutResourcePolicy")
	becomes       = strings.Fields("sts:AssumeRole sts:AssumeRoleWithSAML sts:AssumeRoleWithWebIdentity sts:AssumeRoot")
)

// Words says, for the approver of `access`, what the statement can do that its limit
// does not hold. `permissions` refuses these. The lists cannot be complete, and need
// not be: what is asked for is always shown as it is written.
func (s Statement) Words() []string {
	var out []string
	for _, w := range []struct {
		actions []string
		means   string
	}{
		{slices.Concat(startsCode, lambdaStarts), "starts something that has a role of its own, which this does not limit"},
		{slices.Concat(changesCode, lambdaChanges), "changes something that has a role of its own, which this does not limit"},
		{changesMappings, "changes which function is called, and with what: the function must have this environment's names"},
		{givesCredentials, "gives the credentials of another role, or a way into a machine that has one"},
		{opensData, "gives a token or a password for the data of a service"},
		{becomes, "acts as another role"},
	} {
		for _, a := range s.Actions {
			var fits []string
			for _, listed := range w.actions {
				if canMatch(a, listed) {
					_, name, _ := strings.Cut(listed, ":")
					fits = append(fits, name)
				}
			}
			slices.Sort(fits)
			switch {
			case len(fits) == 0:
			case strings.ContainsAny(a, "*?"):
				out = append(out, "includes "+and(fits)+": "+w.means)
			default:
				out = append(out, w.means)
			}
		}
	}
	// With the tags, it is the project's own function. Without them, no action has a wildcard.
	for _, a := range s.Actions {
		if s.Untagged && has(lambdaOpens, a) {
			out = append(out, "can open a function to others, or send its results elsewhere, and it may be another project's")
		}
	}
	for _, w := range widens {
		for _, a := range s.Actions {
			if !canMatch(a, w.action) {
				continue
			}
			if strings.ContainsAny(a, "*?") {
				_, name, _ := strings.Cut(w.action, ":")
				out = append(out, "includes "+name+": "+w.means)
			} else {
				out = append(out, w.means)
			}
		}
	}
	return out
}

func and(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
