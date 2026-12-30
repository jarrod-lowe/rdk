package apply

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func appYAML(name, more string) string {
	return "kind: typescript\nname: " + name + "\ndescription: d\n" + more
}

func appFiles(more map[string]string) map[string]string {
	files := map[string]string{"rdk/web.yaml": appYAML("web", "bucket: files\n"), "rdk/files.yaml": servedYAML("files", ""),
		"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod")}
	maps.Copy(files, more)
	return files
}

// diagnostics is every diagnostic of an error, which can have joined several.
func diagnostics(err error) []diag.Diagnostic {
	var joined interface{ Unwrap() []error }
	var one *diag.Error
	if errors.As(err, &joined) {
		var all []diag.Diagnostic
		for _, e := range joined.Unwrap() {
			all = append(all, diagnostics(e)...)
		}
		return all
	}
	if errors.As(err, &one) {
		return []diag.Diagnostic{one.Diagnostic}
	}
	return nil
}

// The pipeline deletes what is not of the app, and the app is gone if something else changes the
// bucket. So the bucket has to be for one app, and for nothing else that writes.
func TestTheBucketOfAnApp(t *testing.T) {
	function := func(connection string) map[string]string {
		return map[string]string{"go.mod": "module example.com/x\n\ngo 1.27\n",
			"rdk/save.yaml": "kind: lambda\nname: save\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nconnections:\n  files: " + connection + "\n"}
	}
	policy := func(retention, defaults string) string {
		return "kind: policy/s3-bucket\nname: buckets\ndescription: d\nretention:\n" + retention + defaults
	}
	const (
		short     = "  short: { remove_after_days: { default: 90 } }\n"
		inProd    = "  some: { remove_after_days: { default: never, prod: 90 } }\n"
		inStage   = "  other: { remove_after_days: { default: never, stage: 90 } }\n"
		oldOnly   = "  old: { remove_old_versions_after_days: { default: 7 } }\n"
		byDefault = "defaults:\n  retention: { default: short }\n"
	)
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file, field string // no code if it is right
		says              []string
	}{
		"a bucket of its own":          {},
		"with a CDN":                   {files: map[string]string{"rdk/site.yaml": cdnYAML("site", "files"), "rdk/files.yaml": servedYAML("files", "site")}},
		"two apps, two buckets":        {files: map[string]string{"rdk/admin.yaml": appYAML("admin", "bucket: others\n"), "rdk/others.yaml": servedYAML("others", "")}},
		"two apps, of which one is":    {files: map[string]string{"rdk/admin.yaml": appYAML("admin", "")}},
		"a function that reads":        {files: function("[{ profile: read-only }]")},
		"retention of old versions":    {files: map[string]string{"rdk/buckets.yaml": policy(oldOnly, ""), "rdk/files.yaml": servedYAML("files", "") + "retention_policy: old\n"}},
		"retention in a type not used": {files: map[string]string{"rdk/buckets.yaml": policy(inStage, ""), "rdk/files.yaml": servedYAML("files", "") + "retention_policy: other\n"}},
		"no such bucket": {map[string]string{"rdk/web.yaml": appYAML("web", "bucket: file\n")},
			diag.CodeReferenceResourceUnknown, "web.yaml", "bucket", []string{`did you mean "files"?`}},
		"not a bucket": {map[string]string{"rdk/web.yaml": appYAML("web", "bucket: admin\n"), "rdk/admin.yaml": appYAML("admin", "")},
			diag.CodeReferenceKind, "web.yaml", "bucket", []string{"it has to be a s3-bucket"}},
		"days without a bucket": {map[string]string{"rdk/web.yaml": appYAML("web", "keep_old_files_days: 7\n")},
			diag.CodeFieldNeedsAnother, "web.yaml", "keep_old_files_days", []string{`does nothing without the field "bucket"`}},
		"no days": {map[string]string{"rdk/web.yaml": appYAML("web", "bucket: files\nkeep_old_files_days: 0\n")},
			diag.CodeIntOutOfRange, "web.yaml", "keep_old_files_days", nil},
		"too many days": {map[string]string{"rdk/web.yaml": appYAML("web", "bucket: files\nkeep_old_files_days: 366\n")},
			diag.CodeIntOutOfRange, "web.yaml", "keep_old_files_days", nil},
		"two apps, one bucket": {map[string]string{"rdk/xtra.yaml": appYAML("xtra", "bucket: files\n")},
			diag.CodeAppBucketShared, "xtra.yaml", "bucket", []string{`"files"`, `also the bucket of the app "web"`, "of its own"}},
		"a function that writes": {function("[{ profile: write-only }]"),
			diag.CodeAppBucketWritten, "web.yaml", "bucket", []string{`"save"`, "write-only", "read-only", "rdk/save.yaml"}},
		"a function that adds": {function("[{ profile: add-only }]"),
			diag.CodeAppBucketWritten, "web.yaml", "bucket", []string{"add-only"}},
		"a function that does both": {function("[{ profile: read-write }]"),
			diag.CodeAppBucketWritten, "web.yaml", "bucket", []string{"read-write"}},
		"a function that says nothing": {function("[{}]"),
			diag.CodeAppBucketWritten, "web.yaml", "bucket", []string{"read-write"}},
		"a function that writes in one folder": {function("[{ profile: read-only }, { profile: add-only, folder: new }]"),
			diag.CodeAppBucketWritten, "web.yaml", "bucket", []string{"add-only"}},
		"retention by its name": {map[string]string{"rdk/buckets.yaml": policy(short, ""), "rdk/files.yaml": servedYAML("files", "") + "retention_policy: short\n"},
			diag.CodeAppBucketRemoves, "web.yaml", "bucket", []string{"90 days", "types dev and prod", "rdk/buckets.yaml", `"files"`, "remove_after_days: never"}},
		"retention in one type": {map[string]string{"rdk/buckets.yaml": policy(inProd, ""), "rdk/files.yaml": servedYAML("files", "") + "retention_policy: some\n"},
			diag.CodeAppBucketRemoves, "web.yaml", "bucket", []string{"type prod"}},
		"retention by a default": {map[string]string{"rdk/buckets.yaml": policy(short, byDefault)},
			diag.CodeAppBucketRemoves, "web.yaml", "bucket", []string{"by a default"}},
		"retention of a folder": {map[string]string{"rdk/buckets.yaml": policy(short, ""), "rdk/files.yaml": servedYAML("files", "") + "folders:\n  assets: { retention_policy: short }\n"},
			diag.CodeAppBucketRemoves, "web.yaml", "bucket", []string{"in the folder assets", "90 days"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, appFiles(tt.files)), "v")
			if tt.code == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			all := diagnostics(err)
			if len(all) != 1 || all[0].Code != tt.code || all[0].File != tt.file || all[0].Field != tt.field {
				t.Fatalf("%+v (%v)", all, err)
			}
			for _, want := range tt.says {
				if !strings.Contains(all[0].Summary+" "+all[0].Hint, want) {
					t.Errorf("no %q in %s; %s", want, all[0].Summary, all[0].Hint)
				}
			}
		})
	}
}

// The rules hold before there is an environment too, for every type that one could have.
func TestTheBucketOfAnAppBeforeThereIsAnEnvironment(t *testing.T) {
	_, err := Run(repoOf(t, map[string]string{"rdk/web.yaml": appYAML("web", "bucket: files\n"), "rdk/files.yaml": servedYAML("files", "") + "retention_policy: some\n",
		"rdk/buckets.yaml": "kind: policy/s3-bucket\nname: buckets\ndescription: d\nretention:\n  some: { remove_after_days: { default: never, stage: 9 } }\n"}), "v")
	if all := diagnostics(err); len(all) != 1 || all[0].Code != diag.CodeAppBucketRemoves || !strings.Contains(all[0].Summary, "type stage") {
		t.Errorf("%+v (%v)", all, err)
	}
}
