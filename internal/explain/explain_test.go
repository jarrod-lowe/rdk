package explain

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

const (
	config   = "kind: config\nname: demo\n"
	function = "kind: lambda\nname: api\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
	dev      = "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: a\n"
	prod     = "kind: environment\nname: prod-eu\ndescription: d\ntype: prod\naccount: a\n"
	house    = "kind: policy/lambda\nname: house\ndescription: d\ndefaults:\n  timeout_seconds: { default: 7, prod: 365 }\n"
)

func resource(t *testing.T, name, env string, files map[string]string) (Explanation, []diag.Diagnostic, error) {
	t.Helper()
	m := repofs.NewMem()
	m.Files()["rdk/config.yaml"] = []byte(config)
	for p, text := range files {
		m.Files()["rdk/"+p] = []byte(text)
	}
	return Resource(m, "rdk", name, env)
}

// The owner chose this layout, so it is compared as it is.
func TestTable(t *testing.T) {
	const (
		sizes = "kind: policy/lambda\nname: sizes\ndescription: d\nsizes:\n  large: { memory_mb: { default: 384, prod: 512 } }\ndefaults:\n  timeout_seconds: { default: 7, prod: 365 }\n"
		live  = "kind: environment\nname: prod\ndescription: d\ntype: prod\naccount: a\n"
	)
	for name, tt := range map[string]struct {
		env   string
		files map[string]string
		want  string
	}{
		"every environment": {"", map[string]string{"api.yaml": function + "size_policy: large\n", "sizes.yaml": sizes, "dev.yaml": dev, "prod.yaml": live}, `
                    dev           prod
memory_mb           384           512           size "large" in rdk/sizes.yaml
timeout_seconds     7             365           a default in rdk/sizes.yaml
alarm.errors        1             1             rdk's own default
alarm.send          true          true          rdk's own default
$logs.keep_days     30            30            rdk's own default
$logs.lowest_level  info          info          rdk's own default
$traces.record      true          true          rdk's own default
versions_kept       10            10            rdk's own default
rollout             quick         careful       rdk's own default
rollout.strategy    canary        canary        rdk's own default
rollout.steps       0%            0%, 10%, 50%  rdk's own default`},
		"one environment": {"prod", map[string]string{"api.yaml": function + "size_policy: large\n", "sizes.yaml": sizes, "dev.yaml": dev, "prod.yaml": live}, `
memory_mb           512           size "large" in rdk/sizes.yaml, under prod
timeout_seconds     365           a default in rdk/sizes.yaml, under prod
alarm.errors        1             rdk's own default
alarm.send          true          rdk's own default
$logs.keep_days     30            rdk's own default
$logs.lowest_level  info          rdk's own default
$traces.record      true          rdk's own default
versions_kept       10            rdk's own default
rollout             careful       rdk's own default
rollout.strategy    canary        rdk's own default
rollout.steps       0%, 10%, 50%  rdk's own default`},
		"no policy, and a value of its own": {"", map[string]string{"api.yaml": function + "timeout_seconds: 60\n", "dev.yaml": dev}, `
                    dev
memory_mb           128     rdk's own default
timeout_seconds     60      from rdk/api.yaml
alarm.errors        1       rdk's own default
alarm.send          true    rdk's own default
$logs.keep_days     30      rdk's own default
$logs.lowest_level  info    rdk's own default
$traces.record      true    rdk's own default
versions_kept       10      rdk's own default
rollout             quick   rdk's own default
rollout.strategy    canary  rdk's own default
rollout.steps       0%      rdk's own default`},
		"other sources, and a longer name": {"", map[string]string{"api.yaml": function, "a.yaml": strings.Replace(strings.Replace(house, "{ default: 7, prod: 365 }", "{ prod: 365 }", 1), "house", "a", 1),
			"dev.yaml": dev, "test.yaml": strings.Replace(dev, "name: dev", "name: test", 1), "prod.yaml": prod}, `
                    dev           test          prod-eu
memory_mb           128           128           128           rdk's own default
timeout_seconds     10            10            365           dev, test: rdk's own default
                                                              prod-eu: a default in rdk/a.yaml
alarm.errors        1             1             1             rdk's own default
alarm.send          true          true          true          rdk's own default
$logs.keep_days     30            30            30            rdk's own default
$logs.lowest_level  info          info          info          rdk's own default
$traces.record      true          true          true          rdk's own default
versions_kept       10            10            10            rdk's own default
rollout             quick         quick         careful       rdk's own default
rollout.strategy    canary        canary        canary        rdk's own default
rollout.steps       0%            0%            0%, 10%, 50%  rdk's own default`},
		"environments by type, and then by name": {"", map[string]string{"api.yaml": function,
			"a.yaml": strings.Replace(prod, "prod-eu", "a-live", 1), "b.yaml": prod, "c.yaml": strings.ReplaceAll(dev, "dev", "stage"),
			"d.yaml": strings.Replace(dev, "name: dev", "name: z", 1), "e.yaml": strings.Replace(dev, "name: dev", "name: test", 1)}, `
                    test          z             stage         a-live        prod-eu
memory_mb           128           128           128           128           128           rdk's own default
timeout_seconds     10            10            10            10            10            rdk's own default
alarm.errors        1             1             1             1             1             rdk's own default
alarm.send          true          true          true          true          true          rdk's own default
$logs.keep_days     30            30            30            30            30            rdk's own default
$logs.lowest_level  info          info          info          info          info          rdk's own default
$traces.record      true          true          true          true          true          rdk's own default
versions_kept       10            10            10            10            10            rdk's own default
rollout             quick         quick         careful       careful       careful       rdk's own default
rollout.strategy    canary        canary        canary        canary        canary        rdk's own default
rollout.steps       0%            0%            0%, 10%, 50%  0%, 10%, 50%  0%, 10%, 50%  rdk's own default`},
		"no environments": {"", map[string]string{"api.yaml": function, "house.yaml": house}, `
                    dev           stage         prod
memory_mb           128           128           128           rdk's own default
timeout_seconds     7             7             365           a default in rdk/house.yaml
alarm.errors        1             1             1             rdk's own default
alarm.send          true          true          true          rdk's own default
$logs.keep_days     30            30            30            rdk's own default
$logs.lowest_level  info          info          info          rdk's own default
$traces.record      true          true          true          rdk's own default
versions_kept       10            10            10            rdk's own default
rollout             quick         careful       careful       rdk's own default
rollout.strategy    canary        canary        canary        rdk's own default
rollout.steps       0%            0%, 10%, 50%  0%, 10%, 50%  rdk's own default

there are no environments yet, so the columns are the types of environment`},
		// rdk's own default never takes the place of a size (DD-29).
		"no environments, and a size without some types": {"", map[string]string{"api.yaml": function + "size_policy: large\n",
			"sizes.yaml": "kind: policy/lambda\nname: sizes\ndescription: d\nsizes:\n  large: { memory_mb: { dev: 256 } }\ndefaults:\n  memory_mb: { default: 512 }\n"}, `
                    dev           stage         prod
memory_mb           256           none          none          size "large" in rdk/sizes.yaml
timeout_seconds     10            10            10            rdk's own default
alarm.errors        1             1             1             rdk's own default
alarm.send          true          true          true          rdk's own default
$logs.keep_days     30            30            30            rdk's own default
$logs.lowest_level  info          info          info          rdk's own default
$traces.record      true          true          true          rdk's own default
versions_kept       10            10            10            rdk's own default
rollout             quick         careful       careful       rdk's own default
rollout.strategy    canary        canary        canary        rdk's own default
rollout.steps       0%            0%, 10%, 50%  0%, 10%, 50%  rdk's own default

memory_mb has no value for stage and prod: rdk apply will refuse such an environment
there are no environments yet, so the columns are the types of environment`},
		"variables, by name, after the rest": {"", map[string]string{"api.yaml": function +
			"variables:\n  PAGE_SIZE: { default: 50, prod: 200 }\n  LOG_BODIES: false\n  GREETING: Kia ora\n  EMPTY: { default: \"\", prod: none }\n", "dev.yaml": dev, "prod.yaml": live}, `
                      dev           prod
memory_mb             128           128           rdk's own default
timeout_seconds       10            10            rdk's own default
alarm.errors          1             1             rdk's own default
alarm.send            true          true          rdk's own default
$logs.keep_days       30            30            rdk's own default
$logs.lowest_level    info          info          rdk's own default
$traces.record        true          true          rdk's own default
versions_kept         10            10            rdk's own default
rollout               quick         careful       rdk's own default
rollout.strategy      canary        canary        rdk's own default
rollout.steps         0%            0%, 10%, 50%  rdk's own default
variables.EMPTY       ""            "none"        from rdk/api.yaml
variables.GREETING    Kia ora       Kia ora       from rdk/api.yaml
variables.LOG_BODIES  false         false         from rdk/api.yaml
variables.PAGE_SIZE   50            200           from rdk/api.yaml`},
		"a variable, in one environment": {"prod", map[string]string{"api.yaml": function + "variables: { PAGE_SIZE: { default: 50, prod: 200 } }\n", "dev.yaml": dev, "prod.yaml": live}, `
memory_mb            128           rdk's own default
timeout_seconds      10            rdk's own default
alarm.errors         1             rdk's own default
alarm.send           true          rdk's own default
$logs.keep_days      30            rdk's own default
$logs.lowest_level   info          rdk's own default
$traces.record       true          rdk's own default
versions_kept        10            rdk's own default
rollout              careful       rdk's own default
rollout.strategy     canary        rdk's own default
rollout.steps        0%, 10%, 50%  rdk's own default
variables.PAGE_SIZE  200           from rdk/api.yaml`},
		"no environments, and a variable without some types": {"", map[string]string{"api.yaml": function + "variables: { PAGE_SIZE: { prod: 200 } }\n"}, `
                     dev           stage         prod
memory_mb            128           128           128           rdk's own default
timeout_seconds      10            10            10            rdk's own default
alarm.errors         1             1             1             rdk's own default
alarm.send           true          true          true          rdk's own default
$logs.keep_days      30            30            30            rdk's own default
$logs.lowest_level   info          info          info          rdk's own default
$traces.record       true          true          true          rdk's own default
versions_kept        10            10            10            rdk's own default
rollout              quick         careful       careful       rdk's own default
rollout.strategy     canary        canary        canary        rdk's own default
rollout.steps        0%            0%, 10%, 50%  0%, 10%, 50%  rdk's own default
variables.PAGE_SIZE  none          none          200           from rdk/api.yaml

variables.PAGE_SIZE has no value for dev and stage: rdk apply will refuse such an environment
there are no environments yet, so the columns are the types of environment`},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := resource(t, "api", tt.env, tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(strings.TrimPrefix(tt.want, "\n"), got.Text.Summary); diff != "" {
				t.Error(diff)
			}
		})
	}
}

const (
	bucket = "kind: s3-bucket\nname: api\ndescription: d\n"
	files  = "kind: policy/s3-bucket\nname: files\ndescription: d\n" +
		"retention:\n  keep: { remove_old_versions_after_days: { default: 7, prod: 30 } }\n  ninety-days: { remove_after_days: { default: 90 } }\n"
)

// A bucket's settings are in entries of a policy, which it or a default names.
func TestABucket(t *testing.T) {
	for name, tt := range map[string]struct {
		env   string
		files map[string]string
		want  string
	}{
		"no policy": {"", map[string]string{"api.yaml": bucket + "versions: false\n", "dev.yaml": dev}, `
                                          dev
versions                                  false                from rdk/api.yaml
retention.remove_after_days               never                rdk's own default
retention.remove_old_versions_after_days  30                   rdk's own default
storage.class                             intelligent-tiering  rdk's own default
lock.mode                                 disabled             rdk's own default
lock.days                                 -                    not used while lock.mode is disabled`},
		"its own, and a folder's": {"", map[string]string{"api.yaml": bucket + "retention_policy: keep\nfolders:\n  purges: { retention_policy: ninety-days }\n", "files.yaml": files, "dev.yaml": dev, "prod.yaml": prod}, `
                                               dev                  prod-eu
versions                                       true                 true                 rdk's own default
retention.remove_after_days                    never                never                rdk's own default
retention.remove_old_versions_after_days       7                    30                   retention "keep" in rdk/files.yaml
storage.class                                  intelligent-tiering  intelligent-tiering  rdk's own default
lock.mode                                      disabled             disabled             rdk's own default
lock.days                                      -                    -                    not used while lock.mode is disabled
folders.purges.remove_after_days               90                   90                   retention "ninety-days" in rdk/files.yaml
folders.purges.remove_old_versions_after_days  7                    30                   retention "keep" in rdk/files.yaml`},
		"by defaults": {"prod-eu", map[string]string{"api.yaml": bucket, "files.yaml": files + "defaults: { retention: { prod: keep } }\n", "prod.yaml": prod,
			"more.yaml": "kind: policy/s3-bucket\nname: more\ndescription: d\nstorage: { archive: { class: { default: glacier-instant } } }\n",
			"zz.yaml":   "kind: policy/s3-bucket\nname: zz\ndescription: d\ndefaults: { storage: { default: archive } }\n"}, `
versions                                  true             rdk's own default
retention.remove_after_days               never            rdk's own default
retention.remove_old_versions_after_days  30               retention "keep" in rdk/files.yaml, under prod, by a default
storage.class                             glacier-instant  storage "archive" in rdk/more.yaml, under default, by a default in rdk/zz.yaml
lock.mode                                 disabled         rdk's own default
lock.days                                 -                not used while lock.mode is disabled`},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := resource(t, "api", tt.env, tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(strings.TrimPrefix(tt.want, "\n"), got.Text.Summary); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// The connections to a log and to traces, each with the file that says so (DD-90). What has no levels shows none.
func TestLogsAndTraces(t *testing.T) {
	policies := map[string]string{"dev.yaml": dev, "prod.yaml": prod,
		"logs.yaml": "kind: policy/logs\nname: logs\ndescription: d\nlogs:\n  normal: { keep_days: { default: 7, prod: 90 } }\n  brief: { keep_days: { default: 3 }, lowest_level: { default: info, prod: warn } }\n" +
			"defaults: { log: { default: normal } }\n",
		"traces.yaml": "kind: policy/traces\nname: traces\ndescription: d\ntraces: { never: { record: { default: false } } }\n"}
	for name, tt := range map[string]struct{ definition, want string }{
		"by the defaults": {function, `
$logs.keep_days     7             90            log "normal" in rdk/logs.yaml, by a default
$logs.lowest_level  info          info          rdk's own default
$traces.record      true          true          rdk's own default
`},
		"by their names": {function + "connections: { $logs: [ { log_policy: brief } ], $traces: [ { trace_policy: never } ] }\n", `
$logs.keep_days     3             3             log "brief" in rdk/logs.yaml
$logs.lowest_level  info          warn          log "brief" in rdk/logs.yaml
$traces.record      false         false         trace "never" in rdk/traces.yaml
`},
		"an API": {"kind: http-api\nname: api\ndescription: d\nopenapi: api/openapi.yaml\n", `
$logs.keep_days           7        90       log "normal" in rdk/logs.yaml, by a default

`},
	} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(policies)
			files["api.yaml"] = tt.definition
			got, _, err := resource(t, "api", "", files)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.Text.Summary, tt.want) {
				t.Errorf("got\n%s\nwant in it%s", got.Text.Summary, tt.want)
			}
		})
	}
}

// A script gets which entry a value is from, and which default chose it.
func TestABucketsRecords(t *testing.T) {
	got, _, err := resource(t, "api", "prod-eu", map[string]string{"api.yaml": bucket + "retention_policy: ninety-days\n", "prod.yaml": prod, "files.yaml": files + "defaults: { retention: { default: keep } }\n"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `retention.remove_after_days is 90 in prod-eu: retention "ninety-days" in rdk/files.yaml, under default, in place of never (rdk's own default)`; got.Records[1].Summary != want {
		t.Errorf("got  %s\nwant %s", got.Records[1].Summary, want)
	}
	last := got.Records[2]
	if want := `retention.remove_old_versions_after_days is 30 in prod-eu: rdk's own default, in place of 30 (retention "keep" in rdk/files.yaml, under prod, by a default)`; last.Summary != want {
		t.Errorf("got  %s\nwant %s", last.Summary, want)
	}
	attrs := fmt.Sprint(last.Attrs)
	for _, want := range []string{"retention:keep", "default_in:rdk/files.yaml", "key:prod"} {
		if !strings.Contains(attrs, want) {
			t.Errorf("no %s in %s", want, attrs)
		}
	}
}

// A script gets all that the table says, and what each value is in place of.
func TestRecords(t *testing.T) {
	files := map[string]string{"api.yaml": function + "timeout_seconds: 14\n", "house.yaml": house, "dev.yaml": dev, "prod.yaml": prod}
	for env, want := range map[string]int{"": 22, "prod-eu": 11} {
		got, _, err := resource(t, "api", env, files)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Records) != want {
			t.Fatalf("%d records for %q, want %d", len(got.Records), env, want)
		}
		last := got.Records[want*2/11-1] // the second setting, in the last environment
		if want := "timeout_seconds is 14 in prod-eu: from rdk/api.yaml, in place of 365 (a default in rdk/house.yaml, under prod) and 10 (rdk's own default)"; last.Summary != want {
			t.Errorf("got  %s\nwant %s", last.Summary, want)
		}
	}
}

func TestRecordsOfVariables(t *testing.T) {
	files := map[string]string{"api.yaml": function + "variables: { GREETING: Kia ora, PAGE_SIZE: { prod: 200 } }\n"}
	got, _, err := resource(t, "api", "", files)
	if err != nil {
		t.Fatal(err)
	}
	var says []string
	for _, r := range got.Records[len(got.Records)-6:] {
		says = append(says, r.Summary)
	}
	const missing = " has no value in %s: rdk/api.yaml gives none, so rdk apply will refuse such an environment"
	want := []string{
		"variables.GREETING is Kia ora in dev: from rdk/api.yaml", "variables.GREETING is Kia ora in stage: from rdk/api.yaml", "variables.GREETING is Kia ora in prod: from rdk/api.yaml",
		"variables.PAGE_SIZE" + strings.Replace(missing, "%s", "dev", 1), "variables.PAGE_SIZE" + strings.Replace(missing, "%s", "stage", 1),
		"variables.PAGE_SIZE is 200 in prod: from rdk/api.yaml",
	}
	if diff := cmp.Diff(want, says); diff != "" {
		t.Error(diff)
	}
	// The function gets text, so a script does.
	last := []diag.Attr{diag.Str("resource", "api"), diag.Str("setting", "variables.PAGE_SIZE"), diag.Str("type", "prod"),
		diag.Str("value", "200"), diag.Str("source", "rdk/api.yaml"), diag.List("in_place_of", [][]diag.Attr{})}
	if attrs := got.Records[len(got.Records)-1].Attrs; !reflect.DeepEqual(attrs, last) {
		t.Errorf("got %+v, want %+v", attrs, last)
	}
}

// A setting that is on or off is true or false for a script too, and not text. No kind has
// one yet that a policy gives, so that one is made up.
func TestRecordsOfASettingThatIsOff(t *testing.T) {
	got, _, err := resource(t, "api", "", map[string]string{"api.yaml": bucket + "versions: false\n", "dev.yaml": dev})
	if err != nil {
		t.Fatal(err)
	}
	want := []diag.Attr{diag.Str("resource", "api"), diag.Str("setting", "versions"), diag.Str("environment", "dev"), diag.Str("type", "dev"),
		diag.Bool("value", false), diag.Str("source", "rdk/api.yaml"), diag.List("in_place_of", [][]diag.Attr{{diag.Bool("value", true)}})}
	if attrs := got.Records[0].Attrs; !reflect.DeepEqual(attrs, want) {
		t.Errorf("got %+v, want %+v", attrs, want)
	}

	off := settings.Value{Value: false, Source: settings.Source{File: "house.yaml", Key: "prod"}}
	made := table{dir: "rdk", def: parse.Definition{Name: "api"}, columns: []naming.Environment{{Name: "prod-eu", Type: "prod"}}, one: true,
		rows: []Row{{Name: "protected", Cells: [][]settings.Value{{off, {Value: true}}}}}}
	if text, want := made.text(), "protected  false    a default in rdk/house.yaml, under prod"; text != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
	record := made.records()[0]
	if want := "protected is false in prod-eu: a default in rdk/house.yaml, under prod, in place of true (rdk's own default)"; record.Summary != want {
		t.Errorf("got  %s\nwant %s", record.Summary, want)
	}
	if !slices.ContainsFunc(record.Attrs, func(a diag.Attr) bool { return reflect.DeepEqual(a, diag.Bool("value", false)) }) {
		t.Errorf("the value is not false in %+v", record.Attrs)
	}
}

// A script gets the environments in the order of the table.
func TestRecordsAreInTheOrderOfTheTable(t *testing.T) {
	got, _, err := resource(t, "api", "", map[string]string{"api.yaml": function, "a.yaml": strings.Replace(prod, "prod-eu", "a-live", 1), "c.yaml": strings.ReplaceAll(dev, "dev", "stage"), "d.yaml": dev})
	if err != nil {
		t.Fatal(err)
	}
	for i, env := range []string{"dev", "stage", "a-live"} {
		if want := "memory_mb is 128 in " + env + ":"; !strings.HasPrefix(got.Records[i].Summary, want) {
			t.Errorf("record %d is %q, want %q", i, got.Records[i].Summary, want)
		}
	}
}

func TestAKindThatNoPolicyIsAbout(t *testing.T) {
	got, _, err := resource(t, "queue", "", map[string]string{"queue.yaml": "kind: terraform\nname: queue\ndescription: d\n", "dev.yaml": dev})
	if want := "no policy can give a value to a resource of this kind: each setting is as rdk/queue.yaml says, or is rdk's own default"; err != nil || got.Text.Summary != want || len(got.Records) != 1 || got.Records[0].Summary != want {
		t.Errorf("%v, %+v", err, got)
	}
}

func TestResourceRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		resource, env       string
		files               map[string]string
		code, summary, hint string
	}{
		"an unknown name": {"apy", "", map[string]string{"api.yaml": function, "photos.yaml": "kind: s3-bucket\nname: photos\ndescription: d\n"},
			diag.CodeResourceUnknown, `there is no resource called "apy"; did you mean "api"?`, "the resources are api and photos"},
		"the only one":   {"apy", "", map[string]string{"api.yaml": function}, diag.CodeResourceUnknown, `there is no resource called "apy"; did you mean "api"?`, "the only resource is api"},
		"like none":      {"thumbnailer", "", map[string]string{"api.yaml": function}, diag.CodeResourceUnknown, `there is no resource called "thumbnailer"`, "the only resource is api"},
		"none yet":       {"api", "", nil, diag.CodeResourceUnknown, `there is no resource called "api"`, "there are none yet: add a definition in rdk/"},
		"an environment": {"dev", "", map[string]string{"dev.yaml": dev, "api.yaml": function}, diag.CodeResourceUnknown, `"dev" is not a resource: its kind is environment (rdk/dev.yaml)`, "the only resource is api"},
		"an unknown environment": {"api", "prod", map[string]string{"api.yaml": function, "dev.yaml": dev, "prod.yaml": prod, "stage.yaml": strings.ReplaceAll(dev, "dev", "stage")},
			diag.CodeEnvironmentUnknown, `there is no environment called "prod"`, "the environments are dev, prod-eu and stage"},
		"one mistyped": {"api", "prod-us", map[string]string{"api.yaml": function, "prod.yaml": prod},
			diag.CodeEnvironmentUnknown, `there is no environment called "prod-us"; did you mean "prod-eu"?`, "the only environment is prod-eu"},
		"no environment yet": {"api", "dev", map[string]string{"api.yaml": function},
			diag.CodeEnvironmentUnknown, `there is no environment called "dev"`, "there are none yet: add a definition in rdk/, or leave the name out to see each type of environment"},
		"a file that is wrong": {"api", "", map[string]string{"api.yaml": function + "memory_mb: 1\n"},
			diag.CodeIntOutOfRange, "", ""},
		"a size that is wrong": {"api", "", map[string]string{"api.yaml": function + "size_policy: large\n"},
			diag.CodeSizeUnknown, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := resource(t, tt.resource, tt.env, tt.files)
			var d *diag.Error
			if !errors.As(err, &d) || d.Code != tt.code || len(got.Records) != 0 {
				t.Fatalf("%v, %v", got, err)
			}
			if tt.summary != "" && (d.Summary != tt.summary || d.Hint != tt.hint) {
				t.Errorf("%+v", d.Diagnostic)
			}
		})
	}
}

// The resource may be in a file that is set aside.
func TestAnUnknownNameComesWithTheFilesPassedOver(t *testing.T) {
	_, warnings, err := resource(t, "api", "", map[string]string{"api.yaml.disabled": function})
	if err == nil || len(warnings) != 1 || !strings.Contains(warnings[0].File, "api.yaml.disabled") {
		t.Errorf("%v, %+v", err, warnings)
	}
}

const (
	storeTable = "kind: dynamodb-table\nname: api\ndescription: d\ncapacity_policy: steady\n"
	steady     = "kind: policy/dynamodb-table\nname: tables\ndescription: d\ncapacity:\n  steady:\n    mode: { default: on-demand, prod: provisioned }\n" +
		"    read_units: { prod: 20 }\n    write_units: { prod: 10 }\ndefaults:\n  deletion_protection: { dev: false }\n"
)

// A setting that does not count in an environment has no value there, and says why.
func TestATable(t *testing.T) {
	files := map[string]string{"api.yaml": storeTable, "tables.yaml": steady, "dev.yaml": dev, "prod.yaml": prod}
	got, _, err := resource(t, "api", "", files)
	if err != nil {
		t.Fatal(err)
	}
	want := `                          dev          prod-eu
capacity.mode             on-demand    provisioned  capacity "steady" in rdk/tables.yaml
capacity.max_read_units   12000        -            dev: rdk's own default
                                                    prod-eu: not used while capacity.mode is provisioned
capacity.max_write_units  4000         -            dev: rdk's own default
                                                    prod-eu: not used while capacity.mode is provisioned
capacity.read_units       -            20           dev: not used while capacity.mode is on-demand
                                                    prod-eu: capacity "steady" in rdk/tables.yaml
capacity.write_units      -            10           dev: not used while capacity.mode is on-demand
                                                    prod-eu: capacity "steady" in rdk/tables.yaml
backup.days               35           35           rdk's own default
deletion_protection       false        true         dev: a default in rdk/tables.yaml
                                                    prod-eu: rdk's own default`
	if diff := cmp.Diff(want, got.Text.Summary); diff != "" {
		t.Error(diff)
	}
	unused := got.Records[6]
	if want := "capacity.read_units in dev: not used while capacity.mode is on-demand"; unused.Summary != want || !strings.Contains(fmt.Sprint(unused.Attrs), "unused true") || strings.Contains(fmt.Sprint(unused.Attrs), "{value ") {
		t.Errorf("got  %s\nwant %s\n%v", unused.Summary, want, unused.Attrs)
	}
	if want := `capacity.read_units is 20 in prod-eu: capacity "steady" in rdk/tables.yaml, under prod`; got.Records[7].Summary != want {
		t.Errorf("got  %s\nwant %s", got.Records[7].Summary, want)
	}
	// Until there is a prod, nothing uses the levels, and rdk apply refuses the policy.
	delete(files, "prod.yaml")
	if _, _, err := resource(t, "api", "", files); err == nil || !strings.Contains(err.Error(), "capacity.steady.read_units") {
		t.Errorf("%v", err)
	}
}

// It needs no OpenAPI document: that may be what somebody is still writing.
func TestAnAPI(t *testing.T) {
	files := map[string]string{"dev.yaml": dev, "prod.yaml": prod,
		"core.yaml": "kind: http-api\nname: core\ndescription: d\nopenapi: api/openapi.yaml\nburst: 40\n",
		"apis.yaml": "kind: policy/http-api\nname: apis\ndescription: d\ndefaults:\n  requests_per_second: { default: 10, prod: 80 }\n"}
	got, _, err := resource(t, "core", "", files)
	if err != nil {
		t.Fatal(err)
	}
	want := `                          dev      prod-eu
requests_per_second       10       80       a default in rdk/apis.yaml
burst                     40       40       from rdk/core.yaml
open_requests_per_second  5        5        rdk's own default
open_burst                20       20       rdk's own default
alarm.errors              1        1        rdk's own default
alarm.send                true     true     rdk's own default
$logs.keep_days           30       30       rdk's own default

` + (httpapi.Kind{}).ExplainNote()
	if diff := cmp.Diff(want, got.Text.Summary); diff != "" {
		t.Error(diff)
	}
	last := got.Records[len(got.Records)-1]
	if len(got.Records) != 15 || !strings.Contains(last.Summary, "`permissions`") {
		t.Errorf("%d records, the last with %q", len(got.Records), last.Summary)
	}
}

// A list of addresses has a space between them, as no address has one in it.
func TestAUserPool(t *testing.T) {
	files := map[string]string{"dev.yaml": dev, "prod.yaml": prod,
		"people.yaml": "kind: user-pool\nname: people\ndescription: d\nscopes: { api: a }\nclients:\n  web:\n    description: w\n" +
			"    return_to: { default: [\"https://a.example.com/\", \"http://localhost:1/\"], prod: [\"https://b.example.com/\"] }\n    log_out_to: [\"https://a.example.com/\"]\n",
		"logins.yaml": "kind: policy/user-pool\nname: logins\ndescription: d\ndefaults:\n  login_days: { default: 7 }\n"}
	got, _, err := resource(t, "people", "", files)
	if err != nil {
		t.Fatal(err)
	}
	want := `                        dev                                         prod-eu
login_days              7                                           7                                           a default in rdk/logins.yaml
deletion_protection     true                                        true                                        rdk's own default
clients.web.return_to   https://a.example.com/ http://localhost:1/  https://b.example.com/                      from rdk/people.yaml
clients.web.log_out_to  https://a.example.com/                      https://a.example.com/                      from rdk/people.yaml`
	if diff := cmp.Diff(want, got.Text.Summary); diff != "" {
		t.Error(diff)
	}
	last := got.Records[len(got.Records)-3].Attrs
	if !reflect.DeepEqual(last[4], diag.Str("value", "https://b.example.com/")) {
		t.Errorf("%+v", last)
	}
}

// Its waits are a list. The default policy is rdk's own, and another replaces the list whole.
// What policy/alarms says is for every alarm of the project.
func TestAQueue(t *testing.T) {
	queue := "kind: queue\nname: jobs\ndescription: d\nconnections: { worker: [{ message: { type: Job } }] }\nsenders: [{ rule: { default: test-rule, prod: live } }]\n"
	files := map[string]string{"dev.yaml": dev, "prod.yaml": prod, "jobs.yaml": queue, "worker.yaml": "kind: lambda\nname: worker\ndescription: d\n"}
	for want, policies := range map[string]map[string]string{`
                      dev                   prod-eu
retry.waits_seconds   [60, 300, 900, 3600]  [60, 300, 900, 3600]  rdk's own default
max_concurrent        5                     5                     rdk's own default
messages_per_call     1                     1                     rdk's own default
alarm.set_aside       1                     1                     rdk's own default
alarm.oldest_minutes  15                    15                    rdk's own default
delay.delay_seconds   0                     0                     rdk's own default
deletion_protection   true                  true                  rdk's own default
alarm.send            true                  true                  rdk's own default
senders[0].rule       test-rule             live                  from rdk/jobs.yaml`: {}, `
                      dev        prod-eu
retry.waits_seconds   [5]        []         retry "quick" in rdk/queues.yaml, by a default
max_concurrent        5          5          rdk's own default
messages_per_call     1          1          rdk's own default
alarm.set_aside       1          1          rdk's own default
alarm.oldest_minutes  60         30         alarm "relaxed" in rdk/queues.yaml, by a default
delay.delay_seconds   0          0          rdk's own default
deletion_protection   true       true       rdk's own default
alarm.send            false      true       dev: a default in rdk/quiet.yaml
                                            prod-eu: rdk's own default
senders[0].rule       test-rule  live       from rdk/jobs.yaml`: {
		"queues.yaml": "kind: policy/queue\nname: queues\ndescription: d\nretries:\n  quick:\n    waits_seconds: { default: [5], prod: [] }\n" +
			"alarms:\n  relaxed: { oldest_minutes: { default: 60, prod: 30 } }\ndefaults:\n  retry: { default: quick }\n  alarm: { default: relaxed }\n",
		"quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: d\nsend: { dev: false }\n"},
	} {
		all := maps.Clone(files)
		maps.Copy(all, policies)
		got, _, err := resource(t, "jobs", "", all)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(strings.TrimPrefix(want, "\n"), got.Text.Summary); diff != "" {
			t.Error(diff)
		}
	}
}

func TestTheSchemasThatADefinitionNames(t *testing.T) {
	files := map[string]string{"dev.yaml": dev,
		"jobs.yaml":   "kind: queue\nname: jobs\ndescription: d\nconnections: { worker: [{ schemas: [index-job, remove-job] }] }\n",
		"worker.yaml": "kind: lambda\nname: worker\ndescription: d\n",
		"sums.yaml":   "kind: lambda\nname: sums\ndescription: d\ninput: { schema: numbers }\noutput: { schema: total }\nconnections: { jobs: [{ profile: send, schemas: [index-job] }] }\n"}
	for name, want := range map[string][]string{
		"jobs": {"what connections.worker[0] carries has the schemas index-job and remove-job"},
		"sums": {"what connections.jobs[0] carries has the schema index-job", "input has the schema numbers", "output has the schema total"},
	} {
		got, _, err := resource(t, name, "", files)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range want {
			if !strings.Contains(got.Text.Summary, "\n\n"+line) {
				t.Errorf("%s: no %q in\n%s", name, line, got.Text.Summary)
			}
			if !slices.ContainsFunc(got.Records, func(d diag.Diagnostic) bool { return d.Summary == line }) {
				t.Errorf("%s: no record says %q", name, line)
			}
		}
	}
}

// So are the web pages that may use a bucket. An empty list, for no page, is not a missing one.
func TestAnOwnListByType(t *testing.T) {
	files := map[string]string{"dev.yaml": dev, "prod.yaml": prod,
		"files.yaml": "kind: s3-bucket\nname: files\ndescription: d\ncors_origins: { dev: [https://a.example.com, \"http://localhost:1\"], prod: [] }\n"}
	got, _, err := resource(t, "files", "", files)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^cors_origins +https://a\.example\.com http://localhost:1 +"" +from rdk/files\.yaml$`).MatchString(got.Text.Summary) {
		t.Errorf("got\n%s", got.Text.Summary)
	}
}

const ourData = "kind: policy/data-classification\nname: our-data\ndescription: d\nclassifications:\n  internal: { description: IDs., regions: anywhere }\n  protected: { description: Mail, regions: [ap-southeast-2] }\n"

func TestAClassificationIsExplained(t *testing.T) {
	bucket := "kind: secret\nname: key\ndescription: d\n"
	for name, tt := range map[string]struct {
		ask   string
		files map[string]string
		want  string // the end of the text
	}{
		"in the table": {"api", map[string]string{"api.yaml": function + "data_classification: protected\n", "dev.yaml": dev, "our-data.yaml": ourData}, `
$logs.keep_days      30         rdk's own default
$logs.lowest_level   info       rdk's own default
$traces.record       true       rdk's own default
versions_kept        10         rdk's own default
rollout              quick      rdk's own default
rollout.strategy     canary     rdk's own default
rollout.steps        0%         rdk's own default
data_classification  protected  from rdk/api.yaml`},
		"the only row": {"key", map[string]string{"key.yaml": bucket + "data_classification: internal\n", "dev.yaml": dev, "our-data.yaml": ourData}, `
data_classification  internal  from rdk/key.yaml`},
		"none, and refused": {"api", map[string]string{"api.yaml": function, "dev.yaml": dev, "our-data.yaml": ourData}, `

it handles data and has no data_classification, so rdk apply will refuse it`},
		"none, and accepted": {"key", map[string]string{"key.yaml": bucket, "dev.yaml": dev, "our-data.yaml": ourData + "findings: { not_classified: ignore }\n"}, `

it handles data and has no data_classification, which a policy accepts`},
		"the policy itself": {"our-data", map[string]string{"api.yaml": function + "data_classification: protected\n", "key.yaml": bucket, "x.yaml": strings.Replace(bucket, "key", "x", 1) + "data_classification: protected\n",
			"our-data.yaml": ourData + "findings_by_kind: { cdn: { not_classified: warning } }\nexceptions: [{ resource: key, finding: not_classified, level: ignore, reason: Only made-up data }]\n"},
			`
internal: IDs. May be anywhere. Used by nothing
protected: Mail. Only in ap-southeast-2. Used by api and x
not_classified is warning for the kind cdn
not_classified is ignore for key: Only made-up data`},
		"what a classification allows": {"our-data", map[string]string{"our-data.yaml": strings.Replace(strings.Replace(ourData, "IDs., regions: anywhere }", "IDs., regions: anywhere, can_become: [protected] }", 1), "protected:", "public: { description: All, regions: anywhere, may_be_public: true, can_become: [internal, protected] }\n  protected:", 1)}, `
internal: IDs. May be anywhere. Can become protected. Used by nothing
protected: Mail. Only in ap-southeast-2. Used by nothing
public: All. May be anywhere. Can become internal and protected. May be public. Used by nothing`},
		"every rule, and the Regions of an exception": {"our-data", map[string]string{"files.yaml": strings.Replace(bucket, "kind: secret\nname: key", "kind: s3-bucket\nname: files", 1) + "data_classification: protected\n", "dev.yaml": dev,
			"our-data.yaml": strings.Replace(ourData, "regions: [ap-southeast-2] }", "regions: [ap-southeast-4, ap-southeast-2], encryption: aws-key, minimum_tls: \"1.2\", maximum_log_retention_days: 1, maximum_trace_retention_days: 7 }", 1) +
				"exceptions: [{ resource: files, finding: outside_regions, level: warning, accepted_regions: [us-west-2], reason: Only made-up data }]\n"}, `
protected: Mail. Only in ap-southeast-2 and ap-southeast-4. Encrypted with aws-key. TLS 1.2 or newer. Logs for at most 1 day. Traces for at most 7 days, so none, as AWS keeps them for 30. Used by files
outside_regions is warning for files, for us-west-2: Only made-up data`},
		"what it says of its data": {"api", map[string]string{"api.yaml": function + "data_classification: protected\nconnections:\n  key: [ { data_classification: internal, classification_lowered_from: protected, classification_reason: Only the IDs of threads } ]\n" +
			"  $output: [ { data_classification: internal } ]\n", "key.yaml": bucket + "data_classification: protected\n", "dev.yaml": dev, "our-data.yaml": ourData}, `

between it and key the data is internal, lowered from protected: Only the IDs of threads

its result is internal`},
		"what it says of its log and its traces": {"api", map[string]string{"api.yaml": function + "data_classification: protected\nconnections:\n  $logs: [ { data_classification: internal, classification_lowered_from: protected, classification_reason: Only sizes are logged } ]\n" +
			"  $traces: [ { data_classification: internal, classification_lowered_from: protected, classification_reason: Only times } ]\n", "dev.yaml": dev, "our-data.yaml": ourData}, `

what it logs is internal, lowered from protected: Only sizes are logged

its traces are internal, lowered from protected: Only times`},
		"the key of its log": {"api", map[string]string{"api.yaml": function + "connections: { $logs: [ { encryption_key: ours } ] }\n", "ours.yaml": "kind: encryption-key\nname: ours\ndescription: d\n", "dev.yaml": dev}, `

its log is encrypted with ours`},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := resource(t, tt.ask, "", tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix("\n"+got.Text.Summary, tt.want) {
				t.Errorf("got\n%s\nwant at the end%s", got.Text.Summary, tt.want)
			}
			for _, r := range got.Records {
				if r.Code != diag.CodeExplained || r.Summary == "" {
					t.Errorf("%+v", r)
				}
			}
		})
	}
	// Without a classification in the project there is nothing to say of it.
	got, _, err := resource(t, "api", "", map[string]string{"api.yaml": function, "dev.yaml": dev})
	if err != nil || strings.Contains(got.Text.Summary, "classif") {
		t.Errorf("%v\n%s", err, got.Text.Summary)
	}
	// What rdk apply refuses makes the answer uncertain.
	for _, ask := range []string{"api", "our-data"} {
		if _, _, err := resource(t, ask, "", map[string]string{"api.yaml": function + "data_classification: what\n", "our-data.yaml": ourData}); err == nil {
			t.Errorf("%s: no error", ask)
		}
	}
}

// What is from a shared policy says from which source and version, and the table also says which shared
// values something here is in place of.
func TestSharedPolicies(t *testing.T) {
	const at = "rdk-fetched/house-rules/shared.yaml"
	shared := strings.Replace(house, "name: house", "name: shared", 1) + "sizes:\n  large: { memory_mb: { default: 384 } }\n"
	files := map[string]string{"api.yaml": function + "size_policy: large\n", "dev.yaml": dev, "prod.yaml": prod,
		"own.yaml":         "kind: policy/lambda\nname: own\ndescription: d\ndefaults: { timeout_seconds: { dev: 3 } }\n",
		"house-rules.yaml": "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rules\nversion: v1.2.0\n",
	}
	m := repofs.NewMem()
	m.Files()["rdk/config.yaml"] = []byte(config)
	for p, text := range files {
		m.Files()["rdk/"+p] = []byte(text)
	}
	if _, _, err := Resource(m, "rdk", "api", ""); err == nil || !strings.Contains(err.Error(), "there is no rdk-fetched/house-rules/record.json") {
		t.Errorf("without copies: %v", err)
	}
	m.Files()[at] = []byte(shared)
	m.Files()["rdk-fetched/house-rules/record.json"] = sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rules", Version: "v1.2.0"}, "c", map[string][]byte{"shared.yaml": []byte(shared)}).Bytes()
	got, _, err := Resource(m, "rdk", "api", "")
	if err != nil {
		t.Fatal(err)
	}
	want := `
                    dev           prod-eu
memory_mb           384           384           size "large" in house-rules/shared v1.2.0 at rdk-fetched/house-rules/shared.yaml
timeout_seconds     3             365           dev: a default in rdk/own.yaml
                                                prod-eu: a default in house-rules/shared v1.2.0 at rdk-fetched/house-rules/shared.yaml
alarm.errors        1             1             rdk's own default
alarm.send          true          true          rdk's own default
$logs.keep_days     30            30            rdk's own default
$logs.lowest_level  info          info          rdk's own default
$traces.record      true          true          rdk's own default
versions_kept       10            10            rdk's own default
rollout             quick         careful       rdk's own default
rollout.strategy    canary        canary        rdk's own default
rollout.steps       0%            0%, 10%, 50%  rdk's own default

timeout_seconds is in place of 7 in dev: a default in house-rules/shared v1.2.0 at rdk-fetched/house-rules/shared.yaml`
	if diff := cmp.Diff(strings.TrimPrefix(want, "\n"), got.Text.Summary); diff != "" {
		t.Error(diff)
	}
	last := []diag.Attr{diag.Str("resource", "api"), diag.Str("setting", "timeout_seconds"), diag.Str("environment", "dev"), diag.Str("type", "dev"),
		diag.Int("value", 3), diag.Str("source", "rdk/own.yaml"), diag.Str("key", "dev"), diag.List("in_place_of", [][]diag.Attr{
			{diag.Int("value", 7), diag.Str("source", at), diag.Str("policy", "house-rules/shared"), diag.Str("version", "v1.2.0"), diag.Str("key", "default")},
			{diag.Int("value", 10)}})}
	if attrs := got.Records[2].Attrs; !reflect.DeepEqual(attrs, last) {
		t.Errorf("got %+v, want %+v", attrs, last)
	}
}

// Where alarms go is in a deployment file or a policy, and what it is in place of shows too (DD-85).
func TestWhereTheAlarmsOfAResourceGo(t *testing.T) {
	const (
		places = "kind: policy/alarms\nname: ours\ndescription: d\nplaces:\n  on-call: { topic: { default: on-call, dev: noise }, account: { default: \"555555555555\" } }\n"
		chosen = places + "defaults: { place: { default: on-call } }\n"
		topic  = ", alarm_topic: \"arn:aws:sns:eu-west-1:333333333333:mine\""
		file   = "deployments/github.com/acme/app.yaml"
		at     = "rdk-fetched/house-rules/alarms.yaml"
	)
	deployed := func(dev string) string {
		return "github: { repository_id: \"1\", owner_id: \"2\" }\naws: { accounts: { a: \"111111111111\" } }\nenvironments:\n  dev: { region: eu-west-1" + dev + " }\n  prod-eu: { region: eu-west-1 }\n"
	}
	for name, tt := range map[string]struct {
		files map[string]string
		want  string // from alarm.topic on
	}{
		"nobody has said": {nil, ""},
		"a policy": {map[string]string{"ours.yaml": chosen, file: deployed("")}, `
alarm.topic         noise in 555555555555    on-call in 555555555555  place "on-call" in rdk/ours.yaml, by a default`},
		"a deployment file, in place of a shared policy": {map[string]string{at: chosen, file: deployed(topic),
			"house-rules.yaml": "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rules\nversion: v1.2.0\n"}, `
alarm.topic         mine in 333333333333     on-call in 555555555555  dev: from rdk/` + file + `
                                                                      prod-eu: place "on-call" in house-rules/ours v1.2.0 at ` + at + `, by a default

alarm.topic is in place of noise in 555555555555 in dev: place "on-call" in house-rules/ours v1.2.0 at ` + at + `, by a default`},
		"only one environment": {map[string]string{file: deployed(topic)}, `
alarm.topic         mine in 333333333333  none                  from rdk/` + file + `

alarm.topic has no value for prod-eu: rdk apply will refuse such an environment`},
		"no messages": {map[string]string{"ours.yaml": chosen + "send: { default: true, dev: false }\n", file: deployed(topic)}, `
alarm.topic         -                        on-call in 555555555555  dev: not used while alarm.send is false
                                                                      prod-eu: place "on-call" in rdk/ours.yaml, by a default`},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"config.yaml": config, "dev.yaml": dev, "prod.yaml": prod, "api.yaml": function}
			maps.Copy(files, tt.files)
			m := repofs.NewMem()
			for p, text := range files {
				if p == at {
					m.Files()[at] = []byte(text)
					m.Files()["rdk-fetched/house-rules/record.json"] = sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rules", Version: "v1.2.0"}, "c", map[string][]byte{"alarms.yaml": []byte(text)}).Bytes()
					continue
				}
				m.Files()["rdk/"+p] = []byte(text)
			}
			got, _, err := Resource(m, "rdk", "api", "")
			if err != nil {
				t.Fatal(err)
			}
			_, text, _ := strings.Cut(got.Text.Summary, "\nalarm.topic ")
			if text != "" {
				text = "\nalarm.topic " + text
			}
			if diff := cmp.Diff(tt.want, text); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// What is classified by a shared policy says so, and the name of the definition that brings it lists all.
func TestSharedClassificationsAreExplained(t *testing.T) {
	const (
		dataAt   = "rdk-fetched/house-rules/our-data.yaml"
		levelsAt = "rdk-fetched/house-rules/levels.yaml"
		rules    = "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rules\nversion: v1.2.0\n"
		levels   = "kind: policy/data-classification\nname: levels\ndescription: d\n"
		secret   = "kind: secret\nname: key\ndescription: d\n"
		own      = "kind: policy/data-classification\nname: mine\ndescription: d\nfindings: { not_classified: warning }\n"
	)
	for name, tt := range map[string]struct {
		ask    string
		own    map[string]string
		shared map[string]string
		want   string // the end of the text
	}{
		"in the table": {"key", map[string]string{"key.yaml": secret + "data_classification: internal\n"}, map[string]string{"our-data.yaml": ourData}, `
data_classification  internal  internal  internal  from rdk/key.yaml

there are no environments yet, so the columns are the types of environment

the classification internal is from house-rules/our-data v1.2.0 at ` + dataAt},
		"none, by a shared level": {"key", map[string]string{"key.yaml": secret}, map[string]string{"our-data.yaml": ourData, "levels.yaml": levels + "findings: { not_classified: ignore }\n"}, `
it handles data and has no data_classification, which a policy accepts: not_classified is ignore in house-rules/levels v1.2.0 at ` + levelsAt},
		"the source": {"house-rules", map[string]string{"key.yaml": secret + "data_classification: internal\n", "mine.yaml": own},
			map[string]string{"our-data.yaml": ourData, "levels.yaml": levels + "findings: { not_classified: ignore }\nfindings_by_kind: { cdn: { not_classified: warning } }\n"}, `
internal: IDs. May be anywhere. Used by key (house-rules/our-data v1.2.0 at ` + dataAt + `)
protected: Mail. Only in ap-southeast-2. Used by nothing (house-rules/our-data v1.2.0 at ` + dataAt + `)
not_classified is warning for the kind cdn (house-rules/levels v1.2.0 at ` + levelsAt + `)
not_classified is ignore for the whole project (house-rules/levels v1.2.0 at ` + levelsAt + `), but rdk/mine.yaml has warning, which holds`},
		"the own policy": {"mine", map[string]string{"mine.yaml": own}, map[string]string{"our-data.yaml": ourData, "levels.yaml": levels + "findings: { not_classified: ignore }\n"}, `
not_classified is warning for the whole project, in place of ignore in house-rules/levels v1.2.0 at ` + levelsAt},
		"levels without classifications": {"house-rules", map[string]string{"key.yaml": secret}, map[string]string{"levels.yaml": levels + "findings: { not_classified: ignore }\n"}, `
nothing here uses it, as the project has no data classifications`},
	} {
		t.Run(name, func(t *testing.T) {
			m := repofs.NewMem()
			m.Files()["rdk/config.yaml"], m.Files()["rdk/house-rules.yaml"] = []byte(config), []byte(rules)
			for file, text := range tt.own {
				m.Files()["rdk/"+file] = []byte(text)
			}
			copies := map[string][]byte{}
			for file, text := range tt.shared {
				copies[file] = []byte(text)
				m.Files()["rdk-fetched/house-rules/"+file] = copies[file]
			}
			if _, _, err := Resource(m, "rdk", tt.ask, ""); err == nil || !strings.Contains(err.Error(), "record.json") {
				t.Errorf("without a record: %v", err)
			}
			m.Files()["rdk-fetched/house-rules/record.json"] = sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rules", Version: "v1.2.0"}, "c", copies).Bytes()
			got, _, err := Resource(m, "rdk", tt.ask, "")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix("\n"+got.Text.Summary, tt.want) {
				t.Errorf("got\n%s\nwant at the end%s", got.Text.Summary, tt.want)
			}
		})
	}
}

// A policy/schemas is explained as the other policies with findings are, and a shared one by the name of what brings it.
func TestThePoliciesForSchemasAreExplained(t *testing.T) {
	const (
		levels = "kind: policy/schemas\nname: our-schemas\ndescription: d\n"
		jobs   = "kind: queue\nname: jobs\ndescription: d\n"
	)
	got, _, err := resource(t, "our-schemas", "", map[string]string{"dev.yaml": dev, "jobs.yaml": jobs,
		"our-schemas.yaml": levels + "findings: { no_schema: error }\nfindings_by_kind: { stepfunction: { no_schema: warning } }\nexceptions: [{ resource: jobs, finding: no_schema, level: ignore, reason: It is replaced next month }]\n"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "no_schema is error for the whole project\nno_schema is warning for the kind stepfunction\nno_schema is ignore for jobs: It is replaced next month"; got.Text.Summary != want || len(got.Records) != 3 {
		t.Errorf("got\n%s\nwant\n%s", got.Text.Summary, want)
	}
	// With a mistake in it nothing is certain.
	if _, _, err := resource(t, "jobs", "", map[string]string{"dev.yaml": dev, "jobs.yaml": jobs, "our-schemas.yaml": levels + "findings_by_kind: { cdn: { no_schema: error } }\n"}); err == nil {
		t.Error("a mistake is explained")
	}
}

// Where audit reports go is about no resource, so the policy is what to ask for: an own one, or the source of a shared
// one (DD-88).
func TestWhereAuditReportsGo(t *testing.T) {
	const (
		at      = "rdk-fetched/house-rules/audit.yaml"
		shared  = "kind: policy/audit\nname: audit\ndescription: d\nplaces:\n  all: { address: { default: \"https://audit.example.com/rdk\" } }\ndefaults: { place: { prod: all } }\nwait_seconds: { default: 300 }\n"
		classes = "kind: policy/data-classification\nname: data\ndescription: d\nclassifications:\n  internal: { description: Ours, regions: anywhere }\n"
	)
	m := repofs.NewMem()
	for p, text := range map[string]string{"config.yaml": config, "dev.yaml": dev, "prod.yaml": prod,
		"own.yaml":         "kind: policy/audit\nname: own\ndescription: d\nwhen_unanswered: { prod: continue }\n",
		"house-rules.yaml": "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rules\nversion: v1.2.0\n",
	} {
		m.Files()["rdk/"+p] = []byte(text)
	}
	copies := map[string][]byte{"audit.yaml": []byte(shared), "data.yaml": []byte(classes)}
	for name, text := range copies {
		m.Files()["rdk-fetched/house-rules/"+name] = text
	}
	m.Files()["rdk-fetched/house-rules/record.json"] = sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rules", Version: "v1.2.0"}, "c", copies).Bytes()
	want := strings.TrimPrefix(`
                       dev  prod-eu
audit.address          -    https://audit.example.com/rdk  dev: not used while no policy names a place
                                                           prod-eu: place "all" in house-rules/audit v1.2.0 at rdk-fetched/house-rules/audit.yaml, by a default
audit.wait_seconds     -    300                            dev: not used while no policy names a place
                                                           prod-eu: a default in house-rules/audit v1.2.0 at rdk-fetched/house-rules/audit.yaml
audit.when_unanswered  -    continue                       dev: not used while no policy names a place
                                                           prod-eu: a default in rdk/own.yaml`, "\n")
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, name := range []string{"own", "house-rules"} {
		got, _, err := Resource(m, "rdk", name, "")
		if err != nil {
			t.Fatal(err)
		}
		table, rest, _ := strings.Cut(got.Text.Summary, "\n\n")
		if diff := cmp.Diff(squeeze(want), squeeze(table)); diff != "" {
			t.Error(diff)
		}
		if strings.Contains(rest, "internal: Ours") != (name == "house-rules") {
			t.Errorf("%s: then follows %q", name, rest)
		}
		if first := got.Records[1]; !strings.Contains(first.Summary, "audit.address is https://audit.example.com/rdk in prod-eu: place \"all\" in house-rules/audit v1.2.0 at "+at) {
			t.Errorf("%+v", first)
		}
	}
	if _, _, err := Resource(m, "rdk", "own", "nowhere"); err == nil {
		t.Error("an unknown environment is accepted")
	}
}
