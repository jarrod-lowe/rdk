// Package alarms is the alarms resource kind: alarms of the user's own, on what the functions of
// the project log (DD-47). The alarms that rdk makes by itself are in the modules of what they
// are about.
package alarms

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	logsField        = "logs"
	descriptionField = "description"
	functionField    = "function"
	messageField     = "message"
	fieldField       = "field"
	countField       = "count_over"
	totalField       = "total_over"
	highestField     = "highest_over"
	withinField      = "within"

	// outputLogGroup is the output of a function's module that has its log group.
	outputLogGroup = "log_group_name"
	inputLogGroup  = "log_group_name"
)

// limits are the three ways to say when an alarm goes off. Each entry has one of them.
var limits = []string{countField, totalField, highestField}

// The message and the field go into a filter pattern of CloudWatch Logs, where a quote ends a text,
// * is anything, and % starts a regular expression. These patterns have nothing of the sort:
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/FilterAndPatternSyntaxForMetricFilters.html
const (
	messagePattern = `^[A-Za-z0-9.,:;/()'_#@+=!?-]+( +[A-Za-z0-9.,:;/()'_#@+=!?-]+)*$`
	fieldPattern   = `^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*)*$`
)

// number is a limit that is no count: AWS takes a fraction too.
var number = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,6})?$`)

// count is a whole number.
var count = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})$`)

// The alarm's text in AWS has the description, the message and the field in it, and can have 1024
// characters. These, the function's name (32) and the words between them, are fewer.
const (
	maxDescription = 500
	maxMessage     = 200
	maxField       = 100
)

// Kind is the alarms resource kind.
type Kind struct {
	module fs.FS
}

// New returns the alarms kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "alarms" }

// Schema returns the alarms kind's field metadata.
func (Kind) Schema() schema.Kind {
	byType := "One number, or a number for each type of environment: dev, stage, prod, or default for each type that is not listed."
	return schema.Kind{
		Name: "alarms",
		Description: "Alarms of your own, on what your functions log. rdk makes alarms for queues, functions and APIs by itself, and this adds to them. " +
			"A project can have none, one or several of these.",
		Validate: validate,
		Data:     schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names of the alarms in AWS from it.",
				Example:     "spending"},
			{Name: descriptionField, Type: schema.StringType, Required: true,
				Description: "What these alarms are for; feeds generated documentation.",
				Example:     "Says when the AI costs more than planned"},
			{Name: logsField, Type: schema.MapType, Required: true,
				Description: "The alarms, by the names that you choose. Each counts the lines of one function's log that have a certain message, or adds up or compares a number in them.",
				Example:     "{ sign-in-refused: { description: Many refused sign-ins, function: api, message: sign-in refused, count_over: 50, within: hour } }",
				KeyPattern:  naming.FlatPattern, KeyPatternHint: "lowercase letters and digits, in words joined by single dashes",
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One alarm. It has exactly one of count_over, total_over and highest_over.",
					Example:     "{ description: Many refused sign-ins, function: api, message: sign-in refused, count_over: 50, within: hour }",
					Fields: []schema.Field{
						{Name: descriptionField, Type: schema.StringType, Required: true, MaxLen: maxDescription,
							Description: "What is wrong when the alarm goes off. It is in the message that the alarm sends.",
							Example:     "Many refused sign-ins"},
						{Name: functionField, Type: schema.IdentifierType, Link: schema.LinkNoData, Required: true,
							Description: "The function whose log it is about.",
							Example:     "api"},
						{Name: messageField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: maxMessage,
							Pattern: messagePattern, PatternHint: "letters, digits, spaces and . , : ; / ( ) ' _ # @ + = ! ? -, with no space at either end",
							Description: "The whole message of the lines that count, as the function's code gives it to the logger. rdk cannot check that the code logs it.",
							Example:     "sign-in refused"},
						{Name: fieldField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, MaxLen: maxField,
							Pattern: fieldPattern, PatternHint: "the name of a field of the line, such as cost_usd, or use.tokens for one inside another",
							Description: "The field of the line with the number, for total_over and highest_over. A line without a number there does not count.",
							Example:     "cost_usd"},
						{Name: countField, Type: schema.ScalarType, LessSafe: schema.NoneLessSafe, ByType: true,
							Description: "The alarm goes off when there are more such lines than this. " + byType,
							Example:     "50"},
						{Name: totalField, Type: schema.ScalarType, LessSafe: schema.NoneLessSafe, ByType: true,
							Description: "The alarm goes off when the numbers in the field add up to more than this. Put a fraction in quotes. " + byType,
							Example:     "{ default: 5, prod: 20 }"},
						{Name: highestField, Type: schema.ScalarType, LessSafe: schema.NoneLessSafe, ByType: true,
							Description: "The alarm goes off when the highest number in the field is more than this. Put a fraction in quotes. " + byType,
							Example:     "{ default: 5, prod: 20 }"},
						{Name: withinField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Choices: []string{"hour", "day"},
							Description: "What time counts: the last 60 minutes, or the last 24 hours. It moves along all the time, and is not a calendar day.",
							Example:     "hour"},
					}}},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	logs, _ := attrs[logsField].(map[string]any)
	if len(logs) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: logsField,
			Summary: fmt.Sprintf("%q has no alarms, so the definition makes nothing", logsField),
			Hint:    "add one, or remove the file. rdk's own alarms need no definition"}
	}
	for _, name := range slices.Sorted(maps.Keys(logs)) {
		entry, _ := logs[name].(map[string]any)
		if fe := validateEntry(logsField+"."+name, entry); fe != nil {
			return fe
		}
	}
	return nil
}

func validateEntry(at string, entry map[string]any) *schema.FieldError {
	limit := limitOf(entry)
	wrong := func(field, summary, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeAlarmLimit, Field: field, Summary: fmt.Sprintf("%q %s", at, summary), Hint: hint}
	}
	switch {
	case len(limit) == 0:
		return wrong(at, "does not say when the alarm goes off", "add one of "+strings.Join(limits, ", ")+", for example count_over: 50")
	case len(limit) > 1:
		return wrong(at, "has "+strings.Join(limit, " and ")+", and an alarm has one limit", "keep one, and give the other an alarm of its own")
	}
	_, field := entry[fieldField]
	switch {
	case limit[0] == countField && field:
		return wrong(at+"."+fieldField, "counts lines, and does not look at a field of them", "remove field, or use total_over or highest_over")
	case limit[0] != countField && !field:
		return wrong(at, "has "+limit[0]+", and does not say of what", "add field, with the name of the field of the line that has the number, such as cost_usd")
	}
	name := at + "." + limit[0]
	values, byType := entry[limit[0]].(schema.ByType)
	if !byType {
		return checkLimit(limit[0], name, entry[limit[0]])
	}
	for _, typ := range slices.Sorted(maps.Keys(values)) {
		if fe := checkLimit(limit[0], name+"."+typ, values[typ]); fe != nil {
			return fe
		}
	}
	return nil
}

// checkLimit refuses what is no number: the field takes any plain value, as a fraction is a text.
func checkLimit(limit, name string, value any) *schema.FieldError {
	want, pattern, example := "a whole number, 0 or more", count, "50"
	if limit != countField {
		want, pattern, example = "a number, 0 or more", number, `5, or "2.5"`
	}
	if text := fmt.Sprint(value); !pattern.MatchString(text) {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: name,
			Summary: fmt.Sprintf("field %q must be %s, got %q", name, want, text), Hint: "example: " + example}
	}
	return nil
}

// limitOf is those of the limits that an entry has.
func limitOf(entry map[string]any) []string {
	return slices.DeleteFunc(slices.Clone(limits), func(name string) bool { _, has := entry[name]; return !has })
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// UsesProject marks the module as one that has the project's name in what it makes: the
// namespace of the metrics.
func (Kind) UsesProject() {}

// MakesAlarms: it makes nothing else.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of these alarms.
func (Kind) ShownOnDashboard() {}

// ModuleCall maps definition attrs to module inputs. The log group comes from the function's own
// module, so that Terraform makes the group first and removes it last. A limit is
// text by now, or a reference (schema.Field.ByType), and Terraform makes a number of it.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	logs, _ := attrs[logsField].(map[string]any)
	out := make(map[string]any, len(logs))
	for name, v := range logs {
		entry, _ := v.(map[string]any)
		for _, limit := range limits {
			if _, byType := entry[limit].(schema.ByType); byType {
				return nil, fmt.Errorf("alarms: internal error: %s of %q still has a value for each type of environment", limit, name)
			}
		}
		entry = maps.Clone(entry)
		if f, ok := entry[functionField].(string); ok {
			entry[inputLogGroup] = "${module." + f + "." + outputLogGroup + "}"
		}
		out[name] = entry
	}
	return map[string]any{logsField: out, "environment": "${var.environment.name}"}, nil
}

// NameInputs is empty: each entry has a name, and EntryNames lists them.
func (Kind) NameInputs() []string { return nil }

// EntryNames lists the alarms that a definition has.
func (Kind) EntryNames(attrs map[string]any) []string {
	logs, _ := attrs[logsField].(map[string]any)
	return slices.Sorted(maps.Keys(logs))
}

// EntryNamesInput is the module's input with the alarms' names.
func (Kind) EntryNamesInput() string { return "alarm_names" }

// NameNeeds is a name for each alarm. Its metric and its filter have the same one.
func (k Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	var out []naming.Need
	for _, entry := range k.EntryNames(attrs) {
		need, err := alarm.Need(env, naming.EntryInput(k.EntryNamesInput(), entry), "alarm "+entry, entry)
		if err != nil {
			return nil, err
		}
		out = append(out, need)
	}
	return out, nil
}

// References is the log group of each function that an alarm is about.
func (Kind) References(attrs map[string]any) []offer.Reference {
	logs, _ := attrs[logsField].(map[string]any)
	var out []offer.Reference
	for _, name := range slices.Sorted(maps.Keys(logs)) {
		entry, _ := logs[name].(map[string]any)
		function, _ := entry[functionField].(string)
		out = append(out, offer.Reference{Field: strings.Join([]string{logsField, name, functionField}, "."), Resource: function, Output: outputLogGroup,
			Kind: "lambda", Purpose: "to watch the log for " + name, Carries: offer.CarriesNoData})
	}
	return out
}

// Catalogue is the README's list of these alarms.
func (Kind) Catalogue() (title, item, text string) {
	return "Alarms of your own", "Alarms", "Each of these watches the log of one function. An hour is always the last 60 minutes, and a day the last\n" +
		"24 hours. rdk cannot check that the code logs the message. To see that it does, have the function log it\n" +
		"once, and look in the CloudWatch console, under **All metrics**, for a namespace that starts with `rdk/`."
}

// CatalogueItem is what the README says of one definition: when each of its alarms goes off.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	logs, _ := attrs[logsField].(map[string]any)
	var out []schema.Fact
	for _, name := range k.EntryNames(attrs) {
		entry, _ := logs[name].(map[string]any)
		limit := limitOf(entry)[0]
		over, message, function := limitText(entry[limit]), entry[messageField], entry[functionField]
		var when string
		switch limit {
		case countField:
			when = fmt.Sprintf("the function %s logs %q more than %s times", function, message, over)
		case totalField:
			when = fmt.Sprintf("%s in all the lines %q of the function %s adds up to more than %s", entry[fieldField], message, function, over)
		case highestField:
			when = fmt.Sprintf("%s in a line %q of the function %s is more than %s", entry[fieldField], message, function, over)
		}
		out = append(out, schema.Fact{Name: name, Value: fmt.Sprintf("%s. It goes off when %s, in the last %s.",
			strings.TrimSuffix(fmt.Sprint(entry[descriptionField]), "."), when, entry[withinField])})
	}
	return out
}

// limitText is a limit in words: 50, or "20 (prod) or 5 (elsewhere)".
func limitText(value any) string {
	values, ok := value.(schema.ByType)
	if !ok {
		return fmt.Sprint(value)
	}
	var parts []string
	for _, typ := range slices.Sorted(maps.Keys(values)) {
		if typ != schema.DefaultType {
			parts = append(parts, fmt.Sprintf("%v (%s)", values[typ], typ))
		}
	}
	if v, ok := values[schema.DefaultType]; ok {
		if len(parts) == 0 {
			return fmt.Sprint(v)
		}
		parts = append(parts, fmt.Sprintf("%v (elsewhere)", v))
	}
	return strings.Join(parts, " or ")
}
