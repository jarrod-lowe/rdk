package explain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const (
	config   = "kind: config\nname: demo\n"
	function = "kind: lambda\nname: api\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
	dev      = "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: a\n"
	prod     = "kind: environment\nname: prod-eu\ndescription: d\ntype: prod\naccount: a\n"
	house    = "kind: policy\nname: house\ndescription: d\ndefaults:\n  lambda:\n    log_retention_days: { default: 7, prod: 365 }\n"
	last     = "its names in AWS and its connections are in rdk-managed/README.md, after rdk apply"
)

func resource(t *testing.T, name string, files map[string]string) ([]string, []diag.Diagnostic, error) {
	t.Helper()
	m := repofs.NewMem()
	m.Files()["rdk/config.yaml"] = []byte(config)
	for p, text := range files {
		m.Files()["rdk/"+p] = []byte(text)
	}
	lines, warnings, err := Resource(m, "rdk", name)
	var out []string
	for _, l := range lines {
		out = append(out, l.Summary)
	}
	return out, warnings, err
}

func TestResource(t *testing.T) {
	const api = "api has the kind lambda, and is defined in rdk/api.yaml"
	for name, tt := range map[string]struct {
		resource string
		files    map[string]string
		want     []string
	}{
		"no policy": {"api", map[string]string{"api.yaml": function + "timeout_seconds: 60\n", "dev.yaml": dev, "prod.yaml": prod}, []string{api,
			"memory_mb is 128 in every environment: rdk's own default",
			"timeout_seconds is 60 in every environment: from rdk/api.yaml, in place of 10 (rdk's own default)",
			"log_retention_days is 30 in every environment: rdk's own default", last}},
		"a default, and a value of its own over it": {"api", map[string]string{"api.yaml": function + "log_retention_days: 14\n", "house.yaml": house, "dev.yaml": dev, "prod.yaml": prod}, []string{api,
			"memory_mb is 128 in every environment: rdk's own default",
			"timeout_seconds is 10 in every environment: rdk's own default",
			"log_retention_days is 14 in dev: from rdk/api.yaml, in place of 7 (a default in rdk/house.yaml, under default) and 30 (rdk's own default)",
			"log_retention_days is 14 in prod-eu: from rdk/api.yaml, in place of 365 (a default in rdk/house.yaml, under prod) and 30 (rdk's own default)", last}},
		"no environments": {"api", map[string]string{"api.yaml": function, "house.yaml": house}, []string{api,
			"memory_mb is 128 in every environment: rdk's own default",
			"timeout_seconds is 10 in every environment: rdk's own default",
			"log_retention_days is 7 in dev and stage: a default in rdk/house.yaml, under default, in place of 30 (rdk's own default)",
			"log_retention_days is 365 in prod: a default in rdk/house.yaml, under prod, in place of 30 (rdk's own default)",
			"there are no environments yet, so this is by type of environment", last}},
		// rdk's own default never takes the place of a size (DD-29).
		"no environments, and a size without some types": {"api", map[string]string{"api.yaml": function + "size: large\n",
			"sizes.yaml": "kind: policy\nname: sizes\ndescription: d\nsizes:\n  lambda:\n    large: { memory_mb: { dev: 256 } }\ndefaults:\n  lambda:\n    memory_mb: { default: 512 }\n"}, []string{api,
			"memory_mb is 256 in dev: size \"large\" in rdk/sizes.yaml, under dev, in place of 512 (a default in rdk/sizes.yaml, under default) and 128 (rdk's own default)",
			"memory_mb has no value in stage and prod: size \"large\" in rdk/sizes.yaml gives none, so rdk apply will refuse such an environment",
			"timeout_seconds is 10 in every environment: rdk's own default",
			"log_retention_days is 30 in every environment: rdk's own default",
			"there are no environments yet, so this is by type of environment", last}},
		"a kind that no policy is about": {"photos", map[string]string{"photos.yaml": "kind: s3-bucket\nname: photos\ndescription: d\n", "dev.yaml": dev}, []string{
			"photos has the kind s3-bucket, and is defined in rdk/photos.yaml",
			"no policy can give a value to a resource of this kind: each setting is as rdk/photos.yaml says, or is rdk's own default", last}},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := resource(t, tt.resource, tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func TestResourceRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		resource            string
		files               map[string]string
		code, summary, hint string
	}{
		"an unknown name": {"apy", map[string]string{"api.yaml": function, "photos.yaml": "kind: s3-bucket\nname: photos\ndescription: d\n"},
			diag.CodeResourceUnknown, `there is no resource called "apy"; did you mean "api"?`, "the resources are api and photos"},
		"the only one":   {"apy", map[string]string{"api.yaml": function}, diag.CodeResourceUnknown, `there is no resource called "apy"; did you mean "api"?`, "the only resource is api"},
		"like none":      {"thumbnailer", map[string]string{"api.yaml": function}, diag.CodeResourceUnknown, `there is no resource called "thumbnailer"`, "the only resource is api"},
		"none yet":       {"api", nil, diag.CodeResourceUnknown, `there is no resource called "api"`, "there are none yet: add a definition in rdk/"},
		"an environment": {"dev", map[string]string{"dev.yaml": dev, "api.yaml": function}, diag.CodeResourceUnknown, `"dev" is not a resource: its kind is environment (rdk/dev.yaml)`, "the only resource is api"},
		"a file that is wrong": {"api", map[string]string{"api.yaml": function + "memory_mb: 1\n"},
			diag.CodeIntOutOfRange, "", ""},
		"a size that is wrong": {"api", map[string]string{"api.yaml": function + "size: large\n"},
			diag.CodeSizeUnknown, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			lines, _, err := resource(t, tt.resource, tt.files)
			var d *diag.Error
			if !errors.As(err, &d) || d.Code != tt.code || len(lines) != 0 {
				t.Fatalf("%v, %v", lines, err)
			}
			if tt.summary != "" && (d.Summary != tt.summary || d.Hint != tt.hint) {
				t.Errorf("%+v", d.Diagnostic)
			}
		})
	}
}

// The resource may be in a file that is set aside.
func TestAnUnknownNameComesWithTheFilesPassedOver(t *testing.T) {
	_, warnings, err := resource(t, "api", map[string]string{"api.yaml.disabled": function})
	if err == nil || len(warnings) != 1 || !strings.Contains(warnings[0].File, "api.yaml.disabled") {
		t.Errorf("%v, %+v", err, warnings)
	}
}
