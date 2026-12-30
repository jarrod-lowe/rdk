package deployment

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Every field is described and exemplified (DD-13: a field without
// documentation is a bug), every pattern compiles and has its words, and the
// shape is the one the design gives.
func TestSchemaIsDocumentedAndCoherent(t *testing.T) {
	k := Schema()
	if k.Name == "" || k.Description == "" {
		t.Errorf("schema has no name or description: %q / %q", k.Name, k.Description)
	}
	var walk func(owner string, fields []schema.Field)
	walk = func(owner string, fields []schema.Field) {
		if len(fields) == 0 {
			t.Errorf("%s has no fields", owner)
		}
		for _, f := range fields {
			where := owner + "." + f.Name
			if f.Name == "" || strings.TrimSpace(f.Description) == "" || strings.TrimSpace(f.Example) == "" {
				t.Errorf("%s lacks a name, description or example", where)
			}
			if f.Pattern != "" {
				if _, err := regexp.Compile(f.Pattern); err != nil {
					t.Errorf("%s: pattern: %v", where, err)
				}
				if f.PatternHint == "" {
					t.Errorf("%s: pattern without a hint", where)
				}
			}
			if f.Type == schema.ObjectType {
				walk(where, f.Fields)
			}
			if f.Item != nil {
				if f.Item.Description == "" || f.Item.Example == "" {
					t.Errorf("%s: its item lacks a description or example", where)
				}
				if f.Item.Type == schema.ObjectType {
					walk(where+"[]", f.Item.Fields)
				}
			}
			if (f.Type == schema.ListType || f.Type == schema.MapType) && f.Item == nil {
				t.Errorf("%s has no item", where)
			}
		}
	}
	walk(k.Name, k.Fields)

	paths := map[string]schema.Field{}
	var collect func(prefix string, fields []schema.Field)
	collect = func(prefix string, fields []schema.Field) {
		for _, f := range fields {
			paths[prefix+f.Name] = f
			if f.Type == schema.ObjectType {
				collect(prefix+f.Name+".", f.Fields)
			}
			if f.Type == schema.MapType && f.Item != nil && f.Item.Type == schema.ObjectType {
				collect(prefix+f.Name+".*.", f.Item.Fields)
			}
		}
	}
	collect("", k.Fields)
	for _, name := range []string{"github.repository_id", "github.owner_id", "aws.state_prefix", "aws.state_profile", "aws.accounts", "environments", "environments.*.region", "environments.*.reviewers", "environments.*.alarm_topic"} {
		if _, ok := paths[name]; !ok {
			t.Errorf("schema has no %s", name)
		}
	}
	for _, name := range []string{"github.repository_id", "github.owner_id", "environments.*.region"} {
		if !paths[name].Required {
			t.Errorf("%s is not required", name)
		}
	}
	for _, name := range []string{"github", "aws", "aws.state_prefix", "aws.state_profile", "aws.accounts", "environments", "environments.*.reviewers", "environments.*.alarm_topic"} {
		if paths[name].Required {
			t.Errorf("%s is required", name)
		}
	}
	if got := paths["aws.state_prefix"].Default; got != "rdk-terraform-state" {
		t.Errorf("state_prefix default = %v", got)
	}
	if got := paths["aws.state_profile"].Default; got != "standard" {
		t.Errorf("state_profile default = %v", got)
	}
}
