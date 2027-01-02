package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// previousRdk is the version that TestUpgradeFromThePreviousRdk upgrades from. It must
// be a release, but need not be the last one: a release is not stopped by it, and only
// warns, as scripts/release.sh tries an upgrade from the last release itself.
//
// Raise it to the last release, and then empty notReadByThePreviousRdk and
// acceptedChanges, when the series in docs/releases/SERIES is raised, or when one of
// those two names something that is released: until then, no upgrade of it is tested.
const previousRdk = "v0.5.13"

// notReadByThePreviousRdk names each golden case that the previous rdk refuses, and
// why: it uses something new, or a definition had to be edited. The release notes
// (docs/releases/README.md) must say the second. It is better to put something new in a case of its own, as a
// case here is not tested.
var notReadByThePreviousRdk = map[string]string{
	"alarms":                   "a queue names its function under `connections`, so its definition had to be edited",
	"api-names":                "the kind `dns-zone` is new, and so is a name for an `http-api`",
	"logs-and-traces":          "the kinds `policy/logs` and `policy/traces` are new",
	"api-schemas":              "the directory `schemas` is new, and so is a `$ref` to a file in it",
	"audit-policy":             "the kinds `external-policies` and `policy/audit` are new",
	"cdn":                      "the kinds `cdn` and `policy/cdn` are new, and so is a bucket's `served_by`",
	"cors":                     "`cors_origins`, of a bucket and of an `http-api`, is new",
	"dashboard":                "the kind `dashboard` is new",
	"domain-names":             "the kind `dns-zone` is new, and so is `dns_zones`",
	"event-bus":                "the kinds `event-bus` and `policy/event-bus` are new",
	"external-schemas":         "the kind `external-schemas` is new",
	"external-user-pool":       "the kinds `cdn`, `browser-tests` and `external-user-pool` are new",
	"live-updates":             "the kinds `live-updates` and `policy/live-updates` are new",
	"locks":                    "`lock` of a `policy/s3-bucket` is new, and so is a bucket's `lock_policy`",
	"managed-zone":             "the kind `dns-zone` is new, and so is a zone of the type `managed`",
	"open-call":                "a call that is open to anyone is new",
	"pool-details":             "a connection's `apps` is new",
	"classified-schemas":       "the kind `policy/schemas` is new, and so is `x-rdk-data-classification` in a schema",
	"pull-requests":            "the kind `policy/pull-request` is new",
	"queue":                    "a queue names its function under `connections`, so its definition had to be edited",
	"schedule":                 "the kinds `schedule` and `policy/schedule` are new",
	"stepfunction":             "the kinds `stepfunction` and `policy/stepfunction` are new",
	"stepfunction-extra":       "the kind `stepfunction` is new, and so are its `extra_permissions`",
	"stepfunction-connections": "the kind `stepfunction` is new, and so are its connections to anything but a function",
	"stepfunction-events":      "the kind `stepfunction` is new, and so are its connections to event buses and its `starters`",
	"queue-events":             "the kinds `event-bus` and `policy/event-bus` are new, and so is a connection of a table or of a queue to a bus",
	"schemas":                  "the directory `schemas` is new, and so is what names a schema",
	"secret":                   "the kind `secret` is new",
	"shared-events":            "a bus's `subscribe_permissions` is new",
	"shared-policies":          "the kind `external-policies` is new",
	"shared-test-login":        "a test login's `used_by_projects` is new",
	"table-backups":            "`backup_policy`, and `backup` in a `policy/dynamodb-table`, are new",
	"table-events":             "the kinds `event-bus` and `policy/event-bus` are new, and so is a table's connection to a bus",
	"typescript":               "the kind `typescript` is new",
	"vector-bucket":            "the kind `vector-bucket` is new",
	"web-app":                  "the kinds `typescript` and `cdn` are new",
	"data-classification":      "the kind `policy/data-classification` is new, and so is `data_classification`",
	"rollouts":                 "the kind `policy/rollout` is new",
	"scheduled-tests":          "the kind `scheduled-tests` is new",
	"scheduled-tests-login":    "the kinds `scheduled-tests` and `policy/scheduled-tests` are new",
	"scheduled-tests-site":     "the kinds `scheduled-tests`, `cdn` and `dns-zone` are new",
}

// TestUpgradeFromThePreviousRdk generates each golden project with the previous
// rdk, and applies this one over it. An upgrade must work, leave what a new project
// would get, keep the user's files, and give Terraform no reason to replace what is
// deployed, or to look for its state elsewhere: see replacements.
//
// Any other attribute whose change replaces a resource shows only in the pull
// request's plan, and in the list of changed files that this writes to the summary of
// the CI job.
func TestUpgradeFromThePreviousRdk(t *testing.T) {
	previous := installRdk(t, previousRdk)
	cases, err := os.ReadDir(filepath.Join("testdata", "golden"))
	if err != nil {
		t.Fatal(err)
	}
	unread, accepted := maps.Clone(notReadByThePreviousRdk), map[string]bool{}
	var summary strings.Builder
	fmt.Fprintf(&summary, "### What changes in an upgrade from rdk %s\n\n", previousRdk)
	for _, c := range cases {
		reason, isUnread := unread[c.Name()]
		delete(unread, c.Name())
		t.Run(c.Name(), func(t *testing.T) {
			upgraded, fresh := goldenProject(t, c.Name()), goldenProject(t, c.Name())

			cmd := exec.Command(previous, "apply")
			cmd.Dir = upgraded
			out, err := cmd.CombinedOutput()
			if isUnread {
				if err == nil {
					t.Fatal("the previous rdk reads this case: take it out of notReadByThePreviousRdk")
				}
				fmt.Fprintf(&summary, "- **%s**: not tested: %s\n", c.Name(), reason)
				return
			}
			if err != nil {
				t.Fatalf("rdk %s refuses this case, so its upgrade cannot be tested; see notReadByThePreviousRdk: %v\n%s", previousRdk, err, out)
			}
			before, beforeOutside, seeds := managed(t, upgraded), outsideTree(t, upgraded), seedTree(t, upgraded)

			res := applyNew(t, upgraded)
			if res.VersionChanged == nil || !strings.Contains(res.VersionChanged.Summary, "from "+previousRdk+" to ") {
				t.Errorf("the apply does not say that the version changed: %+v", res.VersionChanged)
			}
			applyNew(t, fresh)

			after, afterOutside := managed(t, upgraded), outsideTree(t, upgraded)
			if diff := cmp.Diff(managed(t, fresh), after); diff != "" {
				t.Errorf("an upgraded project differs from a new one (-new +upgraded):\n%s", diff)
			}
			if diff := cmp.Diff(outsideTree(t, fresh), afterOutside); diff != "" {
				t.Errorf("the files outside %s/ differ from a new project's (-new +upgraded):\n%s", apply.ManagedDir, diff)
			}
			if diff := cmp.Diff(executableFiles(t, filepath.Join(fresh, apply.ManagedDir)), executableFiles(t, filepath.Join(upgraded, apply.ManagedDir))); diff != "" {
				t.Errorf("the executable files differ from a new project's (-new +upgraded):\n%s", diff)
			}
			now := seedTree(t, upgraded)
			for _, p := range slices.Sorted(maps.Keys(seeds)) {
				if now[p] != seeds[p] {
					t.Errorf("the upgrade changed the user's %s", p)
				}
			}
			for _, problem := range replacements(t, before, after) {
				if reason, ok := acceptedChanges[problem]; ok {
					accepted[problem] = true
					fmt.Fprintf(&summary, "- %s (accepted: %s)\n", problem, reason)
					continue
				}
				t.Error(problem)
			}

			changed := append(changedFiles(apply.ManagedDir+"/", before, after), changedFiles("", beforeOutside, afterOutside)...)
			fmt.Fprintf(&summary, "- **%s**: %d files\n", c.Name(), len(changed))
			for _, f := range changed {
				fmt.Fprintf(&summary, "  - %s\n", f)
			}
		})
	}
	for problem := range acceptedChanges {
		if !accepted[problem] {
			t.Errorf("acceptedChanges has %q, which does not happen", problem)
		}
	}
	for name := range unread {
		t.Errorf("notReadByThePreviousRdk names %q, which is not a golden case", name)
	}
	t.Log(summary.String())
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(summary.String()); err != nil {
			t.Fatal(err)
		}
	}
}

// installRdk installs a version of rdk as a user would, and returns its path. It
// fails, and never skips, if it cannot: a suite that passes without the upgrade
// says nothing about it. The module comes from GitHub and not from Go's proxy,
// which would keep the version for ever if it is a commit's.
func installRdk(t *testing.T, version string) string {
	t.Helper()
	const module = "github.com/jarrod-lowe/rdk"
	bin := t.TempDir()
	var out []byte
	var err error
	for range 3 { // the network can fail for a moment
		cmd := exec.Command("go", "install", module+"@"+version)
		cmd.Dir = bin // not this module's directory
		cmd.Env = append(os.Environ(), "GOBIN="+bin, "GOFLAGS=", "GOWORK=off", "GOPRIVATE="+module)
		if out, err = cmd.CombinedOutput(); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("cannot install rdk %s, which the upgrade test needs, in three tries. It needs git and the network, and a commit that is on GitHub: %v\n%s", version, err, out)
	}
	rdk := filepath.Join(bin, "rdk")
	got, err := exec.Command(rdk, "version").CombinedOutput()
	if want := "rdk version " + version; err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("the installed rdk says %q (%v), want %q", got, err, want)
	}
	return rdk
}

// goldenProject copies a golden case's own files, with its modules finished.
func goldenProject(t *testing.T, name string) string {
	t.Helper()
	work, src := t.TempDir(), filepath.Join("testdata", "golden", name)
	copyDefinitions(t, src, work)
	if filled := filepath.Join(src, "filled"); dirExists(filled) {
		copyDir(t, filled, work)
	}
	if mod, err := os.ReadFile(filepath.Join(src, "go.mod")); err == nil {
		if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return work
}

// applyNew applies this rdk, as a version that is newer than any.
func applyNew(t *testing.T, work string) apply.Result {
	t.Helper()
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	res, err := apply.Run(store, "v999.0.0")
	if err != nil {
		t.Fatalf("this rdk cannot apply over rdk %s: %v", previousRdk, err)
	}
	return res
}

func managed(t *testing.T, work string) map[string]string {
	t.Helper()
	return readTree(t, filepath.Join(work, apply.ManagedDir))
}

func changedFiles(prefix string, before, after map[string]string) []string {
	var out []string
	for p, content := range before {
		if now, ok := after[p]; !ok {
			out = append(out, prefix+p+" (removed)")
		} else if now != content {
			out = append(out, prefix+p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, prefix+p+" (new)")
		}
	}
	slices.Sort(out)
	return out
}

// acceptedChanges are problems, as the test prints them, that the next release has on
// purpose, or that change nothing in AWS, each with the reason. The release notes must
// say the first. Empty it after a release.
var acceptedChanges = map[string]string{
	`terraform/modules/http-api: aws_apigatewayv2_stage.this name was "\"$default\"" and is "each.key": Terraform may replace it`:                                                     "the stage that there was moves to the key $default, which is its name, and nothing is replaced: TestAFunctionGetsVersions",
	`terraform/modules/http-api: aws_lambda_permission.this function_name was "each.value" and is "trimsuffix(each.value, \":live\")": Terraform may replace it`:                      "the value is the same, and nothing is replaced: TestAFunctionGetsVersions",
	`terraform/modules/invoke-permission: aws_lambda_permission.this function_name was "var.function_arn" and is "trimsuffix(var.function_arn, \":live\")": Terraform may replace it`: "the value is the same, and nothing is replaced: TestAConnectionOfAModuleGetsLive",
}

// replacements says what in one generated tree would make Terraform lose or replace
// something that an earlier one deployed.
//
// Names are compared as they are written: the values in the variables files, and the
// expressions inside modules. A name that a module makes in its locals is not followed.
func replacements(t *testing.T, before, after map[string]string) []string {
	t.Helper()
	var out []string
	changed := func(where, was, is, effect string) {
		if was != is {
			out = append(out, fmt.Sprintf("%s was %q and is %q: %s", where, was, is, effect))
		}
	}
	old, now := readTerraform(t, before), readTerraform(t, after)
	for _, a := range slices.Sorted(maps.Keys(old.blocks)) {
		to, ok := now.find(a)
		if ok && to == a && (old.blocks[a]["for_each"] == "") != (now.blocks[a]["for_each"] == "") {
			ok = false // one with for_each has other addresses
			if target := now.moved[a]; target != "" && target != a {
				_, ok = now.blocks[withoutKey(target)]
			}
		}
		if !ok {
			out = append(out, a+" is gone, with no `moved` block to something that exists: Terraform would destroy it")
			continue
		}
		for _, attr := range attributeNames(old.blocks[a], now.blocks[to]) {
			if attr == "for_each" && (old.blocks[a][attr] == "" || now.blocks[to][attr] == "") {
				continue // the addresses, above
			}
			changed(a+" "+attr, old.blocks[a][attr], now.blocks[to][attr], "Terraform may replace it")
		}
	}
	oldNames, newNames := physicalNames(t, before), physicalNames(t, after)
	for _, key := range slices.Sorted(maps.Keys(oldNames)) {
		changed(key, oldNames[key], newNames[key], "Terraform would replace what has it, or lose its state")
	}
	return out
}

func attributeNames(a, b map[string]string) []string {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return slices.Sorted(maps.Keys(all))
}

// terraformTree is what decides which of the deployed things a tree of Terraform
// means. A block's address has its directory in front, as in
// "terraform/modules/lambda: aws_lambda_function.this".
type terraformTree struct {
	blocks map[string]map[string]string // the resources and module calls: the attributes in deciding, as written
	moved  map[string]string            // from, to
}

// find follows `moved` blocks from an address to a block that exists.
func (tr terraformTree) find(address string) (string, bool) {
	seen := map[string]bool{}
	for !seen[address] {
		if _, ok := tr.blocks[address]; ok {
			return address, true
		}
		seen[address] = true
		to, ok := tr.moved[address]
		if !ok {
			return "", false
		}
		address = withoutKey(to)
	}
	return "", false
}

// withoutKey is an address without the key of one instance: x.y["k"] is x.y.
func withoutKey(address string) string {
	if i := strings.LastIndex(address, "["); i >= 0 && strings.HasSuffix(address, "]") {
		return address[:i]
	}
	return address
}

// deciding are the attributes that say which thing in AWS a block is: names, the
// parts of names, and the keys of its instances.
var deciding = regexp.MustCompile(`^(name|bucket|path|for_each|.*_(name|prefix|namespace|identifier))$`)

func readTerraform(t *testing.T, tree map[string]string) terraformTree {
	t.Helper()
	out := terraformTree{blocks: map[string]map[string]string{}, moved: map[string]string{}}
	schema := &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "resource", LabelNames: []string{"type", "name"}},
		{Type: "module", LabelNames: []string{"name"}},
		{Type: "moved"},
	}}
	for p, content := range tree {
		read := hclparse.NewParser().ParseHCL
		if strings.HasSuffix(p, ".tf.json") {
			read = hclparse.NewParser().ParseJSON
		} else if !strings.HasSuffix(p, ".tf") {
			continue
		}
		f, diags := read([]byte(content), p)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		body, _, diags := f.Body.PartialContent(schema)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		dir := path.Dir(p) + ": "
		for _, b := range body.Blocks {
			// Its only complaint is of blocks inside this one, which are left out.
			attrs, _ := b.Body.JustAttributes()
			text := map[string]string{}
			for name, a := range attrs {
				r := a.Expr.Range()
				text[name] = strings.Join(strings.Fields(content[r.Start.Byte:r.End.Byte]), " ")
			}
			switch b.Type {
			case "moved":
				out.moved[dir+strings.Trim(text["from"], `"`)] = dir + strings.Trim(text["to"], `"`)
				continue
			case "module":
				b.Labels = append([]string{"module"}, b.Labels...)
			}
			maps.DeleteFunc(text, func(name, _ string) bool { return !deciding.MatchString(name) })
			out.blocks[dir+strings.Join(b.Labels, ".")] = text
		}
	}
	return out
}

// physicalNames flattens the values that say what a deployment is called and where
// its state is: the names and the path of roles in each environment's variables
// file, the backend's settings, and what the pipeline and the bootstrap use.
func physicalNames(t *testing.T, tree map[string]string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, content := range tree {
		dir, file := path.Split(p)
		var keep *regexp.Regexp
		switch {
		case p == "terraform/backend.s3.tfbackend":
			f, diags := hclparse.NewParser().ParseHCL([]byte(content), p)
			if diags.HasErrors() {
				t.Fatal(diags)
			}
			attrs, diags := f.Body.JustAttributes()
			if diags.HasErrors() {
				t.Fatal(diags)
			}
			for _, name := range []string{"key", "workspace_key_prefix", "bucket", "region"} {
				out[p+": "+name] = "" // to add one moves the state as well
				if a := attrs[name]; a != nil {
					r := a.Expr.Range()
					out[p+": "+name] = strings.Trim(content[r.Start.Byte:r.End.Byte], `"`)
				}
			}
			continue
		case p == "terraform/main.tf.json":
			keep = regexp.MustCompile(`^terraform\.backend\.`)
		case dir == "terraform/environments/" && strings.HasSuffix(file, ".tfvars.json"):
			keep = regexp.MustCompile(`^(names\..*|roles\.path)$`)
		case p == "pipeline/environments.json":
			keep = regexp.MustCompile(`^(project|environments\.[^.]+\.(state_key|stack|plan_role|apply_role|role_path))$`)
		case strings.HasPrefix(p, "deployments/") && strings.HasSuffix(p, ".json"):
			keep = regexp.MustCompile(`^(state_prefix|environments\.[^.]+\.(state_bucket|region|account|plan_role_arn|apply_role_arn))$`)
		default:
			continue
		}
		var doc any
		if err := json.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		flatten("", doc, func(key, value string) {
			if keep.MatchString(key) {
				out[p+": "+key] = value
			}
		})
	}
	return out
}

// flatten calls f with each value in a JSON document and where it is, as in
// environments.dev.state_key. An item of a list that has a name goes by that.
func flatten(at string, v any, f func(key, value string)) {
	join := func(key string) string { return strings.TrimPrefix(at+"."+key, ".") }
	switch v := v.(type) {
	case map[string]any:
		if len(v) == 0 {
			f(join(""), "{}")
		}
		for key, x := range v {
			flatten(join(key), x, f)
		}
	case []any:
		for i, x := range v {
			key := fmt.Sprint(i)
			if m, ok := x.(map[string]any); ok && m["name"] != nil {
				key = fmt.Sprint(m["name"])
			}
			flatten(join(key), x, f)
		}
	default:
		f(at, fmt.Sprint(v))
	}
}

func TestReplacementsAreFound(t *testing.T) {
	const (
		module   = "terraform/modules/x/main.tf"
		root     = "terraform/main.tf.json"
		vars     = "terraform/environments/dev.tfvars.json"
		backend  = "terraform/backend.s3.tfbackend"
		pipeline = "pipeline/environments.json"
		deployed = "deployments/github.com/acme/app.json"
	)
	before := map[string]string{
		module:   "resource \"aws_x\" \"a\" {\n  name = var.name\n  tags = {}\n  nested {}\n}\nresource \"aws_x\" \"b\" {\n  for_each = var.b\n}\ndata \"aws_y\" \"c\" {}\n",
		root:     `{"terraform": {"backend": {"s3": {}}}, "module": {"jobs": {"source": "./modules/x", "name": "${var.names.jobs}"}}, "resource": {"terraform_data": {"check": {}}}}`,
		vars:     `{"names": {"jobs": {"name": "acme-dev-jobs"}}, "roles": {"path": "/rdk/acme/dev/", "boundary": "b"}}`,
		backend:  "key = \"terraform.tfstate\"\nworkspace_key_prefix = \"acme\"\nencrypt = true\n",
		pipeline: `{"project": "acme", "environments": [{"name": "dev", "state_key": "acme/dev/terraform.tfstate", "roles_version": 3}]}`,
		deployed: `{"environments": {"dev": {"state_bucket": "state-1", "reviewers": []}}}`,
	}
	const renamed = "resource \"aws_x\" \"z\" {\n  name = var.name\n  "
	moved := func(from, to string) string {
		return "moved {\n  from = " + from + "\n  to   = " + to + "\n}\n"
	}
	const a = "resource \"aws_x\" \"a\" {\n  name = var.name\n  "
	for name, tt := range map[string]struct {
		file, old, new string
		want           string // empty: nothing is replaced
	}{
		"nothing":                        {module, "", "", ""},
		"a data source":                  {module, `data "aws_y" "c" {}`, "", ""},
		"a new resource":                 {module, `data "aws_y" "c" {}`, `resource "aws_x" "d" {}`, ""},
		"another attribute":              {module, "tags = {}", "tags = { a = 1 }", ""},
		"a renamed resource":             {module, a, renamed, "x: aws_x.a is gone"},
		"moved":                          {module, a, moved("aws_x.a", "aws_x.z") + renamed, ""},
		"moved twice":                    {module, a, moved("aws_x.a", "aws_x.y") + moved("aws_x.y", "aws_x.z") + renamed, ""},
		"moved to nothing":               {module, a, moved("aws_x.a", "aws_x.y") + renamed, "x: aws_x.a is gone"},
		"moved in a circle":              {module, a, moved("aws_x.a", "aws_x.y") + moved("aws_x.y", "aws_x.a") + renamed, "x: aws_x.a is gone"},
		"moved, and named otherwise":     {module, a, moved("aws_x.a", "aws_x.z") + strings.Replace(renamed, "var.name", "local.n", 1), `x: aws_x.a name was "var.name" and is "local.n"`},
		"for_each is new":                {module, a, a + "for_each = var.a\n  ", "x: aws_x.a is gone"},
		"for_each is new, moved":         {module, a, moved("aws_x.a", `aws_x.a["k"]`) + a + "for_each = var.a\n  ", ""},
		"for_each is gone":               {module, "for_each = var.b", "", "x: aws_x.b is gone"},
		"other keys":                     {module, "for_each = var.b", "for_each = var.c", "x: aws_x.b for_each was"},
		"a name in a module":             {module, "name = var.name", `name = "x-${var.name}"`, "x: aws_x.a name was"},
		"a name in a module, reindented": {module, "name = var.name", "name   =   var.name", ""},
		"a new part of a name":           {module, "tags = {}", "bucket_namespace = null", "x: aws_x.a bucket_namespace was"},
		"a module call":                  {root, `"jobs": {`, `"work": {`, "terraform: module.jobs is gone"},
		"a module call, moved":           {root, `"module": {"jobs"`, `"moved": [{"from": "module.jobs", "to": "module.work"}], "module": {"work"`, ""},
		"a name given to a module":       {root, "${var.names.jobs}", "x-${var.names.jobs}", "terraform: module.jobs name was"},
		"a root resource":                {root, `"check"`, `"guard"`, "terraform: terraform_data.check is gone"},
		"the kind of backend":            {root, `"s3"`, `"gcs"`, "terraform.backend.s3"},
		"a name":                         {vars, "acme-dev-jobs", "acme-jobs-dev", `names.jobs.name was "acme-dev-jobs"`},
		"the path of roles":              {vars, "/rdk/acme/dev/", "/acme/dev/", "roles.path was"},
		"the boundary":                   {vars, `"b"`, `"c"`, ""},
		"the backend's key":              {backend, "terraform.tfstate", "state", `key was "terraform.tfstate"`},
		"the backend's prefix":           {backend, `"acme"`, `"rdk/acme"`, "workspace_key_prefix was"},
		"a bucket in the backend":        {backend, "encrypt = true", "bucket = \"other\"", `bucket was "" and is "other"`},
		"another setting of the backend": {backend, "encrypt = true", "", ""},
		"the pipeline's state key":       {pipeline, "acme/dev/", "acme-dev/", "environments.dev.state_key was"},
		"the roles' version":             {pipeline, "3", "4", ""},
		"the state bucket":               {deployed, "state-1", "state-2", "environments.dev.state_bucket was"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(before[tt.file], tt.old) {
				t.Fatalf("%s lacks %q", tt.file, tt.old)
			}
			after := maps.Clone(before)
			after[tt.file] = strings.Replace(after[tt.file], tt.old, tt.new, 1)
			got := replacements(t, before, after)
			if tt.want == "" && len(got) > 0 || tt.want != "" && (len(got) != 1 || !strings.Contains(got[0], tt.want)) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
