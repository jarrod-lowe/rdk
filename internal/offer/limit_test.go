package offer

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestOnlyAFreeTextMayHoldAValueOfTheCaller(t *testing.T) {
	setting := schema.Field{Name: "folder", Type: schema.StringType, InLimit: true, Description: "d", Example: "a/"}
	choice, number := setting, setting
	choice.Choices = []string{"a"}
	number.Type = schema.IntType
	for name, c := range map[string]struct {
		field schema.Field
		ok    bool
	}{"a text": {setting, true}, "a choice": {choice, false}, "a number": {number, false}} {
		if err := (Offer{Description: "d", Settings: []schema.Field{c.field}}).Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
