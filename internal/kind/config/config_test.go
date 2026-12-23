package config_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func validate(t *testing.T, doc map[string]any) (map[string]any, error) {
	t.Helper()
	k := config.New().Schema()
	attrs, err := parse.ValidateSettings("config.yaml", "", k.Fields, doc)
	if err != nil {
		return nil, err
	}
	if k.Validate != nil {
		if fe := k.Validate(attrs); fe != nil {
			return nil, diag.New(diag.Diagnostic{Code: fe.Code, File: "config.yaml", Field: fe.Field, Summary: fe.Summary, Hint: fe.Hint})
		}
	}
	return attrs, nil
}

func TestRepositoryRules(t *testing.T) {
	long := strings.Repeat("a", 39)
	good := []string{"acme/acme", "Acme-Org/my.repo_1", "a/b", long + "/x", "o/" + strings.Repeat("n", 100), "o/.github", "o/...", "o/-x", "a-b-c/n"}
	bad := []string{"", "acme", "/x", "x/", "a/b/c", "-a/b", "a-/b", "a--b/n", "a_b/n", "o/.", "o/..", "o/has space", "o/" + strings.Repeat("n", 101), long + "a/x", "o/n@x", "https://github.com/a/b"}
	for _, r := range good {
		if _, err := validate(t, map[string]any{"name": "p", "repository": r}); err != nil {
			t.Errorf("repository %q rejected: %v", r, err)
		}
	}
	for _, r := range bad {
		_, err := validate(t, map[string]any{"name": "p", "repository": r})
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Errorf("repository %q accepted", r)
			continue
		}
		if d.Field != "repository" {
			t.Errorf("repository %q: field = %q", r, d.Field)
		}
	}
}

func TestRepositoryIsOptionalAndStateDefaults(t *testing.T) {
	attrs, err := validate(t, map[string]any{"name": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := attrs["repository"]; ok {
		t.Error("repository was invented")
	}
	want := map[string]any{"prefix": "rdk-terraform-state", "profile": "standard"}
	if !reflect.DeepEqual(attrs["state"], want) {
		t.Errorf("state = %#v, want %#v", attrs["state"], want)
	}
	if got := config.StatePrefix(attrs); got != "rdk-terraform-state" {
		t.Errorf("StatePrefix = %q", got)
	}
}

func TestStateSettings(t *testing.T) {
	attrs, err := validate(t, map[string]any{"name": "p", "state": map[string]any{"prefix": "my-state"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := config.StatePrefix(attrs); got != "my-state" {
		t.Errorf("StatePrefix = %q", got)
	}
	for doc, field := range map[string]string{"profile": "state.profile", "prefix": "state.prefix", "extra": "state.extra"} {
		state := map[string]any{doc: "Not Valid"}
		_, err := validate(t, map[string]any{"name": "p", "state": state})
		var d *diag.Error
		if !errors.As(err, &d) || d.Field != field {
			t.Errorf("state.%s: err = %v, want field %s", doc, err, field)
		}
	}
}

func TestRepositoryAccessor(t *testing.T) {
	if got := config.Repository(map[string]any{"repository": "o/n"}); got != "o/n" {
		t.Errorf("Repository = %q", got)
	}
	if got := config.Repository(map[string]any{}); got != "" {
		t.Errorf("Repository = %q, want empty", got)
	}
}

func TestSchemaIsDocumented(t *testing.T) {
	for _, f := range config.New().Schema().Fields {
		if f.Description == "" || f.Example == "" {
			t.Errorf("field %q lacks a description or example", f.Name)
		}
		for _, n := range f.Fields {
			if n.Description == "" || n.Example == "" {
				t.Errorf("field %q.%q lacks a description or example", f.Name, n.Name)
			}
		}
	}
}

func TestStateProfileDefaultsAndReadsTheSetting(t *testing.T) {
	if got := config.StateProfile(map[string]any{}); got != "standard" {
		t.Errorf("default = %q", got)
	}
	if got := config.StateProfile(map[string]any{"state": map[string]any{"profile": "standard"}}); got != "standard" {
		t.Errorf("set = %q", got)
	}
}

func TestRepositoryDescriptionWarnsAboutCapitalisation(t *testing.T) {
	for _, f := range config.New().Schema().Fields {
		if f.Name == "repository" {
			if !strings.Contains(f.Description, "capitalisation") {
				t.Errorf("description = %q", f.Description)
			}
			return
		}
	}
	t.Fatal("no repository field")
}

func TestRepositoryIDs(t *testing.T) {
	for _, field := range []string{"repository_id", "repository_owner_id"} {
		for _, good := range []string{"1", "41766555", "1508062318"} {
			if _, err := validate(t, map[string]any{"name": "p", field: good}); err != nil {
				t.Errorf("%s %q rejected: %v", field, good, err)
			}
		}
		for doc, bad := range map[string]any{"empty": "", "letters": "abc", "negative": "-1", "spaced": "1 2", "leading zero": "012", "zero": "0", "bare number": 41766555} {
			_, err := validate(t, map[string]any{"name": "p", field: bad})
			var d *diag.Error
			if !errors.As(err, &d) || d.Field != field {
				t.Errorf("%s %s (%v): err = %v, want an error on the field", field, doc, bad, err)
			}
		}
	}
	// A number YAML read without quotes is reported as a number, with the
	// quoting advice, like an account id.
	_, err := validate(t, map[string]any{"name": "p", "repository_id": 41766555})
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeNumberNotString {
		t.Errorf("unquoted id: err = %v, want %s", err, diag.CodeNumberNotString)
	}
}

func TestRepositoryIDAccessors(t *testing.T) {
	attrs := map[string]any{"repository_id": "1508062318", "repository_owner_id": "41766555"}
	if got := config.RepositoryID(attrs); got != "1508062318" {
		t.Errorf("RepositoryID = %q", got)
	}
	if got := config.RepositoryOwnerID(attrs); got != "41766555" {
		t.Errorf("RepositoryOwnerID = %q", got)
	}
	if config.RepositoryID(map[string]any{}) != "" || config.RepositoryOwnerID(map[string]any{}) != "" {
		t.Error("absent ids are not empty")
	}
}

func TestRepositoryIDDescriptionsExplainImmutableSubjects(t *testing.T) {
	for _, name := range []string{"repository_id", "repository_owner_id"} {
		f, ok := config.New().Schema().Field(name)
		if !ok {
			t.Fatalf("no %s field", name)
		}
		if !strings.Contains(f.Description, "immutable") || !strings.Contains(f.Description, "gh api") {
			t.Errorf("%s description does not explain immutable subjects and how to look it up: %q", name, f.Description)
		}
		if !f.RejectNumber {
			t.Errorf("%s does not reject unquoted numbers", name)
		}
	}
}
