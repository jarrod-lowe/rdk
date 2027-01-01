package apply

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const spendingYAML = `kind: alarms
name: spending
description: d
logs:
  ai-month: { description: AI spending, function: enrich, message: monthly AI spending, field: cost_usd, highest_over: { default: 5, prod: "20.5" }, within: day }
  slow: { description: Slow, function: enrich, message: slow, count_over: 3, within: hour }
`

func alarmFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/spending.yaml": spendingYAML, "rdk/enrich.yaml": lambdaYAMLNamed("enrich"),
		"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod")}
	maps.Copy(files, more)
	return files
}

func TestAlarmsOfYourOwn(t *testing.T) {
	m := repoOf(t, alarmFiles(map[string]string{"rdk/quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: d\nsend: { default: true, dev: false }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	name := func(entry string) string {
		return `${replace(replace(var.names["spending"]["alarm_names/` + entry + `"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`
	}
	want := map[string]any{
		"source": "./modules/alarms", "project": "demo", "environment": "${var.environment.name}",
		"alarm_topic": "${var.deployment.alarm_topic}", "alarm": map[string]any{"send": `${var.settings["spending"]["alarm.send"]}`},
		"alarm_names": map[string]any{"ai-month": name("ai-month"), "slow": name("slow")},
		"logs": map[string]any{
			"ai-month": map[string]any{"description": "AI spending", "function": "enrich", "log_group_name": "${module.enrich.log_group_name}", "message": "monthly AI spending",
				"field": "cost_usd", "highest_over": `${var.settings["spending"]["logs.ai-month.highest_over"]}`, "within": "day"},
			"slow": map[string]any{"description": "Slow", "function": "enrich", "log_group_name": "${module.enrich.log_group_name}", "message": "slow", "count_over": "3", "within": "hour"},
		},
	}
	if diff := cmp.Diff(want, moduleInputs(t, m.ReadFile, "spending")); diff != "" {
		t.Error(diff)
	}
	if got := moduleInputs(t, m.ReadFile, "enrich"); got["alarm_topic"] != "${var.deployment.alarm_topic}" || got["alarm"].(map[string]any)["send"] != `${var.settings["enrich"]["alarm.send"]}` {
		t.Errorf("rdk's own alarm does not go by the policy: %v", got)
	}
	b, err := m.ReadFile("rdk-managed/terraform/environments/prod.tfvars.json")
	if err != nil {
		t.Fatal(err)
	}
	var vars struct {
		Names    map[string]map[string]string
		Settings map[string]map[string]any
	}
	if err := json.Unmarshal(b, &vars); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(map[string]string{"alarm_names/ai-month": "demo-prod-spending-ai-month", "alarm_names/slow": "demo-prod-spending-slow"}, vars.Names["spending"]); diff != "" {
		t.Error(diff)
	}
	if diff := cmp.Diff(map[string]map[string]any{"enrich": {"alarm.send": true}, "spending": {"alarm.send": true, "logs.ai-month.highest_over": "20.5"}}, vars.Settings); diff != "" {
		t.Error(diff)
	}
}

func TestMistakesWithAlarms(t *testing.T) {
	change := func(old, new string) map[string]string {
		if !strings.Contains(spendingYAML, old) {
			t.Fatalf("nothing to change: %s", old)
		}
		return map[string]string{"rdk/spending.yaml": strings.Replace(spendingYAML, old, new, 1)}
	}
	for name, tt := range map[string]struct {
		files                   map[string]string
		code, file, field, hint string
	}{
		"no such function":    {change("function: enrich", "function: enrihc"), diag.CodeReferenceResourceUnknown, "spending.yaml", "logs.ai-month.function", `"enrich"`},
		"not a function":      {map[string]string{"rdk/enrich.yaml": "kind: s3-bucket\nname: enrich\ndescription: d\n"}, diag.CodeReferenceKind, "spending.yaml", "logs.ai-month.function", "kind: lambda"},
		"a type with nothing": {change("default: 5, prod", "prod"), diag.CodeEnvironmentValueMissing, "spending.yaml", "logs.ai-month.highest_over", "add dev"},
		"an environment":      {change("default: 5, prod", "default: 5, live"), diag.CodeEnvironmentTypeUnknown, "spending.yaml", "logs.ai-month.highest_over.live", "dev, stage, prod"},
		"no alarms":           {map[string]string{"rdk/spending.yaml": "kind: alarms\nname: spending\ndescription: d\nlogs: {}\n"}, diag.CodeEmptyField, "spending.yaml", "logs", "remove the file"},
		// AWS has one alarm of a name, and would let the last one win.
		"a name that is taken": {map[string]string{"rdk/spending-slow.yaml": lambdaYAMLNamed("spending-slow"), "rdk/spending.yaml": change("slow:", "slow-errors:")["rdk/spending.yaml"]}, diag.CodeNameClash, "", "", ""},
	} {
		_, err := Run(repoOf(t, alarmFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// rdk makes no topic, so alarms that send need one of the deployment's (DD-58).
func TestAlarmsNeedATopic(t *testing.T) {
	const topic = `region: ap-southeast-2, alarm_topic: "arn:aws:sns:ap-southeast-2:111111111111:rdk-alarms"`
	quiet := func(send string) map[string]string {
		return map[string]string{"rdk/quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: d\nsend: " + send + "\n"}
	}
	noAlarms := map[string]string{"rdk/spending.yaml": "kind: s3-bucket\nname: spending\ndescription: d\n", "rdk/enrich.yaml": "kind: s3-bucket\nname: enrich\ndescription: d\n"}
	for name, c := range map[string]struct {
		files     map[string]string
		dev, prod string
		want      []string // the environments that are reported
	}{
		"both have one":                     {nil, topic, topic, nil},
		"neither has":                       {nil, sydney, sydney, []string{"dev", "prod"}},
		"one has none":                      {nil, topic, sydney, []string{"prod"}},
		"the one without sends none":        {quiet("{ default: true, dev: false }"), sydney, topic, nil},
		"the one with a topic sends none":   {quiet("{ default: true, dev: false }"), topic, sydney, []string{"prod"}},
		"none sends":                        {quiet("{ default: false }"), sydney, sydney, nil},
		"a queue without a function":        {map[string]string{"rdk/spending.yaml": "kind: queue\nname: spending\ndescription: d\n", "rdk/enrich.yaml": noAlarms["rdk/enrich.yaml"]}, sydney, sydney, nil},
		"a CDN has one":                     {map[string]string{"rdk/spending.yaml": servedYAML("spending", "enrich"), "rdk/enrich.yaml": cdnYAML("enrich", "spending")}, topic, sydney, []string{"prod"}},
		"nothing has an alarm":              {noAlarms, sydney, sydney, nil},
		"only alarms that rdk makes itself": {map[string]string{"rdk/spending.yaml": noAlarms["rdk/spending.yaml"]}, sydney, topic, []string{"dev"}},
	} {
		files := alarmFiles(c.files)
		files[oneDep] = depFile(map[string]string{"dev": "111111111111", "prod": "222222222222"}, map[string]string{"dev": c.dev, "prod": c.prod}, "")
		_, err := Run(repoOf(t, files), "v")
		var got []string
		for _, d := range diagsOf(err) {
			env := strings.TrimSuffix(strings.TrimPrefix(d.Field, "environments."), ".alarm_topic")
			got = append(got, env)
			if d.Code != diag.CodeDeploymentAlarmTopicMissing || d.File != oneDep || !strings.Contains(d.Hint, "add alarm_topic") || !strings.Contains(d.Hint, "defaults: { place: { default: on-call } }") || !strings.Contains(d.Hint, "send: { default: true, "+env+": false }") {
				t.Errorf("%s: %+v", name, d)
			}
		}
		if diff := cmp.Diff(c.want, got); diff != "" {
			t.Errorf("%s: %s\n%v", name, diff, err)
		}
	}
}

// diagsOf is every diagnostic joined into err.
func diagsOf(err error) []diag.Diagnostic {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var out []diag.Diagnostic
		for _, e := range j.Unwrap() {
			out = append(out, diagsOf(e)...)
		}
		return out
	}
	var d *diag.Error
	if errors.As(err, &d) {
		return []diag.Diagnostic{d.Diagnostic}
	}
	return nil
}

// placeYAML is a policy with one place, which is where alarms go.
func placeYAML(policy, place, settings string) string {
	return "kind: policy/alarms\nname: " + policy + "\ndescription: d\nplaces:\n  " + place + ": " + settings + "\ndefaults: { place: { default: " + place + " } }\n"
}

const (
	houseCopy   = "rdk-fetched/house-rules/alarms.yaml"
	houseRecord = "rdk-fetched/house-rules/record.json"
)

// sharing is the files of a source of shared policies, with this text as its policy for alarms.
func sharing(text string) map[string]string {
	files := map[string]string{"rdk/house-rules.yaml": rulesYAML, houseCopy: text}
	files[houseRecord] = recordOf(files, "house-rules", "https://github.com/acme/rdk-policies", "v1.2.0")
	return files
}

// An environment's topic is the deployment file's, or else that of the repository's own policy, or else a shared
// one's (DD-85). All that reads it gets a whole ARN, in the environment's region and partition.
func TestWhereAlarmsGo(t *testing.T) {
	const central = `{ topic: { default: on-call, dev: dev-alarms }, account: { default: "555555555555" } }`
	with := func(all ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, files := range all {
			maps.Copy(out, files)
		}
		return out
	}
	shared := sharing(placeYAML("alarms", "on-call", central))
	own := map[string]string{"rdk/ours.yaml": placeYAML("ours", "team", "{ topic: { default: team } }")}
	quiet := map[string]string{"rdk/quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: d\nsend: { default: true, dev: false }\n"}
	onlyProd := map[string]string{"rdk/ours.yaml": strings.Replace(own["rdk/ours.yaml"], "place: { default:", "place: { prod:", 1)}
	const named = `region: ap-southeast-2, alarm_topic: "arn:aws:sns:ap-southeast-2:333333333333:mine"`
	for name, c := range map[string]struct {
		files             map[string]string
		dev, prod         string // the deployment file's
		wantDev, wantProd string
	}{
		"a shared place":                          {shared, sydney, sydney, "arn:aws:sns:ap-southeast-2:555555555555:dev-alarms", "arn:aws:sns:ap-southeast-2:555555555555:on-call"},
		"the environment's own account":           {own, sydney, sydney, "arn:aws:sns:ap-southeast-2:111111111111:team", "arn:aws:sns:ap-southeast-2:222222222222:team"},
		"its region":                              {shared, "region: us-gov-west-1", "region: eu-west-1", "arn:aws-us-gov:sns:us-gov-west-1:555555555555:dev-alarms", "arn:aws:sns:eu-west-1:555555555555:on-call"},
		"own before shared, with its own account": {with(shared, own), sydney, sydney, "arn:aws:sns:ap-southeast-2:111111111111:team", "arn:aws:sns:ap-southeast-2:222222222222:team"},
		"own for one type":                        {with(shared, onlyProd), sydney, sydney, "arn:aws:sns:ap-southeast-2:555555555555:dev-alarms", "arn:aws:sns:ap-southeast-2:222222222222:team"},
		"the deployment file before both":         {with(shared, own), named, sydney, "arn:aws:sns:ap-southeast-2:333333333333:mine", "arn:aws:sns:ap-southeast-2:222222222222:team"},
		"one that sends nothing":                  {with(shared, quiet), sydney, sydney, "", "arn:aws:sns:ap-southeast-2:555555555555:on-call"},
		"nothing that has alarms yet": {with(own, map[string]string{"rdk/spending.yaml": "kind: s3-bucket\nname: spending\ndescription: d\n", "rdk/enrich.yaml": "kind: s3-bucket\nname: enrich\ndescription: d\n"}),
			sydney, sydney, "arn:aws:sns:ap-southeast-2:111111111111:team", "arn:aws:sns:ap-southeast-2:222222222222:team"},
	} {
		t.Run(name, func(t *testing.T) {
			files := alarmFiles(c.files)
			files[oneDep] = depFile(map[string]string{"dev": "111111111111", "prod": "222222222222"}, map[string]string{"dev": c.dev, "prod": c.prod}, "")
			m := repoOf(t, files)
			if _, err := Run(m, "v"); err != nil {
				t.Fatal(err)
			}
			b, err := m.ReadFile(strings.Replace(strings.Replace(oneDep, "rdk/", "rdk-managed/", 1), ".yaml", ".json", 1))
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Environments map[string]struct {
					AlarmTopic      string            `json:"alarm_topic"`
					StackParameters map[string]string `json:"stack_parameters"`
				}
			}
			if err := json.Unmarshal(b, &out); err != nil {
				t.Fatal(err)
			}
			for env, want := range map[string]string{"dev": c.wantDev, "prod": c.wantProd} {
				if got := out.Environments[env]; got.AlarmTopic != want || got.StackParameters["AlarmTopic"] != want {
					t.Errorf("%s: %+v, want %q", env, got, want)
				}
			}
		})
	}
}

func TestPlacesThatAreWrong(t *testing.T) {
	const ours = "rdk/ours.yaml"
	place := func(settings string) map[string]string {
		return map[string]string{ours: placeYAML("ours", "on-call", settings)}
	}
	clash := sharing(placeYAML("alarms", "on-call", "{ topic: { default: on-call } }"))
	clash[ours] = placeYAML("ours", "on-call", "{ topic: { default: mine } }")
	twoSources := sharing(placeYAML("alarms", "on-call", "{ topic: { default: on-call } }"))
	twoSources["rdk/more-rules.yaml"] = strings.Replace(rulesYAML, "house-rules", "more-rules", 1)
	twoSources["rdk-fetched/more-rules/a.yaml"] = placeYAML("a", "other", "{ topic: { default: other } }")
	twoSources["rdk-fetched/more-rules/record.json"] = recordOf(twoSources, "more-rules", "https://github.com/acme/rdk-policies", "v1.2.0")
	for name, c := range map[string]struct {
		files             map[string]string
		code, field, says string
	}{
		"a place that no policy has": {map[string]string{ours: strings.Replace(placeYAML("ours", "on-call", "{ topic: { default: on-call } }"), "place: { default: on-call", "place: { default: onn-call", 1)},
			diag.CodePolicyEntryUnknown, "defaults.place.default", "the only choice for place is on-call. Or define it under places"},
		"and there are none": {map[string]string{ours: "kind: policy/alarms\nname: ours\ndescription: d\ndefaults: { place: { default: on-call } }\n"},
			diag.CodePolicyEntryUnknown, "defaults.place.default", "define it under places"},
		"a topic for some types":      {place("{ topic: { prod: on-call } }"), diag.CodePolicyEntryIncomplete, "places.on-call.topic", "add dev"},
		"an account for some types":   {place(`{ topic: { default: on-call }, account: { prod: "555555555555" } }`), diag.CodePolicyEntryIncomplete, "places.on-call.account", "add dev"},
		"no topic":                    {place(`{ account: { default: "555555555555" } }`), diag.CodeMissingField, "places.on-call.topic", "topic"},
		"an ARN":                      {place(`{ topic: { default: "arn:aws:sns:ap-southeast-2:555555555555:on-call" } }`), diag.CodeFieldBadFormat, "places.on-call.topic.default", "and not its ARN"},
		"a FIFO topic":                {place("{ topic: { default: on-call.fifo } }"), diag.CodeFieldBadFormat, "places.on-call.topic.default", "FIFO"},
		"an account without quotes":   {place("{ topic: { default: on-call }, account: { default: 555555555555 } }"), diag.CodeFieldNotString, "places.on-call.account.default", `"111111111111"`},
		"a name that a source has":    {clash, diag.CodePolicyEntryDuplicate, "places.on-call", "cannot take the place of a shared one"},
		"two sources, and no own one": {twoSources, diag.CodeDefaultDuplicate, "defaults.place", "say in a policy of this repository's own"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, alarmFiles(c.files)), "v")
			ds := diagsOf(err)
			if len(ds) != 1 || ds[0].Code != c.code || ds[0].Field != c.field || !strings.Contains(ds[0].Summary+" "+ds[0].Hint, c.says) {
				t.Errorf("%+v", ds)
			}
		})
	}
}
