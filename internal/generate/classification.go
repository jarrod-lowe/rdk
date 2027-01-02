package generate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

const classificationText = `
## Data classifications

**The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.**
rdk believes what the definitions say. It does not look at the data, or at what code does with it. It compares the two
ends of each connection and of each call of an API, and reports data that would go where it may not be. It also looks at
the Regions, the versions of TLS, the logs and the traces of each definition. It cannot check:

- What your own Terraform does inside, with the values that it takes with ` + "`ref`" + ` too, and what hooks do.
- What a function sends to the internet.
- What another project does with what it reads here, or with what is sent to its API.
- The login pages of a user pool. They go through CloudFront, all over the world. AWS sets the versions of TLS at its
  own address for them, and does not say which is the oldest.
- The email of a user pool, which AWS can send through other Regions. A pool in Melbourne sends it through Sydney and
  Singapore.
- Whether code asks AWS for an address without TLS. AWS's own libraries use TLS unless they are told not to.
- What is in a log or in traces. Each has the classification of its definition, unless a person gave it another.

AWS keeps traces for 30 days, and nobody can change that. So with less than that in ` + "`" + policy.MaximumTracesField + "`" + `, there may
be none. It keeps what the steps of a standard step function got for 90 days, and rdk compares that with nothing.

People who log in to see their own data are no connection either. The classifications are:

`

const classificationTagText = `
Everything that rdk makes from the definitions, and that AWS can tag, has the tag ` + "`" + kind.TagClassification + "`" + `:

- What belongs to a definition has the tag of that definition, such as its role. So has its log group, unless the
  definition says under ` + "`" + schema.LogsName + "`" + ` that its log has another classification.
- What handles no data has ` + "`" + policy.Unclassified + "`" + `, such as an alarm or a certificate. So does what has no classification.
- A single schedule and the stage of an API have no tags. Nor does your own Terraform, unless you tag it. What takes
  events from a bus to a queue has only the project's own tags, and the queue has this one.
- A trace cannot have tags. The code around each function adds an annotation instead, so X-Ray finds traces with
  ` + "`annotation.rdk_classification = \"%s\"`" + `, for example.
`

// keyTagText is one more of those, for a project with encryption keys (DD-84).
const keyTagText = "- An encryption key has the classifications that it may be used for, with a `+` between them, or `" + policy.AnyClassification + "`.\n"

// ownKeyText is for a project with a classification that needs a key of the project's own.
const ownKeyText = "\n**Terraform's state has a key of AWS's, and so have all traces,** also those about data that needs `" + policy.EncryptionOwnKey + "`. What your own\n" +
	"Terraform encrypts, and with which key, rdk cannot see.\n"

// classificationSection says what the project's data classifications are, what has which, and where the project
// is less strict than rdk. It is empty for a project that has none.
func classificationSection(classes classification.Table, defs []parse.Definition) string {
	if !classes.Any() {
		return ""
	}
	var b strings.Builder
	starters, heard := "", heardLines(defs, "", isStepFunction) != ""
	if slices.ContainsFunc(defs, func(d parse.Definition) bool { return len(stepfunction.StartersOf(d.Attrs)) > 0 }) {
		starters = startersUncheckedText
	}
	b.WriteString(strings.Replace(classificationText, "- Whether code asks", starters+"- Whether code asks", 1))
	for _, c := range classes.Classes() {
		b.WriteString(fmt.Sprintf("- %s: %s%s%s\n", codeSpan(c.Name), escapeNewlines(escapeMarkdown(c.Description)), sharedFrom(c.Shared, c.File), rulesOf(c)))
	}
	if slices.ContainsFunc(classes.Classes(), func(c classification.Class) bool { return c.Encryption == policy.EncryptionOwnKey }) {
		b.WriteString(ownKeyText)
	}
	tags := classificationTagText
	if heard {
		tags = strings.Replace(tags, "events from a bus to a queue has only the project's own tags, and the queue has this one.",
			"events from a bus to a queue or a step function has only the project's own tags, and the queue or the step function has this one.", 1)
	}
	b.WriteString(fmt.Sprintf(tags, classes.Classes()[0].Name))
	if slices.ContainsFunc(defs, func(d parse.Definition) bool { return d.Kind == encryptionkey.Name }) {
		b.WriteString(keyTagText)
	}
	byName := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind != "config" { // its name is the project's
			byName[d.Name] = d
		}
	}
	var has, none strings.Builder
	for _, r := range classes.Resources() {
		what := fmt.Sprintf("- %s (%s)", codeSpan(r.Name), r.Kind)
		if r.Class != "" {
			has.WriteString(fmt.Sprintf("%s: %s, %s\n", what, codeSpan(r.Class), placesOf(r, byName[r.Name])))
		} else {
			none.WriteString(fmt.Sprintf("%s: %s\n", what, placesOf(r, byName[r.Name])))
		}
	}
	list(&b, "What each definition says that it is prepared to handle, and where that is:", has.String())
	list(&b, "These handle data too, and have no classification:", none.String())
	if limited := regionLimits(classes); limited != "" {
		b.WriteString(regionLimitText + limited)
	}
	var stated strings.Builder
	for _, s := range classification.Statements(defs) {
		stated.WriteString("- " + statementText(s) + "\n")
	}
	list(&b, "What goes here is of the classification that a person gave it, and not what its sender is prepared to handle:", stated.String())

	var levels, exceptions strings.Builder
	for _, l := range classes.Levels() {
		what := codeSpan(l.Finding.Name) + " " + levelText(l.Level)
		switch {
		case l.Resource != "":
			if l.Accepted != "" {
				what += " for " + codeSpans(strings.Fields(string(l.Accepted)))
			}
			exceptions.WriteString(fmt.Sprintf("- %s, %s. Reason: %s\n", codeSpan(l.Resource), what, escapeNewlines(escapeMarkdown(l.Reason))))
		case !l.Loosened():
		case l.Kind != "":
			levels.WriteString(fmt.Sprintf("- For %s, %s%s\n", l.Kind, what, sharedFrom(l.Shared, l.File)))
		default:
			levels.WriteString(fmt.Sprintf("- In the whole project, %s%s\n", what, sharedFrom(l.Shared, l.File)))
		}
	}
	list(&b, "This project is less strict here than rdk is by itself:", levels.String())
	list(&b, "These shared levels do not hold here, as a policy in `rdk/` sets another:", replacedLevels(classes.Replaced()))
	list(&b, "Exceptions, each for one definition:", exceptions.String())
	return b.String()
}

// replacedLevels is a line for each shared level that the project's own policies replace.
func replacedLevels(all []classification.Replaced) string {
	var replaced strings.Builder
	for _, r := range all {
		about := "in the whole project"
		if r.Own.Kind != "" {
			about = "for " + r.Own.Kind
		}
		replaced.WriteString(fmt.Sprintf("- %s %s: %s from %s, in place of %s from %s\n", codeSpan(r.Own.Finding.Name), about,
			codeSpan(r.Own.Level), codeSpan(r.Own.Shared.Path("rdk", r.Own.File)), codeSpan(r.Shared.Level), codeSpan(r.Shared.Shared.Path("rdk", r.Shared.File))))
	}
	return replaced.String()
}

const regionLimitText = `
These functions and step functions may call AWS only in the Regions of their classification, in those that an exception accepts, and in
their own. Their role denies the rest, also where code asks for it by mistake. It lets a few services through, wherever
they are: the models that a function connects to, which are checked by themselves, and AWS's global services, which count
as ` + "`us-east-1`" + ` and are no place for data. Calls to the open internet are not stopped.

`

// regionLimits is a line for each function and step function that has such a limit.
func regionLimits(classes classification.Table) string {
	out := ""
	for _, r := range classes.Resources() {
		if rule, ok := classes.RegionRule(r.Name); ok && (r.Kind == lambda.Name || r.Kind == scheduledtests.Name || r.Kind == stepfunction.Name) {
			allowed := "only its own"
			if regions := lambda.RegionsIn(rule); len(regions) > 0 {
				allowed = codeSpans(regions)
			}
			out += fmt.Sprintf("- %s: %s\n", codeSpan(r.Name), allowed)
		}
	}
	return out
}

// placesOf is where the data of a definition is. The README is the same for every deployment, so it does not name the
// Region of an environment.
func placesOf(r classification.Resource, d parse.Definition) string {
	k, _ := kind.Lookup(r.Kind)
	teller, ok := k.(kind.DataTeller)
	if !ok {
		return "" // a test over the registry shows that all are
	}
	does := teller.DataHandled(d.Attrs, schema.DataIn{})
	var out []string
	for _, p := range does.Places {
		switch {
		case p.Worldwide != "":
			out = append(out, "its data "+p.Worldwide)
		case p.Region != "":
			out = append(out, "in "+codeSpan(p.Region))
		default:
			out = append(out, "in the environment's Region")
		}
	}
	if does.MorePlaces {
		out = append(out, "in others that AWS chooses")
	}
	if does.OldestTLS == schema.TLSUnknown {
		out = append(out, "wherever else its own Terraform says")
	}
	return strings.Join(out, ", and ")
}

// rulesOf is what a classification allows, as the end of its line.
func rulesOf(c classification.Class) string {
	var rules []string
	if c.Regions.Listed() {
		rules = append(rules, "only in "+codeSpans(c.Regions.List()))
	} else {
		rules = append(rules, "anywhere")
	}
	if len(c.CanBecome) > 0 {
		rules = append(rules, "can become "+codeSpans(c.CanBecome))
	}
	if c.MayBePublic {
		rules = append(rules, "may be public")
	}
	if c.Encryption != "" {
		rules = append(rules, "encrypted with at least "+codeSpan(c.Encryption))
	}
	if c.MinimumTLS != "" {
		rules = append(rules, "TLS "+c.MinimumTLS+" or newer")
	}
	if c.MaximumLogDays > 0 {
		rules = append(rules, "logs for "+c.LogDays()+" at most")
	}
	if c.MaximumTraceDays > 0 {
		rule := "traces for " + c.TraceDays() + " at most"
		if c.NoTraces() {
			rule += ", so none"
		}
		rules = append(rules, rule)
	}
	return " (" + strings.Join(rules, "; ") + ")"
}

func codeSpans(names []string) string {
	var out []string
	for _, n := range names {
		out = append(out, codeSpan(n))
	}
	return settings.And(out)
}

func statementText(s classification.Statement) string {
	where := fmt.Sprintf("Between %s and %s", codeSpan(s.Definition), codeSpan(s.To))
	switch {
	case s.Result:
		where = "The result of " + codeSpan(s.Definition)
	case s.To == classification.OtherProjects:
		where = "From " + codeSpan(s.Definition) + " to other projects, " + escapeMarkdown(s.What)
	case s.Record == schema.LogsName:
		where = "What " + codeSpan(s.Definition) + " logs"
	case s.Record == schema.TracesName:
		where = "The traces of " + codeSpan(s.Definition)
	case s.What != "":
		where += ", " + escapeMarkdown(s.What)
	}
	out := where + ": " + codeSpan(s.Class)
	if len(s.LoweredFrom) > 0 {
		out += ", lowered from " + codeSpans(s.LoweredFrom)
	}
	if s.Reason != "" {
		out += ". Reason: " + escapeNewlines(escapeMarkdown(s.Reason))
	}
	return out
}

// sharedFrom is where something is from, if that is a shared policy (DD-79).
func sharedFrom(from settings.Shared, file string) string {
	if from == (settings.Shared{}) {
		return ""
	}
	return " (shared, from " + codeSpan(from.Path("rdk", file)) + ")"
}

func levelText(level string) string {
	switch level {
	case policy.LevelIgnore:
		return "is ignored"
	case policy.LevelWarning:
		return "is only a warning"
	}
	return "is an error"
}

// list adds a list under its title, if there is anything in it.
func list(b *strings.Builder, title, items string) {
	if items != "" {
		b.WriteString("\n" + title + "\n\n" + items)
	}
}

const schemaRulesText = `
## Places without a schema

A connection that carries messages can name their schemas, and so can a channel of live updates, a step of a step
function, and the ` + "`input` and `output`" + ` of a function. The policies of the kind ` + "`" + policy.Schemas + "`" + ` say how bad it is to name
none, which ` + "`rdk apply`" + ` then reports. By itself, rdk says nothing. A schema says what a message should look like, and
nothing checks the messages themselves.
`

// schemaRulesSection says how strict the project is about what names no schema (DD-89). It is empty for a project whose
// policies say nothing of it.
func schemaRulesSection(rules classification.SchemaRules) string {
	if len(rules.Levels()) == 0 {
		return ""
	}
	var b, levels, exceptions strings.Builder
	b.WriteString(schemaRulesText)
	for _, l := range rules.Levels() {
		is := levelText(l.Level) + sharedFrom(l.Shared, l.File)
		switch {
		case l.Resource != "":
			exceptions.WriteString(fmt.Sprintf("- %s, %s. Reason: %s\n", codeSpan(l.Resource), codeSpan(l.Finding.Name)+" "+is, escapeNewlines(escapeMarkdown(l.Reason))))
		case l.Kind != "":
			levels.WriteString(fmt.Sprintf("- For %s, %s %s\n", l.Kind, codeSpan(l.Finding.Name), is))
		default:
			levels.WriteString(fmt.Sprintf("- In the whole project, %s %s\n", codeSpan(l.Finding.Name), is))
		}
	}
	list(&b, "What holds here:", levels.String())
	list(&b, "These shared levels do not hold here, as a policy in `rdk/` sets another:", replacedLevels(rules.Replaced()))
	list(&b, "Exceptions, each for one definition:", exceptions.String())
	return b.String()
}
