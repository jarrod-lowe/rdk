package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// envIn is an environment definition, which holds no data of a deployment: its
// account is a name.
func envIn(name, typ, account string) string {
	return "kind: environment\nname: " + name + "\ndescription: d\ntype: " + typ + "\naccount: " + account + "\n"
}

// depFile is a deployment file with the given ids, accounts (name to number)
// and environments (name to the text inside the braces).
func depFile(accounts map[string]string, envs map[string]string, aws string) string {
	var b strings.Builder
	b.WriteString("github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\naws:\n" + aws + "  accounts:\n")
	for _, n := range sortedKeys(accounts) {
		b.WriteString("    " + n + ": \"" + accounts[n] + "\"\n")
	}
	b.WriteString("environments:\n")
	for _, n := range sortedKeys(envs) {
		b.WriteString("  " + n + ": {" + envs[n] + "}\n")
	}
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

const (
	sydney = "region: ap-southeast-2"
	oneDep = "rdk/deployments/github.com/acme-org/demo.yaml"
)

// The prefix of the state bucket is the deployment's, and each deployment file
// is checked on its own.
func TestStatePrefixTooLongReportsTheRoom(t *testing.T) {
	// <prefix>-<12 digits>-<region>-an: 17 + len(region) + len(prefix) <= 63.
	// ap-southeast-2 is 14 characters, so 32 fit; us-east-1 is 9, so 37 fit.
	at := func(n int) string { return strings.Repeat("a", n) }
	run := func(prefix string) error {
		_, err := Run(repoOf(t, map[string]string{
			"rdk/sydney.yaml": envIn("sydney", "development", "main"),
			"rdk/virgin.yaml": envIn("virgin", "development", "main"),
			// Shares sydney's account and region, so its bucket: one error
			// for the bucket, not one per environment.
			"rdk/sydney2.yaml": envIn("sydney2", "stage", "main"),
			oneDep: depFile(map[string]string{"main": "123456789012"},
				map[string]string{"sydney": sydney, "virgin": "region: us-east-1", "sydney2": sydney}, "  state_prefix: "+prefix+"\n"),
		}), "v")
		return err
	}
	if err := run(at(32)); err != nil {
		t.Fatalf("32 characters: %v", err)
	}
	err := run(at(33))
	wantCodes(t, err, diag.CodeStatePrefixTooLong)
	for _, want := range []string{"sydney", "sydney2", "ap-southeast-2", "32"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "virgin") {
		t.Errorf("message %q names an environment that fits", err)
	}
	var d *diag.Error
	if !errors.As(err, &d) || d.File != oneDep || d.Field != "aws.state_prefix" {
		t.Errorf("diagnostic = %+v, want the deployment file and its field", d)
	}
	wantCodes(t, run(at(38)), diag.CodeStatePrefixTooLong, diag.CodeStatePrefixTooLong)
}

func TestStatePrefixWithAnS3ReservedPrefixIsRefused(t *testing.T) {
	run := func(prefix string) error {
		_, err := Run(repoOf(t, map[string]string{
			"rdk/dev.yaml": devYAML,
			oneDep:         depFile(map[string]string{"workloads-dev": "123456789012"}, map[string]string{"dev": sydney}, "  state_prefix: "+prefix+"\n"),
		}), "v")
		return err
	}
	for _, p := range []string{"xn--state", "sthree-state", "amzn-s3-demo-state"} {
		err := run(p)
		if err == nil {
			t.Errorf("%s: accepted", p)
			continue
		}
		wantCodes(t, err, diag.CodeStatePrefixReserved)
		if !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), oneDep) {
			t.Errorf("message %q lacks %q or the file", err, p)
		}
	}
	for _, p := range []string{"xn-state", "amzn-s3-demo", "my-sthree-state", "s3-state"} {
		if err := run(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestProductionWithoutReviewersWarnsInTheDeploymentFile(t *testing.T) {
	run := func(envs string) []string {
		res, err := Run(repoOf(t, map[string]string{
			"rdk/prod.yaml": envIn("prod", "production", "workloads-prod"),
			"rdk/dev.yaml":  devYAML,
			oneDep: depFile(map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"},
				map[string]string{"dev": sydney, "prod": envs}, ""),
		}), "v")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, w := range res.Warnings {
			if w.Code == diag.CodeProductionUnreviewed {
				got = append(got, w.File+":"+w.Field)
			}
		}
		return got
	}
	want := []string{oneDep + ":environments.prod.reviewers"}
	if got := run(sydney + ", reviewers: []"); !slices.Equal(got, want) {
		t.Errorf("with an empty reviewers list: %v", got)
	}
	if got := run(sydney); !slices.Equal(got, want) {
		t.Errorf("without reviewers: %v", got)
	}
	if got := run(sydney + ", reviewers: [acme-org/platform]"); len(got) != 0 {
		t.Errorf("with reviewers: %v", got)
	}
}

// Each deployment is checked on its own and the diagnostics name its own file:
// two deployments with the same long prefix and unreviewed production
// environments get two sets.
func TestDeploymentChecksRunPerDeploymentAndNameItsFile(t *testing.T) {
	mk := func(file string) deployment.Deployment {
		return deployment.Deployment{
			File: file, StatePrefix: "a-very-long-prefix-that-leaves-no-room-in-any-bucket-name",
			Accounts: map[string]string{"main": "123456789012"},
			Environments: map[string]deployment.DeployedEnvironment{
				"prod": {AccountName: "main", Account: "123456789012", Region: "ap-southeast-2", Reviewers: []string{}, File: file},
			},
		}
	}
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		{Kind: "environment", Name: "prod", File: "prod.yaml", Attrs: map[string]any{"name": "prod", "type": "production", "account": "main"}},
	}
	ds := checkDeployment(defs, []deployment.Deployment{mk("rdk/deployments/github.com/a/one.yaml"), mk("rdk/deployments/github.com/a/two.yaml")})
	var got []string
	for _, d := range ds {
		got = append(got, d.Code+" "+d.File)
	}
	want := []string{
		diag.CodeStatePrefixTooLong + " rdk/deployments/github.com/a/one.yaml",
		diag.CodeStatePrefixTooLong + " rdk/deployments/github.com/a/two.yaml",
		diag.CodeProductionUnreviewed + " rdk/deployments/github.com/a/one.yaml",
		diag.CodeProductionUnreviewed + " rdk/deployments/github.com/a/two.yaml",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics:\n%v\nwant\n%v", got, want)
	}
}

// The checks read definitions, not their order: the same files, in any order,
// report the same diagnostics.
func TestDeploymentChecksDoNotDependOnOrder(t *testing.T) {
	prefix := strings.Repeat("a", 40)
	files := map[string]string{
		"rdk/a.yaml": envIn("a", "production", "main"),
		"rdk/b.yaml": envIn("b", "production", "main"),
		"rdk/deployments/github.com/acme-org/one.yaml": depFile(map[string]string{"main": "111111111111"}, map[string]string{"a": sydney, "b": "region: us-east-1"}, "  state_prefix: "+prefix+"\n"),
		"rdk/deployments/github.com/acme-org/two.yaml": depFile(map[string]string{"main": "222222222222"}, map[string]string{"a": sydney, "b": "region: us-east-1"}, "  state_prefix: "+prefix+"\n"),
	}
	m := repoOf(t, files)
	defs, _, err := parse.Dir(m, DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	loaded, _, err := deployment.Load(m, deployment.DefaultDir)
	if err != nil {
		t.Fatal(err)
	}
	deps, ds := resolveDeployments(defs, loaded)
	want := append(slices.Clone(ds), checkDeployment(defs, deps)...)
	if len(want) != 8 {
		t.Fatalf("diagnostics = %+v, want two prefixes and two warnings for each file", want)
	}
	for i := 1; i < len(loaded); i++ {
		rot := append(slices.Clone(loaded[i:]), loaded[:i]...)
		d2, ds2 := resolveDeployments(defs, rot)
		got := append(slices.Clone(ds2), checkDeployment(defs, d2)...)
		if !slices.EqualFunc(got, want, func(a, b diag.Diagnostic) bool {
			return a.Code == b.Code && a.File == b.File && a.Field == b.Field && a.Summary == b.Summary
		}) {
			t.Errorf("rotation %d differs:\n%+v\nwant\n%+v", i, got, want)
		}
	}
}
