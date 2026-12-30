package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// s3TagValue is what S3 takes as a tag's value, as Go has it:
// https://docs.aws.amazon.com/AmazonS3/latest/API/API_control_Tag.html
var s3TagValue = regexp.MustCompile(`^[\p{L}\p{Z}\p{N}_.:/=+\-@]*$`)

// A description is free text and S3 refuses many tags, but only when the bucket is
// created: no plan says so. This plans what rdk generates, and reads the tag from the
// plan. A function has the same description, which Lambda takes as it is.
func TestADescriptionIsATagThatS3Takes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 60)
	cases := []struct{ name, description, tag string }{
		// S3 takes these today, so a bucket that is deployed must not change.
		{"plain", "Original photos", "Original photos"},
		{"symbols", " a  b_c.d:e/f=g+h-i@j ", " a  b_c.d:e/f=g+h-i@j "},
		{"letters", "Größe 写真 ٣", "Größe 写真 ٣"},
		{"full", strings.Repeat("é", 256), strings.Repeat("é", 256)},
		// Terraform joins a letter and its accent, so S3 gets one letter.
		{"accent", "cafe\u0301", "café"},

		{"comma", "Notes, each with its number of words", "Notes each with its number of words"},
		{"quotes", `The "raw" & 'cooked' (100%) \ notes!`, "The raw cooked 100 notes"},
		{"dollar", "Costs $5 {a} $ {b}", "Costs 5 a b"},
		{"lines", "First line\n\n\tsecond line\r\nthird\n", "First line second line third"},
		{"emoji", "Photos 📷 of us", "Photos of us"},
		{"marks", "हिन्दी", "ह न द"}, // vowel signs are not letters
		{"nothing", "!?!", "BUCKET"},
		{"long", long, strings.TrimSpace(long[:256])},
		{"long-other", strings.Repeat("é", 300), strings.Repeat("é", 256)},
		{"long-comma", "a, " + strings.Repeat("é", 300), "a " + strings.Repeat("é", 254)},
	}
	// rdk refuses this in a definition, so the test gives it to the module.
	const template = "a ${b} %{c}"
	files := map[string]string{
		"go.mod":          "module example.com/tags\n\ngo 1.24\n",
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: \"d, \\\"e\\\"\"\ntype: dev\naccount: a\n",
		"rdk/t.yaml":      "kind: s3-bucket\nname: template\ndescription: d\naccount_local: false\n",
		"deployment.json": `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"}}`,
	}
	quoted := func(s string) string {
		b, err := json.Marshal(s) // also a YAML string
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range cases {
		files["rdk/"+c.name+".yaml"] = fmt.Sprintf("kind: s3-bucket\nname: %s\ndescription: %s\naccount_local: false\n", c.name, quoted(c.description))
		if utf8.RuneCountInString(c.description) <= 256 {
			files["rdk/f-"+c.name+".yaml"] = fmt.Sprintf("kind: lambda\nname: f-%s\ndescription: %s\ninput: { type: In }\noutput: { type: Out }\n", c.name, quoted(c.description))
			files[".rdk/build/f-"+c.name+".zip"] = "not really a zip"
		}
	}
	work := t.TempDir()
	writeFiles(t, work, files)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "v999.0.0"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(&fakeFunctions{functions: map[string]map[string]any{}})
	defer server.Close()
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{
		"test_override.tf.json":     sizesOverride,
		"template_override.tf.json": `{"module": {"template": {"description": "a $${b} %%{c}"}}}`,
	})
	tf := terraformBinary(t)
	initTerraform(t, tf, dir)
	runTerraform(t, tf, dir, "workspace", "new", "dev")
	if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-refresh=false", "-out=p.tfplan",
		"-var-file=environments/dev.tfvars.json", "-var-file="+filepath.Join(work, "deployment.json")); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", "p.tfplan"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var plan struct {
		Changes []struct {
			Address string
			Change  struct {
				After struct {
					Bucket, Description string
					Tags                map[string]string
				}
			}
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	tags, names, descriptions := map[string]string{}, map[string]string{}, map[string]string{}
	for _, r := range plan.Changes {
		module, resource, _ := strings.Cut(strings.TrimPrefix(r.Address, "module."), ".")
		switch resource {
		case "aws_s3_bucket.this":
			tags[module], names[module] = r.Change.After.Tags["Purpose"], r.Change.After.Bucket
		case "aws_lambda_function.this":
			descriptions[module] = r.Change.After.Description
		}
	}
	cases = append(cases, struct{ name, description, tag string }{"template", template, "a b c"})
	for _, c := range cases {
		got, planned := tags[c.name]
		if !planned {
			t.Errorf("%s: no bucket in the plan", c.name)
			continue
		}
		want := c.tag
		if want == "BUCKET" {
			want = names[c.name]
		}
		if got != want {
			t.Errorf("%s: the tag is %q, want %q", c.name, got, want)
		}
		if !s3TagValue.MatchString(got) || utf8.RuneCountInString(got) > 256 {
			t.Errorf("%s: S3 refuses the tag %q", c.name, got)
		}
		if f, ok := descriptions["f-"+c.name]; ok && c.name != "accent" && f != c.description {
			t.Errorf("%s: the function's description is %q, want %q", c.name, f, c.description)
		}
	}
	if len(descriptions) < 10 {
		t.Errorf("only %d functions in the plan", len(descriptions))
	}
}
