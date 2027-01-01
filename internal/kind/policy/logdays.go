package policy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// oldLogDays is how a function, an API and the policies about them said how long logs are kept, before there was a
// policy/logs (DD-90).
const oldLogDays = "log_retention_days"

// hadLogDays is the kinds that had it.
var hadLogDays = []string{"lambda", "http-api"}

// MovedLogDays is the schema.Kind.Moved of those kinds. Its hint has what to write instead.
func MovedLogDays(doc map[string]any) []schema.FieldError {
	v, has := doc[oldLogDays]
	if !has {
		return nil
	}
	name, days := "other", "<days>"
	if n := fmt.Sprint(v); isWhole(v) {
		name, days = "for-"+n+"-days", n
	}
	return []schema.FieldError{{Code: diag.CodeFieldMoved, Field: oldLogDays,
		Summary: fmt.Sprintf("%s is no longer a field: how long a log is kept is in a %s", oldLogDays, Logs),
		Hint: "name an entry of such a policy instead:\n  connections:\n    " + schema.LogsName + ":\n      - " + LogField().Name + ": " + name +
			"\nand add the entry to your " + Logs + ", or write one, in a file such as our-logs.yaml:\n" + logsFile(name, "default: "+days)}}
}

// movedLogDefault is the same for the defaults of a policy about one of those kinds.
func movedLogDefault(doc map[string]any) []schema.FieldError {
	defaults, _ := doc["defaults"].(map[string]any)
	v, has := defaults[oldLogDays]
	if !has {
		return nil
	}
	values, _ := v.(map[string]any)
	var by []string
	types := 0
	for _, key := range []string{Default, "dev", "stage", "prod"} {
		if n, ok := values[key]; ok {
			by = append(by, fmt.Sprintf("%s: %v", key, n))
			types++
		}
	}
	if _, ok := values[Default]; !ok && types < 3 { // the rest had rdk's own value, and an entry needs one for each
		by = slices.Insert(by, 0, fmt.Sprintf("%s: %d", Default, defaultKeepDays))
	}
	return []schema.FieldError{{Code: diag.CodeFieldMoved, Field: "defaults." + oldLogDays,
		Summary: fmt.Sprintf("%s is no longer a default of this policy: how long logs are kept is in a %s", oldLogDays, Logs),
		Hint: "write it in a file such as our-logs.yaml:\n" + logsFile("normal", strings.Join(by, ", ")) + "\n  defaults:\n    log: { default: normal }\n" +
			"That is the default for every log: of functions, of APIs, of express step functions, and of what sends the events of tables. If some had another time, add an entry for it, and name it in those definitions with " +
			LogField().Name + " under " + schema.LogsName + " in their connections"}}
}

func logsFile(entry, days string) string {
	return "  kind: " + Logs + "\n  name: our-logs\n  description: How long logs are kept\n  logs:\n    " + entry + ": { " + schema.KeepDays + ": { " + days + " } }"
}

func isWhole(v any) bool {
	switch v.(type) {
	case int, int64, uint64:
		return true
	}
	return false
}
