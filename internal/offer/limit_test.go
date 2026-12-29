package offer

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestOnlyAFreeTextMayHoldAValueOfTheCaller(t *testing.T) {
	setting := schema.Field{Name: "folder", Type: schema.StringType, InLimit: true, Description: "d", Example: "a/"}
	choice, number, list := setting, setting, setting
	choice.Choices = []string{"a"}
	number.Type = schema.IntType
	list.Type, list.Item = schema.ListType, &schema.Field{Type: schema.StringType}
	names, choices, nothing := list, list, list
	names.Item = &schema.Field{Type: schema.IdentifierType}
	choices.Item = &schema.Field{Type: schema.StringType, Choices: []string{"a"}}
	nothing.Item = nil
	for name, c := range map[string]struct {
		field schema.Field
		ok    bool
	}{"a text": {setting, true}, "a choice": {choice, false}, "a number": {number, false},
		"a list": {list, true}, "a list of names": {names, false}, "a list of choices": {choices, false}, "a list of nothing": {nothing, false}} {
		if err := (Offer{Description: "d", Settings: []schema.Field{c.field}}).Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
