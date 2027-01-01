package settings

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func pullRequestPolicy(file string, missing values) parse.Definition {
	return parse.Definition{Kind: policy.PullRequest, Name: file, File: file, Attrs: m{policy.MissingReviewers: missing}}
}

func TestWhatAPullRequestDoes(t *testing.T) {
	prod := env("prod", "prod")
	for name, tt := range map[string]struct {
		defs []parse.Definition
		want string
	}{
		"rdk's own default":      {nil, "warn"},
		"for the type":           {[]parse.Definition{pullRequestPolicy("a.yaml", values{"prod": "fail"})}, "fail"},
		"for every type":         {[]parse.Definition{pullRequestPolicy("a.yaml", values{"default": "fail"})}, "fail"},
		"a shared one":           {[]parse.Definition{source("house", "v1.0.0", pullRequestPolicy("p.yaml", values{"prod": "fail"}))}, "fail"},
		"its own before another": {[]parse.Definition{source("house", "v1.0.0", pullRequestPolicy("p.yaml", values{"prod": "fail"})), pullRequestPolicy("a.yaml", values{"default": "warn"})}, "warn"},
	} {
		table, ds := Resolve(append([]parse.Definition{prod}, tt.defs...))
		if got := table.PullRequest(policy.MissingReviewers, "prod"); len(ds) > 0 || got != tt.want {
			t.Errorf("%s: %q, want %q: %+v", name, got, tt.want, ds)
		}
		if got := table.PullRequest(policy.DifferentReviewers, "prod"); got != "warn" {
			t.Errorf("%s: the other setting is %q", name, got)
		}
	}
}

func TestPoliciesForPullRequestsThatDoNotGoTogether(t *testing.T) {
	prod := env("prod-eu", "prod")
	shared := func(name string) parse.Definition {
		return source(name, "v1.0.0", pullRequestPolicy("p.yaml", values{"prod": "fail"}))
	}
	for name, tt := range map[string]struct {
		defs        []parse.Definition
		code, field string
	}{
		"twice":                      {[]parse.Definition{pullRequestPolicy("a.yaml", values{"prod": "fail"}), pullRequestPolicy("b.yaml", values{"prod": "warn"})}, diag.CodeDefaultDuplicate, "missing_reviewers.prod"},
		"the name of an environment": {[]parse.Definition{pullRequestPolicy("a.yaml", values{"prod-eu": "fail"})}, diag.CodePolicyTypeUnknown, "missing_reviewers.prod-eu"},
		"in two sources":             {[]parse.Definition{shared("one"), shared("two")}, diag.CodeDefaultDuplicate, "missing_reviewers"},
	} {
		_, ds := Resolve(append([]parse.Definition{prod}, tt.defs...))
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}
