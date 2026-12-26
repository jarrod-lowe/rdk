package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	prodYAML = "kind: environment\nname: prod\ndescription: Production\ntype: production\naccount: workloads-prod\n"
)

func twoEnvFiles(extra map[string]string) map[string]string {
	files := map[string]string{
		"rdk/dev.yaml":  devYAML,
		"rdk/prod.yaml": prodYAML,
		oneDep: depFile(map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"},
			map[string]string{"dev": sydney, "prod": "region: us-east-1, reviewers: [acme-org/platform]"}, ""),
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

// rdk apply reads every deployment file and writes one JSON for each, at its
// own path, holding its data; nothing else holds it.
func TestRunGeneratesOneJSONPerDeploymentFile(t *testing.T) {
	forkFile := depFile(map[string]string{"workloads-dev": "333333333333", "workloads-prod": "444444444444"},
		map[string]string{"dev": "region: eu-west-1", "prod": "region: eu-west-2, reviewers: [someone]"}, "  state_prefix: fork-state\n")
	m := repoOf(t, twoEnvFiles(map[string]string{"rdk/deployments/github.com/someone/demo.yaml": forkFile}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	own, err := m.ReadFile("rdk-managed/deployments/github.com/acme-org/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	fork, err := m.ReadFile("rdk-managed/deployments/github.com/someone/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"repository": "acme-org/demo"`, "111111111111", "222222222222", "us-east-1", "acme-org/platform"} {
		if !strings.Contains(string(own), want) {
			t.Errorf("acme-org's JSON lacks %q", want)
		}
	}
	for _, want := range []string{`"repository": "someone/demo"`, "333333333333", "444444444444", "eu-west-1", "eu-west-2", "fork-state"} {
		if !strings.Contains(string(fork), want) {
			t.Errorf("someone's JSON lacks %q", want)
		}
	}
	for _, not := range []string{"333333333333", "eu-west-1", "someone", "fork-state"} {
		if strings.Contains(string(own), not) {
			t.Errorf("acme-org's JSON holds the other deployment's %q", not)
		}
	}
}

// With environments but no deployment file, apply still generates all that is
// data-free; there is simply no deployment JSON. (The pipeline and scripts
// fail in a repository that has no file, naming the path they expected.)
func TestRunWithNoDeploymentFilesGeneratesTheDataFreeOutput(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/photos.yaml": photosYAML, noDeployment: ""})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if res.FilesWritten == 0 {
		t.Fatal("nothing written")
	}
	for p := range m.Files() {
		if strings.HasPrefix(p, "rdk-managed/deployments/") {
			t.Errorf("unexpected %s", p)
		}
	}
	for _, p := range []string{"rdk-managed/pipeline/environments.json", "rdk-managed/terraform/environments/dev.tfvars.json", "rdk-managed/bootstrap/workloads-dev/bootstrap.sh", "rdk-managed/terraform/backend.s3.tfbackend"} {
		if _, ok := m.Files()[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
}

func TestADeploymentFileThatDoesNotMatchTheDefinitionsIsRefusedByName(t *testing.T) {
	good := map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"}
	envs := map[string]string{"dev": sydney, "prod": "region: us-east-1, reviewers: [a]"}
	cases := map[string]struct {
		file string
		code string
		in   []string
	}{
		"account has no number": {depFile(map[string]string{"workloads-dev": "111111111111"}, envs, ""), diag.CodeDeploymentAccountMissing, []string{"workloads-prod", "aws.accounts.workloads-prod"}},
		"account unused":        {depFile(map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222", "spare": "333333333333"}, envs, ""), diag.CodeDeploymentAccountUnused, []string{"spare"}},
		"environment missing":   {depFile(good, map[string]string{"dev": sydney}, ""), diag.CodeDeploymentEnvironmentMissing, []string{"prod", "region"}},
		"environment unknown":   {depFile(good, map[string]string{"dev": sydney, "prod": "region: us-east-1, reviewers: [a]", "qa": sydney}, ""), diag.CodeDeploymentEnvironmentUnknown, []string{"qa"}},
		"unknown field":         {depFile(good, envs, "") + "regoin: x\n", diag.CodeUnknownField, []string{"regoin"}},
		"ids missing":           {strings.Replace(depFile(good, envs, ""), "github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\n", "", 1), diag.CodeDeploymentIDsMissing, []string{"github.repository_id", "gh api repos/acme-org/demo --jq .id", "--jq .owner.id", "rdk/deployments/github.com/acme-org/demo.yaml"}},
		"number as id":          {strings.Replace(depFile(good, envs, ""), `"1508062318"`, "1508062318", 1), diag.CodeNumberNotString, []string{"repository_id"}},
	}
	for name, c := range cases {
		_, err := Run(repoOf(t, twoEnvFiles(map[string]string{oneDep: c.file})), "v")
		wantCodes(t, err, c.code)
		var d *diag.Error
		if !errors.As(err, &d) || d.File != oneDep {
			t.Errorf("%s: the diagnostic does not name the file: %+v", name, d)
		}
		for _, w := range c.in {
			if !strings.Contains(err.Error()+" "+d.Field+" "+d.Hint, w) {
				t.Errorf("%s: %q lacks %q", name, err, w)
			}
		}
	}
}

func TestADeploymentFileAtABadPathIsRefused(t *testing.T) {
	for path, code := range map[string]string{
		"rdk/deployments/github.com/acme-org.yaml":           diag.CodeDeploymentPathBad,
		"rdk/deployments/github.com/acme-org/demo.yml":       diag.CodeDeploymentPathBad,
		"rdk/deployments/github.com/acme-org/team/demo.yaml": diag.CodeDeploymentPathBad,
		"rdk/deployments/gitlab.com/acme-org/demo.yaml":      diag.CodeDeploymentHostUnsupported,
		"rdk/deployments/readme.md":                          diag.CodeDeploymentPathBad,
		"rdk/deployments/github.com/ACME-ORG/demo.yaml":      "",
	} {
		files := twoEnvFiles(nil)
		files[path] = files[oneDep]
		_, err := Run(repoOf(t, files), "v")
		if code == "" {
			// Differs from acme-org/demo only in case, and holds the same
			// numbers: refused as a case clash, then it would share accounts.
			wantCodes(t, err, diag.CodeDeploymentPathCase)
			continue
		}
		wantCodes(t, err, code)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %q does not name the file", path, err)
		}
	}
}

// The same account number in two deployments is deployment-account-shared,
// reported on the later file and naming the first; one file may use a number
// for two account names.
func TestTheSameAccountNumberInTwoDeploymentFilesIsRefused(t *testing.T) {
	same := depFile(map[string]string{"workloads-dev": "111111111111", "workloads-prod": "999999999999"},
		map[string]string{"dev": "region: eu-west-1", "prod": "region: eu-west-2, reviewers: [x]"}, "")
	_, err := Run(repoOf(t, twoEnvFiles(map[string]string{"rdk/deployments/github.com/someone/demo.yaml": same})), "v")
	wantCodes(t, err, diag.CodeDeploymentAccountShared)
	var d *diag.Error
	if !errors.As(err, &d) || d.File != "rdk/deployments/github.com/someone/demo.yaml" || d.Field != "aws.accounts.workloads-dev" {
		t.Fatalf("diagnostic = %+v", d)
	}
	if !strings.Contains(d.Summary, oneDep) || !strings.Contains(d.Summary, "111111111111") {
		t.Errorf("summary = %q, want the first file and the number", d.Summary)
	}
	// One file, two names, one number: allowed.
	one := depFile(map[string]string{"workloads-dev": "111111111111", "workloads-prod": "111111111111"},
		map[string]string{"dev": sydney, "prod": "region: us-east-1, reviewers: [x]"}, "")
	if _, err := Run(repoOf(t, twoEnvFiles(map[string]string{oneDep: one})), "v"); err != nil {
		t.Fatalf("one file, two names, one number: %v", err)
	}
	// Different numbers in two files: fine.
	diff := strings.NewReplacer("111111111111", "333333333333", "222222222222", "444444444444").Replace(twoEnvFiles(nil)[oneDep])
	if _, err := Run(repoOf(t, twoEnvFiles(map[string]string{"rdk/deployments/github.com/someone/demo.yaml": diff})), "v"); err != nil {
		t.Fatalf("different numbers: %v", err)
	}
}

// Two account names the deployment maps to one number are one account, so
// names that are global to it can clash only there: the clash is reported
// against the deployment file, and not against another that has two numbers.
func TestANameClashOnlyAnAccountNumberShowsIsReportedAgainstTheDeploymentFile(t *testing.T) {
	defs := map[string]string{
		"rdk/eu-photos.yaml": "kind: s3-bucket\nname: eu-photos\ndescription: x\n",
		"rdk/photos.yaml":    photosYAML,
		"rdk/dev.yaml":       envIn("dev", "development", "acct-a"),
		"rdk/dev-eu.yaml":    envIn("dev-eu", "development", "acct-b"),
	}
	run := func(a, b string) error {
		files := map[string]string{}
		for k, v := range defs {
			files[k] = v
		}
		files[oneDep] = depFile(map[string]string{"acct-a": a, "acct-b": b}, map[string]string{"dev": sydney, "dev-eu": sydney}, "")
		_, err := Run(repoOf(t, files), "v")
		return err
	}
	if err := run("111111111111", "222222222222"); err != nil {
		t.Fatalf("two numbers: %v", err)
	}
	err := run("111111111111", "111111111111")
	wantCodes(t, err, diag.CodeNameClash)
	var d *diag.Error
	if !errors.As(err, &d) || d.File != oneDep {
		t.Fatalf("diagnostic = %+v", d)
	}
	for _, w := range []string{"acct-a", "acct-b"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	if strings.Contains(err.Error(), "111111111111") {
		t.Errorf("the message shows the account number: %v", err)
	}
}

// origin: a recognised GitHub repository with no deployment file warns, and a
// file that matches only in capitalisation says so.
func TestOriginWithNoDeploymentFileWarns(t *testing.T) {
	warn := func(files map[string]string, raw string, ok bool) []diag.Diagnostic {
		res, err := RunWith(repoOf(t, files), Options{Version: "v", Origin: func() (string, bool) { return raw, ok }})
		if err != nil {
			t.Fatal(err)
		}
		var out []diag.Diagnostic
		for _, w := range res.Warnings {
			if w.Code == diag.CodeDeploymentMissingForOrigin {
				out = append(out, w)
			}
		}
		return out
	}
	files := twoEnvFiles(nil)
	for _, raw := range []string{"git@github.com:acme-org/demo.git", "https://github.com/acme-org/demo"} {
		if w := warn(files, raw, true); len(w) != 0 {
			t.Errorf("%s: %+v", raw, w)
		}
	}
	w := warn(files, "git@github.com:other-org/app.git", true)
	if len(w) != 1 || !diag.IsWarning(w[0].Code) {
		t.Fatalf("warnings = %+v", w)
	}
	for _, want := range []string{"github.com/other-org/app", "rdk/deployments/github.com/other-org/app.yaml"} {
		if !strings.Contains(w[0].Summary+" "+w[0].Hint, want) {
			t.Errorf("%q lacks %q", w[0].Summary+" "+w[0].Hint, want)
		}
	}
	// Only in capitalisation: a different message that names the file's case.
	w = warn(files, "https://github.com/Acme-Org/Demo.git", true)
	if len(w) != 1 || !strings.Contains(w[0].Summary, "capitalisation") || !strings.Contains(w[0].Summary+w[0].Hint, "acme-org/demo") {
		t.Fatalf("case-only warnings = %+v", w)
	}
	// Origin is not assumed right: either spelling may be the wrong one, and
	// the file must match GitHub's own, which is what the pipeline uses.
	msg := w[0].Summary + " | " + w[0].Hint
	for _, want := range []string{"one of them is wrong", "gh repo view --json nameWithOwner", "github.com/Acme-Org/Demo", "rdk/deployments/github.com/acme-org/demo.yaml"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the case-only warning lacks %q: %s", want, msg)
		}
	}
	for _, not := range []string{"would not be found", "rename it to"} {
		if strings.Contains(msg, not) {
			t.Errorf("the case-only warning still says %q: %s", not, msg)
		}
	}
	// With environments and no deployment file at all, it says so too.
	if w := warn(map[string]string{"rdk/dev.yaml": devYAML, noDeployment: ""}, "git@github.com:acme-org/demo.git", true); len(w) != 1 {
		t.Errorf("no deployment files at all: %+v", w)
	}
	for name, c := range map[string]struct {
		files map[string]string
		raw   string
		ok    bool
	}{
		"no origin":       {files, "", false},
		"not github":      {files, "https://gitlab.com/other/app.git", true},
		"local remote":    {files, "/srv/git/other.git", true},
		"no environments": {map[string]string{}, "git@github.com:other-org/app.git", true},
	} {
		if w := warn(c.files, c.raw, c.ok); len(w) != 0 {
			t.Errorf("%s: %+v", name, w)
		}
	}
}

func TestCredentialsInTheRemoteAreNeverPrinted(t *testing.T) {
	res, err := RunWith(repoOf(t, twoEnvFiles(nil)), Options{Version: "v", Origin: func() (string, bool) {
		return "https://user:tok3n@github.com/other-org/app.git", true
	}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range res.Warnings {
		found = found || w.Code == diag.CodeDeploymentMissingForOrigin
		if s := w.Summary + w.Hint + w.File + w.Field; strings.Contains(s, "tok3n") || strings.Contains(s, "user:") {
			t.Errorf("credentials leaked: %+v", w)
		}
	}
	if !found {
		t.Error("no warning")
	}
}

func TestRunWithoutAnOriginDoesNotCheck(t *testing.T) {
	res, err := Run(repoOf(t, twoEnvFiles(nil)), "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code == diag.CodeDeploymentMissingForOrigin {
			t.Errorf("warned with no origin: %+v", w)
		}
	}
}

// Machine and editor files among the deployment files are warned of, as they
// are in rdk/, and the apply goes on.
func TestMachineFilesAmongDeploymentFilesWarn(t *testing.T) {
	files := twoEnvFiles(nil)
	files["rdk/deployments/.DS_Store"] = "x"
	files["rdk/deployments/github.com/acme-org/.DS_Store"] = "x"
	res, err := Run(repoOf(t, files), "v")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range res.Warnings {
		if w.Code == diag.CodeMachineFile {
			got = append(got, w.File)
		}
	}
	want := []string{"rdk/deployments/.DS_Store", "rdk/deployments/github.com/acme-org/.DS_Store"}
	if !slices.Equal(got, want) {
		t.Errorf("machine-file warnings = %v, want %v", got, want)
	}
}

// Bahrain and the UAE lack the S3 namespace the state bucket needs, so rdk
// refuses them, once for each environment, whatever its other regions are.
func TestARegionWithoutTheStateBucketsNamespaceIsRefused(t *testing.T) {
	numbers := map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"}
	for _, c := range []struct {
		name, dev, prod string
		fields          []string
	}{
		{"beside a supported region", "me-south-1", "us-east-1", []string{"environments.dev.region"}},
		{"both", "me-south-1", "me-central-1", []string{"environments.dev.region", "environments.prod.region"}},
		{"neither", "il-central-1", "us-east-1", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			file := depFile(numbers, map[string]string{"dev": "region: " + c.dev, "prod": "region: " + c.prod + ", reviewers: [a]"}, "")
			_, err := Run(repoOf(t, twoEnvFiles(map[string]string{oneDep: file, "rdk/b.yaml": globalBucketYAML("b")})), "v")
			if c.fields == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var want []string
			for range c.fields {
				want = append(want, diag.CodeDeploymentRegionUnsupported)
			}
			wantCodes(t, err, want...)
			var d *diag.Error
			if !errors.As(err, &d) || d.File != oneDep || d.Field != c.fields[0] {
				t.Errorf("the first diagnostic is not about %s: %+v", c.fields[0], d)
			}
			for _, w := range []string{"state bucket", c.dev} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q lacks %q", err, w)
				}
			}
		})
	}
}

// The whole apply refuses a bucket that would be the state bucket. One
// deployment's bucket cannot be another's state bucket, because two deployment
// files may not share an account: that is refused whatever the names are.
func TestRunRefusesABucketNamedLikeTheStateBucket(t *testing.T) {
	accounts := map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"}
	envs := map[string]string{"dev": sydney, "prod": "region: us-east-1, reviewers: [a]"}
	files := twoEnvFiles(map[string]string{
		"rdk/photos.yaml": photosYAML,
		oneDep:            depFile(accounts, envs, "  state_prefix: demo-dev-photos\n"),
	})
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeNameClash)
	var d *diag.Error
	if !errors.As(err, &d) || d.File != oneDep || d.Field != "aws.state_prefix" {
		t.Errorf("diagnostic = %+v", d)
	}

	files[oneDep] = depFile(accounts, envs, "")
	if _, err := Run(repoOf(t, files), "v"); err != nil {
		t.Fatalf("the default prefix: %v", err)
	}
	files["rdk/deployments/github.com/someone/demo.yaml"] = depFile(accounts, envs, "  state_prefix: demo-dev-other\n")
	_, err = Run(repoOf(t, files), "v")
	if err == nil || !strings.Contains(err.Error(), "two deployments cannot share an AWS account") {
		t.Errorf("two deployments in one account: %v", err)
	}
}
