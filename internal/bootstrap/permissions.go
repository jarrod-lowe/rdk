package bootstrap

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// PermissionsFile is what the definitions ask the deployment to be allowed, for
// bootstrap.sh to show the person who approves it and for the pipeline to have
// AWS check. It is written only if they ask for something.
const PermissionsFile = Dir + "/permissions.json"

// permissionsOutput begins the name of each stack output that lists the ids of the
// deployed statements. An output holds 1,024 characters, so there may be several.
const permissionsOutput = "Permissions"

const maxOutput = 1024

// MaxTemplate is the longest template that CloudFormation takes in the call itself.
// A longer one would have to be put in a bucket first, which bootstrap.sh does not.
const MaxTemplate = 51200

// RolesTemplate is this repository's roles.yaml: the one every repository has and,
// when definitions ask for permissions, a managed policy with them, and when they
// declare access, more statements in the boundary. Without any it
// is the same, byte for byte, so nothing changes for a project that has none.
func RolesTemplate(policy perm.Policy) ([]byte, error) {
	source, err := rolesSource(policy)
	if err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(source, []byte(templateHashPlaceholder), []byte(hashOf(source))), nil
}

// RolesTemplateSHA256 identifies the roles template. The generated
// roles.yaml carries it as the TemplateSha256 output, and the pipeline's
// bootstrap check compares it with the deployed stack's, which survives
// CloudFormation's re-serialisation of the template where a text comparison
// would not.
func RolesTemplateSHA256(policy perm.Policy) (string, error) {
	source, err := rolesSource(policy)
	return hashOf(source), err
}

// BaseTemplateSHA256 identifies what every repository's roles.yaml has: the template
// without permissions or access. One with either carries it as the BaseSha256 output, so
// that the pipeline can tell whether the rest is out of date while the permissions
// differ.
func BaseTemplateSHA256() string { return hashOf(narrow(rolesTemplate)) }

// The places in roles.yaml where a repository's own part goes. A test checks that
// each is there once, or for everyParameter twice.
const (
	beforeBoundary  = "\n  Boundary:\n    Type: AWS::IAM::ManagedPolicy\n"
	boundaryDepends = "    DependsOn:\n      - PlanRole\n      - ApplyRole\n"
	// afterBoundary is what follows the boundary's last statement.
	afterBoundary = "\n\nOutputs:\n"
	// afterRead is what follows the last statement of the policy that both roles have.
	afterRead = "\n  PlanRole:\n"
	// everyParameter is the denial in each role of reading any parameter that is not published.
	// Its last line goes when a path is opened, as an Allow cannot undo it, and a denial of all
	// others comes, in the policy that both have.
	everyParameter  = parameterDenial + "                  - ssm:GetParameter\n"
	parameterDenial = "              - Sid: NeverReadUnpublished\n                Effect: Deny\n                Action:\n"
	// onlyToOurs, the services that rdk's kinds give a role to, goes from PassOwnRoles when there are permissions: whichever service a
	// module gives a role to, making the thing that uses it takes a statement that an
	// administrator approved. The role has the boundary as before.
	onlyToOurs = "                Condition:\n                  StringEquals:\n                    iam:PassedToService: [appsync.amazonaws.com, events.amazonaws.com, lambda.amazonaws.com, scheduler.amazonaws.com]\n"
)

// BoundaryOwn is the length of the boundary's own statements, as IAM counts it, in the
// environment with the longest names. A test counts them.
const BoundaryOwn = 4421

// BoundarySize is the length of the boundary with the access, in that environment.
func BoundarySize(access perm.Access) (int, error) {
	n := BoundaryOwn
	for _, s := range access.Statements() {
		text, err := s.JSON(perm.Longest.Fill)
		if err != nil {
			return 0, err
		}
		n += len(",") + utf8.RuneCount(text)
	}
	return n, nil
}

// ReadOwn is the length of the statements that every repository's read policy has, as
// IAM counts it, in the environment with the longest names. A test counts them.
const ReadOwn = 5096

// ReadSize is the length of the read policy with what the permissions add to it.
func ReadSize(policy perm.Policy) (int, error) {
	n := ReadOwn
	for _, s := range policy.Reads() {
		text, err := s.JSON(perm.Longest.Fill)
		if err != nil {
			return 0, err
		}
		n += len(",") + utf8.RuneCount(text)
	}
	return n, nil
}

// listHashComment is before the SHA-256 of permissions.json in roles.yaml, by which
// bootstrap.sh knows that what it shows was made with the template.
const listHashComment = "The SHA-256 of ../permissions.json, which bootstrap.sh shows: "

// narrow indents a template by one space for each level, and not by two, and a list no more than its key. That
// changes nothing of what it says, and takes about a seventh off its size, of which CloudFormation has a limit
// (MaxTemplate). bootstrap.sh finds the outputs by their one space. It is for rdk's own YAML, which has no text over
// several lines: a test compares what both say.
func narrow(template []byte) []byte {
	const kept = 0 // the parts of the template, such as Resources
	// The levels that a line is in: how far each was indented, and how far it is now.
	type level struct{ was, is int }
	var levels []level
	lines := strings.SplitAfter(string(template), "\n")
	for i, line := range lines {
		text := strings.TrimLeft(line, " ")
		was := len(line) - len(text)
		if was <= kept || strings.TrimSpace(text) == "" {
			levels = levels[:0]
			continue
		}
		for len(levels) > 0 && levels[len(levels)-1].was > was {
			levels = levels[:len(levels)-1]
		}
		if len(levels) == 0 {
			levels = append(levels, level{kept, kept})
		}
		item := strings.HasPrefix(text, "- ")
		if last := levels[len(levels)-1]; last.was < was {
			is := last.is + 1
			if item && last.was > kept {
				is = last.is // YAML lets a list start right under its key.
			}
			levels = append(levels, level{was, is})
		}
		is := levels[len(levels)-1].is
		lines[i] = strings.Repeat(" ", is) + text
		if item {
			// What follows the dash is a level too, and its other lines are under it.
			levels = append(levels, level{was + 2, is + 2})
		}
	}
	return []byte(strings.Join(lines, ""))
}

// rolesSource is the roles template before its hash is in it.
func rolesSource(policy perm.Policy) ([]byte, error) {
	source, err := wideRoles(policy)
	return narrow(source), err
}

// wideRoles is rolesSource, with the indentation of rdk's own copy.
func wideRoles(policy perm.Policy) ([]byte, error) {
	if policy.Empty() {
		return rolesTemplate, nil
	}
	text := string(rolesTemplate)
	for _, at := range []string{beforeBoundary, boundaryDepends, afterBoundary, onlyToOurs, afterRead} {
		if strings.Count(text, at) != 1 {
			return nil, fmt.Errorf("bootstrap: roles.yaml does not have %q once", at)
		}
	}
	if strings.Count(text, everyParameter) != 2 {
		return nil, fmt.Errorf("bootstrap: roles.yaml does not have %q once for each role", everyParameter)
	}
	if len(policy.Grants) > 0 {
		own, err := permissionsPolicy(policy)
		if err != nil {
			return nil, err
		}
		text = strings.Replace(text, beforeBoundary, own+beforeBoundary, 1)
		text = strings.Replace(text, onlyToOurs, "", 1)
		reads := "          # What this repository's definitions add, by their permissions. Both roles have it.\n"
		for _, s := range policy.Reads() {
			statement, err := s.Template("          ")
			if err != nil {
				return nil, err
			}
			reads += "          # " + s.Why + "\n" + statement
		}
		text = strings.Replace(text, afterRead, reads+afterRead, 1)
		if policy.OpensParameters() {
			text = strings.ReplaceAll(text, everyParameter, parameterDenial)
		}
		text = strings.Replace(text, boundaryDepends, boundaryDepends+"      - "+perm.PolicyName+"\n", 1)
	}
	if !policy.Access.Empty() {
		added := "\n          # What this repository's definitions declare in their access. Any role of the\n" +
			"          # environment may be given it. ../permissions.json has who declares it.\n"
		for _, s := range policy.Access.Statements() {
			if s.Grant == nil {
				added += "          # " + s.Why + "\n"
			}
			statement, err := s.Template("          ")
			if err != nil {
				return nil, err
			}
			added += statement
		}
		text = strings.Replace(text, afterBoundary, strings.TrimSuffix(added, "\n")+afterBoundary, 1)
	}
	list, err := permissionsFile(policy)
	if err != nil {
		return nil, err
	}
	text += "  # " + listHashComment + hashOf(list) + "\n"
	what := "the statements of " + perm.PolicyName + " ask for"
	switch {
	case len(policy.Grants) == 0:
		what = "the statements that begin with Access give, in the boundary"
	case !policy.Access.Empty():
		what += ",\n  # and what those that begin with Access give, in the boundary"
	}
	text += "  # What " + what + ". Each is a\n" +
		"  # service and a SHA-256, by which bootstrap.sh and the pipeline know it.\n"
	text += "  # TemplateSha256 of this template without the permissions, by which the pipeline knows\n" +
		"  # whether the rest is out of date while they differ.\n" +
		"  BaseSha256:\n    Value: \"" + BaseTemplateSHA256() + "\"\n"
	for i, ids := range outputs(policy.IDs()) {
		text += fmt.Sprintf("  %s%d:\n    Value: %s\n", permissionsOutput, i+1, ids)
	}
	return []byte(text), nil
}

// permissionsPolicy is the resource with the deploy role's own policy.
func permissionsPolicy(policy perm.Policy) (string, error) {
	var b strings.Builder
	b.WriteString(`
  # What this repository's own Terraform needs, from the permissions in its
  # definitions. It is a policy of its own so that the roles above are the same in
  # every repository. CloudFormation makes its name, which KeepPermissions relies on.
  ` + perm.PolicyName + `:
    Type: AWS::IAM::ManagedPolicy
    Properties:
      Description: What the raw Terraform of this repository needs. Generated by rdk.
      Roles:
        - !Ref ApplyRole
      PolicyDocument:
        Version: "2012-10-17"
        Statement:
`)
	for _, s := range policy.Statements() {
		if s.Grant == nil {
			b.WriteString("          # " + s.Why + "\n")
		} else {
			for _, a := range s.Grant.Askers {
				b.WriteString("          # " + asker(a) + "\n")
			}
		}
		text, err := s.Template("          ")
		if err != nil {
			return "", err
		}
		b.WriteString(text)
	}
	return b.String(), nil
}

// outputs joins ids with spaces into as few texts as fit an output each.
func outputs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if n := len(out); n > 0 && len(out[n-1])+1+len(id) <= maxOutput {
			out[n-1] += " " + id
		} else {
			out = append(out, id)
		}
	}
	return out
}

// asker is who asks for a statement and why, on one line. Its text was checked to
// be one line of visible characters.
func asker(a perm.Asker) string {
	s := a.Definition
	if a.Label != "" {
		s += " (" + a.Label + ")"
	}
	if a.Reason != "" {
		s += ": " + a.Reason
	}
	return s
}

// permissionsDoc is permissions.json. Texts have the placeholders, which the reader
// fills in for one environment.
type permissionsDoc struct {
	Grants []grantDoc `json:"grants"`
	// About says more of a group.
	About map[string]string `json:"about,omitempty"`
	// Added says what rdk adds to the policy and the boundary for itself.
	Added []string `json:"added,omitempty"`
	// Policy is the deploy role's, and Boundary what the access adds to the boundary.
	// Each is there if it has a statement.
	Policy   json.RawMessage `json:"policy,omitempty"`
	Boundary json.RawMessage `json:"boundary,omitempty"`
	// Reads is what the policy of both deploy roles gets. AWS is not asked to check it, as
	// it would report the calls that a service does not have, such as sqs:Describe*.
	Reads json.RawMessage `json:"reads,omitempty"`
}

type grantDoc struct {
	ID    string   `json:"id"`
	Was   string   `json:"was,omitempty"` // the id that an older rdk gave it
	Label string   `json:"label"`         // what people see of the id
	Group string   `json:"group"`
	Lines []string `json:"lines"`
}

// The groups that the approver sees, what reaches furthest first.
var groups = []string{
	"REACHES, OR MAY REACH, PAST THIS PROJECT",
	"THIS PROJECT'S TAGS",
	"THIS PROJECT'S TAGS AND NAMES",
	"WHAT ANY ROLE DEPLOYED IN THIS ENVIRONMENT MAY BE GIVEN, FROM NOW ON",
}

// accessGroup is the last of them, which is not about the deploy role.
const accessGroup = 3

const aboutAccess = "Later merges can use this without asking you: for other functions, or for a role that someone outside this account may use."

func groupOf(g perm.Grant) int {
	switch {
	case g.Reaches():
		return 0
	case g.Limit == perm.Tags:
		return 1
	}
	return 2
}

func permissionsJSON(policy perm.Policy) (permissionsDoc, error) {
	doc := permissionsDoc{About: map[string]string{}}
	if len(policy.Grants) > 0 {
		if err := deployRole(&doc, policy); err != nil {
			return doc, err
		}
	}
	if !policy.Access.Empty() {
		statements := policy.Access.Statements()
		for _, s := range statements {
			if s.Grant == nil {
				doc.Added = append(doc.Added, "In the boundary, "+s.Sid+": "+s.Why)
			}
		}
		text, err := perm.Document(statements, func(s string) string { return s })
		if err != nil {
			return doc, err
		}
		doc.Boundary = text
		doc.About[groups[accessGroup]] = aboutAccess
		if slices.ContainsFunc(policy.Access.Grants, perm.Grant.Reaches) {
			doc.About[groups[accessGroup]] += " " + aboutReach
		}
		for _, g := range policy.Access.Grants {
			doc.Grants = append(doc.Grants, grantDoc{ID: g.ID, Label: perm.Short(g.ID), Group: groups[accessGroup], Lines: accessLines(g)})
		}
	}
	return doc, nil
}

// deployRole puts the deploy role's part into the document.
func deployRole(doc *permissionsDoc, policy perm.Policy) error {
	statements := policy.Statements()
	for _, s := range statements {
		if s.Grant == nil {
			doc.Added = append(doc.Added, s.Sid+": "+s.Why)
		}
	}
	doc.Added = append(doc.Added, "PassOwnRoles: The apply role may give this environment's own roles, with the boundary, to any AWS service and not only to Lambda.")
	reads := policy.Reads()
	for _, s := range reads {
		doc.Added = append(doc.Added, s.Sid+": "+s.Why)
	}
	text, err := perm.Document(statements, func(s string) string { return s })
	if err != nil {
		return err
	}
	doc.Policy = text
	if doc.Reads, err = perm.Document(reads, func(s string) string { return s }); err != nil {
		return err
	}
	grants := slices.Clone(policy.Grants)
	slices.SortStableFunc(grants, func(a, b perm.Grant) int { return cmp.Compare(groupOf(a), groupOf(b)) })
	for _, g := range grants {
		doc.Grants = append(doc.Grants, grantDoc{ID: g.ID, Was: g.Was, Label: perm.Short(g.ID), Group: groups[groupOf(g)], Lines: grantLines(g)})
	}
	if grants[0].Reaches() {
		doc.About[groups[0]] = aboutReach
	}
	return nil
}

// grantLines says in full what a statement allows, on what, when, and who asks. Each
// line begins with rdk's words, and what the author wrote is in quotes, but for
// actions and ARNs, which have no spaces.
func grantLines(g perm.Grant) []string {
	s := g.Statement
	lines := []string{actionsLine(g)}
	for i, r := range s.Resources {
		on := "on "
		if i > 0 {
			on = "and on "
		}
		lines = append(lines, on+r)
	}
	lines = append(lines, conditionLines(s)...)
	lines = append(lines, limitLines(g)...)
	for _, a := range g.Askers {
		line := "for " + a.Definition
		if a.Label != "" {
			line += " (" + a.Label + ")"
		}
		if a.Reason != "" {
			line += ": " + strconv.Quote(a.Reason)
		}
		lines = append(lines, line)
	}
	return lines
}

// notLimited is on each statement that nothing holds, and aboutReach, the one warning, once
// above its group. rdk has no list of the actions it is true of: none could be complete.
const (
	notLimited = "NOT LIMITED TO THIS PROJECT"
	aboutReach = "Where an entry says " + notLimited + ", or that it may reach past this project: anyone who can merge here may be able to use it on other projects' things in this account, without asking you again. If it can run code, change code or give credentials, they may get the rights of anything else in the account, an administrator's included. If it can set tags, they can mark other projects' things as this project's, and then every other line here reaches those too."
)

// limitLines says what does not hold a statement, or may not.
func limitLines(g perm.Grant) []string {
	var lines []string
	for _, on := range g.Opens {
		lines = append(lines, "lets a stage be added to "+on)
	}
	switch {
	case g.Limit == perm.Unlimited:
		lines = append(lines, notLimited)
	case g.Limit == perm.Names:
		lines = append(lines, "may reach past this project: its tags are not required, and another project's names can fit too")
	case g.Reaches():
		lines = append(lines, "may reach past this project: rdk has not tried whether the tags hold this")
	}
	if g.Reaches() && g.Statement.LooseNames() {
		lines = append(lines, "the name may be no limit after a * for the region or account")
	}
	return lines
}

func actionsLine(g perm.Grant) string {
	tried := "tried by rdk"
	if !g.Tried {
		tried = "NOT tried by rdk"
	}
	return strings.Join(g.Statement.Actions, ", ") + "   (" + tried + ")"
}

func conditionLines(s perm.Statement) []string {
	var lines []string
	for _, op := range s.Condition {
		for _, k := range op.Keys {
			var values []string
			for _, v := range k.Values {
				values = append(values, strconv.Quote(v))
			}
			lines = append(lines, "only if "+op.Name+" "+strconv.Quote(k.Name)+" = "+strings.Join(values, " or "))
			if w := op.Weakness(k); w != "" {
				lines = append(lines, "THE CONDITION ABOVE "+w)
			}
		}
	}
	return lines
}

// accessLines is as grantLines, for an entry of the boundary.
func accessLines(g perm.Grant) []string {
	s := g.Statement
	lines := []string{actionsLine(g)}
	const tags = "this project's and environment's tags"
	if !s.Untagged && slices.Equal(s.Resources, []string{"*"}) {
		lines = append(lines, "on anything with "+tags)
	} else {
		on := "on "
		for _, r := range s.Resources {
			lines = append(lines, on+r)
			on = "and on "
		}
		if !s.Untagged {
			lines = append(lines, "only if it has "+tags)
		}
	}
	lines = append(lines, conditionLines(s)...)
	lines = append(lines, limitLines(g)...)
	for _, a := range g.Askers {
		who := a.Definition + ", " + a.Profile
		if a.Label != "" {
			who += " (" + a.Label + ")"
		}
		lines = append(lines, "for "+who+": "+strconv.Quote(a.Description))
		if a.Reason != "" {
			lines = append(lines, "without the tags, because: "+strconv.Quote(a.Reason))
		}
	}
	return lines
}

// permissionsFile is the text of permissions.json.
func permissionsFile(policy perm.Policy) ([]byte, error) {
	doc, err := permissionsJSON(policy)
	if err != nil {
		return nil, err
	}
	return repofs.EncodeJSON(doc)
}

// addPermissions writes permissions.json, and returns the README's section, if the
// definitions ask for anything.
func addPermissions(set *repofs.FileSet, policy perm.Policy) (section string, err error) {
	if policy.Empty() {
		return "", nil
	}
	doc, err := permissionsJSON(policy)
	if err != nil {
		return "", err
	}
	if err := set.JSON(repofs.Managed(PermissionsFile), doc); err != nil {
		return "", err
	}
	return permissionsReadme(doc)
}

// readmeWidth is where a line of the README's list is folded. A page scrolls sideways
// for a longer one, so its end would be easy to miss. foldMark begins what follows,
// here and in bootstrap.sh, so that no part of a line looks like another line.
const (
	readmeWidth = 100
	foldMark    = "        | "
)

func fold(line string) string {
	var out strings.Builder
	rest := []rune(line)
	mark := ""
	for {
		room := readmeWidth - len(mark)
		out.WriteString(mark)
		if len(rest) <= room {
			out.WriteString(string(rest))
			return out.String()
		}
		cut, next := room, room
		for i := room; i > room/2; i-- {
			if rest[i] == ' ' {
				cut, next = i, i+1
				break
			}
		}
		out.WriteString(string(rest[:cut]) + "\n")
		rest, mark = rest[next:], foldMark
	}
}

const accessReadme = `
### Taking access away

**If the boundary loses something that a role still needs, nothing reports it.** The function's
calls are refused, and an event source mapping stops without an error of its own: it still says
that it is enabled. So before an entry whose name begins with ` + "`Access`" + ` goes, the script reads the
deployed roles that have the boundary:

- If one has a statement that rdk wrote for the entry, the script stops, names the roles, and
  changes nothing. No option passes this. If this branch is behind the main branch, and only
  lacks what that has, merge the main branch into this one. If this branch removes the entry,
  that does not help: if nothing is new, merge the removal, let it deploy to
  every environment in this account, and run the script then.
- If something is new as well, no deployment runs until the roles have it, so the removal
  cannot be deployed first. Declare the old statement again beside the new one, as below.
- A role that is left from a destroy that failed keeps the script stopped, and no deployment
  changes it: an administrator must delete it.
- If one has another policy that may need the entry, such as one that a module writes itself, the
  script names it before it asks.

If you deploy in another way, look for this yourself.
A statement that is changed is a new entry and one that goes. So is one removal and one
addition, in one pull request, or in two while an environment such as production still waits
for the first. The way is the same for all:

1. Keep the old statement beside the new one. If its definition is gone, put it in the ` + "`access`" + ` of
   one that remains, in a profile that nothing connects to: the same action and condition, with
   ` + "`Resource: \"*\"`" + ` where the old one named an output. That is the same entry.
2. Run the script, merge, and deploy to every environment in this account.
3. Remove the old statement in another pull request, merge it, and deploy that everywhere too.
4. Run the script from the main branch.
`

// permissionsReadme is for the person who approves, whichever way they deploy. The
// author's text is only inside fences, on lines that begin with rdk's own.
func permissionsReadme(doc permissionsDoc) (string, error) {
	var b strings.Builder
	b.WriteString("\n## What this repository's own Terraform may do\n\n")
	if doc.Policy != nil {
		b.WriteString("Definitions of `kind: terraform` ask for the permissions below, beyond what every\n" +
			"repository's apply role has. They are the policy `" + perm.PolicyName + "` in `roles.yaml`.\n" +
			"**Each also lets both roles read,** and any branch can use the plan role: every `BatchGet`,\n" +
			"`Describe`, `Get` and `List` call of each service that a statement names, and the plain parameters\n" +
			"in a path that it opens. Mostly those calls return settings. **It includes whatever else they\n" +
			"return,** such as a key or a password in a setting, unless rdk denies it. rdk denies the calls\n" +
			"that it knows to return what is stored. Both are in `ReadPolicy`, and at the end of the list below.\n")
	}
	if doc.Boundary != nil {
		b.WriteString("Definitions of `kind: terraform` declare the access under \"" + groups[accessGroup] + "\".\n" +
			"The apply role does not get it: it goes in the permissions boundary, `Boundary` in `roles.yaml`,\n" +
			"which is the most that a function's role, or any other that a deployment makes, can be given.\n")
	}
	b.WriteString(`**Deploying the roles stack is what allows them**, so read them first. They are
the same in every environment, with that environment's values for the ` + "`${...}`" + ` names.
"Tried by rdk" means that the limit was tested in AWS for that service. A line that begins with
` + "`|`" + ` goes on from the one above.

` + "```text\n")
	group := ""
	for _, g := range doc.Grants {
		if g.Group != group {
			if group != "" {
				b.WriteString("\n")
			}
			group = g.Group
			b.WriteString(group + "\n")
			if about := doc.About[group]; about != "" {
				b.WriteString(fold("  "+about) + "\n")
			}
		}
		b.WriteString(fold("  "+g.Label+"  "+g.Lines[0]) + "\n")
		for _, line := range g.Lines[1:] {
			b.WriteString(fold("      "+line) + "\n")
		}
	}
	if len(doc.Added) > 0 {
		b.WriteString("\nRDK ADDS\n")
	}
	for _, line := range doc.Added {
		b.WriteString(fold("  "+line) + "\n")
	}
	b.WriteString("```\n")
	for _, p := range []struct {
		title string
		text  json.RawMessage
	}{{"The whole policy:", doc.Policy}, {"What the boundary gets:", doc.Boundary}, {"What the policy of both roles gets:", doc.Reads}} {
		if p.text == nil {
			continue
		}
		var policy bytes.Buffer
		if err := json.Indent(&policy, p.text, "", "  "); err != nil {
			return "", err
		}
		b.WriteString("\n" + p.title + "\n\n```json\n" + policy.String() + "\n```\n")
	}
	b.WriteString(`
The script shows what differs from the deployed stack, has AWS look for mistakes in
the policy (a free check), and asks before it deploys. Without a terminal it stops
unless given ` + "`--allow-new`" + `, or ` + "`--allow-removal`" + ` for what is no longer asked for. If you
deploy in another way, compare the stack's outputs ` + "`Permissions1`" + ` and on, which list
what is there.

Nothing in this directory proves itself: a branch can change these files, the scripts and
the pipeline together. **Before you approve, run ` + "`rdk apply`" + ` on the branch with your own copy of
rdk,** see that ` + "`git status`" + ` (or, where git changes line endings, ` + "`git diff`" + `) shows no
change, and read what the branch changes. The pipeline's check job does the same
comparison, but not for a development build of rdk.

### To add a permission

Deploy the roles from the pull request's branch, then merge. An apply stops, before
Terraform runs, while one is missing. IAM takes a few minutes to use a changed policy, and
the apply job waits for it.

### To remove one

Merge first, and let the apply destroy what used it, in every environment in this account.
Then deploy the roles from the main branch. The other way round, the apply cannot destroy it.
bootstrap.sh does all of the account's environments at once, so wait for the last, such as a
production that waits for a reviewer.

### To add and remove

Make two pull requests:

1. In the first, add the new statements and keep the old ones. If it deletes the definition
   that has the old ones, put them in the ` + "`" + `permissions` + "`" + ` of one that remains, or, for those
   whose name begins with ` + "`Access`" + `, in its ` + "`access`" + `.
2. Run bootstrap.sh from its branch, then merge it.
3. In the second, remove the old statements. Merge it, and wait for the apply to destroy
   what used them, in every environment in this account.
4. Then run bootstrap.sh from the main branch.

A statement that is only changed counts as both. It needs only one pull request if the new
one allows what the old one did.

### If something cannot be destroyed

The roles were deployed without the permissions before the apply that needed them. If no
permission was added since:

1. Run bootstrap.sh from the last commit that had the statement.
2. Run the deployment that failed again.
3. When what was left is destroyed in every environment in this account, run bootstrap.sh from
   the main branch.

If one was, the older commit's roles would lack it, and the apply would stop. So go on from
where you are:

1. Find the old statements. ` + "`" + `git show <merge>~1:rdk/<name>.yaml` + "`" + ` shows the definition as it
   was, where ` + "`" + `<merge>` + "`" + ` is the commit on the main branch that removed it.
2. On a new branch, put them in the ` + "`" + `permissions` + "`" + ` of a definition that remains, beside the
   new ones. Run ` + "`" + `rdk apply` + "`" + ` and commit the result.
3. Run bootstrap.sh from that branch, then merge it. The apply destroys what was left.
4. Remove the old statements in another pull request, and merge it.
5. When that is deployed to every environment in this account, run bootstrap.sh from the main
   branch.

### Two branches that each add one

The roles from each take away the other's permission. The apply of the first one merged stops
if the other was bootstrapped after it.

1. Merge one.
2. Merge the main branch into the other. For conflicts in ` + "`" + `rdk-managed` + "`" + `, run ` + "`" + `rdk apply` + "`" + `,
   which writes its files again. Commit the result.
3. Run bootstrap.sh from that branch, which now asks for both.
4. If the first one's apply stopped, run it again. Then merge the other.
`)
	if doc.Boundary != nil {
		b.WriteString(accessReadme)
	}
	return b.String(), nil
}
