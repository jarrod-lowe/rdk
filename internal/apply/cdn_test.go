package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func cdnYAML(name, bucket string) string {
	return "kind: cdn\nname: " + name + "\ndescription: d\nconnections: { " + bucket + ": [{}] }\n"
}

// aCDN is one with no connections yet.
const aCDN = "kind: cdn\nname: site\ndescription: d\n"

func servedYAML(name, cdn string) string {
	text := "kind: s3-bucket\nname: " + name + "\ndescription: d\n"
	if cdn != "" {
		text += "served_by: " + cdn + "\n"
	}
	return text
}

func cdnFiles(more map[string]string) map[string]string {
	files := map[string]string{"rdk/site.yaml": cdnYAML("site", "files"), "rdk/files.yaml": servedYAML("files", "site"),
		"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod")}
	maps.Copy(files, more)
	return files
}

func TestACDN(t *testing.T) {
	m := repoOf(t, cdnFiles(map[string]string{"rdk/other.yaml": servedYAML("other", ""),
		"rdk/cdns.yaml": "kind: policy/cdn\nname: cdns\ndescription: d\ndefaults:\n  plan: { default: pay-as-you-go, prod: free }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	site := moduleInputs(t, m.ReadFile, "site")
	if site["bucket_domain_name"] != "${module.files.regional_domain_name}" || site["unknown_paths"] != "not-found" || site["plan"] != `${var.settings["site"]["plan"]}` {
		t.Errorf("the CDN gets %v", site)
	}
	if got := moduleInputs(t, m.ReadFile, "files"); got["cdn_arn"] != "${module.site.arn}" || got["served_by"] != nil {
		t.Errorf("the bucket gets %v", got)
	}
	if got := moduleInputs(t, m.ReadFile, "other"); fmt.Sprint(got["cdn_arn"], got["served_by"]) != "<nil> <nil>" {
		t.Errorf("a bucket without a CDN gets %v", got)
	}
}

// An alarm of a CDN asks a function of rdk's own, which is there once, and only with a CDN (DD-65).
func TestCDNsShareOneFunction(t *testing.T) {
	root := func(files map[string]string) (map[string]map[string]any, *repofs.Mem) {
		t.Helper()
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		raw, err := m.ReadFile("rdk-managed/terraform/main.tf.json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ Module map[string]map[string]any }
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Module, m
	}
	modules, m := root(cdnFiles(map[string]string{"rdk/docs.yaml": cdnYAML("docs", "pages"), "rdk/pages.yaml": servedYAML("pages", "docs"),
		"rdk/cdns.yaml": "kind: policy/cdn\nname: cdns\ndescription: d\nalarms:\n  patient: { errors: { default: 50 } }\n",
		"rdk/site.yaml": cdnYAML("site", "files") + "alarm_policy: patient\n"}))
	if len(modules) != 5 {
		t.Errorf("there are %v", slices.Sorted(maps.Keys(modules)))
	}
	numbers := modules["rdk_cdn_numbers"]
	if got := slices.Sorted(maps.Keys(numbers)); !slices.Equal(got, []string{"log_group_name", "name", "role_boundary_name", "role_name", "role_path", "source"}) || numbers["source"] != "./modules/cdn-numbers" {
		t.Errorf("the function's module gets %v", numbers)
	}
	for _, name := range []string{"site", "docs"} {
		if got := modules[name]; got["helper_function"] != "${module.rdk_cdn_numbers.function_name}" || got["alarm_topic"] != "${var.deployment.alarm_topic}" || (got["alarm"] != nil) != (name == "site") {
			t.Errorf("%s gets %v", name, got)
		}
	}
	for _, f := range []string{"main.tf", "cdn_numbers.py", "cdn_numbers.zip"} {
		if _, err := m.ReadFile("rdk-managed/terraform/modules/cdn-numbers/" + f); err != nil {
			t.Error(err)
		}
	}
	readme, err := m.ReadFile("rdk-managed/README.md")
	if err != nil || !strings.Contains(string(readme), "`demo-dev-rdk-cdn-numbers`") || !strings.Contains(string(readme), "/demo/dev/rdk/cdn-numbers") {
		t.Errorf("the README does not have the function's names: %v", err)
	}

	modules, m = root(map[string]string{"rdk/files.yaml": servedYAML("files", "")})
	if _, err := m.ReadFile("rdk-managed/terraform/modules/cdn-numbers/main.tf"); err == nil || len(modules) != 1 {
		t.Errorf("without a CDN there are %v", modules)
	}
}

// A lambda of that name would be the same function.
func TestALambdaNamedLikeTheFunctionOfCDNsClashes(t *testing.T) {
	const name = "rdk-cdn-numbers"
	defs := defsOf(t, cdnFiles(map[string]string{"rdk/" + name + ".yaml": "kind: lambda\nname: " + name + "\ndescription: x\ninput: { type: In }\noutput: { type: Out }\n"}))
	_, ds := NameTable(defs, naming.Default{})
	if len(ds) == 0 || slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return d.Code != diag.CodeNameClash || d.File != name+".yaml" }) {
		t.Errorf("%+v", ds)
	}
}

// Both sides have to name the other. Otherwise a wrong name in one file would show everyone the
// files of a bucket that is not for them.
func TestACDNAndItsBucketHaveToAgree(t *testing.T) {
	const glacier = "kind: policy/s3-bucket\nname: buckets\ndescription: d\nstorage:\n  cold: { class: { default: intelligent-tiering, prod: glacier-instant } }\n  colder: { class: { default: glacier-instant } }\n"
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file, field string
		says              []string // in the summary or the hint
		more              int      // errors beside that one
	}{
		"the bucket does not say so": {map[string]string{"rdk/files.yaml": servedYAML("files", "")},
			diag.CodeCDNBucket, "site.yaml", "connections.files", []string{`"files" does not name`, "everyone", "served_by: site", "rdk/files.yaml"}, 0},
		"the CDN names another bucket": {map[string]string{"rdk/site.yaml": cdnYAML("site", "other"), "rdk/other.yaml": servedYAML("other", "site")},
			diag.CodeCDNBucket, "files.yaml", "served_by", []string{`"site" serves the files of "other"`, "remove served_by", "files: [{}] under connections in rdk/site.yaml"}, 0},
		"each names something else": {map[string]string{"rdk/site.yaml": cdnYAML("site", "other"), "rdk/other.yaml": servedYAML("other", "")},
			diag.CodeCDNBucket, "files.yaml", "served_by", []string{`"site" serves the files of "other"`}, 1},
		"two CDNs, of which the bucket names one": {map[string]string{"rdk/second.yaml": cdnYAML("second", "files")},
			diag.CodeCDNBucket, "second.yaml", "connections.files", []string{`already the bucket of the CDN "site"`, "a bucket has one CDN"}, 0},
		"two CDNs, of which the bucket names none": {map[string]string{"rdk/second.yaml": cdnYAML("second", "files"), "rdk/files.yaml": servedYAML("files", "")},
			diag.CodeCDNBucket, "second.yaml", "connections.files", []string{`also the bucket of the CDN "site"`, "a bucket has one CDN"}, 1},
		"a bucket that names no definition": {map[string]string{"rdk/files.yaml": servedYAML("files", "sit")},
			diag.CodeReferenceResourceUnknown, "files.yaml", "served_by", []string{`did you mean "site"?`}, 1},
		"a bucket that names no CDN": {map[string]string{"rdk/files.yaml": servedYAML("files", "other"), "rdk/other.yaml": servedYAML("other", "")},
			diag.CodeReferenceKind, "files.yaml", "served_by", []string{"it has to be a cdn"}, 1},
		"a CDN that names no definition": {map[string]string{"rdk/site.yaml": cdnYAML("site", "file")},
			diag.CodeConnectionTargetUnknown, "site.yaml", "connections.file", []string{`did you mean "files"?`}, 0},
		"a CDN that names another CDN": {map[string]string{"rdk/site.yaml": cdnYAML("site", "second"), "rdk/second.yaml": cdnYAML("second", "files")},
			diag.CodeConnectionTargetRefused, "site.yaml", "connections.second", []string{`only to the kind dns-zone or s3-bucket`}, 1},
		"a CDN with no connection": {map[string]string{"rdk/site.yaml": aCDN},
			diag.CodeConnectionMissing, "site.yaml", "connections", []string{"no bucket", "[{}]", "served_by"}, 0},
		"a CDN with a domain name and no bucket": {map[string]string{"rdk/site.yaml": aCDN + "connections: { main: [{ name: app }] }\n", "rdk/main.yaml": aZone},
			diag.CodeConnectionMissing, "site.yaml", "connections", []string{"no bucket"}, 2},
		"a CDN with two buckets": {map[string]string{"rdk/site.yaml": aCDN + "connections: { files: [{}], other: [{}] }\n", "rdk/other.yaml": servedYAML("other", "site")},
			diag.CodeConnectionMultiple, "site.yaml", "connections.other", []string{`"files" and "other"`, "a CDN of its own"}, 0},
		"a bucket twice": {map[string]string{"rdk/site.yaml": aCDN + "connections: { files: [{}, {}] }\n"},
			diag.CodeConnectionMultiple, "site.yaml", "connections.files", []string{"keep one"}, 0},
		"a profile": {map[string]string{"rdk/site.yaml": aCDN + "connections: { files: [{ profile: read-only }] }\n"},
			diag.CodeUnknownField, "site.yaml", "connections.files[0].profile", nil, 0},
		"a domain name in the wrong connection": {map[string]string{"rdk/site.yaml": aCDN + "connections: { files: [{ name: app }] }\n"},
			diag.CodeUnknownField, "site.yaml", "connections.files[0].name", []string{"to the kind dns-zone", "to the kind s3-bucket has no settings"}, 0},
		"glacier-instant in one type": {map[string]string{"rdk/buckets.yaml": glacier, "rdk/files.yaml": servedYAML("files", "site") + "storage_policy: cold\n"},
			diag.CodeCDNStorage, "files.yaml", "served_by", []string{"glacier-instant in prod", "intelligent-tiering"}, 0},
		"glacier-instant by a default": {map[string]string{"rdk/buckets.yaml": glacier + "defaults:\n  storage: { default: colder }\n"},
			diag.CodeCDNStorage, "files.yaml", "served_by", []string{"in dev and in prod"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, cdnFiles(tt.files)), "v")
			var all []diag.Diagnostic
			var joined interface{ Unwrap() []error }
			var one *diag.Error
			if errors.As(err, &joined) {
				for _, e := range joined.Unwrap() {
					if errors.As(e, &one) {
						all = append(all, one.Diagnostic)
					}
				}
			} else if errors.As(err, &one) {
				all = append(all, one.Diagnostic)
			}
			found := false
			for _, d := range all {
				if d.Code != tt.code || d.File != tt.file || d.Field != tt.field {
					continue
				}
				found = true
				for _, want := range tt.says {
					if !strings.Contains(d.Summary+" "+d.Hint, want) {
						t.Errorf("no %q in %s; %s", want, d.Summary, d.Hint)
					}
				}
			}
			if !found || len(all) != 1+tt.more {
				t.Errorf("%+v", all)
			}
		})
	}
	// The storage is only wrong with a CDN.
	if _, err := Run(repoOf(t, map[string]string{"rdk/buckets.yaml": glacier, "rdk/files.yaml": servedYAML("files", "") + "storage_policy: colder\n"}), "v"); err != nil {
		t.Error(err)
	}
}

// The field that named the bucket before is refused, and the hint has the connection to copy. Every CDN is told in one run.
func TestTheOldFormOfACDN(t *testing.T) {
	old := aCDN + "bucket: files\n"
	_, err := Run(repoOf(t, cdnFiles(map[string]string{"rdk/site.yaml": old, "rdk/second.yaml": strings.Replace(old, "name: site", "name: second", 1)})), "v")
	ds := diagsOf(err)
	if len(ds) != 2 || ds[0].File != "second.yaml" || ds[1].File != "site.yaml" {
		t.Fatalf("%+v", err)
	}
	const want = "write it there, beside the one to a dns-zone if there is one:\n  connections:\n    files:\n      - {}"
	if d := ds[1]; d.Code != diag.CodeFieldMoved || d.Field != "bucket" || !strings.Contains(d.Summary, "a connection of the CDN") || d.Hint != want {
		t.Errorf("%+v", d)
	}
	// What the hint shows is right.
	_, shown, _ := strings.Cut(want, "\n")
	m := repoOf(t, cdnFiles(map[string]string{"rdk/site.yaml": aCDN + strings.ReplaceAll(strings.TrimPrefix(shown, "  "), "\n  ", "\n") + "\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := moduleInputs(t, m.ReadFile, "site"); got["bucket_domain_name"] != "${module.files.regional_domain_name}" {
		t.Errorf("%v", got)
	}
}

// The README has the connection at both ends. It gives the CDN no permission: the bucket's policy does.
func TestTheConnectionOfACDNToItsBucketIsShown(t *testing.T) {
	m := repoOf(t, cdnFiles(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	readme, err := m.ReadFile("rdk-managed/README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### site (cdn)\n\nConnects to:\n\n- files (s3-bucket)\n", "### files (s3-bucket)\n\nConnected from:\n\n- site (cdn)\n"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README has no %q", want)
		}
	}
	defs := withUses(defsOf(t, cdnFiles(nil)))
	graph, ds := connect.Resolve(defs, connect.Names{})
	site, _ := graph.Node("site")
	files, _ := graph.Node("files")
	if len(ds) != 0 || len(site.Out) != 1 || len(files.In) != 1 {
		t.Fatalf("%+v, %+v, %+v", ds, site, files)
	}
	want := offer.Edge{Type: "serve", Description: "serves to everyone the objects in", Data: offer.DataToConsumer, Carries: offer.CarriesData}
	if l := site.Out[0]; l.Edge != want || files.In[0].Edge != want || len(l.Effects) != 0 || len(l.Grants) != 0 {
		t.Errorf("%+v, %+v", l, files.In[0])
	}
}
