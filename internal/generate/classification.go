package generate

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

const classificationText = `
## Data classifications

**The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.**
rdk believes what the definitions say. It does not look at the data, or at what code does with it. It compares the two
ends of each connection and of each call of an API, and reports data that would go where it may not be. It cannot check:

- What your own Terraform does inside, with the values that it takes with ` + "`ref`" + ` too, and what hooks do.
- What a function sends to the internet.
- What another project does with what it reads here.

People who log in to see their own data are no connection either. The classifications are:

`

const classificationTagText = `
Everything that rdk makes from the definitions, and that AWS can tag, has the tag ` + "`" + kind.TagClassification + "`" + `:

- What belongs to a definition has the tag of that definition, such as its log group and its role.
- What handles no data has ` + "`" + policy.Unclassified + "`" + `, such as an alarm or a certificate. So does what has no classification.
- A single schedule and the stage of an API have no tags. Nor does your own Terraform, unless you tag it. What takes
  events from a bus to a queue has only the project's own tags, and the queue has this one.
- A trace cannot have tags. The code around each function adds an annotation instead, so X-Ray finds traces with
  ` + "`annotation.rdk_classification = \"%s\"`" + `, for example.
`

// classificationSection says what the project's data classifications are, what has which, and where the project
// is less strict than rdk. It is empty for a project that has none.
func classificationSection(classes classification.Table, statements []classification.Statement) string {
	if !classes.Any() {
		return ""
	}
	var b strings.Builder
	b.WriteString(classificationText)
	for _, c := range classes.Classes() {
		b.WriteString(fmt.Sprintf("- %s: %s%s%s\n", codeSpan(c.Name), escapeNewlines(escapeMarkdown(c.Description)), sharedFrom(c.Shared, c.File), rulesOf(c)))
	}
	b.WriteString(fmt.Sprintf(classificationTagText, classes.Classes()[0].Name))
	var has, none strings.Builder
	for _, r := range classes.Resources() {
		what := fmt.Sprintf("- %s (%s)", codeSpan(r.Name), r.Kind)
		if r.Class != "" {
			has.WriteString(fmt.Sprintf("%s: %s\n", what, codeSpan(r.Class)))
		} else {
			none.WriteString(what + "\n")
		}
	}
	list(&b, "What each definition says that it is prepared to handle:", has.String())
	list(&b, "These handle data too, and have no classification:", none.String())
	var stated strings.Builder
	for _, s := range statements {
		stated.WriteString("- " + statementText(s) + "\n")
	}
	list(&b, "What goes here is of the classification that a person gave it, and not what its sender is prepared to handle:", stated.String())

	var levels, exceptions, replaced strings.Builder
	for _, l := range classes.Levels() {
		what := codeSpan(l.Finding.Name) + " " + levelText(l.Level)
		switch {
		case l.Resource != "":
			exceptions.WriteString(fmt.Sprintf("- %s, %s. Reason: %s\n", codeSpan(l.Resource), what, escapeNewlines(escapeMarkdown(l.Reason))))
		case !l.Loosened():
		case l.Kind != "":
			levels.WriteString(fmt.Sprintf("- For %s, %s%s\n", l.Kind, what, sharedFrom(l.Shared, l.File)))
		default:
			levels.WriteString(fmt.Sprintf("- In the whole project, %s%s\n", what, sharedFrom(l.Shared, l.File)))
		}
	}
	list(&b, "This project is less strict here than rdk is by itself:", levels.String())
	for _, r := range classes.Replaced() {
		about := "in the whole project"
		if r.Own.Kind != "" {
			about = "for " + r.Own.Kind
		}
		replaced.WriteString(fmt.Sprintf("- %s %s: %s from %s, in place of %s from %s\n", codeSpan(r.Own.Finding.Name), about,
			codeSpan(r.Own.Level), codeSpan(r.Own.Shared.Path("rdk", r.Own.File)), codeSpan(r.Shared.Level), codeSpan(r.Shared.Shared.Path("rdk", r.Shared.File))))
	}
	list(&b, "These shared levels do not hold here, as a policy in `rdk/` sets another:", replaced.String())
	list(&b, "Exceptions, each for one definition:", exceptions.String())
	return b.String()
}

// rulesOf is what a classification allows, as the end of its line.
func rulesOf(c classification.Class) string {
	var rules []string
	if len(c.CanBecome) > 0 {
		rules = append(rules, "can become "+codeSpans(c.CanBecome))
	}
	if c.MayBePublic {
		rules = append(rules, "may be public")
	}
	if len(rules) == 0 {
		return ""
	}
	return " (" + strings.Join(rules, ", and ") + ")"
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
