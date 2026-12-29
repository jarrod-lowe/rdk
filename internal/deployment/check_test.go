package deployment

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

var checkView = View{Environments: []ViewEnvironment{
	{Name: "dev", Account: "workloads-dev"},
	{Name: "prod", Account: "workloads-prod"},
}}

func checkFile() File {
	return File{
		Path:         Path{"github.com", "acme", "app"},
		File:         "rdk/deployments/github.com/acme/app.yaml",
		RepositoryID: "1508062318", OwnerID: "41766555",
		Accounts: map[string]string{
			"workloads-dev": "111111111111", "workloads-prod": "111111111112",
		},
		Environments: map[string]Environment{
			"dev": {Region: "ap-southeast-2"}, "prod": {Region: "ap-southeast-2"},
		},
	}
}

func codes(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code+" "+d.Field)
	}
	return out
}

func TestCheckAcceptsAnExactFile(t *testing.T) {
	if got := Check(checkFile(), checkView); len(got) != 0 {
		t.Errorf("diagnostics = %v", codes(got))
	}
}

func TestCheckIsExact(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*File)
		want   []string
	}{
		{"account missing", func(f *File) { delete(f.Accounts, "workloads-prod") },
			[]string{diag.CodeDeploymentAccountMissing + " aws.accounts.workloads-prod"}},
		{"account unused", func(f *File) { f.Accounts["spare"] = "111111111113" },
			[]string{diag.CodeDeploymentAccountUnused + " aws.accounts.spare"}},
		{"environment missing", func(f *File) { delete(f.Environments, "dev") },
			[]string{diag.CodeDeploymentEnvironmentMissing + " environments.dev"}},
		{"environment unknown", func(f *File) { f.Environments["qa"] = Environment{Region: "ap-southeast-2"} },
			[]string{diag.CodeDeploymentEnvironmentUnknown + " environments.qa"}},
		{"several, in a fixed order", func(f *File) {
			delete(f.Accounts, "workloads-dev")
			delete(f.Environments, "prod")
			f.Accounts["zeta"] = "111111111119"
			f.Accounts["alpha"] = "111111111118"
			f.Environments["qa"] = Environment{Region: "ap-southeast-2"}
		}, []string{
			diag.CodeDeploymentAccountMissing + " aws.accounts.workloads-dev",
			diag.CodeDeploymentAccountUnused + " aws.accounts.alpha",
			diag.CodeDeploymentAccountUnused + " aws.accounts.zeta",
			diag.CodeDeploymentEnvironmentMissing + " environments.prod",
			diag.CodeDeploymentEnvironmentUnknown + " environments.qa",
		}},
	}
	for _, c := range cases {
		f := checkFile()
		c.mutate(&f)
		got := Check(f, checkView)
		if !reflect.DeepEqual(codes(got), c.want) {
			t.Errorf("%s: got %v, want %v", c.name, codes(got), c.want)
		}
		for _, d := range got {
			if d.File != f.File {
				t.Errorf("%s: %s names file %q, want %q", c.name, d.Code, d.File, f.File)
			}
			if !strings.Contains(d.Summary, f.File) && !strings.Contains(d.Summary, "environment") && !strings.Contains(d.Summary, "account") {
				t.Errorf("%s: summary %q names neither the key nor the file", c.name, d.Summary)
			}
			if d.Hint == "" {
				t.Errorf("%s: %s has no hint", c.name, d.Code)
			}
		}
	}
}

// Two environments may share an account name, and two names may share a
// number: neither is an error, and an account used twice is reported once.
func TestCheckSharedAccounts(t *testing.T) {
	view := View{Environments: []ViewEnvironment{
		{Name: "dev", Account: "shared"}, {Name: "stage", Account: "shared"}, {Name: "prod", Account: "other"},
	}}
	f := File{Path: Path{"github.com", "a", "b"}, File: "f", RepositoryID: "1", OwnerID: "2",
		Accounts:     map[string]string{"shared": "111111111111", "other": "111111111111"},
		Environments: map[string]Environment{"dev": {}, "stage": {}, "prod": {}}}
	if got := Check(f, view); len(got) != 0 {
		t.Errorf("diagnostics = %v", codes(got))
	}
	delete(f.Accounts, "shared")
	got := Check(f, view)
	if want := []string{diag.CodeDeploymentAccountMissing + " aws.accounts.shared"}; !reflect.DeepEqual(codes(got), want) {
		t.Errorf("got %v, want %v", codes(got), want)
	}
}

func TestCheckIsIndependentOfViewOrder(t *testing.T) {
	f := checkFile()
	f.Accounts = map[string]string{}
	f.Environments = map[string]Environment{}
	rev := View{Environments: []ViewEnvironment{checkView.Environments[1], checkView.Environments[0]}}
	if a, b := codes(Check(f, checkView)), codes(Check(f, rev)); !reflect.DeepEqual(a, b) {
		t.Errorf("order dependent: %v vs %v", a, b)
	}
}

// Check is not wired in: the whole package is data; it never reads or changes
// its inputs.
func TestCheckDoesNotChangeItsInputs(t *testing.T) {
	f := checkFile()
	delete(f.Accounts, "workloads-prod")
	before := checkFile()
	delete(before.Accounts, "workloads-prod")
	Check(f, checkView)
	if !reflect.DeepEqual(f, before) {
		t.Error("Check changed the file")
	}
}

// GitHub's ids are needed once the file lists an account or an environment;
// a file with neither needs none.
func TestCheckNeedsTheIDsOnceTheFileListsAnythingToDeploy(t *testing.T) {
	withIDs := func(f File) File { f.RepositoryID, f.OwnerID = "1508062318", "41766555"; return f }
	empty := File{Path: Path{"github.com", "Acme-Org", "acme"}, File: "rdk/deployments/github.com/Acme-Org/acme.yaml",
		Accounts: map[string]string{}, Environments: map[string]Environment{}}
	if got := Check(empty, View{}); len(got) != 0 {
		t.Errorf("an empty file without ids: %v", codes(got))
	}
	for name, mutate := range map[string]func(*File){
		"an environment": func(f *File) { f.Environments["dev"] = Environment{Region: "ap-southeast-2"} },
		"an account":     func(f *File) { f.Accounts["workloads-dev"] = "111111111111" },
	} {
		f := empty
		f.Accounts, f.Environments = map[string]string{}, map[string]Environment{}
		mutate(&f)
		var ids []diag.Diagnostic
		for _, d := range Check(f, View{Environments: []ViewEnvironment{{Name: "dev", Account: "workloads-dev"}}}) {
			if d.Code == diag.CodeDeploymentIDsMissing {
				ids = append(ids, d)
			}
		}
		if len(ids) != 1 {
			t.Fatalf("%s: ids-missing diagnostics = %v", name, ids)
		}
		d := ids[0]
		if d.File != f.File || d.Field != "github" {
			t.Errorf("%s: file/field = %q/%q", name, d.File, d.Field)
		}
		for _, want := range []string{"immutable", "OIDC", "gh api repos/Acme-Org/acme --jq .id", "gh api repos/Acme-Org/acme --jq .owner.id", f.File} {
			if !strings.Contains(d.Summary+" "+d.Hint, want) {
				t.Errorf("%s: message lacks %q:\n%s\n%s", name, want, d.Summary, d.Hint)
			}
		}
		// With the ids, nothing is said.
		for _, d := range Check(withIDs(f), View{Environments: []ViewEnvironment{{Name: "dev", Account: "workloads-dev"}}}) {
			if d.Code == diag.CodeDeploymentIDsMissing {
				t.Errorf("%s: with ids: %v", name, d)
			}
		}
	}
	// One id is not both.
	f := empty
	f.Environments = map[string]Environment{"dev": {Region: "ap-southeast-2"}}
	f.RepositoryID = "1"
	found := false
	for _, d := range Check(f, View{}) {
		found = found || d.Code == diag.CodeDeploymentIDsMissing
	}
	if !found {
		t.Error("only the repository id was given, and nothing was said")
	}
}

// An alarm can only send to a topic in its own region and partition. The account may differ.
func TestCheckHoldsTheAlarmTopicToTheRegion(t *testing.T) {
	const field = "environments.dev.alarm_topic"
	for topic, bad := range map[string]bool{
		"": false,
		"arn:aws:sns:ap-southeast-2:111111111111:on-call":    false,
		"arn:aws:sns:ap-southeast-2:999999999999:on-call":    false,
		"arn:aws:sns:us-east-1:111111111111:on-call":         true,
		"arn:aws-cn:sns:ap-southeast-2:111111111111:on-call": true,
	} {
		f := File{File: "f.yaml", RepositoryID: "1", OwnerID: "2", Accounts: map[string]string{"main": "111111111111"},
			Environments: map[string]Environment{"dev": {Region: "ap-southeast-2", AlarmTopic: topic}}}
		got := Check(f, View{Environments: []ViewEnvironment{{Name: "dev", Account: "main"}}})
		if !bad && len(got) != 0 {
			t.Errorf("%q: %v", topic, codes(got))
		}
		if bad && (len(got) != 1 || got[0].Code != diag.CodeDeploymentAlarmTopicRegion || got[0].Field != field || got[0].File != "f.yaml") {
			t.Errorf("%q: %v", topic, got)
		}
	}
}
