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

func TestConditionsOfAPolicy(t *testing.T) {
	good := Condition{Operator: "StringLike", Key: "s3:prefix", Values: []Value{Literal("a/*")}}
	with := func(change func(*Condition)) Effect {
		c := good
		change(&c)
		return PolicyWith("Allow", []string{"s3:ListBucket"}, []Value{RefTo("arn", "")}, c)
	}
	if err := with(func(*Condition) {}).Valid(); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*Condition){
		"no operator": func(c *Condition) { c.Operator = "" },
		"no key":      func(c *Condition) { c.Key = "" },
		"no values":   func(c *Condition) { c.Values = nil },
		"a bad value": func(c *Condition) { c.Values = []Value{{}} },
	} {
		if with(change).Valid() == nil {
			t.Errorf("%s is valid", name)
		}
	}
}
