package perm

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// family is a kind of value that operators compare.
type family int

const (
	text family = iota
	numeric
	date
	boolean
	binary
	address
	arn
)

// operators is every condition operator of IAM, without its beginnings and ending.
var operators = map[string]family{
	"StringEquals": text, "StringNotEquals": text, "StringEqualsIgnoreCase": text,
	"StringNotEqualsIgnoreCase": text, "StringLike": text, "StringNotLike": text,
	"NumericEquals": numeric, "NumericNotEquals": numeric, "NumericLessThan": numeric,
	"NumericLessThanEquals": numeric, "NumericGreaterThan": numeric, "NumericGreaterThanEquals": numeric,
	"DateEquals": date, "DateNotEquals": date, "DateLessThan": date,
	"DateLessThanEquals": date, "DateGreaterThan": date, "DateGreaterThanEquals": date,
	"Bool": boolean, "Null": boolean, "BinaryEquals": binary,
	"IpAddress": address, "NotIpAddress": address,
	"ArnEquals": arn, "ArnLike": arn, "ArnNotEquals": arn, "ArnNotLike": arn,
}

const (
	forAll   = "ForAllValues:"
	forAny   = "ForAnyValue:"
	ifExists = "IfExists"
)

// base is an operator without its beginning and ending.
func base(name string) string {
	name = strings.TrimPrefix(strings.TrimPrefix(name, forAll), forAny)
	return strings.TrimSuffix(name, ifExists)
}

// operatorNames is every operator in full, for a suggestion.
func operatorNames() []string {
	var out []string
	for name := range operators {
		if name == "Null" {
			out = append(out, name)
			continue
		}
		for _, begin := range []string{"", forAll, forAny} {
			out = append(out, begin+name, begin+name+ifExists)
		}
	}
	slices.Sort(out)
	return out
}

// matchesMissing says whether an operator also holds when the call does not send
// the key, so that a mistake in the key limits nothing.
func matchesMissing(op Operator) bool {
	b := base(op.Name)
	if b == "Null" {
		return slices.ContainsFunc(op.Keys, func(k Key) bool { return slices.Contains(k.Values, "true") })
	}
	if strings.HasPrefix(op.Name, forAll) || strings.HasSuffix(op.Name, ifExists) {
		return true
	}
	// With ForAnyValue a missing key never holds, whatever the operator (IAM's guide).
	return strings.Contains(b, "Not") && !strings.HasPrefix(op.Name, forAny)
}

// itself says whether a value is the variable that IAM fills in with the key's own
// value, as in "sns:Endpoint": "${sns:Endpoint}". A variable may have a default.
func itself(key, value string) bool {
	name, ok := strings.CutPrefix(value, "${")
	if !ok || !strings.HasSuffix(name, "}") {
		return false
	}
	name, _, _ = strings.Cut(strings.TrimSuffix(name, "}"), ",")
	return strings.EqualFold(strings.TrimSpace(name), key)
}

// fitsAll says whether an operator holds with a value whatever the key has.
func fitsAll(op, key, value string) bool {
	b := base(op)
	if strings.Contains(b, "Not") {
		return false
	}
	wild := func(s string) bool { return s != "" && strings.Trim(s, "*?") == "" && strings.Contains(s, "*") }
	switch operators[b] {
	case text:
		return b == "StringLike" && (wild(value) || itself(key, strings.Trim(value, "*"))) || itself(key, value)
	case arn:
		p := splitARN(value)
		return len(p) == 6 && !slices.ContainsFunc(p[1:], func(s string) bool { return !wild(s) })
	case address:
		return strings.HasSuffix(value, "/0")
	}
	return false
}

// Weakness says in words, for the approver, how a condition on a key may limit
// nothing. It is empty if it limits. The key is not in the words: the author wrote it.
func (op Operator) Weakness(k Key) string {
	present := alwaysPresent[strings.ToLower(k.Name)]
	missing := matchesMissing(op) && !present
	both := op.Name == "Null" || base(op.Name) == "Bool"
	both = both && slices.Contains(k.Values, "true") && slices.Contains(k.Values, "false")
	all := slices.IndexFunc(k.Values, func(v string) bool { return fitsAll(op.Name, k.Name, v) })
	switch {
	case all >= 0 && missing:
		return "LIMITS NOTHING: every value fits, and a call without the key is allowed too"
	case both && missing, both && op.Name == "Null":
		return "LIMITS NOTHING: it holds with the key and without it"
	case (all >= 0 || both) && present:
		return "LIMITS NOTHING: every value fits, and every call has the key"
	case op.Name == "Null" && present && slices.Contains(k.Values, "false"):
		return "LIMITS NOTHING: every call has the key"
	case all >= 0 || both:
		return "LIMITS ALMOST NOTHING: every value fits, so a call only needs to have the key"
	case missing && op.Name == "Null":
		return "MAY LIMIT NOTHING: it holds for every call without the key, so for all of them if the key is mistyped or never sent"
	case missing:
		return "MAY LIMIT NOTHING: a call without the key is allowed too, so all of them are if the key is mistyped or never sent"
	}
	return ""
}

// globalKeys is AWS's own condition keys, which every service may send. Those
// that end in a slash are followed by the name of a tag. An unknown one is an
// error, as under an operator that matches a missing key it would limit nothing.
var globalKeys = strings.Fields(`
	aws:AssumedRoot aws:CalledVia aws:CalledViaAWSMCP aws:CalledViaFirst aws:CalledViaLast aws:ChatbotSourceArn
	aws:CurrentTime aws:Ec2InstanceSourcePrivateIPv4 aws:Ec2InstanceSourceVpc
	aws:EpochTime aws:FederatedProvider aws:MultiFactorAuthAge aws:MultiFactorAuthPresent
	aws:PrincipalAccount aws:PrincipalArn aws:PrincipalIsAWSService aws:PrincipalOrgID
	aws:PrincipalOrgPaths aws:PrincipalServiceName aws:PrincipalServiceNamesList
	aws:PrincipalTag/ aws:PrincipalType aws:Referer aws:RequestTag/ aws:RequestedRegion
	aws:ResourceAccount aws:ResourceOrgID aws:ResourceOrgPaths aws:ResourceTag/
	aws:SecureTransport aws:SignInSessionArn aws:SourceAccount aws:SourceArn
	aws:SourceIdentity aws:SourceIp aws:SourceOrgID aws:SourceOrgPaths aws:SourceVpc
	aws:SourceVpcArn aws:SourceVpce aws:TagKeys aws:TokenIssueTime aws:UserAgent
	aws:ViaAWSMCPService aws:ViaAWSService aws:VpcSourceIp aws:VpceAccount aws:VpceOrgID aws:VpceOrgPaths
	aws:userid aws:username`)

// functionKey is a key that Lambda adds to every call that a function makes with its role,
// to any service. The deploy role is never a function's.
const functionKey = "lambda:SourceFunctionArn"

// alwaysPresent is those that every call of the deploy role has, in lower case.
var alwaysPresent = lowerSet("aws:RequestedRegion", "aws:CurrentTime", "aws:EpochTime", "aws:SecureTransport",
	"aws:PrincipalArn", "aws:PrincipalAccount", "aws:PrincipalType", "aws:PrincipalIsAWSService",
	"aws:ViaAWSService", "aws:userid")

var (
	// A key is what is before the first colon (a service, or a sign-in provider's
	// address) and the rest, which can end in the name of a tag,
	// after a slash. Only there may it have a space or an equals sign, as a tag may.
	keyPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+:[A-Za-z0-9._:-]+(/[\p{L}\p{N} _.:/=+@-]*)?$`)
	// rdkTag is the name of one of rdk's own tags in a key, whatever service's.
	rdkTag = regexp.MustCompile(`(?i)/\s*rdk:`)
)

// condition checks a Condition and returns it sorted.
func (c *checker) condition(field string, n Node, untagged bool) []Operator {
	if n.Kind != Map || len(n.Pairs) == 0 {
		c.add(diag.CodePermissionBadCondition, field, field+" must hold at least one operator, got "+n.what(), `for example Condition: { StringEquals: { "aws:RequestedRegion": eu-west-1 } }, or remove it`)
		return nil
	}
	var out []Operator
	seen := map[string]bool{}
	for _, p := range n.Pairs {
		at := field + "." + p.Key
		if !c.operator(field, p.Key) {
			continue
		}
		if seen[p.Key] {
			c.add(diag.CodePermissionBadCondition, field, fmt.Sprintf("%s has %s twice", field, p.Key), "put the keys together under one")
			continue
		}
		seen[p.Key] = true
		if p.Value.Kind != Map || len(p.Value.Pairs) == 0 {
			c.add(diag.CodePermissionBadCondition, at, at+" must hold at least one condition key, got "+p.Value.what(), `for example { "aws:RequestedRegion": eu-west-1 }`)
			continue
		}
		op := Operator{Name: p.Key}
		keys := map[string]string{}
		for _, kv := range p.Value.Pairs {
			if first, dup := keys[strings.ToLower(kv.Key)]; dup {
				c.add(diag.CodePermissionBadCondition, at, fmt.Sprintf("%s has %s and %s, which are one key to IAM: only one would count", at, quote(first), quote(kv.Key)), "give the key once, with a list of values")
				continue
			}
			keys[strings.ToLower(kv.Key)] = kv.Key
			if !c.key(at, kv, untagged) {
				continue
			}
			op.Keys = append(op.Keys, Key{kv.Key, c.values(at, p.Key, kv)})
		}
		slices.SortFunc(op.Keys, func(a, b Key) int { return strings.Compare(a.Name, b.Name) })
		out = append(out, op)
	}
	slices.SortFunc(out, func(a, b Operator) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (c *checker) operator(field, name string) bool {
	b := base(name)
	_, known := operators[b]
	if known && b == "Null" {
		known = name == "Null"
	}
	// Trimming could leave a doubled beginning or ending.
	if known && !slices.Contains([]string{b, b + ifExists, forAll + b, forAny + b, forAll + b + ifExists, forAny + b + ifExists}, name) {
		known = false
	}
	if known {
		return true
	}
	hint := "IAM's operators include StringEquals, StringLike, ArnLike, NumericLessThan, Bool and Null, each exact, capital letters included"
	if best, ok := nearest(name, operatorNames()); ok {
		hint = fmt.Sprintf("did you mean %s? IAM's operators are exact, capital letters included", best)
	}
	c.add(diag.CodePermissionBadCondition, field, fmt.Sprintf("%s has the operator %s, which IAM does not have", field, quote(name)), hint)
	return false
}

func (c *checker) key(field string, kv Pair, untagged bool) bool {
	bad := func(why, hint string) bool {
		c.add(diag.CodePermissionBadCondition, field, fmt.Sprintf("%s has the key %s: %s", field, quote(kv.Key), why), hint)
		return false
	}
	switch {
	case !strings.Contains(kv.Key, ":"):
		hint := "a key is a service, a colon and a name, such as aws:RequestedRegion or sns:Protocol"
		if kv.Value.Kind == Map || refusedServices[strings.ToLower(kv.Key)] != "" || strings.EqualFold(kv.Key, "aws") {
			hint = `if the key has a colon, put it in quotes, as in "aws:RequestedRegion"`
		}
		return bad("it is not a condition key", hint)
	case strings.Contains(kv.Key, "${"):
		return bad("IAM reads no ${...} in a key", "write the key out")
	case !c.textOK(field, kv.Key):
		return false
	case !keyPattern.MatchString(kv.Key) || strings.TrimSpace(kv.Key) != kv.Key:
		return bad("it is not a condition key", "a key is a service, a colon and a name, such as aws:RequestedRegion or sns:Protocol")
	case !untagged && rdkTag.MatchString(kv.Key):
		return bad("rdk adds its own tags", "remove it: without without_tags, the statement is held to this project and environment already")
	}
	if len(kv.Key) >= 4 && strings.EqualFold(kv.Key[:4], "aws:") {
		return c.globalKey(kv.Key, bad)
	}
	return true
}

func (c *checker) globalKey(key string, bad func(why, hint string) bool) bool {
	var names []string
	for _, g := range globalKeys {
		tag, isTag := strings.CutSuffix(g, "/")
		names = append(names, tag)
		if isTag {
			if len(key) > len(g) && strings.EqualFold(key[:len(g)], g) {
				return true
			}
			if strings.EqualFold(strings.TrimSuffix(key, "/"), tag) {
				return bad("it needs the name of a tag", "for example "+g+"team")
			}
		} else if strings.EqualFold(key, g) {
			return true
		}
	}
	hint := "see AWS's list of global condition keys; one that is newer than this rdk needs a newer rdk"
	before, _, _ := strings.Cut(key, "/")
	if best, ok := nearest(before, names); ok {
		hint = "did you mean " + best + "?"
	}
	return bad("it is none of AWS's global keys", hint)
}

var (
	literalNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	digits        = regexp.MustCompile(`^[0-9]+$`)
)

// values checks a key's values and returns them sorted, each once.
func (c *checker) values(field, op string, kv Pair) []string {
	at := field + "." + kv.Key
	items := []Node{kv.Value}
	if kv.Value.Kind == List {
		items = kv.Value.Items
		if len(items) == 0 {
			c.add(diag.CodePermissionBadCondition, at, at+" has no values", "a condition with none never holds: give at least one")
		}
	}
	var out []string
	for _, v := range items {
		if c.value(at, op, kv.Key, v) {
			out = append(out, v.Text)
		}
	}
	return sortedSet(out)
}

func (c *checker) value(at, op, key string, v Node) bool {
	bad := func(why, hint string) bool {
		c.add(diag.CodePermissionBadCondition, at, fmt.Sprintf("%s has the value %s: %s", at, v.show(), why), hint)
		return false
	}
	switch v.Kind {
	case String:
	case Literal:
		if !literalNumber.MatchString(v.Text) && !strings.EqualFold(v.Text, "true") && !strings.EqualFold(v.Text, "false") {
			return bad("YAML has its own meaning for it", "put it in quotes if it is what you mean")
		}
	case Map:
		return bad("it must be one value or a list of them", quoteHint)
	default:
		return bad("it must be one value or a list of them", "put it in quotes if it is what you mean")
	}
	if v.Text == "" {
		return bad("it is empty", "write the value, or remove the key")
	}
	fam := operators[base(op)]
	if !c.textOK(at, v.Text) || !c.placeholdersOK(at, v.Text, fam == text || fam == arn) {
		return false
	}
	ok, want := true, ""
	switch fam {
	case numeric:
		ok, want = literalNumber.MatchString(v.Text), "a number, such as 10"
	case date:
		ok, want = isDate(v.Text), "a date, such as 2026-12-25T00:00:00Z"
	case boolean:
		ok, want = v.Text == "true" || v.Text == "false", "true or false"
	case binary:
		_, err := base64.StdEncoding.DecodeString(v.Text)
		ok, want = err == nil && v.Text != "", "text in base64"
	case address:
		ok, want = isAddress(v.Text), "an IP address or range, such as 10.0.0.0/8"
	case arn:
		p := splitARN(v.Text)
		ok, want = len(p) == 6 && p[0] == "arn", `an ARN with all six parts, such as "arn:aws:sqs:*:*:${prefix}-*"`
	}
	if !ok {
		return bad(base(op)+" needs "+want, "write "+want)
	}
	if fitsAll(op, key, v.Text) {
		c.add(diag.CodePermissionNoLimit, at, at+" has the value "+v.Text+", which every value fits: it limits nothing but that the key is there", "write what it must be like, or remove the key")
	}
	return true
}

func isDate(s string) bool {
	if digits.MatchString(s) { // seconds since 1970
		return true
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02"} {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}

func isAddress(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return !strings.Contains(s, "%")
	}
	_, err := netip.ParsePrefix(s)
	return err == nil
}

// tagged adds the condition on the project's tags, for a statement without a
// reason. Its keys are never the author's too (rdkTag), so the author cannot add a
// value to one, and every key of an operator must hold: a condition only narrows.
func tagged(in []Operator) []Operator {
	own := []Key{
		{"aws:ResourceTag/rdk:project", []string{phProject}},
		{"aws:ResourceTag/rdk:environment", []string{phEnvironment}},
	}
	out := []Operator{{Name: "StringEquals", Keys: own}}
	for _, op := range in {
		if op.Name == "StringEquals" {
			out[0].Keys = append(own, op.Keys...)
		} else {
			out = append(out, op)
		}
	}
	return out
}
