package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

const (
	mailYAML = "kind: terraform\nname: raw-email\ndescription: Gets one email\noutputs:\n" +
		"  endpoint_url: { description: Where to call it }\n  function_arn: { description: The function }\n"
	publisherYAML = "kind: published-addresses\nname: entry-points\ndescription: Where the raw emails are\naddresses:\n" +
		"  raw-email: { target: raw-email, values: { url: endpoint_url, arn: function_arn } }\n"
	readerYAML = "kind: external-addresses\nname: core\ndescription: The mail service\nproject: jmail-core\naddresses:\n  api: [url, arn]\n"
)

func addressDefs(t *testing.T) []parse.Definition {
	return defsOf(t, map[string]string{
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
		"rdk/raw-email.yaml": mailYAML, "rdk/entry-points.yaml": publisherYAML, "rdk/core.yaml": readerYAML,
	})
}

// The reader asks for the other project's names, in its own environment.
func TestAddressesAreNamedForPublisherAndReader(t *testing.T) {
	table, ds := NameTable(addressDefs(t), naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for env, inputs := range map[string]map[string]string{
		"dev":  {"entry-points raw-email/url": "/published/dev/demo/raw-email/url", "core path": "/published/dev/jmail-core/", "core api/arn": "/published/dev/jmail-core/api/arn"},
		"prod": {"entry-points raw-email/arn": "/published/prod/demo/raw-email/arn", "core path": "/published/prod/jmail-core/", "core api/url": "/published/prod/jmail-core/api/url"},
	} {
		for k, want := range inputs {
			resource, input, _ := strings.Cut(k, " ")
			if got, _ := table.Get(env, resource, input); got != want {
				t.Errorf("%s %s = %q, want %q", env, k, got, want)
			}
		}
	}
	for resource, theirs := range map[string]bool{"entry-points": false, "core": true} {
		items := table.Names("dev", resource)
		if len(items) == 0 {
			t.Errorf("%s has no names", resource)
		}
		for _, it := range items {
			if it.Theirs != theirs {
				t.Errorf("%s: %+v", resource, it)
			}
		}
	}
}

// Permissions are built on the paths, and other projects look for the names, so each answer is
// checked, whichever policy gave it.
func TestABadAnswerAboutPublishedAddressesIsRefused(t *testing.T) {
	defs := addressDefs(t)
	all := func(f func(env string) string) func(naming.Environment) (string, error) {
		return func(e naming.Environment) (string, error) {
			if e.Account != "" || e.Region != "" || e.Type == "" {
				t.Errorf("the policy was given %+v", e)
			}
			return f(e.Name), nil
		}
	}
	project := func(f func(project, env string) string) func(string, naming.Environment) (string, error) {
		return func(p string, e naming.Environment) (string, error) {
			if e.Account != "" || e.Region != "" || e.Type == "" {
				t.Errorf("the policy was given %+v", e)
			}
			return f(p, e.Name), nil
		}
	}
	name := func(f func(project, env, address, value string) string) func(string, naming.Environment, string, string) (string, error) {
		return func(p string, e naming.Environment, address, value string) (string, error) {
			if e.Account != "" || e.Region != "" || e.Type == "" {
				t.Errorf("the policy was given %+v", e)
			}
			return f(p, e.Name, address, value), nil
		}
	}
	for title, c := range map[string]struct {
		policy fakePolicy
		code   string
		want   string
	}{
		"a malformed path":            {fakePolicy{published: all(func(e string) string { return "published/" + e })}, diag.CodeInternal, "begin and end"},
		"every parameter":             {fakePolicy{published: all(func(string) string { return "/" })}, diag.CodeInternal, "every parameter in the account"},
		"one path for two":            {fakePolicy{published: all(func(string) string { return "/published/" }), projectPublished: project(func(p, e string) string { return "/published/" + p + "/" })}, diag.CodeInternal, "one holds the other"},
		"a project outside":           {fakePolicy{projectPublished: project(func(p, e string) string { return "/other/" + e + "/" + p + "/" })}, diag.CodeInternal, "is not inside"},
		"a project that has all":      {fakePolicy{projectPublished: project(func(p, e string) string { return "/published/" + e + "/" })}, diag.CodeInternal, "is not inside"},
		"one path for every project":  {fakePolicy{projectPublished: project(func(p, e string) string { return "/published/" + e + "/x/" })}, diag.CodeInternal, "another project overlap"},
		"parameters of its own there": {fakePolicy{parameters: project(func(p, e string) string { return "/published/" + e + "/own/" + p + "/" })}, diag.CodeInternal, "only this one's"},
		"this project's there": {fakePolicy{parameters: project(func(p, e string) string {
			if p == "demo" {
				return "/published/" + e + "/own/"
			}
			return "/" + p + "/" + e + "/"
		})}, diag.CodeNameNotPossible, "own SSM parameters"},
		"no path": {fakePolicy{published: func(naming.Environment) (string, error) { return "", errors.New("no way") }}, diag.CodeNameNotPossible, "no way"},
		"a name outside": {fakePolicy{publishedName: name(func(p, e, a, v string) string { return "/published/" + e + "/x/" + a + "/" + v })}, diag.CodeInternal,
			"is not inside the project's path"},
		"one name for two": {fakePolicy{publishedName: name(func(p, e, a, v string) string { return "/published/" + e + "/" + p + "/" + a })}, diag.CodeInternal, "for both"},
		"no name":          {fakePolicy{publishedName: func(string, naming.Environment, string, string) (string, error) { return "", errors.New("no way") }}, diag.CodeNameNotPossible, "no way"},
	} {
		c.policy.name = naming.Default{}.NewNamer().Name
		_, ds := NameTable(defs, c.policy)
		if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return strings.Contains(d.Summary, c.want) }) {
			t.Errorf("%s: no diagnostic says %q: %+v", title, c.want, ds)
		}
		for _, d := range ds {
			if d.Code != c.code {
				t.Errorf("%s: %+v", title, d)
			}
		}
	}
}

// rdk apply refuses such a project before it asks for any name. The policy's answers are
// checked all the same.
func TestAProjectCalledPublishedIsRefused(t *testing.T) {
	defs := addressDefs(t)
	for i := range defs {
		if defs[i].Kind == "config" {
			defs[i].Attrs["name"] = "published"
		}
	}
	_, ds := NameTable(defs, naming.Default{})
	if len(ds) != 2 || ds[0].Code != diag.CodeNameNotPossible || ds[0].File != "config.yaml" || !strings.Contains(ds[0].Hint, "rename the project") {
		t.Errorf("diagnostics = %+v", ds)
	}
}
