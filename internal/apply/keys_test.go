package apply

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func keyYAML(name, more string) string {
	return "kind: encryption-key\nname: " + name + "\ndescription: For what is ours\n" + more
}

// keyed is a project in which everything that can have a key has the same one, and that has all that gets the use of it.
func keyed() map[string]string {
	const key = "encryption_key: ours\n"
	return map[string]string{"go.mod": goModText, "rdk/dev.yaml": devYAML, "rdk/ours.yaml": keyYAML("ours", ""),
		"rdk/files.yaml":         servedYAML("files", "site") + key,
		"rdk/site.yaml":          cdnYAML("site", "files"),
		"rdk/rows.yaml":          "kind: dynamodb-table\nname: rows\ndescription: d\n" + key + "connections: { events: [ { event: changed, on: [changed], reshape: { id: \"${new.PK}\" } } ] }\n",
		"rdk/events.yaml":        "kind: event-bus\nname: events\ndescription: d\n" + key,
		"rdk/jobs.yaml":          "kind: queue\nname: jobs\ndescription: d\n" + key + "senders: [ { rule: arrived } ]\nconnections: { events: [ { events: [changed] } ] }\n",
		"rdk/daily.yaml":         "kind: schedule\nname: daily\ndescription: d\ntime: \"03:30\"\ntime_zone: Pacific/Auckland\nconnections: { jobs: [ { message: { a: 1 } } ] }\n",
		"rdk/api.yaml":           "kind: lambda\nname: api\ndescription: d\n" + started + "connections: { files: [ { profile: read-only } ], rows: [ {} ], jobs: [ {} ] }\n",
		"rdk/mine.yaml":          "kind: terraform\nname: mine\ndescription: d\ninputs: { key: { ref: ours.arn } }\n",
		"terraform/mine/main.tf": "variable \"key\" {\n  type = string\n}\n",
	}
}

func modulesOf(t *testing.T, m *repofs.Mem) map[string]map[string]any {
	t.Helper()
	var root struct {
		Module map[string]map[string]any `json:"module"`
	}
	b, err := m.ReadFile("rdk-managed/terraform/main.tf.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatal(err)
	}
	return root.Module
}

func TestAProjectWithAKey(t *testing.T) {
	m := repoOf(t, keyed())
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	// What a key costs is for rdk costs, and no message here (DD-84).
	for _, w := range res.Warnings {
		if text := strings.ToLower(w.Summary + w.Hint); strings.Contains(text, "key") || strings.Contains(text, "cost") {
			t.Errorf("%+v", w)
		}
	}
	modules := modulesOf(t, m)
	arn := map[string]any{"arn": "${module.ours.arn}"}
	for name, want := range map[string]any{"files": arn, "rows": arn, "jobs": arn, "events": map[string]any{"arn": "${module.ours.arn_with_policy}"}, "site": nil} {
		if got := modules[name]["encryption_key"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s gets the key %v, want %v", name, got, want)
		}
	}
	for input, want := range map[string]any{"cdn_arns": []any{"${module.site.arn}"}, "senders": []any{"${module.jobs.outside_senders}"}} {
		if got := modules["ours"][input]; !reflect.DeepEqual(got, want) {
			t.Errorf("the key gets %s: %v, want %v", input, got, want)
		}
	}
	// By its name and not its module, which waits for the key.
	if got, _ := modules["ours"]["event_bus_names"].([]any); len(got) != 1 || got[0] != modules["events"]["name"] || strings.Contains(got[0].(string), "module.") {
		t.Errorf("the key gets %v", modules["ours"]["event_bus_names"])
	}
	if got := modules["rows"]["bus_keys"]; !reflect.DeepEqual(got, map[string]any{"events": "${module.events.encryption_key_arn}"}) {
		t.Errorf("the table gets %v", got)
	}
	if got := modules["daily"]["queue_keys"]; !reflect.DeepEqual(got, map[string]any{"jobs": "${module.jobs.encryption_key_arn}"}) {
		t.Errorf("the schedule gets %v", got)
	}
	if got := modules["mine"]["key"]; got != "${module.ours.arn}" {
		t.Errorf("the custom module gets %v", got)
	}
	// The function has the use of each store's key, only through that store's service.
	policy := toJSON(t, modules["api"])
	for store, want := range map[string]string{"files": "s3", "rows": "dynamodb", "jobs": "sqs"} {
		if !strings.Contains(policy, "${module."+store+".encryption_key_arn}") || !strings.Contains(policy, want+".*.amazonaws.com") {
			t.Errorf("the function may not use the key of %s:\n%s", store, policy)
		}
	}
	if n := strings.Count(policy, "kms:ViaService"); n != 3 {
		t.Errorf("%d conditions on the service, and there are three keys", n)
	}
	if _, has := modules["ours"]["classification"]; has {
		t.Error("the key has a classification, in a project that has none")
	}
}

// A step that uses a store without a function does so as the step function's role, which needs the use of the key as a
// function's does (DD-80, DD-84). Of an old key that is only for what reads.
func TestStepsThatUseAStoreWithAKey(t *testing.T) {
	const keys = "encryption_key: ours\nold_encryption_keys: [before]\n"
	files := directFiles(map[string]string{"rdk/ours.yaml": keyYAML("ours", ""), "rdk/before.yaml": keyYAML("before", "")})
	for _, store := range []string{"main", "photos", "jobs"} {
		files["rdk/"+store+".yaml"] += keys
	}
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, s := range modulesOf(t, m)["direct"]["policy_statements"].([]any) {
		if text := toJSON(t, s); strings.Contains(text, "kms:") {
			for _, store := range []string{"main", "photos", "jobs"} {
				if strings.Contains(text, "module."+store+".") {
					got[store] = append(got[store], text)
				}
			}
		}
	}
	statement := func(service, resources string, actions ...string) string {
		return `{"actions":` + toJSON(t, actions) + `,"conditions":[{"test":"StringLike","values":["` + service + `.*.amazonaws.com"],"variable":"kms:ViaService"}],"effect":"Allow","resources":[` + resources + `]}`
	}
	want := map[string][]string{
		"main":   {statement("dynamodb", `"${module.main.encryption_key_arn}","${module.main.old_encryption_key_arns[\"before\"]}"`, "kms:Decrypt")},
		"photos": {statement("s3", `"${module.photos.encryption_key_arn}"`, "kms:Decrypt", "kms:GenerateDataKey")},
		"jobs":   {statement("sqs", `"${module.jobs.encryption_key_arn}"`, "kms:Decrypt", "kms:GenerateDataKey")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the step function may use the keys so:\n%s\nwant\n%s", toJSON(t, got), toJSON(t, want))
	}
}

// A step function with a limit on its Regions (DD-78) still has the use of its stores' keys.
func TestStepsWithAKeyAndALimitOnRegions(t *testing.T) {
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/dev.yaml": devYAML, "rdk/our-data.yaml": theRules, "rdk/ours.yaml": keyYAML("ours", ""),
		"rdk/rows.yaml":      "kind: dynamodb-table\nname: rows\ndescription: d\ndata_classification: protected\nencryption_key: ours\n",
		"rdk/job.yaml":       "kind: stepfunction\nname: job\ndescription: d\ndata_classification: protected\nsteps: workflows/job.yaml\nconnections: { rows: [ { profile: read-only } ] }\n",
		"workflows/job.yaml": "StartAt: Get\nStates:\n  Get:\n    Type: Task\n    x-rdk-connection: rows\n    Resource: arn:aws:states:::dynamodb:getItem\n    Arguments:\n      Key: { PK: { S: x } }\n    End: true\n"})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	job := modulesOf(t, m)["job"]
	if got := toJSON(t, job["regions"]); got != `["ap-southeast-2"]` {
		t.Errorf("the steps may call AWS in %s", got)
	}
	if got := toJSON(t, job["policy_statements"]); !strings.Contains(got, `"resources":["${module.rows.encryption_key_arn}"]`) {
		t.Errorf("the steps may not use the table's key: %s", got)
	}
}

// A step that sends to a bus with a key needs the use of it, as AWS looks for that in the sender's own leave. A step function
// that only gets events there needs none: EventBridge calls it with a role that has no use of a key either.
func TestStepsWithABusWithAKey(t *testing.T) {
	const steps = "StartAt: A\nStates:\n  A:\n    Type: Task\n    x-rdk-connection: news\n    x-rdk-event: closed\n    Resource: arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents\n    Arguments: { id: x }\n    End: true\n"
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/dev.yaml": devYAML, "rdk/ours.yaml": keyYAML("ours", ""),
		"rdk/news.yaml":        "kind: event-bus\nname: news\ndescription: d\nencryption_key: ours\n",
		"rdk/sends.yaml":       "kind: stepfunction\nname: sends\ndescription: d\nsteps: workflows/sends.yaml\nconnections: { news: [ { event: closed } ] }\n",
		"rdk/gets.yaml":        "kind: stepfunction\nname: gets\ndescription: d\nsteps: workflows/gets.yaml\nconnections: { news: [ { events: [closed] } ] }\n",
		"workflows/sends.yaml": steps, "workflows/gets.yaml": "StartAt: Done\nStates: { Done: { Type: Succeed } }\n"})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	modules := modulesOf(t, m)
	const use = `{"actions":["kms:Decrypt"],"conditions":[{"test":"StringLike","values":["events.*.amazonaws.com"],"variable":"kms:ViaService"}],"effect":"Allow","resources":["${module.news.encryption_key_arn}"]}`
	if got := toJSON(t, modules["sends"]["policy_statements"]); !strings.Contains(got, use) {
		t.Errorf("the step that sends may not use the key of the bus: %s", got)
	}
	if got := toJSON(t, modules["gets"]); strings.Contains(got, "kms:") || strings.Contains(got, "encryption_key") {
		t.Errorf("what gets events may use the key: %s", got)
	}
}

// The same project with no key has nothing of one.
func TestAProjectWithNoKeyIsAsItWas(t *testing.T) {
	files := keyed()
	delete(files, "rdk/ours.yaml")
	delete(files, "rdk/mine.yaml")
	delete(files, "terraform/mine/main.tf")
	for name, text := range files {
		files[name] = strings.ReplaceAll(text, "encryption_key: ours\n", "")
	}
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	for file, text := range m.Files() {
		if strings.HasPrefix(file, "rdk-managed/") && !strings.Contains(file, "/terraform/modules/") && !strings.HasPrefix(file, "rdk-managed/pipeline/") && !strings.HasPrefix(file, "rdk-managed/bootstrap/") {
			if s := string(text); strings.Contains(s, "encryption_key") || strings.Contains(s, "kms:") {
				t.Errorf("%s has something of a key", file)
			}
		}
	}
}

func TestTheKeyThatADefinitionNames(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		code  string
		says  string
	}{
		"no such key":             {map[string]string{"rdk/files.yaml": servedYAML("files", "") + "encryption_key: our\n"}, diag.CodeReferenceResourceUnknown, `did you mean "ours"?`},
		"another kind":            {map[string]string{"rdk/files.yaml": servedYAML("files", "") + "encryption_key: others\n", "rdk/others.yaml": servedYAML("others", "")}, diag.CodeReferenceKind, "it has to be a encryption-key"},
		"old and unknown":         {map[string]string{"rdk/files.yaml": servedYAML("files", "") + "old_encryption_keys: [our]\n"}, diag.CodeReferenceResourceUnknown, `did you mean "ours"?`},
		"old and current":         {map[string]string{"rdk/files.yaml": servedYAML("files", "") + "encryption_key: ours\nold_encryption_keys: [ours]\n"}, diag.CodeKeyOldAndCurrent, "remove it from old_encryption_keys"},
		"both, of a queue":        {map[string]string{"rdk/files.yaml": "kind: queue\nname: files\ndescription: d\nencryption_key: ours\nold_encryption_keys: [ours]\n"}, diag.CodeKeyOldAndCurrent, "old_encryption_keys[0]"},
		"both, of a table":        {map[string]string{"rdk/files.yaml": "kind: dynamodb-table\nname: files\ndescription: d\nencryption_key: ours\nold_encryption_keys: [ours]\n"}, diag.CodeKeyOldAndCurrent, "old_encryption_keys[0]"},
		"old twice":               {map[string]string{"rdk/files.yaml": servedYAML("files", "") + "old_encryption_keys: [ours, ours]\n"}, diag.CodeListDuplicate, "old_encryption_keys"},
		"old, of a bus":           {map[string]string{"rdk/files.yaml": "kind: event-bus\nname: files\ndescription: d\nold_encryption_keys: [ours]\n"}, diag.CodeUnknownField, "old_encryption_keys"},
		"what takes none":         {map[string]string{"rdk/files.yaml": "kind: secret\nname: files\ndescription: d\nencryption_key: ours\n"}, diag.CodeUnknownField, "encryption_key"},
		"no such key, of a log":   {map[string]string{"rdk/files.yaml": "kind: lambda\nname: files\ndescription: d\n" + started + "connections: { $logs: [ { encryption_key: our } ] }\n"}, diag.CodeReferenceResourceUnknown, `did you mean "ours"?`},
		"another kind, of a log":  {map[string]string{"rdk/files.yaml": "kind: lambda\nname: files\ndescription: d\n" + started + "connections: { $logs: [ { encryption_key: others } ] }\n", "rdk/others.yaml": servedYAML("others", "")}, diag.CodeReferenceKind, "connections.$logs[0].encryption_key"},
		"a log that is not there": {map[string]string{"rdk/files.yaml": "kind: dynamodb-table\nname: files\ndescription: d\nconnections: { $logs: [ { encryption_key: ours } ] }\n"}, diag.CodeBadConnections, "connections.$logs"},
		"too often":               {map[string]string{"rdk/keys.yaml": "kind: policy/encryption-key\nname: keys\ndescription: d\nrotation:\n  often: { rotate_every_days: { default: 89 } }\n"}, diag.CodeIntOutOfRange, "90"},
		"too seldom":              {map[string]string{"rdk/keys.yaml": "kind: policy/encryption-key\nname: keys\ndescription: d\nrotation:\n  seldom: { rotate_every_days: { default: 2561 } }\n"}, diag.CodeIntOutOfRange, "2560"},
	} {
		t.Run(name, func(t *testing.T) {
			tt.files["rdk/ours.yaml"] = keyYAML("ours", "")
			_, err := Run(repoOf(t, tt.files), "v")
			wantCodes(t, err, tt.code)
			if ds := diagnostics(err); !strings.Contains(ds[0].Summary+ds[0].Hint+ds[0].Field, tt.says) {
				t.Errorf("%+v\ndoes not say %q", ds, tt.says)
			}
		})
	}
}

// A policy says how often, for each type of environment.
func TestHowOftenAKeyIsRotated(t *testing.T) {
	const policy = "kind: policy/encryption-key\nname: keys\ndescription: d\nrotation:\n  yearly: { rotate_every_days: { default: 365 } }\n  no-rotation: { rotate_every_days: { default: never } }\n"
	for name, tt := range map[string]struct{ key, policy, dev, prod string }{
		"with no policy the module has its own value": {"", "", "", ""},
		"by a default": {"", policy + "defaults:\n  rotation: { default: yearly, dev: no-rotation }\n", `"never"`, "365"},
		"by the key":   {"rotation_policy: no-rotation\n", policy, `"never"`, `"never"`},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"rdk/ours.yaml": keyYAML("ours", tt.key), "rdk/dev.yaml": devYAML, "rdk/prod.yaml": prodYAML}
			if tt.policy != "" {
				files["rdk/keys.yaml"] = tt.policy
			}
			m := repoOf(t, files)
			if _, err := Run(m, "v"); err != nil {
				t.Fatal(err)
			}
			if got := modulesOf(t, m)["ours"]["rotation"]; (got != nil) != (tt.policy != "") {
				t.Errorf("the module gets %v", got)
			}
			for env, want := range map[string]string{"dev": tt.dev, "prod": tt.prod} {
				if want == "" {
					continue
				}
				found := strings.Contains(toJSON(t, modulesOf(t, m)["ours"]["rotation"]), want) // the same in every type
				for file, text := range m.Files() {
					found = found || strings.HasPrefix(file, "rdk-managed/terraform/") && strings.Contains(file, env) && strings.Contains(string(text), `"rotation.rotate_every_days": `+want)
				}
				if !found {
					t.Errorf("no file of %s has %s", env, want)
				}
			}
		})
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Credentials of a limit have what both the function's role and the limit allow, so the limit has to name the key too.
func TestLimitsWithAKey(t *testing.T) {
	const key = "encryption_key: ours\n"
	run := func(allow string) string {
		m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/ours.yaml": keyYAML("ours", ""),
			"rdk/files.yaml":  strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  main: [{ rows: [\"A#*\"] }]\n", 1) + allow,
			"rdk/photos.yaml": photosYAML + key, "rdk/main.yaml": "kind: dynamodb-table\nname: main\ndescription: d\n" + key})
		if _, err := applyLimits(m); err != nil {
			t.Fatal(err)
		}
		b, err := m.ReadFile("rdk-managed/lambda/files/limits/limits.go")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const (
		files = `"Action":["kms:Decrypt","kms:GenerateDataKey"],"Resource":"${env:PHOTOS_ENCRYPTION_KEY_ARN}","Condition":{"StringLike":{"kms:ViaService":"s3.*.amazonaws.com"}}`
		rows  = `"Action":["kms:Decrypt"],"Resource":"${env:MAIN_ENCRYPTION_KEY_ARN}","Condition":{"StringLike":{"kms:ViaService":"dynamodb.*.amazonaws.com"}}`
	)
	if got := run(""); !strings.Contains(got, files) || strings.Contains(got, "MAIN_") {
		t.Errorf("the limit has %s:\n%s", files, got)
	}
	got := run("      main: [{ profile: read-only, rows: [\"A#${user}#*\"] }]\n")
	if !strings.Contains(got, files) || !strings.Contains(strings.ReplaceAll(got, `"Action":"kms:Decrypt"`, `"Action":["kms:Decrypt"]`), rows) {
		t.Errorf("the limit has %s:\n%s", rows, got)
	}
}

// The keys from before are in a limit too, and count for AWS's 2,048 characters.
func TestLimitsWithOldKeys(t *testing.T) {
	run := func(old int) (string, error) {
		files := map[string]string{"rdk/dev.yaml": devYAML, "rdk/ours.yaml": keyYAML("ours", "")}
		var names []string
		for i := range old {
			names = append(names, fmt.Sprintf("old-%d", i))
			files["rdk/"+names[i]+".yaml"] = keyYAML(names[i], "")
		}
		keys := "old_encryption_keys: [" + strings.Join(names, ", ") + "]\n"
		files["rdk/files.yaml"] = strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  main: [{ rows: [\"A#*\"] }]\n", 1) + "      main: [{ profile: read-only, rows: [\"A#${user}#*\"] }]\n"
		files["rdk/photos.yaml"], files["rdk/main.yaml"] = photosYAML+keys, "kind: dynamodb-table\nname: main\ndescription: d\nencryption_key: ours\n"+keys
		m := limitedRepo(t, files)
		if _, err := applyLimits(m); err != nil {
			return "", err
		}
		b, err := m.ReadFile("rdk-managed/lambda/files/limits/limits.go")
		return string(b), err
	}
	got, err := run(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`{"Effect":"Allow","Action":"kms:Decrypt","Resource":"${env:PHOTOS_OLD_ENCRYPTION_KEY_1_ARN}","Condition":{"StringLike":{"kms:ViaService":"s3.*.amazonaws.com"}}}`,
		`{"Effect":"Allow","Action":"kms:Decrypt","Resource":["${env:MAIN_ENCRYPTION_KEY_ARN}","${env:MAIN_OLD_ENCRYPTION_KEY_1_ARN}"],"Condition":{"StringLike":{"kms:ViaService":"dynamodb.*.amazonaws.com"}}}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the limit lacks %s:\n%s", want, got)
		}
	}
	_, err = run(8)
	wantCodes(t, err, diag.CodeLimitPolicyTooLarge)
}

// A CDN reads files that still need a key from before, so that key lets it in. Nobody who only writes is there, but for EventBridge, which every key lets in.
func TestThePolicyOfAnOldKey(t *testing.T) {
	files := keyed()
	files["rdk/old.yaml"] = keyYAML("old", "")
	for _, name := range []string{"files", "rows", "jobs"} {
		files["rdk/"+name+".yaml"] = strings.Replace(files["rdk/"+name+".yaml"], "encryption_key: ours\n", "encryption_key: ours\nold_encryption_keys: [old]\n", 1)
	}
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	modules := modulesOf(t, m)
	if got := modules["old"]["cdn_arns"]; !reflect.DeepEqual(got, []any{"${module.site.arn}"}) {
		t.Errorf("the old key lets in %v", got)
	}
	if modules["old"]["senders"] != nil {
		t.Errorf("the old key lets in what only writes: %v", modules["old"])
	}
	for _, name := range []string{"files", "rows", "jobs"} {
		if got := modules[name]["old_encryption_keys"]; !reflect.DeepEqual(got, map[string]any{"old": "${module.old.arn}"}) {
			t.Errorf("%s gets the old keys %v", name, got)
		}
	}
	// The function reads files and rows, and only sends messages.
	policy := toJSON(t, modules["api"])
	for name, want := range map[string]bool{"files": true, "rows": true, "jobs": false} {
		if got := strings.Contains(policy, "${module."+name+".old_encryption_key_arns["); got != want {
			t.Errorf("the function may read %s with the old key: %v", name, got)
		}
	}
	if keys := toJSON(t, modules["daily"]["queue_keys"]); strings.Contains(keys, "old") {
		t.Errorf("the schedule, which only sends, gets %s", keys)
	}
}

// EventBridge has to decrypt with a bus's old key to put another in its place, or none, and refuses to show what hangs on a bus
// whose key does not let it in. So each key lets in every bus, whichever key the definition names now.
func TestEveryKeyLetsInEveryBus(t *testing.T) {
	for name, bus := range map[string]string{"a bus with a key": "encryption_key: ours\n", "a bus with no key": ""} {
		t.Run(name, func(t *testing.T) {
			files := keyed()
			files["rdk/other.yaml"] = keyYAML("other", "")
			files["rdk/events.yaml"] = strings.Replace(files["rdk/events.yaml"], "encryption_key: ours\n", bus, 1)
			files["rdk/news.yaml"] = "kind: event-bus\nname: news\ndescription: d\n"
			m := repoOf(t, files)
			if _, err := Run(m, "v"); err != nil {
				t.Fatal(err)
			}
			modules := modulesOf(t, m)
			want := []any{modules["events"]["name"], modules["news"]["name"]}
			for _, key := range []string{"ours", "other"} {
				// By name and not by module, as a bus with a key waits for that key's policy.
				if got := modules[key]["event_bus_names"]; !reflect.DeepEqual(got, want) || strings.Contains(fmt.Sprint(got), "module.") {
					t.Errorf("%s lets in the buses %v, want %v", key, got, want)
				}
			}
			if got := modules["events"]["encryption_key"]; (got != nil) != (bus != "") {
				t.Errorf("the bus gets the key %v", got)
			}
			// The rest of a key's policy is only for what uses that key.
			if modules["other"]["cdn_arns"] != nil || modules["other"]["senders"] != nil {
				t.Errorf("the other key lets in %v", modules["other"])
			}
		})
	}
}

// Everything that has a log can give it a key, which is that of any log of the project (DD-90).
func TestLogsWithAKey(t *testing.T) {
	const log = "$logs: [ { encryption_key: diary } ]"
	files := keyed()
	files["rdk/diary.yaml"] = keyYAML("diary", "")
	files["rdk/rows.yaml"] = strings.Replace(files["rdk/rows.yaml"], "connections: { ", "connections: { "+log+", ", 1)
	files["rdk/api.yaml"] = strings.Replace(files["rdk/api.yaml"], "connections: { ", "connections: { "+log+", ", 1)
	files["rdk/watch.yaml"] = "kind: scheduled-tests\nname: watch\ndescription: d\nconnections: { site: [ {} ], " + log + " }\n"
	files["rdk/add.yaml"] = "kind: stepfunction\nname: add\ndescription: d\ntype: express\nsteps: workflows/add.yaml\nconnections: { " + log + " }\n"
	files["workflows/add.yaml"] = "StartAt: Done\nStates: { Done: { Type: Succeed } }\n"
	files["rdk/other.yaml"] = "kind: lambda\nname: other\ndescription: d\n" + started
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	modules := modulesOf(t, m)
	// Once the key's policy is there, as AWS looks in it when it gives a log the key.
	for name, want := range map[string]any{"rows": "${module.diary.arn_with_policy}", "api": "${module.diary.arn_with_policy}", "watch": "${module.diary.arn_with_policy}", "add": "${module.diary.arn_with_policy}", "other": nil} {
		logs, _ := modules[name]["logs"].(map[string]any)
		if got := logs["encryption_key_arn"]; got != want {
			t.Errorf("the log of %s gets the key %v, want %v", name, got, want)
		}
	}
	// A store and its log can have different keys, and who uses the one gets nothing of the other.
	if got := modules["rows"]["encryption_key"]; !reflect.DeepEqual(got, map[string]any{"arn": "${module.ours.arn}"}) {
		t.Errorf("the table has the key %v", got)
	}
	if got := toJSON(t, modules["api"]["policy_statements"]); strings.Contains(got, "diary") {
		t.Errorf("the function may use the key of its log: %s", got)
	}
	// A log can leave a key, so each lets in them all, whichever key they name. The function that counts for CDNs has no key.
	for _, key := range []string{"ours", "diary"} {
		if got := modules[key]["log_groups"]; got != "/demo/${var.environment.name}/*" {
			t.Errorf("%s is for the logs %v", key, got)
		}
	}
	if got := toJSON(t, modules["rdk_cdn_numbers"]); strings.Contains(got, "encryption_key") {
		t.Errorf("rdk's own function has a key: %s", got)
	}
}

// The tag says what the key may be used for.
func TestTheTagOfAKey(t *testing.T) {
	for list, want := range map[string]string{"": "rdk:any", "allowed_data_classifications: [protected, internal]\n": "internal+protected", "allowed_data_classifications: [protected]\n": "protected"} {
		files := dataFiles(map[string]string{"files": as("s3-bucket", "protected", "encryption_key: ours\n")})
		files["rdk/ours.yaml"] = keyYAML("ours", list)
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		if got := modulesOf(t, m)["ours"]["classification"]; got != want {
			t.Errorf("%q: the key gets %v, want %s", list, got, want)
		}
	}
}

// The README says what a key is for, and what never has one.
func TestTheREADMEOfAProjectWithAKey(t *testing.T) {
	files := dataFiles(map[string]string{"files": as("s3-bucket", "protected", "encryption_key: ours\n"), "events": as("event-bus", "internal")})
	files["rdk/ours.yaml"] = keyYAML("ours", "allowed_data_classifications: [protected]\n")
	files["rdk/our-data.yaml"], files["rdk/dev.yaml"] = strings.Replace(theRules, "encryption: aws-key", "encryption: own-key", 1), devYAML
	const logs, tag = "**Terraform's state has a key of AWS's, and so have all traces,**", "An encryption key has the classifications that it may be used for"
	readme := func() string {
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		b, err := m.ReadFile("rdk-managed/README.md")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, want := range []string{"## Encryption keys", "For what is ours", "Only for data that is: protected", "An administrator turns a key off", logs, tag} {
		if got := readme(); !strings.Contains(got, want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	delete(files, "rdk/ours.yaml")
	files["rdk/our-data.yaml"] = theRules
	files["rdk/files.yaml"] = strings.Replace(files["rdk/files.yaml"], "encryption_key: ours\n", "", 1)
	if got := readme(); strings.Contains(got, logs) || strings.Contains(got, tag) || strings.Contains(got, "## Encryption keys") {
		t.Error("the README of a project with no key has something of one")
	}
}
