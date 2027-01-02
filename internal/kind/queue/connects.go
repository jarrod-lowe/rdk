package queue

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a queue does as a consumer. It connects to the function that handles its messages (DD-71), and to the event
// buses that it gets events from (DD-64): to either, or to both. It implements kind.FunctionConnector and
// kind.EventListener. Package listening has what is about the buses, which a step function has too.

// Capabilities lists what a queue can take from a connection.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.CallsFunctions, offer.GetsEvents}
}

// TargetKinds is what a queue can connect to.
func (Kind) TargetKinds() []string { return []string{eventbus.Name, lambda.Name} }

// WithConnections adds the function with what the connection to it says, and the events that the buses give.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	return listening.With(lambda.WithFunction(attrs, to), to)
}

// gets is what a queue is to the events that it gets.
var gets = listening.Listener{What: "queue", Another: "Or use a second queue: one function can handle both", Retries: "retries"}

// HeardEvents implements kind.EventListener.
func (Kind) HeardEvents(attrs map[string]any) []events.Heard { return listening.Heard(attrs) }

func (k Kind) listens(attrs map[string]any) bool { return len(k.HeardEvents(attrs)) > 0 }

// CreatesRoles and MakesRole: EventBridge delivers with a role of the queue's own, and there is only one if the
// queue gets events.
func (Kind) CreatesRoles()                         {}
func (k Kind) MakesRole(attrs map[string]any) bool { return k.listens(attrs) }

// EntryNamesInput and EntryNames give the module the names of what such a queue has besides.
func (Kind) EntryNamesInput() string { return listening.NamesInput }

// EntryNames is empty for a queue that gets no events.
func (k Kind) EntryNames(attrs map[string]any) []string { return listening.Names(k.HeardEvents(attrs)) }

// CallEdge says what the connection to the function means.
func (Kind) CallEdge() offer.Edge {
	return offer.Edge{Type: "calls", Description: "gives its messages to", Data: offer.DataToTarget, Carries: offer.CarriesData}
}

// CheckLinks refuses a second function, and a type of message that rdk's own code has.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	if fe := lambda.CheckOneFunction(links, "queue", diag.CodeQueueFunctionsSeveral,
		"keep one, as each message goes to one function; for the other, make a queue of its own"); fe != nil {
		return fe
	}
	for _, l := range links {
		if l.Kind != lambda.Name {
			continue
		}
		field := lambda.SettingField(l.Target, messageField)
		message, typed := l.Settings[messageField].(schema.TypeRef)
		_, named := l.Settings[schema.SchemasField]
		switch {
		case typed && named:
			return &schema.FieldError{Code: diag.CodeSchemaAndType, Field: lambda.SettingField(l.Target, schema.SchemasField),
				Summary: fmt.Sprintf("the connection to %q has both %s and %s, and each says what a message is", l.Target, messageField, schema.SchemasField),
				Hint:    "keep the one that is right: " + schema.SchemasField + " for schemas of the project, or " + messageField + " for a Go type of your own"}
		case typed:
			if fe := lambda.CheckOwnType(field, message.Type); fe != nil {
				return fe
			}
		case !named:
			return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
				Summary: fmt.Sprintf("the connection to %q has neither %s nor %s, so nothing says what a message is", l.Target, messageField, schema.SchemasField),
				Hint:    "write message: { type: IndexJob }, with the name of a Go type of your own, or schemas: [<name>] for a schema in " + schema.SchemasDir + "/"}
		}
	}
	return nil
}

// CheckReceived checks the entries for buses together. The function gives the queue nothing.
func (k Kind) CheckReceived(attrs map[string]any, _ []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	return gets.Check(k.HeardEvents(attrs))
}

// DeliveredKey is never asked for: a function and a bus give no values.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey refuses every value, as a queue has no place for one.
func (Kind) CheckKey(key string) error {
	return fmt.Errorf("a queue takes no values, and got %q", key)
}

// ConnectionInputs is nothing: ModuleCall has what the queue needs of the function and of the buses.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	if len(effects) > 0 {
		return nil, fmt.Errorf("queue: internal error: %q gives something that a queue has no use for", effects[0].Source())
	}
	return nil, nil
}

// EntryUses says which entries the connections ask for: that to the function, of the queue's own policy, and those to
// buses, of the policy about buses. It implements kind.EntryUser.
func (k Kind) EntryUses(attrs map[string]any) []schema.EntryUse {
	return append(k.functionUses(attrs), gets.Uses(k.HeardEvents(attrs))...)
}

func (k Kind) functionUses(attrs map[string]any) []schema.EntryUse {
	f := lambda.FunctionOf(attrs)
	if f == "" {
		return nil
	}
	var out []schema.EntryUse
	for _, field := range k.Schema().CallFields {
		if len(field.Entry) == 0 {
			continue
		}
		name, _ := attrs[field.Name].(string)
		out = append(out, schema.EntryUse{About: k.Name(), Field: field, Name: name, At: lambda.SettingField(f, field.Name), To: []string{field.EntryBlock()}})
	}
	return out
}

// oldFunctionField named the function before DD-71, when the queue had the settings of its connection beside it.
const oldFunctionField = "function"

// moved shows what a queue had at the top level as the connection that has it now. It is one report for
// all of them, as they go to one place.
func moved(doc map[string]any) []schema.FieldError {
	var had, settings []string
	function := "<function>"
	if v, ok := doc[oldFunctionField]; ok {
		had = append(had, oldFunctionField)
		if name, ok := v.(string); ok {
			function = name
		}
	}
	for _, f := range New().Schema().CallFields {
		v, ok := doc[f.Name]
		if ok {
			had = append(had, f.Name)
			settings = append(settings, f.Name+": "+flow(v))
		} else if f.Name == messageField && doc[schema.SchemasField] == nil {
			settings = append(settings, f.Name+": { type: <Name> }")
		}
	}
	if len(had) == 0 {
		return nil
	}
	are := "is a setting"
	if len(had) > 1 {
		are = "are settings"
	}
	last := len(had) - 1
	names := had[last]
	if last > 0 {
		names = strings.Join(had[:last], ", ") + " and " + names
	}
	return []schema.FieldError{{Code: diag.CodeFieldMoved, Field: had[0],
		Summary: fmt.Sprintf("%s %s of the queue's connection to its function, and no longer of the queue itself", names, are),
		Hint:    "write them in the connection to the function, beside those to event buses if there are any:\n  connections:\n    " + function + ":\n      - " + strings.Join(settings, "\n        ")}}
}

// flow is a value as an author writes it on one line.
func flow(v any) string {
	if m, ok := v.(map[string]any); ok {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(m)) {
			parts = append(parts, k+": "+flow(m[k]))
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	}
	b, err := yaml.MarshalWithOptions(v, yaml.Flow(true))
	if err != nil {
		return fmt.Sprint(v) // unreachable: it was read from YAML
	}
	return strings.TrimSpace(string(b))
}
