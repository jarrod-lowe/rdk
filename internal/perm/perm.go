// Package perm is the `permissions` of a raw Terraform definition: IAM policy
// statements that the user writes, which rdk checks and adds to the deployment's
// apply role (DD-23). It has no I/O. Parse checks what one definition says,
// Check compares it with the project, and Build joins every definition's into the
// policy. Which services are refused is in refuse.go and nowhere else.
package perm

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// Field is the definition's field that holds the statements.
const Field = "permissions"

// Node is a YAML value with its text as the author wrote it. YAML's own types lose
// digits (1.10, and an account number that starts with 0), so numbers are kept as
// text.
type Node struct {
	Kind   NodeKind
	Text   string // a scalar's text; for Other, what it is, in words
	Quoted bool   // a scalar in quotes, which is a string whatever it looks like
	Items  []Node // a list's
	Pairs  []Pair // a mapping's, in the order written
}

// Pair is one entry of a mapping. A key is a scalar.
type Pair struct {
	Key   string
	Value Node
}

// NodeKind is what a Node is.
type NodeKind int

const (
	Null    NodeKind = iota
	String           // a string
	Literal          // a number, true or false, written without quotes
	List             // a list
	Map              // a mapping
	Other            // something these statements may not hold, such as an alias
)

// Statement is one checked statement. Its text still has the placeholders.
type Statement struct {
	Label     string // the author's Sid
	Actions   []string
	Resources []string
	Condition []Operator // sorted by name
	Untagged  bool       // without_tags was given, so rdk adds no tags
	Reason    string     // why, in the author's words
	Index     int        // its place in the definition's list
	// field is its path in the definition, as in "permissions[0]".
	field string
}

// Operator is one operator of a Condition, with its keys sorted.
type Operator struct {
	Name string
	Keys []Key
}

// Key is one condition key, with its values sorted.
type Key struct {
	Name   string
	Values []string
}

// Problem is an error or a warning (diag.IsWarning of its Code tells which) about
// one statement.
type Problem struct {
	Code, Field, Summary, Hint string
}

// checker collects the problems of one definition.
type checker struct {
	rules    rules
	problems []Problem
}

func (c *checker) add(code, field, summary, hint string) {
	c.problems = append(c.problems, Problem{code, field, summary, hint})
}

// failed says whether an error was found since there were n problems.
func (c *checker) failed(n int) bool {
	return slices.ContainsFunc(c.problems[n:], func(p Problem) bool { return !diag.IsWarning(p.Code) })
}

const quoteHint = "YAML reads some characters in { } and [ ] in its own way: put the text in quotes, or write it on a line of its own"

var statementKeys = []string{"Action", "Condition", "Effect", "Resource", "Sid", "without_tags"}

// Parse checks the value of a definition's `permissions`. It returns every
// problem, not the first. With an error among them the statements are not usable.
func Parse(n Node) ([]Statement, []Problem) {
	statements, problems := parseList(n, Field, deployRules)
	for _, s := range statements {
		if slices.ContainsFunc(s.Actions, func(a string) bool { return service(a) == "cognito-idp" }) {
			problems = append(problems, Problem{diag.CodePermissionCognitoSecret, s.field + ".Action",
				s.field + " is for Cognito user pools. If this module makes a client with a secret, any branch can read the secret, from AWS or from Terraform's state",
				"make only clients without a secret, as rdk's own kind user-pool does; if one needs a secret, make it outside rdk"})
			break // once is enough
		}
	}
	return statements, problems
}

// parseList checks a list of statements that is in a field, by the rules for whoever
// gets them.
func parseList(n Node, list string, r rules) ([]Statement, []Problem) {
	c := &checker{rules: r}
	if n.Kind != List {
		hint := "write a list with one item for each statement"
		if n.Kind == Map {
			hint = "give only the list of statements, without Version or Statement, each starting with a dash"
		}
		c.add(diag.CodePermissionBadStatement, list, fmt.Sprintf("%q must be a list of IAM statements, got %s", list, n.what()), hint)
		return nil, c.problems
	}
	if len(n.Items) == 0 {
		c.add(diag.CodePermissionBadStatement, list, fmt.Sprintf("%q is an empty list", list), r.empty)
		return nil, c.problems
	}
	var out []Statement
	for i, item := range n.Items {
		field := fmt.Sprintf("%s[%d]", list, i)
		if s, ok := c.statement(field, item); ok {
			s.Index, s.field = i, field
			out = append(out, s)
		}
	}
	return out, c.problems
}

// statement checks one item. ok is false if it has an error.
func (c *checker) statement(field string, n Node) (s Statement, ok bool) {
	before := len(c.problems)
	if n.Kind != Map {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s must be an IAM statement, got %s", field, n.what()), "a statement has Effect, Action and Resource")
		return s, false
	}
	got := map[string]Node{}
	for _, p := range n.Pairs {
		if _, dup := got[p.Key]; dup {
			c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has %s twice", field, p.Key), "keep one of them")
			continue
		}
		if !slices.Contains(statementKeys, p.Key) {
			c.unknownKey(field, p.Key)
			continue
		}
		got[p.Key] = p.Value
	}
	c.effect(field, got)

	reason, untagged := got["without_tags"]
	s.Untagged = untagged
	if untagged {
		s.Reason = c.reason(field+".without_tags", reason)
	}
	if v, given := got["Sid"]; given {
		s.Label = c.label(field+".Sid", v)
	}
	if v, given := got["Action"]; given {
		s.Actions = c.actions(field+".Action", v)
	} else {
		c.missing(field, "Action", "for example Action: \"sqs:*\"")
	}
	if v, given := got["Resource"]; given {
		s.Resources = c.resources(field+".Resource", v, untagged)
	} else {
		c.missing(field, "Resource", `for example Resource: "arn:aws:sqs:*:*:${prefix}-*"`)
	}
	if !c.rules.access {
		c.ownParameters(field+".Resource", s)
	}
	if v, given := got["Condition"]; given {
		s.Condition = c.condition(field+".Condition", v, untagged)
	}
	if c.failed(before) {
		return s, false
	}
	// What an output holds is not known here, so it could be anything.
	c.mismatches(field, s.bounded())
	return s, true
}

func (c *checker) missing(field, key, hint string) {
	c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has no %s", field, key), hint)
}

func (c *checker) effect(field string, got map[string]Node) {
	v, given := got["Effect"]
	field2 := field + ".Effect"
	switch {
	case !given:
		c.missing(field, "Effect", "write Effect: Allow, as IAM needs it")
	case v.Kind == String && strings.EqualFold(v.Text, "Deny"):
		c.add(diag.CodePermissionBadStatement, field2, field2+" is Deny, which applies to every module and to rdk's own work", "make the statement that allows it narrower")
	case v.Kind != String || v.Text != "Allow":
		c.add(diag.CodePermissionBadStatement, field2, field2+" must be Allow, got "+v.show(), "write Effect: Allow")
	}
}

// unknownKey explains a key that a statement here may not have.
func (c *checker) unknownKey(field, key string) {
	hint := "a statement has " + strings.Join(statementKeys, ", ")
	switch strings.ToLower(key) {
	case "notaction", "notresource":
		hint = "it allows what no one listed, new AWS services included: list what is needed in Action and Resource"
	case "principal", "notprincipal":
		hint = "it belongs in a policy on a resource, and this one is on " + c.rules.holder + ": remove it"
	case "version", "statement", "id":
		hint = "give only the list of statements"
	default:
		for _, k := range statementKeys {
			if strings.EqualFold(k, key) || near(k, key) {
				hint = fmt.Sprintf("did you mean %s? IAM's keys are exact, capital letters included", k)
			}
		}
	}
	c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has %s, which rdk does not take", field, quote(key)), hint)
}

// The lengths of a reason. The longest keeps the template under
// CloudFormation's limit; the shortest refuses "x".
const minReason, maxReason = 10, 200

func (c *checker) reason(field string, n Node) string {
	if n.Kind != String && n.Kind != Literal {
		c.add(diag.CodePermissionBadStatement, field, field+" must be a reason in words, got "+n.what(), "say why this cannot be held to the project's tags; the administrator who approves it reads it")
		return ""
	}
	if l := utf8.RuneCountInString(strings.TrimSpace(n.Text)); l < minReason || utf8.RuneCountInString(n.Text) > maxReason {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s must be a reason of %d to %d characters", field, minReason, maxReason), "say why this cannot be held to the project's tags; the administrator who approves it reads it")
	}
	if t := strings.TrimSpace(n.Text); len(t) > 1 && t[0] == '<' && strings.IndexAny(t[1:], "<>") == len(t)-2 && t[len(t)-1] == '>' {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s is %s, which is a place to fill in and not a reason", field, quote(t)), "write the reason in place of <...>; the administrator who approves it reads it")
	}
	c.visible(field, n.Text)
	return n.Text
}

var labelPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

func (c *checker) label(field string, n Node) string {
	if (n.Kind != String && n.Kind != Literal) || !labelPattern.MatchString(n.Text) {
		c.add(diag.CodePermissionBadStatement, field, field+" must be letters and digits, as in IAM, 64 at most", "or remove it: rdk writes an id of its own")
	}
	return n.Text
}

// texts is the strings of a value that is one or a list of them.
func (c *checker) texts(field string, n Node) []string {
	items, one := []Node{n}, true
	if n.Kind == List {
		items, one = n.Items, false
		if len(items) == 0 {
			c.add(diag.CodePermissionBadStatement, field, field+" is an empty list", "it would match nothing: list what is needed")
		}
	}
	var out []string
	for i, item := range items {
		at := field
		if !one {
			at = fmt.Sprintf("%s[%d]", field, i)
		}
		if item.Kind != String {
			hint := "write it in quotes"
			if item.Kind == Map {
				hint = quoteHint
			}
			c.add(diag.CodePermissionBadStatement, at, fmt.Sprintf("%s must be a string, got %s", at, item.what()), hint)
			continue
		}
		out = append(out, item.Text)
	}
	return out
}

// mismatches warns of an ARN or a condition key for a service that no action has.
// A few are right (a web firewall on an API), and otherwise it is a mistake.
func (c *checker) mismatches(field string, s Statement) {
	services := map[string]bool{}
	for _, a := range s.Actions {
		services[service(a)] = true
	}
	list := strings.Join(slices.Sorted(maps.Keys(services)), ", ")
	for _, r := range s.Resources {
		if r == "*" {
			continue
		}
		if svc := splitARN(r)[2]; !services[svc] {
			c.add(diag.CodePermissionServiceMismatch, field+".Resource", fmt.Sprintf("%s has the resource %s, of the service %s, and its actions are of %s", field, r, svc, list), "check it: with a few exceptions, an action never matches another service's resource")
		}
	}
	for _, op := range s.Condition {
		for _, k := range op.Keys {
			if c.rules.access && strings.EqualFold(k.Name, functionKey) {
				continue
			}
			svc, _, _ := strings.Cut(strings.ToLower(k.Name), ":")
			if svc != "aws" && !services[svc] {
				c.add(diag.CodePermissionServiceMismatch, field+".Condition."+op.Name, fmt.Sprintf("%s has the condition key %s, and its actions are of %s", field, k.Name, list), "check it: with a few exceptions, a service sends only its own keys, and the statement would never match")
			}
			if len(s.Actions) == 1 && !strings.ContainsAny(s.Actions[0], "*?") || matchesMissing(op) || alwaysPresent[strings.ToLower(k.Name)] {
				continue
			}
			c.add(diag.CodePermissionKeyMayBeMissing, field+".Condition."+op.Name, fmt.Sprintf("%s has the condition key %s for more than one action: those that do not send it are never allowed", field, k.Name), "give the actions that send it a statement of their own; AWS's service authorization reference lists each action's keys")
		}
	}
}

// what says what a node is, for a message.
func (n Node) what() string {
	switch n.Kind {
	case Null:
		return "nothing"
	case String:
		return "a string"
	case Literal:
		return "the number or boolean " + quote(n.Text)
	case List:
		return "a list"
	case Map:
		return "a mapping"
	}
	return n.Text
}

func (n Node) show() string {
	if n.Kind == String || n.Kind == Literal {
		return quote(n.Text)
	}
	return n.what()
}

// quote shows text from a definition in a message: no control character of it
// reaches a terminal.
func quote(s string) string { return fmt.Sprintf("%q", s) }

// near says whether two words differ by a typing mistake.
func near(a, b string) bool { return distance(strings.ToLower(a), strings.ToLower(b)) <= 2 }

// nearest is the candidate closest to s, if one is close.
func nearest(s string, candidates []string) (string, bool) {
	best, at := "", 3
	for _, c := range candidates {
		if d := distance(strings.ToLower(c), strings.ToLower(s)); d < at {
			best, at = c, d
		}
	}
	return best, best != ""
}

func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := range len(a) {
		cur := []int{i + 1}
		for j := range len(b) {
			d := prev[j]
			if a[i] != b[j] {
				d = min(d, prev[j+1], cur[j]) + 1
			}
			cur = append(cur, d)
		}
		prev = cur
	}
	return prev[len(b)]
}

// sortedSet is the distinct values, sorted.
func sortedSet[T cmp.Ordered](in []T) []T {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
