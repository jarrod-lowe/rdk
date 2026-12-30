package lambda

import (
	"fmt"
	"maps"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a kind needs that calls the function which its definitions connect to (kind.FunctionConnector,
// DD-71). Such a definition has one function, or none.

// Name is the kind's name, for the TargetKinds of those that connect to a function.
const Name = "lambda"

// calledAttr is where WithFunction puts the connection's function in the attributes. No field can have a
// name with a space.
const calledAttr = "function called"

// WithFunction is a WithConnections that adds the function which the definition connects to, and the settings
// of that connection, each under its own name. It passes over connections to anything else. Of several functions
// it takes the first, and CheckOneFunction refuses the others.
func WithFunction(attrs map[string]any, to []emit.Connected) map[string]any {
	for _, c := range to {
		if c.Kind != Name {
			continue
		}
		out := make(map[string]any, len(attrs)+len(c.Settings)+1)
		maps.Copy(out, attrs)
		maps.Copy(out, c.Settings)
		out[calledAttr] = c.Target
		return out
	}
	return attrs
}

// FunctionOf is the function that a definition calls, or "". attrs have been through WithFunction.
func FunctionOf(attrs map[string]any) string {
	name, _ := attrs[calledAttr].(string)
	return name
}

// ConnectionField is where a definition that connects to a function names it, and SettingField is where it
// has a setting of that connection.
func ConnectionField(function string) string { return "connections." + function }

// SettingField is described with ConnectionField.
func SettingField(function, setting string) string {
	return ConnectionField(function) + "[0]." + setting
}

// CheckOneFunction refuses a second function. The code and the hint are the calling kind's.
func CheckOneFunction(links []emit.Connected, caller, code, hint string) *schema.FieldError {
	first := ""
	for _, l := range links {
		switch {
		case l.Kind != Name:
		case first == "":
			first = l.Target
		case l.Target != first:
			return &schema.FieldError{Code: code, Field: ConnectionField(l.Target),
				Summary: fmt.Sprintf("the %s connects to the functions %q and %q, and it can have one", caller, first, l.Target), Hint: hint}
		}
	}
	return nil
}

// Called is a function as the target of a definition that calls it. What such a connection can say is the
// calling kind's to know, and it gives the caller nothing: the caller's module takes what it needs of the
// function from the function's outputs.
type Called struct {
	Kind
	// By is the calling kind's schema, and Means what the connection means.
	By    schema.Kind
	Means offer.Edge
}

// Offer has the settings that the calling kind has for a function (schema.Kind.CallFields).
func (c Called) Offer() offer.Offer {
	return offer.Offer{
		Description: "Being called by the " + c.By.Name + ".",
		Requires:    []offer.Capability{offer.CallsFunctions},
		Settings:    c.By.CallFields,
	}
}

// Edge is what the calling kind says.
func (c Called) Edge(_, _ map[string]any) offer.Edge { return c.Means }

// Effects is nothing.
func (Called) Effects(string, map[string]any, map[string]any, []string, []offer.Capability) ([]offer.Effect, error) {
	return nil, nil
}
