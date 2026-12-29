package perm

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// The placeholders that a resource and a condition's values may hold. The
// bootstrap stack fills them in for each environment.
const (
	phPrefix      = "${prefix}"
	phProject     = "${project}"
	phEnvironment = "${environment}"
	phAccount     = "${account}"
	phRegion      = "${region}"
	phPartition   = "${partition}"
	// phParameterPath begins and ends with a slash. The naming policy decides it.
	phParameterPath = "${parameter_path}"
)

// phStack stands for the bootstrap stack's name in rdk's own statement. A
// definition may not have it.
const phStack = "${stack}"

// phPublishedPath is the path of all that projects publish for each other in the environment
// (DD-43), also for rdk's own statement alone. It begins and ends with a slash.
const phPublishedPath = "${published_path}"

var placeholders = []string{phPrefix, phProject, phEnvironment, phAccount, phRegion, phPartition, phParameterPath}

var (
	bracesPattern = regexp.MustCompile(`\$\{[^{}]*\}`)
	// IAM's own variables always have a colon, or are one of three escapes, so
	// they cannot be a placeholder.
	iamVariable = regexp.MustCompile(`^\$\{([A-Za-z0-9.-]+:[^{}!$]+|\*|\?|\$)\}$`)
)

// isVariable says whether a ${...} is IAM's own.
func isVariable(s string) bool { return iamVariable.MatchString(s) }

// outputPattern is a declared output of the same definition, by its name in Terraform.
var outputPattern = regexp.MustCompile(`^\$\{outputs\.([a-z][a-z0-9_]*)\}`)

// output is the name of the output that a resource begins with, if it does.
func output(resource string) (name string, ok bool) {
	m := outputPattern.FindStringSubmatch(resource)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// OutputOf is the output that a resource of `access` begins with, and what follows it.
func OutputOf(resource string) (name, ending string, ok bool) {
	name, ok = output(resource)
	return name, outputPattern.ReplaceAllString(resource, ""), ok
}

// placeholdersOK checks every ${...} of a text. variables says whether IAM's own
// may be there.
func (c *checker) placeholdersOK(field, s string, variables bool) bool {
	bad := func(why, hint string) bool {
		c.add(diag.CodePermissionBadPlaceholder, field, fmt.Sprintf("%s has %s: %s", field, quote(s), why), hint)
		return false
	}
	valid := "the placeholders are " + strings.Join(placeholders, ", ")
	rest := s
	for {
		at := strings.Index(rest, "${")
		if at < 0 {
			return true
		}
		if at > 0 && rest[at-1] == '$' {
			return bad("$${ is not an escape here", valid)
		}
		loc := bracesPattern.FindStringIndex(rest[at:])
		if loc == nil || loc[0] != 0 {
			return bad("a ${ is not closed", valid)
		}
		token := rest[at : at+loc[1]]
		rest = rest[at+loc[1]:]
		switch {
		case isVariable(token):
			if !variables {
				return bad(token+" is an IAM variable, which IAM reads only in a resource and in conditions with a string or ARN operator", "write the value")
			}
		case outputPattern.MatchString(token):
			hint := `write the names by hand, as in "arn:aws:sns:*:*:${prefix}-*"`
			if c.rules.access {
				hint = `an output can only stand at the start of a Resource, as in "${outputs.table_arn}/index/*"; otherwise ` + hint
			}
			return bad(token+" is not a placeholder here: the administrator could not see what it stands for", hint)
		case !slices.Contains(placeholders, token):
			return bad(token+" is not a placeholder", valid+"; IAM's own variables, such as ${aws:PrincipalTag/team}, have a colon")
		case token == phPrefix && rest != "" && !strings.ContainsRune("-/:", rune(rest[0])):
			return bad(phPrefix+" must be followed by a dash, a slash, a colon or nothing: otherwise it also fits another environment's names", `write "${prefix}-*"`)
		}
	}
}

// splitARN splits an ARN into its six parts. A colon in a ${...} is not one that
// splits. It returns fewer than six parts for what is not an ARN.
func splitARN(s string) []string {
	masked := bracesPattern.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat("_", len(m)) })
	var parts []string
	from := 0
	for i := 0; i < len(masked) && len(parts) < 5; i++ {
		if masked[i] == ':' {
			parts = append(parts, s[from:i])
			from = i + 1
		}
	}
	return append(parts, s[from:])
}

var partitions = []string{"aws", "aws-cn", "aws-eusc", "aws-iso", "aws-iso-b", "aws-iso-e", "aws-iso-f", "aws-us-gov"}

var (
	regionPattern  = regexp.MustCompile(`^(\$\{region\}|[a-z0-9*?-]*)$`)
	accountPattern = regexp.MustCompile(`^(\$\{account\}|[0-9*?]*|aws)$`)
)

// visible refuses, in any text that people are shown, what they could not see or
// what would change how the rest looks, and what CloudFormation would replace.
func (c *checker) visible(field, s string) bool {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r) || r == 0x2800 ||
			unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point, unicode.Bidi_Control)
	}) {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s must be one line with no control, invisible or bidirectional character, got %+q", field, s), "write it again on one line")
		return false
	}
	if strings.Contains(s, "  ") {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has two spaces together, which could make it look like another line to the person who approves it: %s", field, quote(s)), "write one")
		return false
	}
	if strings.Contains(s, "{{") {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has {{, with which CloudFormation reads a secret into a template: %s", field, quote(s)), "remove it")
		return false
	}
	return true
}

// textOK is visible for a text that goes into the policy, where IAM takes only
// Latin letters and symbols.
func (c *checker) textOK(field, s string) bool {
	if !c.visible(field, s) {
		return false
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r > 0xff }) {
		c.add(diag.CodePermissionBadStatement, field, fmt.Sprintf("%s has a character that IAM does not take: %+q", field, s), "write it with Latin letters")
		return false
	}
	return true
}

func (c *checker) resources(field string, n Node, untagged bool) []string {
	var out []string
	for _, r := range c.texts(field, n) {
		if c.resource(field, r, untagged) {
			out = append(out, r)
		}
	}
	return sortedSet(out)
}

func (c *checker) resource(field, r string, untagged bool) bool {
	bad := func(why, hint string) bool {
		c.add(diag.CodePermissionBadResource, field, fmt.Sprintf("%s has %s: %s", field, quote(r), why), hint)
		return false
	}
	if r == "*" {
		return true
	}
	if !c.textOK(field, r) {
		return false
	}
	if _, ok := output(r); ok && c.rules.access {
		if untagged {
			c.add(diag.CodePermissionBadPlaceholder, field, fmt.Sprintf("%s has %s with without_tags: the administrator could not see what it stands for, and nothing would hold it", field, quote(r)), `write the ARN by hand, as in "arn:aws:dynamodb:${region}:${account}:table/${prefix}-*", or remove without_tags`)
			return false
		}
		ending := outputPattern.ReplaceAllString(r, "")
		if strings.Contains(ending, " ") {
			return bad("an ARN has no space", `write the output and what follows, as in "${outputs.table_arn}/index/*"`)
		}
		return c.placeholdersOK(field, ending, true)
	}
	if !c.placeholdersOK(field, r, true) {
		return false
	}
	p := splitARN(r)
	const example = `an ARN is arn:partition:service:region:account:resource, such as "arn:aws:sqs:*:*:${prefix}-*"`
	switch {
	case len(p) != 6 || p[0] != "arn" || p[5] == "" || strings.Contains(r, " "):
		return bad("it is not an ARN or \"*\"", example)
	case p[1] != phPartition && !slices.Contains(partitions, p[1]):
		return bad("the partition "+quote(p[1])+" is not one of AWS's", "write arn:aws:, or arn:${partition}: if the environments are in different ones")
	case !servicePattern.MatchString(p[2]):
		return bad("the service must be written out, in lower case", example)
	case !regionPattern.MatchString(p[3]):
		return bad("the region must be a region, *, ${region} or nothing", example)
	case !accountPattern.MatchString(p[4]):
		return bad("the account must be *, ${account} or nothing, or a number", example)
	case p[2] == "apigateway" && strings.HasPrefix(p[5], "/tags"):
		return bad("rdk adds this one", "remove it: an API's tags may be changed when a statement allows changes to the API")
	}
	return true
}

// Limit is what holds a statement, from the most to the least.
type Limit int

const (
	TagsAndNames Limit = iota // this project's tags and names
	Tags                      // this project's tags
	Names                     // names that fit, whoever owns them
	Unlimited                 // nothing: it reaches past the project
)

func (l Limit) String() string {
	return [...]string{"this project's tags and names", "this project's tags", "names that fit, whoever owns them", "reaches past this project"}[l]
}

// oneSort is the beginning of most names in an ARN: the sort of thing, as in table/ or
// alarm:. More than that could be the name of a parent, as in rule/<bus>/.
var oneSort = regexp.MustCompile(`^/?[^/:*?$]+[/:]$`)

// sortless are services whose ARNs, or some of them, begin with a name and not with a
// sort, so that whatever is before a / or : there is a parent.
var sortless = lowerSet("aws-marketplace", "codecommit", "codepipeline", "execute-api", "mapcredits", "neptune-db", "s3", "servicequotas", "sns", "sqs", "ssm-sap")

// longSorts is what else may come before a name, by service: a sort of two words, or
// a name that is itself a path. (From AWS's service reference.)
var longSorts = map[string]*regexp.Regexp{
	"codepipeline":         regexp.MustCompile(`^webhook:$`),
	"ecr":                  regexp.MustCompile(`^repository/[^:*?$]+/$`),
	"elasticloadbalancing": regexp.MustCompile(`^(loadbalancer|listener|listener-rule)/(app|net|gwy)/$`),
	"kms":                  regexp.MustCompile(`^alias/[^:*?$]+/$`),
	"logs":                 regexp.MustCompile(`^log-group:[^:*?$]+/$`),
	"scheduler":            regexp.MustCompile(`^schedule/default/$`),
	"secretsmanager":       regexp.MustCompile(`^secret:[^:*?$]+/$`),
	"ssm":                  regexp.MustCompile(`^parameter/[^:*?$]+/$`),
	"wafv2":                regexp.MustCompile(`^(regional|global)/[a-z]+/$`),
}

// named says whether a resource is held to this environment's names: its name starts
// with them. The name of a thing inside another project's (a rule on its event bus,
// a stream in its log group) does not count. Where rdk cannot tell, it says no.
func named(r string) bool {
	if r == "*" {
		return false
	}
	p := splitARN(r)
	if p[2] == "ssm" && strings.HasPrefix(p[5], ownParameters) {
		return true
	}
	before, _, ok := strings.Cut(p[5], phPrefix)
	switch {
	case !ok:
		return false
	case before == "":
		return true
	case longSorts[p[2]] != nil && longSorts[p[2]].MatchString(before):
		return true
	}
	return !sortless[p[2]] && oneSort.MatchString(before)
}

// noColons are services whose names cannot have a colon, so that a name after a * in
// the region or account still holds. (Rule names are the ones that count for events.)
var noColons = lowerSet("sqs", "events")

// runsOn says whether a resource's region or account has a wildcard that can run on
// into the name. IAM matches an ARN as one text: with alarm:${prefix}-* after *:*, the
// deploy role made and changed alarms called other:alarm:<prefix>-x (measured).
func runsOn(r string) bool {
	p := splitARN(r)
	return len(p) == 6 && strings.ContainsAny(p[3]+p[4], "*?")
}

// LooseNames says that the statement has this environment's names, and that a
// wildcard in the region or account makes them no limit.
func (s Statement) LooseNames() bool {
	return slices.ContainsFunc(s.Resources, func(r string) bool {
		return named(r) && runsOn(r) && (s.Untagged || !noColons[splitARN(r)[2]])
	})
}

// Limit works out what holds the statement: that of its weakest resource. Names do
// not hold it if a wildcard before them can run on into the name.
func (s Statement) Limit() Limit {
	limit := TagsAndNames
	if s.Untagged {
		limit = Names
	}
	for _, r := range s.Resources {
		if !named(r) || runsOn(r) && (s.Untagged || !noColons[splitARN(r)[2]]) {
			return limit + 1
		}
	}
	return limit
}

// Place is one environment of a deployment, for Check.
type Place struct {
	Environment string
	Deployment  string // names the deployment in a message
	Partition   string
}

// Check compares statements with where the project is deployed: an ARN of one
// partition in another never matches, and a name written out means the same thing
// in every environment.
func Check(statements []Statement, project string, places []Place) []Problem {
	c := &checker{}
	names := map[string]bool{}
	for _, p := range places {
		names[project+"-"+p.Environment+"-"] = true
	}
	for _, s := range statements {
		check := func(field, text string, arn bool) {
			if arn && strings.HasPrefix(text, "arn:") {
				if p := splitARN(text); len(p) == 6 && slices.Contains(partitions, p[1]) {
					for _, place := range places {
						if place.Partition != "" && place.Partition != p[1] {
							c.add(diag.CodePermissionPartition, field, fmt.Sprintf("%s has %s, and the environment %s of %s is in the partition %s", field, quote(text), place.Environment, place.Deployment, place.Partition), "write arn:${partition}: in its place")
							break
						}
					}
				}
			}
			for _, name := range slices.Sorted(maps.Keys(names)) {
				if strings.Contains(text, name) {
					c.add(diag.CodePermissionNameWrittenOut, field, fmt.Sprintf("%s has %s, which is the same name in every environment", field, quote(text)), "write ${prefix}- in place of "+name)
				}
			}
		}
		for _, r := range s.Resources {
			check(s.field+".Resource", r, true)
		}
		for _, op := range s.Condition {
			for _, k := range op.Keys {
				for _, v := range k.Values {
					check(s.field+".Condition."+op.Name, v, true)
				}
			}
		}
	}
	return c.problems
}

func lowerSet(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[strings.ToLower(n)] = true
	}
	return out
}
