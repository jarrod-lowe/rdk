package kind

import (
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/zclconf/go-cty/cty"
)

// tellProblems is what is wrong with what a kind says of its definitions' data (DD-78). module is nil if it has none
// of rdk's.
func tellProblems(t *testing.T, name string, does schema.DataHandled, module fs.FS, holder bool) []string {
	t.Helper()
	var out []string
	if does.AtRest == "" {
		out = append(out, name+" does not say whether it stores data, and with whose key: set AtRest in DataHandled")
	}
	if len(does.Places) == 0 {
		out = append(out, name+" does not say where its data is: set Places in DataHandled")
	}
	if does.OldestTLS == "" {
		out = append(out, name+" does not say with which TLS someone gets at its data: set OldestTLS in DataHandled")
	}
	if (does.MorePlaces || does.CallsAWS) && !holder {
		out = append(out, name+" leaves Regions to its module, and gives it none: it needs RegionInputs")
	}
	if module == nil {
		return out
	}
	var made []string
	takes, traces := false, false
	blocks := blocksOf(t, module)
	locals := keyLocals(blocks)
	for _, b := range blocks {
		if b.Type == "resource" && stores(b) {
			switch does.AtRest {
			case schema.AtRestNothing:
				out = append(out, fmt.Sprintf("%s says that it stores nothing, and its module makes %s.%s: set AtRest in DataHandled", name, b.Labels[0], b.Labels[1]))
			case schema.AtRestAWSKey, schema.AtRestOwnKey:
				if !usesKey(b.Body, locals) {
					out = append(out, fmt.Sprintf("%s can have a key, and %s.%s of its module does not use var.%s", name, b.Labels[0], b.Labels[1], schema.EncryptionKey))
				}
			}
		}
		if b.Type == "resource" {
			for _, inner := range b.Body.Blocks {
				traces = traces || strings.HasPrefix(inner.Type, "tracing_config")
			}
		}
		switch {
		case b.Type == "variable" && b.Labels[0] == InputRegions:
			takes = true
			if b.Body.Attributes["default"] == nil {
				out = append(out, name+"'s module has to do without "+InputRegions+", in a project with no classifications")
			}
		case b.Type == "resource" && b.Labels[0] == "aws_cloudwatch_log_group":
			days, field := "", ""
			if a := b.Body.Attributes["retention_in_days"]; a != nil {
				if v, ds := a.Expr.Value(nil); !ds.HasErrors() && v.Type() == cty.Number {
					days = v.AsBigFloat().String()
				}
				if e, ok := a.Expr.(*hclsyntax.ScopeTraversalExpr); ok && len(e.Traversal) == 3 && refersTo(e, "var", schema.InputLogs) {
					field = schema.InputLogs + "." + e.Traversal[2].(hcl.TraverseAttr).Name
				}
			}
			if key, ok := attributeOf(b, "kms_key_id").(*hclsyntax.ScopeTraversalExpr); field != "" && (!ok || len(key.Traversal) != 3 || !refersTo(key, "var", schema.InputLogs) || key.Traversal[2].(hcl.TraverseAttr).Name != schema.InputRecordKey) {
				out = append(out, name+"'s log cannot have a key of the project's own: give it kms_key_id = var."+schema.InputLogs+"."+schema.InputRecordKey)
			}
			made = append(made, days+field)
		}
	}
	if traces != does.Traces {
		out = append(out, fmt.Sprintf("%s says that it has traces: %v, and its module makes them: %v", name, does.Traces, traces))
	}
	if takes != holder {
		out = append(out, fmt.Sprintf("%s has RegionInputs: %v, and its module takes %s: %v", name, holder, InputRegions, takes))
	}
	var said []string
	for _, l := range does.Logs {
		if l.Field != "" {
			said = append(said, l.Field)
		} else {
			said = append(said, fmt.Sprint(l.Days))
		}
		if l.Name == "" || l.Days < 1 {
			out = append(out, fmt.Sprintf("%s has a log with no name, or for no time: %+v", name, l))
		}
	}
	if slices.Sort(said); !slices.Equal(said, slices.Sorted(slices.Values(made))) {
		out = append(out, fmt.Sprintf("%s says that it has logs for %v, and its module makes some for %v: say so in DataHandled", name, said, made))
	}
	return out
}

func attributeOf(b *hclsyntax.Block, name string) hclsyntax.Expression {
	if a := b.Body.Attributes[name]; a != nil {
		return a.Expr
	}
	return nil
}

// keepers are the resources that keep the project's data, and that encrypt it themselves. A bucket is not one here, as a
// resource beside it says with which key.
var keepers = []string{"aws_cognito_user_pool", "aws_dynamodb_table", "aws_eventbridgev2_event_bus", "aws_s3_bucket_server_side_encryption_configuration",
	"aws_s3vectors_vector_bucket", "aws_secretsmanager_secret", "aws_sfn_state_machine", "aws_sqs_queue"}

func stores(b *hclsyntax.Block) bool {
	if b.Labels[0] == cloudControl {
		v, _ := b.Body.Attributes["type_name"].Expr.Value(nil)
		return v.AsString() == "AWS::Cognito::UserPool"
	}
	return slices.Contains(keepers, b.Labels[0])
}

// usesKey reports whether a resource gets the key that the definition names, in itself, in a block of its own or through one of
// the locals given.
func usesKey(n hclsyntax.Node, locals []string) bool {
	found := false
	_ = hclsyntax.VisitAll(n, func(n hclsyntax.Node) hcl.Diagnostics {
		if e, ok := n.(*hclsyntax.ScopeTraversalExpr); ok {
			found = found || refersTo(e, "var", schema.EncryptionKey) || slices.ContainsFunc(locals, func(l string) bool { return refersTo(e, "local", l) })
		}
		return nil
	})
	return found
}

// keyLocals lists the locals of a module that are the key. A file that two kinds share has it in one, as not each can have a key.
func keyLocals(blocks hclsyntax.Blocks) []string {
	var out []string
	for _, b := range blocks {
		if b.Type == "locals" {
			for name, a := range b.Body.Attributes {
				if usesKey(a.Expr, nil) {
					out = append(out, name)
				}
			}
		}
	}
	return out
}

// A kind can take a key if it says so, has the field, and gives the key to its module and to those who connect.
func TestEveryKindThatCanHaveAKeySaysSo(t *testing.T) {
	found := 0
	for _, k := range All() {
		teller, tells := k.(DataTeller)
		_, user := k.(KeyUser)
		field := slices.ContainsFunc(k.Schema().Fields, func(f schema.Field) bool { return f.Name == schema.EncryptionKey })
		if !tells {
			if user || field {
				t.Errorf("%s can have a key, and no data", k.Name())
			}
			continue
		}
		without := teller.DataHandled(map[string]any{}, schema.DataIn{}).AtRest
		with := teller.DataHandled(map[string]any{schema.EncryptionKey: "ours"}, schema.DataIn{}).AtRest
		if can := without == schema.AtRestAWSKey && with == schema.AtRestOwnKey; can != user || can != field || !can && without != with {
			t.Errorf("%s says %q without a key and %q with one, has the field: %v, and has KeyGrants: %v", k.Name(), without, with, field, user)
		}
		if !user {
			continue
		}
		found++
		attrs := map[string]any{"name": "x", schema.EncryptionKey: "ours"}
		if refs := k.(Referrer).References(attrs); !slices.ContainsFunc(refs, func(r offer.Reference) bool {
			return r.Field == schema.EncryptionKey && r.Resource == "ours" && r.Kind == "encryption-key" && r.Carries == offer.CarriesNoData
		}) {
			t.Errorf("%s does not refer to its key: %+v", k.Name(), refs)
		}
		// A bus reads what it has with the new key alone, as AWS encrypts the bus's own key again (DD-84).
		old := slices.ContainsFunc(k.Schema().Fields, func(f schema.Field) bool { return f.Name == schema.OldEncryptionKeys })
		if want := k.Name() != "event-bus"; old != want {
			t.Errorf("%s has %s: %v, want %v", k.Name(), schema.OldEncryptionKeys, old, want)
		}
		if old {
			with := map[string]any{"name": "x", schema.OldEncryptionKeys: []string{"ours"}}
			inputs, err := k.(Resource).ModuleCall(with)
			if got := fmt.Sprint(inputs[schema.OldEncryptionKeys]); err != nil || got != "map[ours:${module.ours.arn}]" {
				t.Errorf("%s gives its module the old keys %s: %v", k.Name(), got, err)
			}
			if how := teller.DataHandled(with, schema.DataIn{}).AtRest; how != schema.AtRestAWSKey {
				t.Errorf("%s says %q with only an old key", k.Name(), how)
			}
			if refs := k.(Referrer).References(with); len(refs) != 1 || refs[0].Field != schema.OldEncryptionKeys+"[0]" || refs[0].Carries != offer.CarriesNoData {
				t.Errorf("%s does not refer to its old key: %+v", k.Name(), refs)
			}
		}
		inputs, err := k.(Resource).ModuleCall(attrs)
		if key, ok := inputs[schema.EncryptionKey].(map[string]any); err != nil || !ok || !strings.HasPrefix(fmt.Sprint(key["arn"]), "${module.ours.arn") {
			t.Errorf("%s does not give its module the key: %v, %v", k.Name(), inputs, err)
		}
		if inputs, _ := k.(Resource).ModuleCall(map[string]any{"name": "x"}); inputs[schema.EncryptionKey] != nil {
			t.Errorf("%s has a key with none named: %v", k.Name(), inputs)
		}
	}
	if found != 4 {
		t.Errorf("%d kinds can have a key", found)
	}
}

// What connects to a store needs the use of its key. A function and the user's own Terraform take every statement that a
// connection gives. So does a step function (TestStepsThatUseAStoreWithAKey, TestStepsWithABusWithAKey). The others have a policy or a key's policy of
// their own, which has it: each has a test. A kind that can newly connect to such a store is for a person to look at.
func TestWhatConnectsToAStoreWithAKeyIsKnown(t *testing.T) {
	want := []string{"cdn to s3-bucket", "dynamodb-table to event-bus", "queue to event-bus", "schedule to queue", "stepfunction to dynamodb-table", "stepfunction to event-bus", "stepfunction to queue", "stepfunction to s3-bucket"}
	var got []string
	for _, k := range All() {
		to, ok := k.(interface{ TargetKinds() []string })
		if !ok {
			continue
		}
		for _, target := range to.TargetKinds() {
			for _, store := range All() {
				if _, user := store.(KeyUser); user && store.Name() == target {
					got = append(got, k.Name()+" to "+target)
				}
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("these connect to what can have a key: %q, and these are looked at: %q", got, want)
	}
}

// Every kind that handles data says where, over which TLS and with which logs. A kind that forgets would otherwise
// keep data in a place that nobody hears of.
func TestEveryKindSaysWhereItsDataIs(t *testing.T) {
	in := schema.DataIn{Settings: schema.Settings{Values: map[string]any{"logs.keep_days": 77, "traces.record": true}}}
	for _, k := range All() {
		teller, tells := k.(DataTeller)
		if handles := k.Schema().Data == schema.HandlesData; handles != tells {
			t.Errorf("%s handles data: %v, and has DataHandled: %v", k.Name(), handles, tells)
		}
		if !tells {
			continue
		}
		var module fs.FS
		if r, ok := k.(Resource); ok {
			module = r.ModuleFS()
		}
		_, holder := k.(RegionHolder)
		// With events that it sends, if it is a table, a model whose Regions AWS chooses, the sort of job that has a log, and
		// an API that tests call.
		attrs := map[string]any{"events sent": []events.Sent{{}}, "model": "au.anthropic.claude-haiku-4-5-20251001-v1:0", "type": "express", "calls apis": []string{"core"}}
		does := teller.DataHandled(attrs, in)
		for _, problem := range tellProblems(t, k.Name(), does, module, holder) {
			t.Error(problem)
		}
		// What has $logs and $traces is what has a log and traces that the two decide (DD-90).
		chosen := slices.ContainsFunc(does.Logs, func(l schema.DataLog) bool { return l.Field == "logs.keep_days" })
		has, recorder := RecordsOf(k, attrs)
		if has.Logs != chosen || has.Traces != does.Traces || recorder != (has.Logs || has.Traces) || recorder && !has.Traces && has.NoTraces == "" {
			t.Errorf("%s records %+v, and does %+v", k.Name(), has, does)
		}
		if without, _ := RecordsOf(k, map[string]any{}); recorder && !without.Logs && without.NoLogs == "" {
			t.Errorf("%s does not say why some have no log", k.Name())
		}
		if does := teller.DataHandled(attrs, schema.DataIn{Settings: schema.Settings{Values: map[string]any{"traces.record": false}}}); does.Traces {
			t.Errorf("%s has traces with none recorded", k.Name())
		}
		teller.DataHandled(map[string]any{}, schema.DataIn{}) // it may not need more: the README asks with no environment
	}
}

// What the test above is for.
func TestAKindThatSaysTooLittleIsFound(t *testing.T) {
	const log, regions = "resource \"aws_cloudwatch_log_group\" \"x\" {\n  retention_in_days = %s\n}\n", "variable \"regions\" {\n  default = null\n}\n"
	const aLog = "resource \"aws_cloudwatch_log_group\" \"x\" {\n  retention_in_days = %s\n  kms_key_id = %s\n}\n"
	const queue = "resource \"aws_sqs_queue\" \"x\" {\n  kms_master_key_id = %s\n}\n"
	fine := schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}
	keeps := func(how schema.AtRest) schema.DataHandled { d := fine; d.AtRest = how; return d }
	with := func(logs ...schema.DataLog) schema.DataHandled { d := fine; d.Logs = logs; return d }
	more := func() schema.DataHandled { d := fine; d.MorePlaces = true; return d }
	for name, tc := range map[string]struct {
		does   schema.DataHandled
		tf     string
		holder bool
		want   string
	}{
		"fine":                         {fine, "", false, ""},
		"no place":                     {schema.DataHandled{OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}, "", false, "where its data is"},
		"no TLS":                       {schema.DataHandled{Places: fine.Places, AtRest: schema.AtRestNothing}, "", false, "which TLS"},
		"no word on what it stores":    {keeps(""), "", false, "whether it stores data"},
		"a store that says nothing":    {fine, fmt.Sprintf(queue, "null"), false, "makes aws_sqs_queue.x"},
		"a store that has AWS's key":   {keeps(schema.AtRestOnlyAWSKey), fmt.Sprintf(queue, "null"), false, ""},
		"a store that forgets its key": {keeps(schema.AtRestAWSKey), fmt.Sprintf(queue, "null"), false, "does not use var.encryption_key"},
		"a store that uses its key":    {keeps(schema.AtRestAWSKey), fmt.Sprintf(queue, "try(var.encryption_key.arn, null)"), false, ""},
		"a store that uses its local":  {keeps(schema.AtRestAWSKey), "locals {\n  keys = var.encryption_key[*].arn\n}\n" + fmt.Sprintf(queue, "one(local.keys)"), false, ""},
		"a local that is no key":       {keeps(schema.AtRestAWSKey), "locals {\n  keys = []\n}\n" + fmt.Sprintf(queue, "one(local.keys)"), false, "does not use var.encryption_key"},
		"a log that it does not say":   {fine, fmt.Sprintf(log, "30"), false, "makes some for [30]"},
		"another time":                 {with(schema.DataLog{Name: "a", Days: 7}), fmt.Sprintf(log, "30"), false, "logs for [7]"},
		"a log for ever":               {with(schema.DataLog{Name: "a", Days: 30}), "resource \"aws_cloudwatch_log_group\" \"x\" {}\n", false, "makes some for []"},
		"the same time":                {with(schema.DataLog{Name: "a", Days: 30}), fmt.Sprintf(log, "30"), false, ""},
		"a setting":                    {with(schema.DataLog{Name: "a", Days: 77, Field: "logs.keep_days"}), fmt.Sprintf(aLog, "var.logs.keep_days", "var.logs.encryption_key_arn"), false, ""},
		"a log that cannot have a key": {with(schema.DataLog{Name: "a", Days: 77, Field: "logs.keep_days"}), fmt.Sprintf(aLog, "var.logs.keep_days", "var.logs.key"), false, "give it kms_key_id = var.logs.encryption_key_arn"},
		"another setting":              {with(schema.DataLog{Name: "a", Days: 77, Field: "logs.keep_days"}), fmt.Sprintf(log, "var.logs.days"), false, "makes some for [logs.days]"},
		"traces that it does not say":  {fine, "resource \"aws_lambda_function\" \"x\" {\n  tracing_config {}\n}\n", false, "its module makes them: true"},
		"Regions that only AWS knows":  {more(), "", false, "needs RegionInputs"},
		"Regions, and the module":      {more(), regions, true, ""},
		"Regions, and not the module":  {more(), "", true, "takes regions: false"},
		"Regions that it cannot leave": {more(), "variable \"regions\" {}\n", true, "has to do without"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(tellProblems(t, "x", tc.does, fstest.MapFS{"main.tf": {Data: []byte(tc.tf)}}, tc.holder), "\n")
			if !strings.Contains(got, tc.want) || (got == "") != (tc.want == "") {
				t.Errorf("found %q, want %q", got, tc.want)
			}
		})
	}
}

// A Region is written in one way, wherever it is.
func TestTheRegionsOfAPolicyAreAsInADeploymentFile(t *testing.T) {
	pattern := regexp.MustCompile("(?m)regionPattern += (`.*`)$")
	first := ""
	for _, p := range []string{"../deployment/schema.go", "policy/classification.go", "aimodel/aimodel.go"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		found := pattern.FindStringSubmatch(string(b))
		if found == nil {
			t.Fatalf("%s has no regionPattern", p)
		}
		if first == "" {
			first = found[1]
		}
		if found[1] != first {
			t.Errorf("%s has %s, and another has %s", p, found[1], first)
		}
	}
}
