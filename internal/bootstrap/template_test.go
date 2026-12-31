package bootstrap

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// linesWith is the calls that have the text.
func linesWith(calls, text string) []string {
	var out []string
	for _, line := range strings.Split(calls, "\n") {
		if strings.Contains(line, text) {
			out = append(out, line)
		}
	}
	return out
}

const (
	devStack   = "acme-dev-rdk-bootstrap"
	devChanges = "arn:aws:cloudformation:ap-southeast-2:111111111111:changeSet/" + devStack + "/1"
	swapped    = `jq -Rs '{TemplateBody: (. + "# x\n")}' "$AWS_SENT"`
	noChange   = `["FAILED", "The submitted information didn't contain changes. Submit different information to create a change set."]`
)

// present is a roles stack of dev that is there, with an output for the hash of its template.
func present(hash string) []rule {
	return []rule{{match: devStatus, out: "CREATE_COMPLETE"}, {match: devStack + " --query Stacks[0].Outputs[?OutputKey=='TemplateSha256']", out: hash},
		{match: devIDs, out: ""}}
}

// The roles' templates go through the state bucket (DD-68) of the stack's own region, under the
// project's own prefix, however the account stack was found. The account stack makes the bucket, so
// its own template cannot.
func TestTheRolesTemplateGoesThroughTheStateBucket(t *testing.T) {
	t.Parallel()
	there := rule{match: statusCall, out: "CREATE_COMPLETE"}
	for name, c := range map[string]struct {
		o     options
		rules []rule
		stage string // its region
	}{
		"a new account stack":       {options{}, nil, "ap-southeast-2"},
		"one that is there":         {options{}, []rule{there, {match: tagCall, out: "standard@1"}, {match: outputCall, out: "None"}}, "ap-southeast-2"},
		"one that is left as it is": {options{}, []rule{there, {match: tagCall, out: "standard@9"}, {match: outputCall, out: "None"}}, "ap-southeast-2"},
		"a second region":           {options{deployments: twoRegions(t)}, nil, "eu-west-1"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, c.o, c.rules...)
			if r.code != 0 {
				t.Fatalf("exit %d:\n%s", r.code, r.stderr)
			}
			at := 0
			for i, s := range [][2]string{{"dev", "ap-southeast-2"}, {"stage", c.stage}} {
				stack, region := "acme-"+s[0]+"-rdk-bootstrap", s[1]
				bucket, key := "rdk-terraform-state-111111111111-"+region+"-an", "_rdk/templates/acme/"+stack+".yaml"
				change := "arn:aws:cloudformation:" + region + ":111111111111:changeSet/" + stack + "/1"
				for _, want := range []string{
					"s3api put-object --region " + region + " --bucket " + bucket + " --key " + key + " --body roles.yaml",
					"cloudformation create-change-set --region " + region + " --stack-name " + stack + " --change-set-name rdk-",
					"--change-set-type CREATE --template-url https://s3." + region + ".amazonaws.com/" + bucket + "/" + key + "?versionId=v" + strconv.Itoa(i+1) + "%2B --parameters file://",
					"cloudformation get-template --region " + region + " --change-set-name " + change + " --template-stage Original",
					"cloudformation execute-change-set --region " + region + " --change-set-name " + change,
					"cloudformation wait stack-create-complete --region " + region + " --stack-name arn:aws:cloudformation:" + region + ":111111111111:stack/" + stack + "/1",
				} {
					next := strings.Index(r.calls[at:], want)
					if next < 0 {
						t.Fatalf("no call, or not in this order:\n%s\nin\n%s", want, r.calls)
					}
					at += next
				}
			}
			for _, line := range linesWith(r.calls, "account.yaml") {
				if !strings.Contains(line, "--template-file account.yaml") || strings.Contains(line, "s3") {
					t.Errorf("the account stack goes through the bucket that it makes:\n%s", line)
				}
			}
			if strings.Contains(r.calls, "delete-") {
				t.Errorf("something was deleted:\n%s", r.calls)
			}
		})
	}
}

// CloudFormation is told which version of the file to read, so a file that somebody put in its place
// is not read. If it has another template all the same, nothing is executed, and the change set goes.
func TestATemplateThatIsNotOursIsNotDeployed(t *testing.T) {
	t.Parallel()
	const refused = "the template that CloudFormation has for the stack " + devStack + " in ap-southeast-2 is not the one that was sent, so the stack was not deployed. Done before it: rdk-terraform-state in ap-southeast-2. Not reached: acme-stage-rdk-bootstrap in ap-southeast-2."
	unread := func(what string) string {
		return "the template that CloudFormation has for the stack " + devStack + " in ap-southeast-2 " + what
	}
	for name, c := range map[string]struct {
		rule rule
		says string // "" is that it is deployed
	}{
		"the same":                         {rule{match: "get-template"}, ""},
		"without the last line's end":      {rule{match: "get-template", do: `jq -Rs '{TemplateBody: .[:-1]}' "$AWS_SENT"`}, ""},
		"with one more":                    {rule{match: "get-template", do: `jq -Rs '{TemplateBody: (. + "\n")}' "$AWS_SENT"`}, ""},
		"one more line":                    {rule{match: "get-template", do: swapped}, refused},
		"a space at the end":               {rule{match: "get-template", do: `jq -Rs '{TemplateBody: (. + " ")}' "$AWS_SENT"`}, refused},
		"another letter":                   {rule{match: "get-template", do: `jq -Rs '{TemplateBody: sub("Deny"; "deny")}' "$AWS_SENT"`}, refused},
		"a character that AWS cannot show": {rule{match: "get-template", do: `jq -Rs '{TemplateBody: sub("rdk"; "?dk")}' "$AWS_SENT"`}, refused},
		"JSON, which the CLI reads":        {rule{match: "get-template", out: `{"TemplateBody": {"Resources": {}}}`}, refused},
		"no template":                      {rule{match: "get-template", out: `{}`}, refused},
		"nothing at all":                   {rule{match: "get-template", do: "exit 0"}, refused},
		"two answers":                      {rule{match: "get-template", do: `for i in 1 2; do jq -Rs '{TemplateBody: .}' "$AWS_SENT"; done`}, refused},
		"it cannot be read":                {rule{match: "get-template", err: "AccessDenied", rc: 254}, unread("cannot be read, so the stack was not deployed")},
		"the answer is not JSON":           {rule{match: "get-template", out: "<html>"}, unread("cannot be compared with the one that was sent, so the stack was not deployed")},
	} {
		t.Run(name, func(t *testing.T) {
			rules := []rule{c.rule}
			if name == "the same" {
				rules = nil
			}
			r := runWith(t, options{}, rules...)
			if c.says == "" {
				if r.code != 0 || deployed(r.calls) != 3 {
					t.Errorf("exit %d:\n%s", r.code, r.stderr)
				}
				return
			}
			if r.code == 0 || !strings.Contains(r.stderr, c.says) || strings.Contains(r.stdout, "is complete") {
				t.Errorf("exit %d, want %q:\n%s", r.code, c.says, r.stderr)
			}
			if strings.Contains(r.calls, rolesDeploy) || strings.Contains(r.calls, "acme-stage-rdk-bootstrap --change-set") {
				t.Errorf("it went on:\n%s", r.calls)
			}
			if n := len(linesWith(r.calls, "delete-change-set --region ap-southeast-2 --change-set-name "+devChanges)); n != 1 {
				t.Errorf("the change set was deleted %d times:\n%s", n, r.calls)
			}
			if strings.Contains(r.calls, "delete-stack") {
				t.Errorf("a stack was deleted:\n%s", r.calls)
			}
			if c.says == refused && !strings.Contains(r.stderr, "--bucket rdk-terraform-state-111111111111-ap-southeast-2-an --key _rdk/templates/acme/"+devStack+".yaml --version-id v1+ ") {
				t.Errorf("it does not say where to look:\n%s", r.stderr)
			}
		})
	}
}

// Without its version the file could be another one by the time that CloudFormation reads it.
func TestAnUploadWithoutAVersion(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"none": `{"ETag": "x"}`, "null": `{"VersionId": null}`, "versions are off": `{"VersionId": "null"}`, "empty": `{"VersionId": ""}`,
		"not a text": `{"VersionId": 1}`, "two lines": `{"VersionId": "a\nb"}`, "a space": `{"VersionId": "a --x"}`, "not JSON": `<html>`, "two": `{"VersionId": "a"} {"VersionId": "b"}`,
	} {
		r := runWith(t, options{}, rule{match: "s3api put-object", out: answer})
		if r.code == 0 || !strings.Contains(r.stderr, "gave no usable version of the template of the stack "+devStack+" in ap-southeast-2, so the stack was not deployed. Done before it: rdk-terraform-state") || strings.Contains(r.calls, "create-change-set") {
			t.Errorf("%s: exit %d:\n%s\n%s", name, r.code, r.stderr, r.calls)
		}
	}
	r := runWith(t, options{}, rule{match: "s3api put-object", out: `{"VersionId": "a/b&c=%2.~_-"}`, do: `cp roles.yaml "$AWS_SENT"`})
	if r.code != 0 || !strings.Contains(r.calls, ".yaml?versionId=a%2Fb%26c%3D%252.~_- --parameters") {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stderr, r.calls)
	}
}

// A refused change set leaves a new stack empty, in REVIEW_IN_PROGRESS. The next run takes
// that for a new one, and one that has resources for an old one.
func TestTheNextRunAfterARefusal(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]string{"REVIEW_IN_PROGRESS": "CREATE", "UPDATE_COMPLETE": "UPDATE", "UPDATE_ROLLBACK_COMPLETE": "UPDATE"} {
		r := runWith(t, options{}, append([]rule{{match: devStatus, out: status}}, present("x")...)...)
		waits := "wait stack-" + strings.ToLower(want) + "-complete"
		if r.code != 0 || len(linesWith(r.calls, devStack+" --change-set-name")) != 1 || !strings.Contains(linesWith(r.calls, devStack+" --change-set-name")[0], "--change-set-type "+want+" ") ||
			!strings.Contains(linesWith(r.calls, "stack/"+devStack+"/1")[0], waits) {
			t.Errorf("%s: exit %d:\n%s\n%s", status, r.code, r.stderr, r.calls)
		}
		if strings.Contains(r.calls, "delete-stack") {
			t.Errorf("%s: a stack was deleted:\n%s", status, r.calls)
		}
	}
}

// With nothing to change, CloudFormation makes a change set that failed. What it compared has to be this
// template all the same: with an older one in its place, the person would think that this one is deployed.
func TestNothingToChange(t *testing.T) {
	t.Parallel()
	hash, err := RolesTemplateSHA256(sample().Permissions)
	if err != nil {
		t.Fatal(err)
	}
	empty := rule{match: "describe-change-set --region ap-southeast-2 --change-set-name " + devChanges, out: noChange}
	older := empty
	older.out = `["FAILED", "No updates are to be performed."]`
	for name, c := range map[string]struct {
		rules []rule
		says  string // "" is that all goes on
	}{
		"as it is":                   {append(present(hash), empty), ""},
		"as it is, in other words":   {append(present(hash), older), ""},
		"another template was there": {append(present(strings.Repeat("0", 64)), empty), "is not the one that was sent, so the stack was not deployed"},
		"no hash":                    {append(present("None"), empty), "is not the one that was sent, so the stack was not deployed"},
		"it failed":                  {append(present(hash), rule{match: "describe-change-set", out: `["FAILED", "Transform\u001b[2J is wrong"]`}), "Transform [2J is wrong"},
		"it was deleted":             {append(present(hash), rule{match: "describe-change-set", out: `["DELETE_COMPLETE", null]`}), "the change set is in the state DELETE_COMPLETE"},
		"nonsense":                   {append(present(hash), rule{match: "describe-change-set", out: `<html>`}), "unexpected output from the AWS CLI"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, options{}, c.rules...)
			if len(linesWith(r.calls, rolesDeploy+" --region ap-southeast-2 --change-set-name "+devChanges)) != 0 || len(linesWith(r.calls, "delete-change-set")) != 1 {
				t.Errorf("it was executed, or not deleted:\n%s", r.calls)
			}
			if c.says == "" {
				if r.code != 0 || !strings.Contains(r.stdout, devStack+": nothing to change") || strings.Count(r.calls, rolesDeploy) != 1 {
					t.Errorf("exit %d:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
				}
				return
			}
			if r.code == 0 || !strings.Contains(r.stderr, c.says) || !strings.Contains(r.stderr, "Not reached: acme-stage-rdk-bootstrap") || strings.Contains(r.calls, rolesDeploy) {
				t.Errorf("exit %d, want %q:\n%s", r.code, c.says, r.stderr)
			}
		})
	}
}

// A change set takes a moment.
func TestItWaitsForTheChangeSet(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{}, rule{match: "describe-change-set", do: `[ "$(grep -c describe-change-set "$AWS_CALLS")" != 1 ] || { echo '["CREATE_IN_PROGRESS", null]'; exit 0; }`, out: `["CREATE_COMPLETE", null]`})
	if r.code != 0 || strings.Count(r.calls, "describe-change-set") != 3 || strings.Count(r.calls, rolesDeploy) != 2 {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stderr, r.calls)
	}
}

// Whatever AWS refuses, the script stops there, says what is done, and leaves no change set.
func TestWhatAWSRefusesStopsTheRolesStack(t *testing.T) {
	t.Parallel()
	for call, c := range map[string]struct{ says, after string }{
		"s3api put-object":           {"the template of the stack " + devStack + " in ap-southeast-2 could not be put in the bucket rdk-terraform-state-111111111111-ap-southeast-2-an, so the stack was not deployed", "create-change-set"},
		"create-change-set":          {"the stack " + devStack + " in ap-southeast-2 was not deployed", "describe-change-set"},
		"execute-change-set":         {"the stack " + devStack + " in ap-southeast-2 was not deployed", "wait stack"},
		"wait stack-create-complete": {"the stack " + devStack + " in ap-southeast-2 was not deployed", "stage-rdk-bootstrap --change-set"},
	} {
		r := runWith(t, options{}, rule{match: call, err: "An error occurred (AccessDenied)", rc: 254})
		if r.code == 0 || !strings.Contains(r.stderr, "AccessDenied") || !strings.Contains(r.stderr, c.says+". Done before it: rdk-terraform-state in ap-southeast-2. Not reached: acme-stage-rdk-bootstrap") || strings.Contains(r.calls, c.after) {
			t.Errorf("%s: exit %d:\n%s\n%s", call, r.code, r.stderr, r.calls)
		}
		if got, want := strings.Contains(r.calls, "delete-change-set"), call == "execute-change-set"; got != want {
			t.Errorf("%s: the change set was deleted: %v, want %v", call, got, want)
		}
	}
	r := runWith(t, options{}, rule{match: "create-change-set", out: `{"Id": null}`})
	if r.code == 0 || !strings.Contains(r.stderr, "unexpected output from the AWS CLI") || strings.Contains(r.calls, rolesDeploy) {
		t.Errorf("no ARN: exit %d:\n%s", r.code, r.stderr)
	}
}

// Stopped with Ctrl-C while it waits, it leaves no change set, and says so if one stays.
func TestAnInterruptedRunLeavesNoChangeSet(t *testing.T) {
	t.Parallel()
	stop := rule{match: "describe-change-set", do: `kill -INT "$PPID"; sleep 1`, out: `["CREATE_IN_PROGRESS", null]`}
	r := runWith(t, options{}, stop)
	if r.code != 130 || len(linesWith(r.calls, "delete-change-set")) != 1 || strings.Contains(r.calls, rolesDeploy) {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stderr, r.calls)
	}
	r = runWith(t, options{}, stop, rule{match: "delete-change-set", err: "InvalidChangeSetStatus", rc: 254})
	if r.code != 130 || !strings.Contains(r.stderr, "note: the change set "+devChanges+" was not deleted") {
		t.Errorf("exit %d:\n%s", r.code, r.stderr)
	}
}

// CloudFormation gives characters outside ASCII back as "?", so a template with one could never be
// compared exactly. rdk writes them as YAML's escapes, which say the same.
func TestTheRolesTemplateIsASCII(t *testing.T) {
	t.Parallel()
	const grant = "  - Effect: Allow\n    Action: \"sns:Subscribe\"\n    Resource: \"arn:aws:sns:*:*:alerts\"\n    Condition: {StringEquals: {\"sns:Endpoint\": \"%s\", \"aws:ResourceTag/%s\": \"x\"}}\n    without_tags: \"%s\"\n"
	fill := func(a, b, c string) string {
		return strings.NewReplacer("Endpoint\": \"%s", "Endpoint\": \""+a, "Tag/%s", "Tag/"+b, "without_tags: \"%s", "without_tags: \""+c).Replace(grant)
	}
	policy := policyOf(t, fill("Grüße", "Größe", "für die Größe – 日本 🎉"))
	got, err := RolesTemplate(policy)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(got, func(b byte) bool { return b > 126 || b < ' ' && b != '\n' }); i >= 0 {
		t.Errorf("not ASCII: %q", got[max(0, i-40):min(len(got), i+20)])
	}
	if !bytes.Contains(got, []byte(`f\u00fcr die Gr\u00f6\u00dfe \u2013 \u65e5\u672c \U0001F389`)) {
		t.Errorf("the reason is not there:\n%s", got)
	}
	wide, err := wideRoles(policy)
	if err != nil {
		t.Fatal(err)
	}
	var want, have any
	if err := yaml.Unmarshal(wide, &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(bytes.ReplaceAll(got, []byte(hashIn(t, got)), []byte(templateHashPlaceholder)), &have); err != nil {
		t.Fatal(err)
	}
	if a, b := mustYAML(t, want), mustYAML(t, have); a != b || !strings.Contains(a, "Grüße") || !strings.Contains(a, "Größe") {
		t.Error("the escapes change what the template says")
	}
	// Every other text in it is rdk's own.
	for name, text := range map[string][]byte{"roles.yaml": rolesTemplate, "account.yaml": []byte(accountTemplate)} {
		if i := slices.IndexFunc(text, func(b byte) bool { return b > 126 }); i >= 0 {
			t.Errorf("%s is not ASCII at %d", name, i)
		}
	}
	r := runWith(t, options{permissions: policy, args: []string{"--allow-new"}})
	if r.code != 0 || !strings.Contains(r.stdout, "für die Größe – 日本") {
		t.Errorf("exit %d, or the approver does not see the reason as written:\n%s", r.code, r.stdout+r.stderr)
	}
}

func hashIn(t *testing.T, template []byte) string {
	t.Helper()
	m := regexp.MustCompile(`TemplateSha256:\n *Value: "([0-9a-f]{64})"`).FindSubmatch(template)
	if m == nil {
		t.Fatal("no hash")
	}
	return string(m[1])
}

func mustYAML(t *testing.T, v any) string {
	t.Helper()
	b, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An administrator deploys what is under templatePrefix, so no project's roles may change it. The
// bucket's own policy is what holds, whatever the roles are allowed: it lets a role with a project's
// tag write only under <project>/<environment>/, and no project can have the prefix's name.
func TestNoProjectCanWriteTheTemplates(t *testing.T) {
	t.Parallel()
	first, _, _ := strings.Cut(templatePrefix, "/")
	pattern := at(t, rolesDoc(t), "Parameters.Project.AllowedPattern").(string)
	if regexp.MustCompile(pattern).MatchString(first) {
		t.Errorf("a project can be called %q", first)
	}

	prof, _ := latest("standard")
	var policy struct {
		Statement []map[string]any `yaml:"Statement"`
	}
	text := strings.NewReplacer("!Sub ", "", "${AWS::Partition}", "aws", "${StateBucket}", "state-111111111111-us-east-1-an",
		"${!aws:PrincipalTag/rdk:project}", "acme", "${!aws:PrincipalTag/rdk:environment}", "dev").Replace(prof.Policy)
	if err := yaml.Unmarshal([]byte(text), &policy); err != nil {
		t.Fatal(err)
	}
	refused := func(action, key string, project ...string) bool {
		r := request{action: action, resource: stateARN + "/" + key, keys: keys{"aws:SecureTransport": {"true"}}}
		if len(project) > 0 {
			r.keys["aws:PrincipalTag/rdk:project"] = project
		}
		return slices.ContainsFunc(policy.Statement, func(s map[string]any) bool {
			// The evaluator knows no Bool, and every request here is over TLS.
			return s["Sid"] != "DenyInsecureTransport" && applies(t, s, r)
		})
	}
	template := templatePrefix + "acme/" + devStack + ".yaml"
	for _, action := range []string{"s3:PutObject", "s3:DeleteObject", "s3:DeleteObjectVersion"} {
		if !refused(action, template, "acme") {
			t.Errorf("the bucket lets a project's role do %s to a template", action)
		}
		if refused(action, template) {
			t.Errorf("the bucket refuses an administrator %s of a template", action)
		}
		if refused(action, "acme/dev/terraform.tfstate", "acme") {
			t.Errorf("the bucket refuses a project's role %s of its own state, so this test shows nothing", action)
		}
	}
	// Nor do the roles' own policies allow it, or reading one.
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		statements := roleStatements(t, rolesDoc(t), role, byDefault(t, "acme", "dev"))
		for _, action := range []string{"s3:PutObject", "s3:DeleteObject", "s3:DeleteObjectVersion", "s3:GetObject"} {
			if allow, deny := verdict(t, statements, request{action: action, resource: stateARN + "/" + template}); allow && !deny {
				t.Errorf("%s may do %s to a template", role, action)
			}
		}
	}
}

// By hand it is the same: what is not ours is not executed.
func TestReadmeComparesTheTemplateToo(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/README.md")
	_, text, _ = strings.Cut(text, "### CLI: the roles stacks")
	define := regexp.MustCompile("(?s)```sh\n(deploy_roles\\(\\) \\{.*?)```").FindStringSubmatch(text)
	_, dev, _ := strings.Cut(text, "### CLI: environment `dev`")
	use := regexp.MustCompile("(?s)```sh\n(.*?)```").FindStringSubmatch(dev)
	if define == nil || use == nil {
		t.Fatalf("no commands in\n%s", text)
	}
	tofile := `tofile='to_entries | map({ParameterKey: .key, ParameterValue: .value}) | sort_by(.ParameterKey)'`
	if !strings.Contains(file(t, render(t, sample()), "workloads-dev/README.md"), tofile) {
		t.Fatal("tofile is not as here")
	}
	for name, c := range map[string]struct {
		held, kind string
		executed   bool
	}{
		"no version":    {"no version", "UPDATE", false},
		"ours, new":     {`jq -Rs '{TemplateBody: .}' "$AWS_SENT"`, "CREATE", true},
		"ours, there":   {`jq -Rs '{TemplateBody: .[:-1]}' "$AWS_SENT"`, "UPDATE", true},
		"somebody's":    {swapped, "UPDATE", false},
		"JSON":          {`echo '{"TemplateBody": {}}'`, "UPDATE", false},
		"not to be had": {"exit 254", "UPDATE", false},
	} {
		dir := t.TempDir()
		for name, content := range map[string]string{"roles.yaml": "a: b\n", "d.json": theDeployment(t, nil).json} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		version := `{"VersionId": "a+b"}`
		if c.held == "no version" {
			version = `{"VersionId": "null"}`
		}
		fake := "#!/bin/sh\necho \"$*\" >>calls\nAWS_SENT=roles.yaml\ncase \"$*\" in\n*put-object*) echo '" + version + "' ;;\n*create-change-set*) echo arn:change ;;\n*get-template*) " + c.held + " ;;\nesac\n"
		if err := testfile.Write(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", "deployment=$PWD/d.json account=111111111111 prefix=state params=$PWD\n"+tofile+"\n"+define[1]+strings.ReplaceAll(use[1], "UPDATE", c.kind))
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		b, _ := os.ReadFile(filepath.Join(dir, "calls"))
		calls := string(b)
		if (err == nil) != c.executed || strings.Contains(calls, "execute-change-set --region ap-southeast-2 --change-set-name arn:change") != c.executed {
			t.Errorf("%s: %v\n%s\n%s", name, err, out, calls)
		}
		if strings.Contains(calls, "create-change-set") != (c.held != "no version") || c.executed && !strings.Contains(calls, ".yaml?versionId=a%2Bb ") {
			t.Errorf("%s: not that version:\n%s", name, calls)
		}
		if waits := "wait stack-" + strings.ToLower(c.kind) + "-complete --region ap-southeast-2 --stack-name " + devStack; strings.Contains(calls, waits) != c.executed {
			t.Errorf("%s: want %q in\n%s", name, waits, calls)
		}
	}
}
