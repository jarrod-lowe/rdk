package apply

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// theRules is the design's example of classifications.
const theRules = `kind: policy/data-classification
name: our-data
description: d
classifications:
  public: { description: Anyone may see it, regions: anywhere, may_be_public: true, can_become: [internal] }
  internal: { description: IDs and counts, regions: anywhere, can_become: [protected] }
  protected: { description: Mail, regions: [ap-southeast-2], encryption: aws-key, minimum_tls: "1.2", maximum_log_retention_days: 30 }
`

func TestTheDesignsExampleWithItsRules(t *testing.T) {
	definitions, files := mailLike()
	all := dataFiles(definitions)
	maps.Copy(all, files)
	all["rdk/our-data.yaml"], all["rdk/dev.yaml"] = theRules, devYAML
	if got, ds := foundIn(t, all); len(got) > 0 {
		t.Fatalf("%q\n%+v", got, ds)
	}
	// Its last row: a reranker that comes later.
	const reranker = "ai-model\ndata_classification: protected\nmodel: cohere.rerank-v3-5:0\nregion: us-west-2\n"
	definitions["reranker"] = reranker
	more := dataFiles(definitions)
	maps.Copy(more, files)
	more["rdk/our-data.yaml"], more["rdk/dev.yaml"] = theRules, devYAML
	if got, _ := foundIn(t, more); strings.Join(got, ",") != "outside-regions error reranker.yaml region" {
		t.Errorf("%q", got)
	}
	more["rdk/our-levels.yaml"] = "kind: policy/data-classification\nname: our-levels\ndescription: d\nexceptions:\n" +
		"  - { resource: reranker, finding: outside_regions, level: ignore, accepted_regions: [us-west-2], reason: No model of this sort runs in Australia }\n"
	if got, ds := foundIn(t, more); len(got) > 0 {
		t.Errorf("%q\n%+v", got, ds)
	}
}

// What a policy may say, through the whole of rdk apply.
func TestApplyWithTheRulesOfAClassification(t *testing.T) {
	rules := func(text string) map[string]string {
		return map[string]string{"rdk/our-data.yaml": strings.Replace(theRules, "regions: [ap-southeast-2], encryption: aws-key, minimum_tls: \"1.2\", maximum_log_retention_days: 30", text, 1), "rdk/dev.yaml": devYAML}
	}
	table := map[string]string{"rows": as("dynamodb-table", "protected", "connections: { events: [ { event: changed, on: [changed], reshape: { id: \"${new.PK}\" } } ] }\n"), "events": as("event-bus", "protected")}
	plain := map[string]string{"files": as("s3-bucket", "protected")}
	const field = " our-data.yaml classifications.protected."
	checkData(t, map[string]dataCase{
		"all of them":              {plain, rules("regions: [ap-southeast-2, ap-southeast-4], encryption: aws-key, minimum_tls: \"1.2\", maximum_log_retention_days: 400"), nil, nil},
		"a list is needed":         {plain, rules("encryption: aws-key"), []string{"missing-field error" + field + "regions"}, nil},
		"an empty list":            {plain, rules("regions: []"), []string{"empty-field error" + field + "regions"}, nil},
		"another word":             {plain, rules("regions: everywhere"), []string{"field-not-list error" + field + "regions"}, []string{"anywhere"}},
		"a place that is no code":  {plain, rules("regions: [Sydney]"), []string{"field-bad-format error" + field + "regions[0]"}, nil},
		"the word in a list":       {plain, rules("regions: [anywhere]"), []string{"field-bad-format error" + field + "regions[0]"}, nil},
		"a Region twice":           {plain, rules("regions: [ap-southeast-2, ap-southeast-2]"), []string{"list-duplicate error" + field + "regions[1]"}, nil},
		"a key of one's own":       {plain, rules("regions: anywhere, encryption: own-key"), []string{"encryption-too-weak error files.yaml encryption_key"}, []string{"which needs encryption: own-key (our-data.yaml), and it has a key of AWS's"}},
		"an old version of TLS":    {plain, rules("regions: anywhere, minimum_tls: \"1.1\""), []string{"field-not-in-choices error" + field + "minimum_tls"}, nil},
		"a version with no quotes": {plain, rules("regions: anywhere, minimum_tls: 1.2"), []string{"field-not-string error" + field + "minimum_tls"}, nil},
		"logs for no time":         {plain, rules("regions: anywhere, maximum_log_retention_days: 0"), []string{"int-out-of-range error" + field + "maximum_log_retention_days"}, nil},
		"the wrong Region":         {plain, rules("regions: [eu-west-1]"), []string{"outside-regions error files.yaml data_classification"}, []string{"ap-southeast-2 in dev, by " + demoDeploymentPath}},
		"what sends events":        {table, rules("regions: anywhere, maximum_log_retention_days: 14"), []string{"logs-kept-too-long error rows.yaml data_classification"}, nil},
		"traces for no time":       {plain, rules("regions: anywhere, maximum_trace_retention_days: 0"), []string{"int-out-of-range error" + field + "maximum_trace_retention_days"}, nil},
		"fewer traces than AWS's":  {map[string]string{"api": as("lambda", "protected")}, rules("regions: anywhere, maximum_trace_retention_days: 7"), []string{"traces-kept-too-long error api.yaml data_classification"}, []string{"AWS keeps for 30 days"}},
		"the same, for long":       {table, rules("regions: anywhere, maximum_log_retention_days: 30"), nil, nil},
	})
}

// What the modules get, which Terraform and AWS hold the Regions with.
func TestTheRegionsGoToTheModules(t *testing.T) {
	const profile = "model: au.anthropic.claude-haiku-4-5-20251001-v1:0\n"
	level := func(l, more string) map[string]string {
		return map[string]string{"rdk/levels.yaml": "kind: policy/data-classification\nname: levels\ndescription: d\nfindings: { outside_regions: " + l + " }\n" + more}
	}
	accept := func(name, l string) string {
		return "exceptions: [ { resource: " + name + ", finding: outside_regions, level: " + l + ", accepted_regions: [us-west-2], reason: Nothing else has this one thing } ]\n"
	}
	allDay := as("scheduled-tests", "protected", to("core", "calls: [listThreads]"))
	anAPI := func(rules string) map[string]string {
		out := dataFiles(map[string]string{"mail": as("lambda", "protected"), "core": as("http-api", "protected", "openapi: api/openapi.yaml\n")})
		out["api/openapi.yaml"], out["rdk/our-data.yaml"] = apiText, rules
		return out
	}
	for name, tc := range map[string]struct {
		definition string // called api
		more       map[string]string
		want       string // as JSON, or empty if the module gets none
	}{
		"a function":                       {as("lambda", "protected"), nil, `["ap-southeast-2"]`},
		"a function with data of anywhere": {as("lambda", "internal"), nil, ""},
		"where it is only a warning":       {as("lambda", "protected"), level("warning", ""), `["ap-southeast-2"]`}, // the limit follows the classification
		"where it is nothing":              {as("lambda", "protected"), level("ignore", ""), `["ap-southeast-2"]`},
		"a function with an exception":     {as("lambda", "protected"), level("error", accept("api", "ignore")), `["ap-southeast-2","us-west-2"]`},
		"and one that warns":               {as("lambda", "protected"), level("error", accept("api", "warning")), `["ap-southeast-2","us-west-2"]`},
		"a model in one Region":            {as("ai-model", "protected", "model: cohere.rerank-v3-5:0\nregion: ap-southeast-2\n"), nil, ""},
		"a model in several":               {as("ai-model", "protected", profile), nil, `{"accepted":[],"allowed":["ap-southeast-2"],"level":"error"}`},
		"the same with data of anywhere":   {as("ai-model", "internal", profile), nil, ""},
		"with a warning":                   {as("ai-model", "protected", profile), level("warning", ""), `{"accepted":[],"allowed":["ap-southeast-2"],"level":"warning"}`},
		"with nothing":                     {as("ai-model", "protected", profile), level("ignore", ""), ""},
		"with an exception":                {as("ai-model", "protected", profile), level("error", accept("api", "ignore")), `{"accepted":[],"allowed":["ap-southeast-2","us-west-2"],"level":"error"}`},
		"with one that warns":              {as("ai-model", "protected", profile), level("ignore", accept("api", "warning")), `{"accepted":["us-west-2"],"allowed":["ap-southeast-2"],"level":"ignore"}`},
		"another kind":                     {as("s3-bucket", "protected"), nil, ""},
		"tests that run all the time":      {allDay, anAPI(theRules), `["ap-southeast-2"]`},
		"those with data of anywhere":      {allDay, anAPI(strings.Replace(theRules, "regions: [ap-southeast-2]", "regions: anywhere", 1)), ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := dataFiles(map[string]string{"api": tc.definition})
			if !strings.HasPrefix(tc.definition, "lambda") {
				files["rdk/api.yaml"] = strings.Replace(files["rdk/api.yaml"], started, "", 1)
			}
			files["rdk/our-data.yaml"], files["rdk/dev.yaml"] = theRules, devYAML
			maps.Copy(files, tc.more)
			m := repoOf(t, files)
			if _, err := Run(m, "v"); err != nil {
				t.Fatal(err)
			}
			got, has := moduleInputs(t, m.ReadFile, "api")["regions"]
			if has != (tc.want != "") {
				t.Fatalf("it has %v", got)
			}
			if b, _ := json.Marshal(got); has && string(b) != tc.want {
				t.Errorf("got %s, want %s", b, tc.want)
			}
		})
	}
}

// The limit is one more policy of the definition's own role, so it counts there.
func TestTheLimitOnRegionsCountsInTheRole(t *testing.T) {
	t.Run("a function", func(t *testing.T) { limitCounts(t, lambdaYAMLNamed("fn"), nil) })
	t.Run("a step function", func(t *testing.T) {
		limitCounts(t, "kind: stepfunction\nname: fn\ndescription: d\nsteps: workflows/fn.yaml\n", map[string]string{"workflows/fn.yaml": `StartAt: One
States:
  One: { Type: Task, x-rdk-connection: one, Resource: "arn:aws:states:::dynamodb:getItem", Arguments: { TableName: a, Key: { PK: { S: b } } }, Next: Two }
  Two: { Type: Task, x-rdk-connection: two, Resource: "arn:aws:states:::dynamodb:getItem", Arguments: { TableName: a, Key: { PK: { S: b } } }, End: true }
`})
	})
}

func limitCounts(t *testing.T, definition string, more map[string]string) {
	t.Helper()
	apply := func(actions int, regions string) error {
		with := func(name string, n int) string {
			return strings.Replace(manyActions(name, n), "description: d\n", "description: d\ndata_classification: protected\n", 1)
		}
		// Two modules with the same actions, which take room once in the boundary and twice in the role.
		files := map[string]string{"go.mod": goModText, "rdk/one.yaml": with("one", actions), "rdk/two.yaml": with("two", 20),
			"rdk/fn.yaml":       definition + "data_classification: protected\nconnections:\n  one: [{ profile: x }]\n  two: [{ profile: x }]\n",
			"rdk/our-data.yaml": strings.Replace(theRules, "regions: [ap-southeast-2]", "regions: "+regions, 1), "rdk/dev.yaml": devYAML}
		maps.Copy(files, more)
		_, err := Run(repoOf(t, files), "v")
		return err
	}
	if err := apply(1, "anywhere"); err != nil {
		t.Fatal(err)
	}
	most := 0
	for n := 1; n < 38 && apply(n, "anywhere") == nil; n++ {
		most = n
	}
	if most == 0 || most == 37 { // more would not fit in the boundary
		t.Fatalf("the most actions that fit is %d", most)
	}
	var d *diag.Error
	err := apply(most, "[ap-southeast-2]")
	if !errors.As(err, &d) || d.Code != diag.CodePermissionsTooLarge || d.File != "fn.yaml" || !strings.Contains(d.Summary, "the Regions of its classification (") {
		t.Errorf("%d actions and the limit: %+v", most, err)
	}
	if err := apply(5, "[ap-southeast-2]"); err != nil {
		t.Error(err)
	}
}

// Shared classifications have the same rules, and a project cannot tell the two apart but by where the message says
// that they are from.
func TestTheRulesOfSharedClassifications(t *testing.T) {
	const classified = "data_classification: protected\n"
	shared := func(rules string) string {
		return "classifications: { protected: { description: Mail, " + rules + " } }\n"
	}
	for name, tc := range map[string]struct {
		shared, bucket string
		more           map[string]string
		code, says     string
	}{
		"fine":               {shared("regions: [ap-southeast-2], minimum_tls: \"1.2\""), classified, nil, "", ""},
		"the wrong Region":   {shared("regions: [eu-west-1]"), classified, nil, diag.CodeOutsideRegions, "may be only in eu-west-1 (rdk-fetched/house-rules/classes.yaml)"},
		"a level of its own": {shared("regions: [eu-west-1]") + "findings: { outside_regions: ignore }\n", classified, nil, "", ""},
		"the project's level": {shared("regions: [eu-west-1]") + "findings: { outside_regions: ignore }\n", classified,
			map[string]string{"rdk/mine.yaml": "kind: policy/data-classification\nname: mine\ndescription: d\nfindings: { outside_regions: error }\n"}, diag.CodeOutsideRegions, "eu-west-1"},
		"the project's exception": {shared("regions: [eu-west-1]"), classified,
			map[string]string{"rdk/mine.yaml": "kind: policy/data-classification\nname: mine\ndescription: d\nexceptions: [ { resource: photos, finding: outside_regions, level: ignore, accepted_regions: [ap-southeast-2], reason: It is there since before the rule } ]\n"}, "", ""},
		"an upgrade that loosens": {"classifications: { a: { description: d, regions: [ap-southeast-2], can_become: [protected] }, protected: { description: d, regions: anywhere } }\n", classified, nil, diag.CodeFetchedUnusable, "cannot loosen a rule: protected may be anywhere"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, classifiedFiles(tc.shared, tc.bucket, tc.more)), "v")
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantCodes(t, err, tc.code)
			if d := diagOf(t, err); !strings.Contains(d.Summary, tc.says) {
				t.Errorf("%q does not say %q", d.Summary, tc.says)
			}
		})
	}
}
