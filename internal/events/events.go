// Package events is the events that a table sends to an event bus (DD-64), as definitions say them:
// their settings, what is wrong with those, and the filters of AWS that they come to. The relay's
// own package has the types that all of it becomes, and does what they say.
package events

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	// NameField has the event's name, and ReshapeField what the event of a table has in it.
	NameField    = "event"
	ReshapeField = "reshape"
	onField      = "on"
	filterField  = "filter"
	refineField  = "refine"
	// RetryField and AlarmField name entries of the bus's policy.
	RetryField = "retry_policy"
	AlarmField = "alarm_policy"

	// maxName keeps an event's name short, as it goes with each event and in the relay's settings.
	maxName = 64
)

// Sent is one event that a table sends.
type Sent struct {
	rows.Event
	// Entry is which entry for the bus it is, from 0.
	Entry int
	// Retry and Alarm are the names of entries of the policy, or empty.
	Retry, Alarm string
	// Schema is the name of the event's schema, or empty.
	Schema string
}

// At is a field of the entry, as a message names it.
func (s Sent) At(field string) string {
	return fmt.Sprintf("connections.%s[%d].%s", s.Bus, s.Entry, field)
}

// Settings are the settings of a table's connection to a bus. The last two are the kind's own, as they
// name entries of its policy.
func Settings(connection []schema.Field) []schema.Field {
	return append([]schema.Field{
		{Name: NameField, Type: schema.IdentifierType, Required: true, MaxLen: maxName,
			Description: "The event's name. No other entry for the bus can have it, of this table or another.",
			Example:     "order-placed"},
		{Name: onField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true, Default: []any{rows.Added},
			Item: &schema.Field{Type: schema.StringType, Choices: []string{rows.Added, rows.Changed, rows.Removed, rows.Expired}},
			Description: "What has to happen to a row: any of added, changed, removed, and expired, which is DynamoDB's own removal of a row whose time is over. Default added. " +
				"AWS can take a few days to remove an expired row.",
			Example: "[added, changed]"},
		{Name: filterField, Type: schema.FreeType, LessSafe: schema.NoneLessSafe,
			Description: "Simple tests of the row, in new (the row after the change) and old (the row before it). AWS does them, so a row that they stop costs nothing. " +
				"Each field has a list, where one test is enough: a value, or starts_with, ends_with, not, has_item or exists. Without a filter rdk's relay runs for every change of the sort in on.",
			Example: "{ new: { country: [NZ] } }"},
		{Name: refineField, Type: schema.FreeType, LessSafe: schema.NoneLessSafe,
			Description: "More tests, for rows that pass filter. It takes those of filter, and also changed, which lists fields of which one has to have changed, and above, at_least, below, at_most, contains_text and matches.",
			Example:     "{ changed: [total], new: { total: [{ above: 100 }] } }"},
		schema.NamesSchemas("The schema of the event, as a list of one. rdk apply checks reshape against it: each field that it requires has to be there, with no field that it lacks, and a fixed value has to fit. rdk fills in the fixed values that it requires. What a field of a row has in it is not known, and not checked.", "[order-placed]", 1),
		{Name: ReshapeField, Type: schema.FreeType, LessSafe: schema.NoneLessSafe, Required: true,
			Description: "What the event has in it, as it should look. ${new.field} and ${old.field} take a value from the row, and anything else is a fixed value. Nothing else leaves the table.",
			Example:     "{ orderId: \"${new.orderId}\" }"},
	}, connection...)
}

// Parse reads the settings of one entry, which are right as Settings describes them.
func Parse(settings map[string]any) (Sent, *schema.FieldError) {
	var s Sent
	s.Name, _ = settings[NameField].(string)
	s.On, _ = settings[onField].([]string)
	s.Retry, _ = settings[RetryField].(string)
	s.Alarm, _ = settings[AlarmField].(string)
	if names, _ := settings[schema.SchemasField].([]string); len(names) > 0 {
		s.Schema = names[0] // it takes one
	}
	for _, block := range []struct {
		name string
		to   **rows.Tests
	}{{filterField, &s.Filter}, {refineField, &s.Refine}} {
		raw, ok := settings[block.name].(map[string]any)
		if !ok {
			continue
		}
		t, err := testsOf(block.name, raw, s.On)
		if err != nil {
			return Sent{}, err
		}
		*block.to = t
	}
	raw, _ := settings[ReshapeField].(map[string]any)
	shape, err := shapeOf(ReshapeField, raw, s.On)
	if err != nil {
		return Sent{}, err
	}
	s.Shape = shape
	return s, nil
}

// has reports which of the values of on have a copy of the row.
func has(on []string, copyName string) (with, without []string) {
	for _, what := range on {
		if what == rows.Changed || (copyName == rows.New) == (what == rows.Added) {
			with = append(with, what)
		} else {
			without = append(without, what)
		}
	}
	return with, without
}

// noCopy is the error for a copy of the row that some of the values of on do not have.
func noCopy(field, copyName string, on []string) *schema.FieldError {
	only := map[string]string{
		rows.New: "only added and changed have the row as it is after the change, which is new",
		rows.Old: "only changed, removed and expired have the row as it was before the change, which is old",
	}
	_, without := has(on, copyName)
	return &schema.FieldError{Code: diag.CodeEventCopyMissing, Field: field,
		Summary: fmt.Sprintf("needs the %s copy of the row, and with on: [%s] there is none when it is %s", copyName, strings.Join(on, ", "), strings.Join(without, " or ")),
		Hint:    only[copyName] + ". Change on, or make another entry, with another event, for the rest"}
}

func shapeWrong(field, summary, hint string) *schema.FieldError {
	return &schema.FieldError{Code: diag.CodeEventReshapeInvalid, Field: field, Summary: summary, Hint: hint}
}

const referenceHint = "write ${new.field} or ${old.field} as the whole value, such as country: ${new.delivery.country}. rdk has no calculations, and joins no texts"

// shapeOf reads a part of reshape.
func shapeOf(field string, v any, on []string) (rows.Shape, *schema.FieldError) {
	switch v := v.(type) {
	case map[string]any:
		if len(v) == 0 {
			return rows.Shape{}, shapeWrong(field, "is empty", "say what is in it, such as orderId: ${new.orderId}")
		}
		s := rows.Shape{Fields: map[string]rows.Shape{}}
		for _, name := range sortedKeys(v) {
			part, err := shapeOf(field+"."+name, v[name], on)
			if err != nil {
				return rows.Shape{}, err
			}
			s.Fields[name] = part
		}
		return s, nil
	case []any:
		if len(v) == 0 {
			return rows.Shape{}, shapeWrong(field, "is an empty list", "say what is in it, or leave the field out")
		}
		var s rows.Shape
		for i, item := range v {
			part, err := shapeOf(fmt.Sprintf("%s[%d]", field, i), item, on)
			if err != nil {
				return rows.Shape{}, err
			}
			s.Items = append(s.Items, part)
		}
		return s, nil
	case string:
		if !strings.Contains(v, "${") {
			return rows.Shape{Fixed: &rows.Value{Type: rows.Text, Text: v}}, nil
		}
		inner, whole := strings.CutPrefix(v, "${")
		inner, end := strings.CutSuffix(inner, "}")
		path := strings.Split(inner, ".")
		if !whole || !end || strings.ContainsAny(inner, "${}") || slices.ContainsFunc(path, func(p string) bool { return strings.TrimSpace(p) != p || p == "" }) {
			return rows.Shape{}, shapeWrong(field, fmt.Sprintf("is %q, which is not a reference that rdk knows", v), referenceHint)
		}
		if path[0] != rows.New && path[0] != rows.Old {
			return rows.Shape{}, shapeWrong(field, fmt.Sprintf("is %q, and a reference begins with new or old", v), referenceHint)
		}
		if len(path) == 1 {
			return rows.Shape{}, shapeWrong(field, fmt.Sprintf("is %q, which is a whole row", v), "name each field that the event should have, so that nothing leaves the table by accident")
		}
		if with, _ := has(on, path[0]); len(with) == 0 {
			return rows.Shape{}, noCopy(field, path[0], on)
		}
		return rows.Shape{From: path}, nil
	}
	fixed, problem := valueOf(v)
	if problem != "" {
		return rows.Shape{}, shapeWrong(field, problem, "give a text, a number, true or false, a reference, or a list or mapping of those")
	}
	return rows.Shape{Fixed: &fixed}, nil
}
