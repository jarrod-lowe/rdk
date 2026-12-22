package apply

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func envIn(name, typ, region, extra string) string {
	return "kind: environment\nname: " + name + "\ndescription: d\ntype: " + typ + "\naccount: \"123456789012\"\nregion: " + region + "\n" + extra
}

func TestRepositoryIsRequiredOnceAnEnvironmentExists(t *testing.T) {
	cfg := "kind: config\nname: demo\n"
	files := func(extra map[string]string) map[string]string {
		m := map[string]string{"rdk/config.yaml": cfg}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// No environment: nothing needs the repository.
	if _, err := Run(repoOf(t, files(nil)), "v"); err != nil {
		t.Fatalf("no environment: %v", err)
	}
	_, err := Run(repoOf(t, files(map[string]string{"rdk/dev.yaml": devYAML})), "v")
	wantCodes(t, err, diag.CodeRepositoryMissing)
	if !strings.Contains(err.Error(), "repository") {
		t.Errorf("message = %v", err)
	}
	withRepo := cfg + "repository: acme-org/demo\n"
	if _, err := Run(repoOf(t, files(map[string]string{"rdk/config.yaml": withRepo, "rdk/dev.yaml": devYAML})), "v"); err != nil {
		t.Fatalf("with repository: %v", err)
	}
}

func TestStatePrefixTooLongReportsTheRoom(t *testing.T) {
	// <prefix>-<12 digits>-<region>-an: 17 + len(region) + len(prefix) <= 63.
	// ap-southeast-2 is 14 characters, so 32 fit; us-east-1 is 9, so 37 fit.
	cfg := func(prefix string) string {
		return "kind: config\nname: demo\nrepository: acme-org/demo\nstate: { prefix: " + prefix + " }\n"
	}
	at := func(n int) string { return strings.Repeat("a", n) }
	run := func(prefix string) error {
		_, err := Run(repoOf(t, map[string]string{
			"rdk/config.yaml": cfg(prefix),
			"rdk/sydney.yaml": envIn("sydney", "development", "ap-southeast-2", ""),
			"rdk/virgin.yaml": envIn("virgin", "development", "us-east-1", ""),
			// Shares sydney's account and region, so its bucket: one error
			// for the bucket, not one per environment.
			"rdk/sydney2.yaml": envIn("sydney2", "stage", "ap-southeast-2", ""),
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
	wantCodes(t, run(at(38)), diag.CodeStatePrefixTooLong, diag.CodeStatePrefixTooLong)
}

func TestProductionWithoutReviewersWarns(t *testing.T) {
	run := func(extra string) []string {
		res, err := Run(repoOf(t, map[string]string{
			"rdk/prod.yaml": envIn("prod", "production", "ap-southeast-2", extra),
			"rdk/dev.yaml":  devYAML,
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
	if got := run("reviewers: []\n"); !slices.Equal(got, []string{"prod.yaml:reviewers"}) {
		t.Errorf("with an empty reviewers list: %v", got)
	}
	if got := run(""); !slices.Equal(got, []string{"prod.yaml:reviewers"}) {
		t.Errorf("without reviewers: %v", got)
	}
	if got := run("reviewers: [acme-org/platform]\n"); len(got) != 0 {
		t.Errorf("with reviewers: %v", got)
	}
}

// The checks read definitions, not their order: the same repository listed in
// any order reports the same diagnostics.
func TestDeploymentChecksDoNotDependOnDefinitionOrder(t *testing.T) {
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\nstate: { prefix: " + strings.Repeat("a", 40) + " }\n",
		"rdk/a.yaml":      envIn("a", "production", "ap-southeast-2", ""),
		"rdk/b.yaml":      envIn("b", "production", "us-east-1", ""),
	}
	defs := defsOf(t, files)
	want := checkDeployment(defs)
	if len(want) != 5 {
		t.Fatalf("diagnostics = %+v, want repository-missing, two prefixes, two warnings", want)
	}
	for i := 0; i < len(defs); i++ {
		rot := append(slices.Clone(defs[i:]), defs[:i]...)
		if got := checkDeployment(rot); !slices.EqualFunc(got, want, func(a, b diag.Diagnostic) bool {
			return a.Code == b.Code && a.File == b.File && a.Field == b.Field && a.Summary == b.Summary
		}) {
			t.Errorf("rotation %d differs:\n%+v\nwant\n%+v", i, got, want)
		}
	}
}

func TestStatePrefixWithAnS3ReservedPrefixIsRefused(t *testing.T) {
	run := func(prefix string) error {
		_, err := Run(repoOf(t, map[string]string{
			"rdk/config.yaml": "kind: config\nname: demo\nrepository: acme-org/demo\nstate: { prefix: " + prefix + " }\n",
			"rdk/dev.yaml":    devYAML,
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
		if !strings.Contains(err.Error(), p) {
			t.Errorf("message %q lacks %q", err, p)
		}
	}
	for _, p := range []string{"xn-state", "amzn-s3-demo", "my-sthree-state", "s3-state"} {
		if err := run(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
