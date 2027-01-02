package events

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func sharing(more map[string]any, roles ...map[string]any) map[string]any {
	entry := map[string]any{"events": []string{"placed"}, "granted_to_roles": roles}
	for name, v := range more {
		entry[name] = v
	}
	return map[string]any{PermissionsField: []map[string]any{entry}}
}

func TestPermissionsOfABus(t *testing.T) {
	if got := Permissions(map[string]any{"name": "events"}); got != nil {
		t.Errorf("a bus with none: %+v", got)
	}
	got := Permissions(sharing(map[string]any{"data_classification": "internal", "classification_lowered_from": []string{"protected"}, "classification_reason": " IDs \n"},
		map[string]any{"tags": map[string]any{"rdk:project": []string{"a"}, "rdk:environment": schema.ByType{"default": []string{"${environment}"}, "prod": []string{"prod", "stage"}}}},
		map[string]any{"path": []string{"/app/"}, "name": []string{"app-${environment}-*"}}))
	if len(got) != 1 || len(got[0].Roles) != 2 || !reflect.DeepEqual(got[0].Events, []string{"placed"}) {
		t.Fatalf("%+v", got)
	}
	if s := got[0].Stated; s == nil || s.Class != "internal" || s.Reason != "IDs" || !slices.Equal(s.LoweredFrom, []string{"protected"}) || s.Field != "subscribe_permissions[0].data_classification" {
		t.Errorf("what it says of the data: %+v", s)
	}
	for _, c := range []struct {
		role     int
		env, typ string
		want     Role
	}{
		{0, "dev-2", "dev", Role{Tags: map[string][]string{"rdk:project": {"a"}, "rdk:environment": {"dev-2"}}}},
		{0, "prod", "prod", Role{Tags: map[string][]string{"rdk:project": {"a"}, "rdk:environment": {"prod", "stage"}}}},
		{1, "dev", "dev", Role{Tags: map[string][]string{}, Paths: []string{"/app/"}, Names: []string{"app-dev-*"}}},
	} {
		if role := got[0].Roles[c.role].In(c.env, c.typ); !reflect.DeepEqual(role, c.want) {
			t.Errorf("role %d in %s: %+v, want %+v", c.role, c.env, role, c.want)
		}
	}
}

func TestARoleThatIsTheSameEverywhere(t *testing.T) {
	for name, c := range map[string]struct {
		role map[string]any
		want bool
	}{
		"only a project":               {map[string]any{"tags": map[string]any{"rdk:project": []string{"a"}}}, true},
		"one environment by its name":  {map[string]any{"tags": map[string]any{"rdk:environment": []string{"dev"}}}, true},
		"the bus's environment":        {map[string]any{"tags": map[string]any{"rdk:environment": []string{"${environment}"}}}, false},
		"in the name":                  {map[string]any{"path": []string{"/app/"}, "name": []string{"app-${environment}-*"}}, false},
		"in one of two names":          {map[string]any{"name": []string{"app-${environment}-*", "app"}}, true},
		"by type":                      {map[string]any{"path": schema.ByType{"default": []string{"/test/"}, "prod": []string{"/prod/"}}}, false},
		"by type, and always the same": {map[string]any{"path": schema.ByType{"default": []string{"/a/"}, "prod": []string{"/a/"}}}, true},
		"by type, with one in common":  {map[string]any{"path": schema.ByType{"default": []string{"/a/", "/b/"}, "prod": []string{"/a/"}}}, true},
	} {
		if got := Permissions(sharing(nil, c.role))[0].Roles[0].Everywhere(); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestARoleOfAnyProject(t *testing.T) {
	environment := map[string]any{"rdk:environment": []string{"${environment}"}}
	for name, c := range map[string]struct {
		role map[string]any
		want bool
	}{
		"only the environment":         {map[string]any{"tags": environment}, true},
		"a project":                    {map[string]any{"tags": map[string]any{"rdk:project": []string{"a"}}}, false},
		"another tag":                  {map[string]any{"tags": map[string]any{"team": []string{"a"}}}, false},
		"every name":                   {map[string]any{"name": []string{"*"}}, true},
		"a name by its end":            {map[string]any{"name": []string{"*-deploy"}}, true},
		"a name by its beginning":      {map[string]any{"name": []string{"app-*"}}, false},
		"only an environment's name":   {map[string]any{"name": []string{"${environment}-*"}}, true},
		"one of two names":             {map[string]any{"name": []string{"app-*", "*"}}, true},
		"a path":                       {map[string]any{"path": []string{"/app/"}, "name": []string{"*"}}, false},
		"the root, and any name":       {map[string]any{"path": []string{"/"}, "name": []string{"*-deploy"}}, true},
		"any path, and a name":         {map[string]any{"path": []string{"/*/"}, "name": []string{"app"}}, false},
		"every name in one type only":  {map[string]any{"name": schema.ByType{"default": []string{"app"}, "prod": []string{"*"}}}, true},
		"a tag, and then every name":   {map[string]any{"tags": map[string]any{"team": []string{"a"}}, "name": []string{"*"}}, false},
		"the environment, and one app": {map[string]any{"tags": environment, "name": []string{"app-*"}}, false},
	} {
		if got := Permissions(sharing(nil, c.role))[0].Roles[0].AnyProject(); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestMistakesInPermissions(t *testing.T) {
	ok := map[string]any{"name": []string{"app-*"}}
	for name, c := range map[string]struct {
		attrs             map[string]any
		code, field, says string
	}{
		"fine":                       {sharing(nil, ok), "", "", ""},
		"every role, and it says so": {sharing(nil, map[string]any{"name": []string{"*"}}), "", "", ""},
		"no description":             {sharing(nil, ok, map[string]any{}), diag.CodeSubscribeRole, "subscribe_permissions[0].granted_to_roles[1]", "does not say which"},
		"no tags in tags":            {sharing(nil, map[string]any{"tags": map[string]any{}}), diag.CodeSubscribeRole, "subscribe_permissions[0].granted_to_roles[0]", "does not say which"},
		"one tag twice":              {sharing(nil, map[string]any{"tags": map[string]any{"Team": []string{"a"}, "team": []string{"b"}}}), diag.CodeSubscribeRole, "subscribe_permissions[0].granted_to_roles[0].tags.team", "same tag"},
		"every path":                 {sharing(nil, map[string]any{"path": []string{"/"}}), diag.CodeSubscribeRole, "subscribe_permissions[0].granted_to_roles[0].path", "every role"},
		"every path for one type":    {sharing(nil, map[string]any{"path": schema.ByType{"default": []string{"/a/"}, "prod": []string{"/"}}}), diag.CodeSubscribeRole, "subscribe_permissions[0].granted_to_roles[0].path", "prod"},
		"the root with a name":       {sharing(nil, map[string]any{"path": []string{"/"}, "name": []string{"app"}}), "", "", ""},
		"a reason for nothing":       {sharing(map[string]any{"classification_reason": "x"}, ok), diag.CodeFieldNeedsAnother, "subscribe_permissions[0].classification_reason", "data_classification"},
		"lowered to nothing":         {sharing(map[string]any{"classification_lowered_from": []string{"x"}}, ok), diag.CodeFieldNeedsAnother, "subscribe_permissions[0].classification_lowered_from", "data_classification"},
		"a reason that hides":        {sharing(map[string]any{"data_classification": "a", "classification_reason": "IDs \u202e only"}, ok), diag.CodeFieldBadFormat, "subscribe_permissions[0].classification_reason", ""},
	} {
		err := CheckPermissions(c.attrs)
		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %+v", name, err)
			}
			continue
		}
		if err == nil || err.Code != c.code || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}
