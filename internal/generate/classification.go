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
rdk believes what the definitions say. It does not look at the data, or at what code does with it. And so far it does
not compare what a definition sends with who gets it.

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
func classificationSection(classes classification.Table) string {
	if !classes.Any() {
		return ""
	}
	var b strings.Builder
	b.WriteString(classificationText)
	for _, c := range classes.Classes() {
		b.WriteString(fmt.Sprintf("- %s: %s%s\n", codeSpan(c.Name), escapeNewlines(escapeMarkdown(c.Description)), sharedFrom(c.Shared, c.File)))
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
