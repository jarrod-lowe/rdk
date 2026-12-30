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
