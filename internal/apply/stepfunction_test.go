package apply

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	closeYAML = "kind: stepfunction\nname: close-account\ndescription: Erases an account\nsteps: workflows/close.yaml\nconnections:\n  ask-owner: [{}]\n  erase: [{ retry_policy: patient }]\n"
	closeText = `StartAt: AskOwner
States:
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: ask-owner
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 1209600
    Next: EraseFiles
  EraseFiles:
    Type: Task
    x-rdk-function: erase
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    Arguments: { note: "${x} %{y}", "${z}": 1 }
    Next: EraseRows
  EraseRows:
    Type: Task
    x-rdk-function: erase
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]
    End: true
`
	quickYAML = "kind: stepfunction\nname: quick\ndescription: d\ntype: express\nsteps: workflows/quick.yaml\nconnections:\n  erase: [{}]\n"
	quickText = `StartAt: Tidy
States:
  Tidy: { Type: Task, x-rdk-function: erase, x-rdk-input: EraseJob, x-rdk-output: Tidied, End: true }
`
	patientYAML = `kind: policy/stepfunction
name: retries
description: d
retries:
  patient:
    first_wait_seconds: { default: 300 }
    times_longer: { default: 2 }
    longest_wait_seconds: { default: 3600 }
    more_tries: { default: 8 }
`
)

func jobFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/close.yaml": closeYAML, "workflows/close.yaml": closeText, "rdk/policies.yaml": patientYAML,
		"rdk/ask.yaml": behindAnAPI("ask-owner"), "rdk/erase.yaml": behindAnAPI("erase"),
		"rdk/front.yaml": lambdaYAMLNamed("front") + "connections:\n  close-account: [{ profile: start }, { profile: answer }]\n"}
	maps.Copy(files, more)
	return files
}

func TestAStepFunction(t *testing.T) {
	m := repoOf(t, jobFiles(map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": quickText,
		"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, `close-account: [{ message: { due: "${due_at}" } }]`)}))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code != diag.CodeNoEnvironments && w.Code != diag.CodeGoModIncomplete && w.Code != diag.CodeEnvironmentSizeUnchecked {
			t.Errorf("%+v", w)
		}
	}
	got := moduleInputs(t, m.ReadFile, "close-account")
	for name, want := range map[string]any{
		"type": "standard", "description": "Erases an account",
		"function_arns": map[string]any{"ask-owner": "${module.ask-owner.function_arn}", "erase": "${module.erase.function_arn}"},
	} {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: %v", name, got[name])
		}
	}
	definition := got["definition"].(map[string]any)
	states := definition["States"].(map[string]any)
	if definition["QueryLanguage"] != "JSONata" || definition["StartAt"] != "AskOwner" || len(states) != 3 {
		t.Errorf("%v", definition)
	}
	if got, want := states["EraseFiles"], map[string]any{"Type": "Task", "Resource": "arn:@rdk-partition@:states:::lambda:invoke", "Next": "EraseRows", "Output": "{% $states.result.Payload %}",
		"Retry": "@rdk-retry@erase@", "Arguments": map[string]any{"FunctionName": "${module.erase.arn_by_name}",
			"Payload": map[string]any{"step_function": "close-account", "step": "EraseFiles", "method": "EraseFiles", "input": map[string]any{"note": "$${x} %%{y}", "$${z}": float64(1)}}},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if retry := states["AskOwner"].(map[string]any)["Retry"]; retry != "@rdk-retry@waiting:ask-owner@" {
		t.Errorf("%v", retry)
	}
	if _, own := states["EraseRows"].(map[string]any)["Retry"].([]any); !own {
		t.Error("the step has lost its own Retry")
	}
	if got := moduleInputs(t, m.ReadFile, "sweep"); !reflect.DeepEqual(got["state_machine_arns"], map[string]any{"close-account": "${module.close-account.arn}"}) {
		t.Errorf("%v", got)
	}
	for name, wants := range map[string][]string{
		"handlers/ask-owner/ask_owner_step.go":               {"func (h *Handler) AskOwner(ctx context.Context, input Question, token step.Token) error", "treat it as a secret"},
		"handlers/ask-owner/question_type.go":                {"type Question struct{}"},
		"handlers/close-account/answer_type.go":              {"package closeaccount", "type Answer struct{}"},
		"handlers/erase/erase_files_step.go":                 {"func (h *Handler) EraseFiles(ctx context.Context, input EraseJob) (Erased, error)", "pass IDs, not content"},
		"handlers/erase/erase_rows_step.go":                  {"EraseRows("},
		"handlers/erase/tidy_step.go":                        {"Tidy(ctx context.Context, input EraseJob) (Tidied, error)"},
		"handlers/erase/tidied_type.go":                      {"type Tidied"},
		"handlers/erase/handler.go":                          {"a method for each of its steps"},
		"rdk-managed/steps/erase/steps.go":                   {`"EraseFiles": step.To(calls.EraseFiles)`, `"quick": {`},
		"rdk-managed/steps/ask-owner/steps.go":               {`step.Waiting(calls.AskOwner)`},
		"rdk-managed/lambda/erase/main.go":                   {"steps/erase", "step.Call, step.Result"},
		"rdk-managed/step-functions/close-account/client.go": {"package closeaccount", `"CLOSE_ACCOUNT"`, "AnswerAskOwner(ctx context.Context, token string, answer Answer) error", "StartOnce("},
		"rdk-managed/stepfunction/stepfunction.go":           {"package stepfunction"},
		"rdk-managed/step/step.go":                           {"package step"},
	} {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s has no %s:\n%s", name, want, b)
			}
		}
	}
	if _, err := m.ReadFile("handlers/ask-owner/answer_type.go"); err == nil {
		t.Error("the answer's type is the asking function's too")
	}
}

const (
	directYAML = `kind: stepfunction
name: direct
description: d
steps: workflows/direct.yaml
connections:
  main: [{ profile: read-write }]
  photos: [{ profile: add-only, folder: mail }]
  jobs: [{}]
  search: [{ profile: search, index: "notes-*" }]
  haiku: [{}]
  core: [{ calls: [listThreads] }]
  news: [{ profile: publish }]
  close-account: [{ profile: start }]
`
	directText = `StartAt: Put
States:
  Put:
    Type: Task
    x-rdk-connection: main
    Resource: arn:aws:states:::dynamodb:putItem
    Arguments:
      Item: { id: { S: x } }
    Next: Keep
  Keep:
    Type: Task
    x-rdk-connection: photos
    Resource: arn:aws:states:::aws-sdk:s3:putObject
    Arguments:
      Key: mail/a
      Body: x
    Next: Ask
  Ask:
    Type: Task
    x-rdk-connection: jobs
    x-rdk-output: Answer
    Resource: arn:aws:states:::sqs:sendMessage.waitForTaskToken
    TimeoutSeconds: 60
    Arguments:
      MessageBody: "{% $states.context.Task.Token %}"
    Next: Search
  Search:
    Type: Task
    x-rdk-connection: search
    Resource: arn:aws:states:::aws-sdk:s3vectors:queryVectors
    Arguments:
      IndexName: notes-1
    Next: Write
  Write:
    Type: Task
    x-rdk-connection: haiku
    Resource: arn:aws:states:::bedrock:invokeModel
    Arguments:
      Body: {}
    Next: List
  List:
    Type: Task
    x-rdk-connection: core
    Resource: arn:aws:states:::apigateway:invoke
    Arguments:
      Method: GET
      Path: /threads
    Next: Tell
  Tell:
    Type: Task
    x-rdk-connection: news
    Resource: arn:aws:states:::sns:publish
    Arguments:
      TopicArn: "${outputs.topic_arn}"
    Next: Close
  Close:
    Type: Task
    x-rdk-connection: close-account
    Resource: arn:aws:states:::states:startExecution
    Arguments:
      Input: {}
    End: true
`
)

func directFiles(more map[string]string) map[string]string {
	files := jobFiles(map[string]string{"rdk/direct.yaml": directYAML, "workflows/direct.yaml": directText, "rdk/photos.yaml": photosYAML, "rdk/news.yaml": newsYAML,
		"rdk/main.yaml": "kind: dynamodb-table\nname: main\ndescription: d\n", "rdk/jobs.yaml": "kind: queue\nname: jobs\ndescription: d\n",
		"rdk/search.yaml": "kind: vector-bucket\nname: search\ndescription: d\n", "rdk/haiku.yaml": "kind: ai-model\nname: haiku\ndescription: d\nmodel: au.anthropic.claude-haiku-4-5-20251001-v1:0\n",
		"rdk/core.yaml": apiYAML, "api/openapi.yaml": apiText, "rdk/mail.yaml": behindAnAPI("mail")})
	maps.Copy(files, more)
	return files
}

// What a step gets from each kind of connection is in the golden project stepfunction-connections.
func TestStepsThatUseConnections(t *testing.T) {
	m := repoOf(t, directFiles(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	states := moduleInputs(t, m.ReadFile, "direct")["definition"].(map[string]any)["States"].(map[string]any)
	for step, want := range map[string]map[string]any{
		"Put":   {"TableName": "@rdk-value@main/table_name@"},
		"Keep":  {"Bucket": "@rdk-value@photos/bucket_name@", "IfNoneMatch": "*"},
		"Tell":  {"TopicArn": "@rdk-value@news/topic_arn@"},
		"List":  {"ApiEndpoint": "@rdk-host@core/url@", "AuthType": "IAM_ROLE"},
		"Write": {"ModelId": "@rdk-value@haiku/profile_arn@"},
	} {
		got := states[step].(map[string]any)["Arguments"].(map[string]any)
		for name, v := range want {
			if got[name] != v {
				t.Errorf("%s: %v", step, got)
			}
		}
	}
	if b, err := m.ReadFile("handlers/direct/answer_type.go"); err != nil || !strings.Contains(string(b), "package direct") {
		t.Errorf("the answer that a step waits for has no type: %v\n%s", err, b)
	}
	// A bucket that the steps can also replace files in says so itself, where that is wanted.
	m = repoOf(t, directFiles(map[string]string{"rdk/direct.yaml": strings.Replace(directYAML, "folder: mail }", "folder: mail }, { profile: write-only }", 1)}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	keep := moduleInputs(t, m.ReadFile, "direct")["definition"].(map[string]any)["States"].(map[string]any)["Keep"].(map[string]any)["Arguments"].(map[string]any)
	if _, there := keep["IfNoneMatch"]; there {
		t.Errorf("%v", keep)
	}
}

// Several profiles for one bucket let a step replace files in some folders, and only add them in others. S3 refuses an
// addition without the header, and an upload with it if the file is there.
func TestStepsThatPutFilesInABucketWithSeveralProfiles(t *testing.T) {
	const adds, writes, all = "{ profile: add-only, folder: mail }", "{ profile: write-only, folder: drafts }", "{ profile: write-only }"
	for name, tt := range map[string]struct {
		profiles, key string
		header        any
		warns         bool
	}{
		"a folder for additions":              {adds + ", " + writes, "Key: mail/a", "*", false},
		"and if that comes last":              {writes + ", " + adds, "Key: mail/a", "*", false},
		"a folder whose files it can replace": {adds + ", " + writes, "Key: drafts/a", nil, false},
		"both":                                {adds + ", " + all, "Key: mail/a", nil, false},
		"both, for a folder in the folder":    {"{ profile: add-only }, " + writes, "Key: drafts/a", nil, false},
		"and beside that":                     {"{ profile: add-only }, " + writes, "Key: draft", "*", false},
		"an expression":                       {adds + ", " + writes, `Key: "{% 'mail/' & $x %}"`, nil, true},
		"an expression and the header":        {adds + ", " + writes, "Key: \"{% 'mail/' & $x %}\"\n      IfNoneMatch: '*'", "*", false},
		"an expression, and only additions":   {adds + ", { profile: add-only, folder: drafts }", `Key: "{% 'mail/' & $x %}"`, "*", false},
		"an expression, and reading":          {adds + ", { profile: read-only }", `Key: "{% 'mail/' & $x %}"`, "*", false},
		"an expression, and all files":        {adds + ", " + all, `Key: "{% 'mail/' & $x %}"`, nil, false},
	} {
		m := repoOf(t, directFiles(map[string]string{"rdk/direct.yaml": strings.Replace(directYAML, adds, tt.profiles, 1), "workflows/direct.yaml": strings.Replace(directText, "Key: mail/a", tt.key, 1)}))
		res, err := Run(m, "v")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		keep := moduleInputs(t, m.ReadFile, "direct")["definition"].(map[string]any)["States"].(map[string]any)["Keep"].(map[string]any)["Arguments"].(map[string]any)
		if keep["IfNoneMatch"] != tt.header {
			t.Errorf("%s: %v", name, keep)
		}
		var got []diag.Diagnostic
		for _, w := range res.Warnings {
			if w.Code == diag.CodeStepsUploadUnsure {
				got = append(got, w)
			}
		}
		if !tt.warns && len(got) == 0 {
			continue
		}
		if !tt.warns || len(got) != 1 || got[0].File != "workflows/direct.yaml" || got[0].At != 15 || !strings.Contains(got[0].Hint, `IfNoneMatch: "*"`) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// A policy of the project's that is the default is for the steps too that call no function, also where no step calls one.
func TestTheDefaultWaitsAreForEveryStep(t *testing.T) {
	policy := patientYAML + "defaults: { retry: { default: patient } }\n"
	m := repoOf(t, directFiles(map[string]string{"rdk/policies.yaml": policy}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "direct")["retries"]); got != "map[direct_steps:map[first_wait_seconds:300 longest_wait_seconds:3600 more_tries:8 times_longer:2]]" {
		t.Error(got)
	}
	_, err := Run(repoOf(t, directFiles(map[string]string{"rdk/policies.yaml": strings.Replace(policy, "{ default: 3600 }", "{ default: 60 }", 1)})), "v")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeStepsRetry || !strings.Contains(err.Error(), "the steps that call no function") {
		t.Errorf("%v", err)
	}
}

const (
	outsideYAML = `kind: stepfunction
name: outside
description: Tells another team
steps: workflows/outside.yaml
extra_permissions:
  - Effect: Allow
    Action: sns:Publish
    Resource: "arn:${partition}:sns:${region}:${account}:${prefix}-on-call"
    without_tags: Another team's topic
  - Effect: Allow
    Action: [glue:StartJobRun, glue:GetJobRun]
    Resource: "arn:aws:glue:*:*:job/${project}-${environment}"
`
	outsideText = `StartAt: Tell
States:
  Tell:
    Type: Task
    Resource: arn:aws:states:::sns:publish
    Arguments:
      TopicArn: "arn:${partition}:sns:${region}:${account}:${prefix}-on-call"
      Message: "${project} in ${environment}: ${else} {% $x %}"
    Next: Run
  Run:
    Type: Task
    Resource: arn:aws:states:::glue:startJobRun.sync
    Arguments: { JobName: nightly }
    End: true
`
)

func outsideFiles(more map[string]string) map[string]string {
	files := map[string]string{"rdk/outside.yaml": outsideYAML, "workflows/outside.yaml": outsideText}
	maps.Copy(files, more)
	return files
}

// A step function can use what rdk does not manage, and then needs no function, and no Go code.
func TestStepsThatUseWhatRdkDoesNotManage(t *testing.T) {
	m := rawRepo(t, "", outsideFiles(nil))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if strings.HasPrefix(w.Code, "steps-") {
			t.Errorf("%+v", w)
		}
	}
	got := moduleInputs(t, m.ReadFile, "outside")
	tell := got["definition"].(map[string]any)["States"].(map[string]any)["Tell"].(map[string]any)["Arguments"]
	if want := map[string]any{
		"TopicArn": "arn:@rdk-partition@:sns:${var.deployment.region}:${var.deployment.account}:@rdk-project@-${var.environment.name}-on-call",
		"Message":  "@rdk-project@ in ${var.environment.name}: $${else} {% $x %}",
	}; !reflect.DeepEqual(tell, want) {
		t.Errorf("%v", tell)
	}
	policy, _ := got["extra_permissions"].(string)
	for _, want := range []string{`"Sid"="AccessSns`, `"arn:@rdk-partition@:sns:${var.deployment.region}:${var.deployment.account}:@rdk-project@-${var.environment.name}-on-call"`, `"glue:StartJobRun"`, `@rdk-project@-${var.environment.name}`} {
		if !strings.Contains(policy, want) {
			t.Errorf("the role's policy has no %s: %s", want, policy)
		}
	}
	if strings.Contains(policy, "data.aws_partition") || got["project"] == "" {
		t.Errorf("%v", got)
	}
}

// The module puts something in the place of rdk's own marks, which start with "@rdk-". Where the author's text has that,
// rdk writes a mark for which the module puts it back: see the module's main.tf.
func TestStepsWithTextThatLooksLikeAMark(t *testing.T) {
	m := rawRepo(t, "", outsideFiles(map[string]string{
		"workflows/outside.yaml": strings.Replace(outsideText, `Message: "`, `"@rdk-key": "@rdk-project@"
      Message: "team@rdk-example.com `, 1),
		"rdk/outside.yaml": outsideYAML + "    Condition: { StringLike: { \"aws:userid\": \"*@rdk-project@${project}\" } }\n",
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	got := moduleInputs(t, m.ReadFile, "outside")
	step := got["definition"].(map[string]any)["States"].(map[string]any)["Tell"].(map[string]any)
	tell := step["Arguments"].(map[string]any)
	if retry := step["Retry"].([]any); retry[len(retry)-1] != "@rdk-retry@direct_steps@" {
		t.Errorf("rdk's own mark is not as it was: %v", retry)
	}
	if tell["@rdk-value@@key"] != "@rdk-value@@project@" || tell["Message"] != "team@rdk-value@@example.com @rdk-project@ in ${var.environment.name}: $${else} {% $x %}" {
		t.Errorf("%v", tell)
	}
	if policy, _ := got["extra_permissions"].(string); !strings.Contains(policy, `"*@rdk-value@@project@@rdk-project@"`) {
		t.Error(policy)
	}
}

func TestMistakesWithExtraPermissions(t *testing.T) {
	replaced := func(file, text, old, now string) map[string]string {
		if !strings.Contains(text, old) {
			t.Fatalf("there is no %q", old)
		}
		return map[string]string{file: strings.Replace(text, old, now, 1)}
	}
	definition := func(old, now string) map[string]string {
		return replaced("rdk/outside.yaml", outsideYAML, old, now)
	}
	steps := func(old, now string) map[string]string {
		return replaced("workflows/outside.yaml", outsideText, old, now)
	}
	const field = "extra_permissions"
	before, _, _ := strings.Cut(outsideYAML, field)
	_, extra, _ := strings.Cut(outsideYAML, field)
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file        string
		line              int
		field, says, hint string
	}{
		"none": {map[string]string{"rdk/outside.yaml": before, "workflows/outside.yaml": strings.Replace(strings.Replace(outsideText, "Next: Run", "End: true", 1), outsideText[strings.Index(outsideText, "  Run:"):], "", 1)},
			diag.CodeStepsPermission, "workflows/outside.yaml", 5, "", "nothing lets it", "extra_permissions"},
		"nothing for the service": {steps("sns:publish", "aws-sdk:sqs:sendMessage"), diag.CodeStepsPermission, "workflows/outside.yaml", 5, "", "the service sqs", "sqs:SendMessage"},
		"something of IAM":        {definition("sns:Publish", "iam:PassRole"), diag.CodePermissionRefused, "outside.yaml", 0, field + "[0].Action", "", ""},
		"a secret":                {definition("sns:Publish", "secretsmanager:GetSecretValue"), diag.CodeStepsSecret, "outside.yaml", 0, field + "[0].Action", "secret", "a function"},
		"an output":               {definition("arn:aws:glue:*:*:job/${project}-${environment}", "${outputs.topic}"), diag.CodePermissionBadPlaceholder, "outside.yaml", 0, field + "[1].Resource", "has none", "write the ARN"},
		"a wrong statement":       {definition("Effect: Allow", "Effect: Deny"), diag.CodePermissionBadStatement, "outside.yaml", 0, field + "[0].Effect", "", ""},
	} {
		_, err := Run(rawRepo(t, "", outsideFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || d.File != tt.file || d.At != tt.line || d.Field != tt.field || !strings.Contains(d.Summary, tt.says) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v, %+v", name, err, d)
		}
	}

	res, err := Run(repoOf(t, jobFiles(map[string]string{"rdk/close.yaml": closeYAML + field + extra})), "v")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(res.Warnings, func(w diag.Diagnostic) bool {
		return w.Code == diag.CodeStepsPermissionUnused && w.File == "close.yaml" && w.Field == field
	}) {
		t.Errorf("nothing says that no step needs them: %+v", res.Warnings)
	}

	var many strings.Builder
	for i := range 60 {
		fmt.Fprintf(&many, "  - { Effect: Allow, Action: \"glue:Get%d*\", Resource: \"arn:aws:glue:*:*:job/${prefix}-%s-%d\", without_tags: Another team has them }\n", i, strings.Repeat("x", 80), i)
	}
	_, err = Run(rawRepo(t, "", outsideFiles(map[string]string{"rdk/outside.yaml": outsideYAML + many.String()})), "v")
	if text := fmt.Sprint(err); !strings.Contains(text, "the step function's role gets") || !strings.Contains(text, "its own extra_permissions") {
		t.Errorf("more than the role can have: %v", err)
	}
}

func TestMistakesWithStepsThatUseConnections(t *testing.T) {
	steps := func(old, now string) map[string]string {
		if !strings.Contains(directText, old) {
			t.Fatalf("no step has %q", old)
		}
		return map[string]string{"workflows/direct.yaml": strings.Replace(directText, old, now, 1)}
	}
	definition := func(old, now string) map[string]string {
		if !strings.Contains(directYAML, old) {
			t.Fatalf("the definition has no %q", old)
		}
		return map[string]string{"rdk/direct.yaml": strings.Replace(directYAML, old, now, 1)}
	}
	const file = "workflows/direct.yaml"
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file        string
		line              int
		field, says, hint string
	}{
		"no such connection":                               {definition("  main: [{ profile: read-write }]\n", ""), diag.CodeStepsConnection, file, 5, "", `"main", which the definition does not connect to`, "connections of"},
		"a connection that no step uses":                   {map[string]string{"rdk/direct.yaml": directYAML + "  spare: [{}]\n", "rdk/spare.yaml": "kind: s3-bucket\nname: spare\ndescription: d\n"}, diag.CodeStepsConnection, "direct.yaml", 0, "connections.spare", "no step", "x-rdk-connection: spare"},
		"a function as a connection":                       {map[string]string{"rdk/direct.yaml": strings.Replace(directYAML, "main: [{ profile: read-write }]", "erase: [{}]", 1), file: strings.Replace(directText, "x-rdk-connection: main", "x-rdk-connection: erase", 1)}, diag.CodeStepsConnection, file, 5, "", "is a function", "x-rdk-function: erase"},
		"a table as a function":                            {steps("x-rdk-connection: main\n    Resource: arn:aws:states:::dynamodb:putItem", "x-rdk-function: main\n    x-rdk-input: In\n    x-rdk-output: Out"), diag.CodeStepsFunction, file, 5, "", "dynamodb-table", "x-rdk-connection: main"},
		"a scan":                                           {steps("dynamodb:putItem", "aws-sdk:dynamodb:scan"), diag.CodeStepsAction, file, 6, "", "dynamodb:scan", "dynamodb:getItem"},
		"another service":                                  {steps("dynamodb:putItem", "sns:publish"), diag.CodeStepsAction, file, 6, "", "sns:publish", "dynamodb:getItem"},
		"what the profile lacks":                           {definition("main: [{ profile: read-write }]", "main: [{ profile: read-only }]"), diag.CodeStepsAction, file, 6, "", "does not let", "{ profile: read-write }"},
		"a file that it cannot read":                       {steps("aws-sdk:s3:putObject", "aws-sdk:s3:getObject"), diag.CodeStepsAction, file, 13, "", "does not let", "{ profile: read-only } or { profile: read-write }"},
		"a list of files":                                  {steps("aws-sdk:s3:putObject", "aws-sdk:s3:listObjectsV2"), diag.CodeStepsAction, file, 13, "", "listObjectsV2", "call a function"},
		"a start that waits for the result":                {steps("arn:aws:states:::states:startExecution", "arn:aws:states:::aws-sdk:sfn:startSyncExecution"), diag.CodeStepsAction, file, 59, "", "startSyncExecution", "a success even if the job failed"},
		"the leave to answer":                              {definition("close-account: [{ profile: start }]", "close-account: [{ profile: answer }]"), diag.CodeStepsAction, file, 59, "", "does not let", "{ profile: start }"},
		"a service that the module lacks":                  {steps("sns:publish", "sqs:sendMessage"), diag.CodeStepsAction, file, 52, "", "the service sqs", "sqs:SendMessage"},
		"a wait for a table":                               {steps("dynamodb:putItem", "dynamodb:putItem.waitForTaskToken\n    TimeoutSeconds: 60\n    x-rdk-output: Answer\n    Comment: $states.context.Task.Token"), diag.CodeStepsWait, file, 10, "", "token", ""},
		"a wait for a table with a token":                  {steps("dynamodb:putItem\n    Arguments:\n      Item: { id: { S: x } }", "dynamodb:putItem.waitForTaskToken\n    TimeoutSeconds: 60\n    x-rdk-output: Answer\n    Arguments: { Item: $states.context.Task.Token }"), diag.CodeStepsAction, file, 6, "", "wait for an answer", "a queue"},
		"the end of another job":                           {steps("states:startExecution", "states:startExecution.sync:2"), diag.CodeStepsNotYet, file, 59, "", "the end", ".waitForTaskToken"},
		"a model in another Region":                        {map[string]string{"rdk/haiku.yaml": "kind: ai-model\nname: haiku\ndescription: d\nmodel: au.anthropic.claude-haiku-4-5-20251001-v1:0\nregion: ap-southeast-4\n"}, diag.CodeStepsNotYet, file, 36, "", "ap-southeast-4", "no region"},
		"a table's name":                                   {steps("Item: {", "TableName: x\n      Item: {"), diag.CodeStepsArgument, file, 8, "", "rdk fills in TableName", "remove it"},
		"the header of an addition":                        {steps("Key: mail/a", "Key: mail/a\n      IfNoneMatch: '*'"), diag.CodeStepsArgument, file, 16, "", "rdk fills in IfNoneMatch", "remove it"},
		"that header, beside a profile for another folder": {map[string]string{"rdk/direct.yaml": strings.Replace(directYAML, "folder: mail }", "folder: mail }, { profile: write-only, folder: drafts }", 1), file: strings.Replace(directText, "Key: mail/a", "Key: mail/a\n      IfNoneMatch: '*'", 1)}, diag.CodeStepsArgument, file, 16, "", "rdk fills in IfNoneMatch", "remove it"},
		"an index of a table":                              {steps("Item: {", "IndexName: x\n      Item: {"), diag.CodeStepsArgument, file, 8, "", "IndexName", "no indexes"},
		"a stage":                                          {steps("Path: /threads", "Path: /threads\n      Stage: x"), diag.CodeStepsArgument, file, 48, "", "Stage", ""},
		"a prompt in a bucket":                             {steps("Body: {}", "Input: { S3Uri: x }"), diag.CodeStepsArgument, file, 39, "", "Input", "Body"},
		"no arguments":                                     {steps("    Arguments:\n      Item: { id: { S: x } }\n", ""), diag.CodeStepsArgument, file, 6, "", "what to send", "TableName"},
		"arguments in one expression":                      {steps("    Arguments:\n      Item: { id: { S: x } }\n", "    Arguments: \"{% $states.input %}\"\n"), diag.CodeStepsArgument, file, 6, "", "one expression", "each argument"},
		"a file outside the folder":                        {steps("Key: mail/a", "Key: mailbox/a"), diag.CodeStepsArgument, file, 15, "", `"mailbox/a"`, "AWS would refuse"},
		"an index that is not one of its":                  {steps("IndexName: notes-1", "IndexName: people"), diag.CodeStepsArgument, file, 32, "", `"people"`, ""},
		"a call that it may not make":                      {steps("Method: GET", "Method: POST"), diag.CodeStepsArgument, file, 47, "", `"/threads"`, ""},
		"a path that it may not call":                      {steps("Path: /threads", "Path: /thread"), diag.CodeStepsArgument, file, 47, "", `"/thread"`, ""},
		"a value that the module lacks":                    {steps("outputs.topic_arn", "outputs.table_arn"), diag.CodeStepsArgument, file, 54, "", `no value "table_arn"`, "values"},
		"a secret":                                         {map[string]string{"rdk/direct.yaml": directYAML + "  key: [{}]\n", "rdk/key.yaml": "kind: secret\nname: key\ndescription: d\n"}, diag.CodeConnectionTargetRefused, "direct.yaml", 0, "connections.key", "", "only the code of a function can read a secret"},
		"a secret's Resource":                              {steps("dynamodb:putItem", "aws-sdk:secretsmanager:getSecretValue"), diag.CodeStepsSecret, file, 6, "", "secret", "x-rdk-function"},
		"its own job":                                      {map[string]string{"rdk/direct.yaml": directYAML + "  direct: [{ profile: start }]\n"}, diag.CodeConnectionSelf, "direct.yaml", 0, "connections.direct", "", ""},
		"a policy for its tries":                           {definition("main: [{ profile: read-write }]", "main: [{ retry_policy: patient }]"), diag.CodeUnknownField, "direct.yaml", 0, "connections.main[0].retry_policy", "", ""},
		"an answer of another file's name":                 {steps("x-rdk-output: Answer", "x-rdk-output: Starter"), diag.CodeStepsFunction, file, 20, "", "Starter", "rename"},
	} {
		_, err := Run(repoOf(t, directFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || d.File != tt.file || d.At != tt.line || d.Field != tt.field || !strings.Contains(d.Summary, tt.says) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

func TestMistakesWithAStepFunction(t *testing.T) {
	steps := func(old, now string) map[string]string {
		return map[string]string{"workflows/close.yaml": strings.Replace(closeText, old, now, 1)}
	}
	definition := func(old, now string) map[string]string {
		return map[string]string{"rdk/close.yaml": strings.Replace(closeYAML, old, now, 1)}
	}
	quick := func(function string) map[string]string {
		return map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": strings.Replace(quickText, "Tidy", function, 2)}
	}
	express := strings.Replace(closeYAML, "steps:", "type: express\nsteps:", 1)
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file        string
		line              int
		field, says, hint string
	}{
		"no file":                        {definition("workflows/close.yaml", "workflows/gone.yaml"), diag.CodeStepsUnreadable, "close.yaml", 0, "steps", "no such file", "root of the repository"},
		"not in the repository":          {definition("workflows/close.yaml", "../close.yaml"), diag.CodeFieldBadFormat, "close.yaml", 0, "steps", "", ""},
		"one of rdk's":                   {definition("workflows/close.yaml", "rdk/close.yaml"), diag.CodeFieldBadFormat, "close.yaml", 0, "steps", "rdk's own files", ""},
		"a name of Go's":                 {definition("close-account", "func"), diag.CodeStepsName, "close.yaml", 0, "name", "Go package", ""},
		"not YAML":                       {map[string]string{"workflows/close.yaml": "a: b: c"}, diag.CodeStepsSyntax, "workflows/close.yaml", 1, "", "", ""},
		"a wrong field":                  {steps("TimeoutSeconds: 1209600", "TimeoutSeconds: 1209600\n    Retires: []"), diag.CodeStepsStructure, "workflows/close.yaml", 10, "", "Retires", ""},
		"a step that leads nowhere":      {steps("Next: EraseRows", "Next: EraseRow"), diag.CodeStepsFlow, "workflows/close.yaml", 17, "", "EraseRow", "EraseRows"},
		"no limit":                       {steps("    TimeoutSeconds: 1209600\n", ""), diag.CodeStepsWait, "workflows/close.yaml", 3, "", "TimeoutSeconds", ""},
		"waiting in express":             {map[string]string{"rdk/close.yaml": express}, diag.CodeStepsWait, "workflows/close.yaml", 5, "", "express", "standard"},
		"a table":                        {steps("x-rdk-function: erase\n    x-rdk-input: EraseJob\n    x-rdk-output: Erased", "x-rdk-connection: main\n    Resource: arn:aws:states:::dynamodb:putItem"), diag.CodeStepsConnection, "workflows/close.yaml", 13, "", "does not connect to", ""},
		"a starter for many rules":       {definition("steps:", "starters: [{ rule: closed-* }]\nsteps:"), diag.CodeFieldBadFormat, "close.yaml", 0, "starters[0].rule", "with no *", ""},
		"a starter that is a user":       {definition("steps:", "starters: [{ role: arn:aws:iam::123456789012:user/me }]\nsteps:"), diag.CodeFieldBadFormat, "close.yaml", 0, "starters[0].role", "cannot be a user", ""},
		"a starter that is an account":   {definition("steps:", "starters: [{ role: arn:aws:iam::123456789012:root }]\nsteps:"), diag.CodeFieldBadFormat, "close.yaml", 0, "starters[0].role", "the root of an account", ""},
		"a starter that is many roles":   {definition("steps:", "starters: [{ role: { default: arn:aws:iam::123456789012:role/* } }]\nsteps:"), diag.CodeFieldBadFormat, "close.yaml", 0, "starters[0].role.default", "with a *", ""},
		"a starter of another sort":      {definition("steps:", "starters: [{ rule: \"a-${project}\" }]\nsteps:"), diag.CodeTemplateSyntax, "close.yaml", 0, "starters[0].rule", "", "${account}, ${region}, ${partition}"},
		"a starter that is there twice":  {definition("steps:", "starters: [{ rule: a }, { rule: a }]\nsteps:"), diag.CodeStepsStarter, "close.yaml", 0, "starters[1].rule", "so is starters[0]", "remove one"},
		"a function that is not there":   {map[string]string{"rdk/ask.yaml": behindAnAPI("other") + "input: { type: In }\noutput: { type: Out }\n"}, diag.CodeConnectionTargetUnknown, "close.yaml", 0, "connections.ask-owner", "", ""},
		"a function that it lacks":       {definition("  ask-owner: [{}]\n", ""), diag.CodeStepsFunction, "workflows/close.yaml", 6, "", `"ask-owner", which the definition does not connect to`, "ask-owner: [{}]"},
		"a function that no step calls":  {map[string]string{"rdk/close.yaml": closeYAML + "  idle: [{}]\n", "rdk/idle.yaml": behindAnAPI("idle")}, diag.CodeStepsFunction, "close.yaml", 0, "connections.idle", "no step", ""},
		"its own input":                  {map[string]string{"rdk/erase.yaml": behindAnAPI("erase") + "input: { type: In }\n"}, diag.CodeStepsFunctionTypes, "erase.yaml", 0, "input", "", "each step has a method"},
		"limits":                         {map[string]string{"rdk/erase.yaml": strings.Replace(limitedMail("caller.role"), "name: mail", "name: erase", 1), "rdk/photos.yaml": photosYAML}, diag.CodeLimitsNotAccepted, "erase.yaml", 0, "limits", "", "remove limits"},
		"a queue as well":                {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "erase", "Job")}, diag.CodeFunctionCallersMixed, "jobs.yaml", 0, "connections.erase", "", `let a step send to the queue "jobs"`},
		"a second step of the same name": {quick("EraseRows"), diag.CodeStepsFunction, "workflows/quick.yaml", 3, "", `"EraseRows"`, "rename"},
		"two types for one file":         {map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": strings.Replace(quickText, "Tidied", "ERASED", 1)}, diag.CodeStepsFunction, "workflows/quick.yaml", 3, "", "erased_type.go", "rename"},
		"a type of the client's":         {steps("x-rdk-output: Answer", "x-rdk-output: Answers"), diag.CodeStepsFunction, "workflows/close.yaml", 6, "", "Answers", "rename"},
		"waits that shrink": {map[string]string{"rdk/policies.yaml": strings.Replace(patientYAML, "longest_wait_seconds: { default: 3600 }", "longest_wait_seconds: { default: 60 }", 1)},
			diag.CodeStepsRetry, "close.yaml", 0, "connections.erase[0].retry_policy", "longest_wait_seconds", ""},
		"waits longer than an express job": {map[string]string{"rdk/quick.yaml": strings.Replace(quickYAML, "erase: [{}]", "erase: [{ retry_policy: patient }]", 1), "workflows/quick.yaml": quickText},
			diag.CodeStepsRetry, "quick.yaml", 0, "connections.erase[0].retry_policy", "express", ""},
		"a function longer than an express job": {map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": quickText, "rdk/erase.yaml": behindAnAPI("erase") + "timeout_seconds: 600\n"},
			diag.CodeAPIFunctionTimeout, "erase.yaml", 0, "timeout_seconds", "whose jobs end after 300 seconds", ""},
		"a schedule without a message": {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "close-account: [{}]")}, diag.CodeMissingField, "sweep.yaml", 0, "connections.close-account[0].message", "", ""},
		"no profile":                   {map[string]string{"rdk/front.yaml": lambdaYAMLNamed("front") + "connections: { close-account: [{}] }\n"}, diag.CodeMissingField, "front.yaml", 0, "connections.close-account[0].profile", "", ""},
	} {
		_, err := Run(repoOf(t, jobFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.line != 0 && d.At != tt.line || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Summary, tt.says) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// A policy counts only for the steps that use it: those without a Retry of their own, and only if it has a second try.
func TestWaitsThatNoStepUses(t *testing.T) {
	quick := strings.Replace(quickYAML, "erase: [{}]", "erase: [{ retry_policy: patient }]", 1)
	own := strings.Replace(quickText, "x-rdk-function: erase", "x-rdk-function: erase, Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]", 1)
	if own == quickText {
		t.Fatal("the step has no Retry")
	}
	second := strings.Replace(strings.Replace(quickText, "Tidy", "Sweep", 2), "End: true", "Next: Tidy", 1) + quickText[strings.Index(quickText, "  Tidy:"):]
	shrinks := strings.Replace(patientYAML, "longest_wait_seconds: { default: 3600 }", "longest_wait_seconds: { default: 60 }", 1)
	for name, tt := range map[string]struct {
		steps, policy string
		refused       bool
	}{
		"no step uses waits that are too long": {own, patientYAML, false},
		"no step uses waits that shrink":       {own, shrinks, false},
		"one step of two uses them":            {strings.Replace(second, "x-rdk-function: erase", "x-rdk-function: erase, Retry: []", 1), patientYAML, true},
		"there is no second try to wait for":   {quickText, strings.Replace(shrinks, "more_tries: { default: 8 }", "more_tries: { default: 0 }", 1), false},
		"a second try with waits that shrink":  {quickText, strings.Replace(shrinks, "more_tries: { default: 8 }", "more_tries: { default: 1 }", 1), true},
	} {
		files := map[string]string{"rdk/quick.yaml": quick, "workflows/quick.yaml": tt.steps, "rdk/policies.yaml": tt.policy,
			"rdk/close.yaml": strings.Replace(closeYAML, "{ retry_policy: patient }", "{}", 1)}
		_, err := Run(repoOf(t, jobFiles(files)), "v")
		var d *diag.Error
		if refused := errors.As(err, &d) && d.Code == diag.CodeStepsRetry && d.File == "quick.yaml"; refused != tt.refused || !tt.refused && err != nil {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

func TestAWarningForAPolicyThatNoStepUses(t *testing.T) {
	own := strings.Replace(closeText, "x-rdk-output: Erased\n    Arguments", "x-rdk-output: Erased\n    Retry: []\n    Arguments", 1)
	for name, tt := range map[string]struct {
		files map[string]string
		warns bool
	}{
		"one step of two uses it":  {nil, false},
		"no step uses it":          {map[string]string{"workflows/close.yaml": own}, true},
		"nobody named a policy":    {map[string]string{"workflows/close.yaml": own, "rdk/close.yaml": strings.Replace(closeYAML, "{ retry_policy: patient }", "{}", 1)}, false},
		"and its waits do not fit": {map[string]string{"workflows/close.yaml": own, "rdk/policies.yaml": strings.Replace(patientYAML, "{ default: 3600 }", "{ default: 60 }", 1)}, true},
	} {
		res, err := Run(repoOf(t, jobFiles(tt.files)), "v")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []diag.Diagnostic
		for _, w := range res.Warnings {
			if w.Code == diag.CodeStepsRetryUnused {
				got = append(got, w)
			}
		}
		if tt.warns != (len(got) == 1) || len(got) > 1 {
			t.Errorf("%s: %+v", name, got)
		} else if tt.warns && (got[0].File != "close.yaml" || got[0].Field != "connections.erase[0].retry_policy" || !strings.Contains(got[0].Summary, "workflows/close.yaml")) {
			t.Errorf("%s: %+v", name, got[0])
		}
	}
}

// What becomes of the user's files when steps come, go and get other names. A job that started before still calls
// the old method.
func TestHandlersOfSteps(t *testing.T) {
	m := repoOf(t, jobFiles(nil))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a new project: %+v", ds)
	}
	ds := again(t, m, map[string]string{"workflows/close.yaml": strings.ReplaceAll(closeText, "EraseRows", "EraseTables")})
	wantOutdated(t, ds, "handlers/erase/erase_rows_step.go", "no step now has the method EraseRows", "keep it until they are over")
	if len(ds) != 1 {
		t.Errorf("%+v", ds)
	}

	ds = again(t, m, map[string]string{"workflows/close.yaml": strings.ReplaceAll(closeText, "x-rdk-function: erase", "x-rdk-function: ask-owner"),
		"rdk/close.yaml": strings.Replace(closeYAML, "  erase: [{ retry_policy: patient }]\n", "", 1), "rdk/erase.yaml": behindAnAPI("erase") + "input: { type: In }\noutput: { type: Out }\n"})
	wantOutdated(t, ds, "handlers/erase/erase_files_step.go", "never calls the method EraseFiles", "needs the method Handle")

	for _, name := range []string{"rdk/close.yaml", "rdk/ask.yaml", "rdk/front.yaml"} {
		delete(m.Files(), name)
	}
	ds = again(t, m, nil)
	wantOutdated(t, ds, "handlers/erase/erase_files_step.go", "imports rdk-managed/step, which rdk does not generate any more", "needs the method Handle")

	// The user can put an answer's type in another file.
	m = repoOf(t, jobFiles(map[string]string{"handlers/close-account/types.go": "package closeaccount\n\ntype Answer struct{ Yes bool }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile("handlers/close-account/answer_type.go"); err == nil {
		t.Error("the type is there twice")
	}
}

// bothEnds is a step function that starts with one event, and sends others, which start another and go to a queue.
func bothEnds(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/news.yaml": "kind: event-bus\nname: news\ndescription: d\n",
		"rdk/people.yaml":       "kind: dynamodb-table\nname: people\ndescription: d\nconnections:\n  news:\n    - { event: left, on: [removed], reshape: { id: \"${old.id}\" } }\n",
		"rdk/leaver.yaml":       "kind: stepfunction\nname: leaver\ndescription: d\nsteps: workflows/leaver.yaml\nconnections:\n  news:\n    - { events: [left], filter: { id: [{ starts_with: a }] } }\n    - { event: closed }\n    - { event: told }\n",
		"workflows/leaver.yaml": leaverText,
		"rdk/after.yaml":        "kind: stepfunction\nname: after\ndescription: d\ntype: express\nsteps: workflows/after.yaml\nconnections:\n  news: [{ events: [closed] }]\n",
		"workflows/after.yaml":  "StartAt: A\nStates: { A: { Type: Succeed } }\n",
		"rdk/letters.yaml":      "kind: queue\nname: letters\ndescription: d\nconnections:\n  news: [{ events: [told, closed], filter: { anything: [1] } }]\n"}
	maps.Copy(files, more)
	return files
}

const leaverText = `StartAt: Close
States:
  Close:
    Type: Task
    x-rdk-connection: news
    x-rdk-event: closed
    Resource: arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents
    Arguments:
      account: "{% $states.input.data.id %}"
    Next: Tell
  Tell:
    Type: Task
    x-rdk-connection: news
    x-rdk-event: told
    Resource: arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents
    Arguments: "{% $states.input.data %}"
    Output: { said: true }
    End: true
`

func TestAStepFunctionAtBothEndsOfABus(t *testing.T) {
	m := repoOf(t, bothEnds(nil))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code != diag.CodeNoEnvironments && w.Code != diag.CodeGoModIncomplete && w.Code != diag.CodeEventWithoutFilter {
			t.Errorf("%+v", w)
		}
	}
	got := moduleInputs(t, m.ReadFile, "leaver")
	for name, want := range map[string]any{
		"events":            map[string]any{"news/0": map[string]any{"bus": "${module.news.arn}", "names": `{"event":["left"]}`, "data": `{"id":[{"prefix":"a"}]}`}},
		"listeners":         map[string]any{"news": "${module.rdk_subscribe_letters_news_0.arn}"},
		"subscribers":       map[string]any{"news/0": "${module.rdk_subscribe_leaver_news_0.arn}"},
		"connection_values": map[string]any{"news/arn": "${module.news.arn}"},
		// One for the bus, and not one for each event.
		"policy_statements": []any{map[string]any{"effect": "Allow", "actions": []any{"events:PutRawEvents"}, "resources": []any{"${module.news.arn}"}}},
	} {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: %v", name, got[name])
		}
	}
	states := got["definition"].(map[string]any)["States"].(map[string]any)
	tell := states["Tell"].(map[string]any)
	entry := tell["Arguments"].(map[string]any)["Entries"].([]any)[0].(map[string]any)
	if entry["Data"] != "{% $states.input.data %}" || entry["Metadata"].(map[string]any)["event"] != "told" || !strings.Contains(fmt.Sprint(tell["Output"]), "FailedEntryCount = 0 ? (true) : $error(") {
		t.Errorf("%v", tell)
	}
	if got := moduleInputs(t, m.ReadFile, "after"); got["events"] == nil || got["listeners"] != nil || got["policy_statements"] != nil {
		t.Errorf("one that only listens has leave to send: %v", got)
	}
}

func TestMistakesWithEventsOfStepFunctions(t *testing.T) {
	change := func(file, old, now string) map[string]string {
		text := bothEnds(nil)[file]
		if !strings.Contains(text, old) {
			t.Fatalf("%s has no %q", file, old)
		}
		return map[string]string{file: strings.Replace(text, old, now, 1)}
	}
	const definition, steps, queue = "rdk/leaver.yaml", "workflows/leaver.yaml", "rdk/letters.yaml"
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file        string
		line              int
		field, says, hint string
	}{
		"an event that nothing sends":    {change(definition, "events: [left]", "events: [lefd]"), diag.CodeEventUnknown, "leaver.yaml", 0, "connections.news[0].events[0]", `"lefd"`, `"left"`},
		"a queue for a step's event":     {change(queue, "[told, closed]", "[told, close]"), diag.CodeEventUnknown, "letters.yaml", 0, "connections.news[0].events[1]", `"close"`, `"closed"`},
		"a name that a table has":        {map[string]string{"rdk/people.yaml": bothEnds(nil)["rdk/people.yaml"] + "    - { event: closed, on: [added], filter: { new: { a: [1] } }, reshape: { id: \"${new.id}\" } }\n"}, diag.CodeEventNameTaken, "", 0, "", `"closed"`, ""},
		"an entry for nothing":           {change(definition, "{ event: told }", "{}"), diag.CodeEventEntryUnclear, "leaver.yaml", 0, "connections.news[2].events", "neither", "event: <name>"},
		"an entry for both":              {change(definition, "{ event: told }", "{ event: told, events: [left] }"), diag.CodeEventEntryUnclear, "leaver.yaml", 0, "connections.news[2].event", "both", "two entries"},
		"a field that the event lacks":   {change(definition, "filter: { id:", "filter: { ids:"), diag.CodeEventFieldUnknown, "leaver.yaml", 0, "connections.news[0].filter.ids", "", ""},
		"an event that no step sends":    {change(steps, "x-rdk-event: told", "x-rdk-event: closed"), diag.CodeStepsConnection, "leaver.yaml", 0, "connections.news[2].event", `no step in workflows/leaver.yaml sends the event "told"`, "x-rdk-event: told"},
		"which of the two":               {change(steps, "    x-rdk-event: told\n", ""), diag.CodeStepsConnection, steps, 13, "", "does not say which event", "closed, told"},
		"an event that it does not have": {change(steps, "x-rdk-event: told", "x-rdk-event: tell"), diag.CodeStepsConnection, steps, 14, "", `"tell"`, "add - { event: tell }"},
		"AWS's own arguments":            {change(steps, `      account: "{% $states.input.data.id %}"`, "      Entries: []"), diag.CodeStepsArgument, steps, 9, "", "Entries", "only what is in the event"},
		"no event in it":                 {change(steps, "    Arguments: \"{% $states.input.data %}\"\n", ""), diag.CodeStepsArgument, steps, 15, "", "does not say what is in the event", "Arguments"},
		"an event that is a list":        {change(steps, "Arguments: \"{% $states.input.data %}\"", "Arguments: hello"), diag.CodeStepsArgument, steps, 15, "", "not a mapping", ""},
		"another action":                 {change(steps, "eventbridgev2:putRawEvents\n    Arguments: \"", "eventbridge:putEvents\n    Arguments: \""), diag.CodeStepsAction, steps, 14, "", "", ""},
		"a step of a listener": {map[string]string{"workflows/after.yaml": "StartAt: A\nStates: { A: { Type: Task, x-rdk-connection: news, Resource: \"arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents\", Arguments: { a: 1 }, End: true } }\n"},
			diag.CodeStepsConnection, "workflows/after.yaml", 2, "", "only for events that start a job", "add - { event:"},
		"JSONPath": {map[string]string{steps: "QueryLanguage: JSONPath\nStartAt: Close\nStates:\n  Close: { Type: Task, x-rdk-connection: news, x-rdk-event: closed, Resource: \"arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents\", Parameters: { a: 1 }, End: true }\n",
			definition: strings.Replace(bothEnds(nil)[definition], "    - { event: told }\n", "", 1), queue: strings.Replace(bothEnds(nil)[queue], "told, ", "", 1)}, diag.CodeStepsNotYet, steps, 4, "", "JSONata", "QueryLanguage: JSONata"},
	} {
		_, err := Run(repoOf(t, bothEnds(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.line != 0 && d.At != tt.line || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Summary, tt.says) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v, %+v", name, err, d)
		}
	}
}

// Who may start a job can differ between environments, and so can the name of the role that rdk makes for it.
func TestTheStartersOfAStepFunction(t *testing.T) {
	files := jobFiles(map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod"),
		"rdk/close.yaml": closeYAML + "starters:\n  - rule: { default: closed-test, prod: mail/closed }\n  - role: \"arn:${partition}:iam::${account}:role/billing\"\n  - role: { default: \"arn:aws:iam::${account}:role/x\", prod: \"arn:aws:iam::210987654321:role/x\" }\n"})
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	got := moduleInputs(t, m.ReadFile, "close-account")
	if want := map[string]any{"0": map[string]any{"rule": `${var.settings["close-account"]["starters[0].rule"]}`}, "1": map[string]any{"role": "arn:$${partition}:iam::$${account}:role/billing"},
		"2": map[string]any{"role": `${var.settings["close-account"]["starters[2].role"]}`}}; !reflect.DeepEqual(got["starters"], want) {
		t.Errorf("%v", got["starters"])
	}
	names := got["event_names"].(map[string]any)
	if len(names) != 3 || names["starter/2"] == nil {
		t.Errorf("%v", names)
	}
	for env, wants := range map[string][]string{
		"dev":  {`"starters[0].rule": "closed-test"`, `"starters[2].role": "arn:aws:iam::${account}:role/x"`, `"demo-dev-close-account-starter-`},
		"prod": {`"starters[0].rule": "mail/closed"`, `"starters[2].role": "arn:aws:iam::210987654321:role/x"`, `"demo-prod-close-account-starter-`},
	} {
		text := fileText(t, m, "rdk-managed/terraform/environments/"+env+".tfvars.json")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s has no %s:\n%s", env, want, text)
			}
		}
	}
}
