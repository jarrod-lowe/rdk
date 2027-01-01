package stepfunction

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/aimodel"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func waiting(name, function, answer, next string) string {
	return "  " + name + ":\n    Type: Task\n    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken\n    TimeoutSeconds: 60\n    x-rdk-function: " + function +
		"\n    x-rdk-input: Question\n    x-rdk-output: " + answer + "\n    " + next + "\n"
}

func read(typ, text string) (map[string]any, []diag.Diagnostic) {
	return New().WithDocument(map[string]any{"name": "close-account", "steps": "workflows/close.yaml", "type": typ}, []byte(text))
}

func TestStepsForWhichThereCannotBeCode(t *testing.T) {
	for name, tt := range map[string]struct{ steps, says string }{
		"two answers in one file": {waiting("Ask", "ask", "Answer", "Next: Again") + waiting("Again", "ask", "ANSWER", "End: true"), "answer_type.go"},
		"two methods of a name":   {waiting("Ask", "ask", "Answer", "Next: ask") + waiting("ask", "other", "Answer", "End: true"), "would both be Ask in Go"},
		"a type of the client's":  {waiting("Ask", "ask", "Starter", "End: true"), "has already"},
		"a step's name":           {waiting("1st", "ask", "Answer", "End: true"), "cannot be that of a method"},
	} {
		first := "Ask"
		if name == "a step's name" {
			first = "1st"
		}
		_, ds := read(standard, "StartAt: "+first+"\nStates:\n"+tt.steps)
		if len(ds) != 1 || ds[0].Code != diag.CodeStepsFunction || !strings.Contains(ds[0].Summary, tt.says) || ds[0].At == 0 || ds[0].File != "workflows/close.yaml" {
			t.Errorf("%s: %+v", name, ds)
		}
	}
	if _, ds := read(standard, "StartAt: Ask\nStates:\n"+waiting("Ask", "ask", "Answer", "Next: Again")+waiting("Again", "ask", "Answer", "End: true")); len(ds) > 0 {
		t.Errorf("one type for two answers: %+v", ds)
	}
	// A schema's type has no file in handlers/, so two of them, or one and a type, share none (DD-89).
	for _, again := range []string{"x-rdk-output-schema: other", "x-rdk-output: Answer"} {
		second := strings.Replace(waiting("Again", "ask", "Answer", "End: true"), "x-rdk-output: Answer", again, 1)
		first := strings.Replace(waiting("Ask", "ask", "Answer", "Next: Again"), "x-rdk-output: Answer", "x-rdk-output-schema: answer", 1)
		if _, ds := read(standard, "StartAt: Ask\nStates:\n"+first+second); len(ds) > 0 {
			t.Errorf("a schema, and %s: %+v", again, ds)
		}
	}
}

func TestWhatAConnectionGives(t *testing.T) {
	function := []offer.Capability{offer.Principal, offer.KeyValue}
	for name, tt := range map[string]struct {
		typ, profile string
		consumer     []offer.Capability
		want         string
	}{
		"start":           {standard, "start", function, "states:StartExecution on arn_by_name, state_machine_arn"},
		"start, express":  {express, "start", function, "states:StartExecution states:StartSyncExecution on arn_by_name, state_machine_arn"},
		"answer":          {standard, "answer", function, "states:SendTaskFailure states:SendTaskHeartbeat states:SendTaskSuccess on *"},
		"a schedule":      {standard, "", []offer.Capability{offer.Principal, offer.SendsMessage}, "states:StartExecution on arn"},
		"a module's role": {standard, "start", []offer.Capability{offer.Principal}, "states:StartExecution on arn_by_name"},
	} {
		effects, err := New().Effects("close-account", map[string]any{"type": tt.typ}, map[string]any{"profile": tt.profile}, []string{"acme-dev-close-account"}, tt.consumer)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		for _, e := range effects {
			if err := e.Valid(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if p, ok := e.Policy(); ok {
				on, _ := p.Resources[0].Literal()
				if out, _, ref := p.Resources[0].Ref(); ref {
					on = out
				}
				got = append(got, strings.Join(p.Actions, " ")+" on "+on)
			}
			if p, ok := e.Pair(); ok {
				got = append(got, p.Key)
			}
		}
		if strings.Join(got, ", ") != tt.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if _, err := New().Effects("x", nil, map[string]any{"profile": "read"}, nil, function); err == nil {
		t.Error("read is a profile")
	}
}

// An express job has 5 minutes, so rdk's own retries for one are others.
func TestTheRetriesOfAPolicyGoToTheModuleByFunction(t *testing.T) {
	attrs := New().WithConnections(map[string]any{"type": express}, []emit.Connected{{Target: "erase", Kind: lambda.Name, Settings: map[string]any{"retry_policy": "patient"}}})
	uses := New().EntryUses(attrs)
	if len(uses) != 1 || uses[0].Name != "patient" || uses[0].At != "connections.erase[0].retry_policy" || strings.Join(uses[0].To, "/") != "retries/erase" || uses[0].Field.Entry[0].RdkDefault != 1 {
		t.Errorf("%+v", uses)
	}
}

func TestNames(t *testing.T) {
	needs, err := New().NameNeeds(map[string]any{"name": "close", "type": standard}, naming.Environment{Name: "dev", Type: "dev", Account: "111111111111", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"name": 80, "role_name": 64, "log_group_name": 512, "failed_alarm_name": 255}
	for _, n := range needs {
		if n.Shape.MaxLength != want[n.Input] {
			t.Errorf("%+v", n)
		}
		delete(want, n.Input)
	}
	if len(want) > 0 {
		t.Errorf("no name for %v", want)
	}
}

// rdk explains the defaults, and Terraform applies them.
func TestTheModuleHasTheSameDefaults(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	line := func(typ string) string {
		w := waits(typ)
		return fmt.Sprintf("{ first = %v, times = %v, longest = %v, tries = %v }", w[0].RdkDefault, w[1].RdkDefault, w[2].RdkDefault, w[3].RdkDefault)
	}
	if want := "local.express ? " + line(express) + " : " + line(standard); !strings.Contains(string(b), want) {
		t.Errorf("the module has no %q", want)
	}
}

// What the table of actions says of the other kinds is what their connections give. So a profile that changes there
// cannot leave a wrong hint, or a step that AWS refuses.
func TestTheActionsAreThoseOfTheKinds(t *testing.T) {
	capabilities := New().Capabilities()
	for name, k := range directKinds {
		target := map[string]interface {
			Name() string
			Offer() offer.Offer
			Effects(string, map[string]any, map[string]any, []string, []offer.Capability) ([]offer.Effect, error)
		}{
			tableKind: dynamodbtable.New(), bucketKind: s3bucket.New(), queueKind: queue.New(), vectorKind: vectorbucket.New(), modelKind: aimodel.New(), busKind: eventbus.New(), Name: New(),
		}[name]
		if target == nil {
			if name != apiKind { // its policy needs a document: see internal/apply
				t.Errorf("%s is not tested", name)
			}
			continue
		}
		if target.Name() != name {
			t.Errorf("%s is called %s", name, target.Name())
		}
		profiles := []string{""}
		for _, f := range target.Offer().Settings {
			if f.Name == profileSetting {
				profiles = f.Choices
			}
		}
		for _, profile := range profiles {
			settings := map[string]any{profileSetting: profile}
			if name == busKind {
				settings = map[string]any{"event": "closed"}
			}
			effects, err := target.Effects("x", map[string]any{"type": standard, "model": "amazon.nova-lite-v1:0"}, settings, []string{"demo-dev-x"}, capabilities)
			if err != nil {
				t.Errorf("%s, %s: %v", name, profile, err)
				continue
			}
			var actions, values []string
			for _, e := range effects {
				if p, ok := e.Policy(); ok {
					actions = append(actions, p.Actions...)
				}
				if d, ok := e.Document(); ok {
					actions = append(actions, d.Actions...)
				}
				if p, ok := e.Pair(); ok {
					values = append(values, p.Key)
				}
			}
			for resource, u := range k.uses {
				if want := len(u.profiles) == 0 || slices.Contains(u.profiles, profile); slices.Contains(actions, u.action) != want {
					t.Errorf("%s: that the profile %q is for %s is %v here, and its policy has %v", name, profile, resource, want, actions)
				}
			}
			for _, f := range k.fill {
				if f.value != "" && !slices.Contains(values, f.value) && profile != profileAnswer {
					t.Errorf("%s, %s gives %v, and not %s", name, profile, values, f.value)
				}
			}
		}
	}
}

func TestTheActionOfAResource(t *testing.T) {
	for resource, want := range map[string]string{"sns:publish": "sns:Publish", "aws-sdk:bedrockruntime:converse": "bedrock:InvokeModel", "aws-sdk:sfn:describeExecution": "states:DescribeExecution", "apigateway:invoke": "execute-api:Invoke"} {
		if got := actionOf(resource); got != want {
			t.Errorf("%s: %s", resource, got)
		}
	}
}

// rdk explain shows the waits too, and it does not read the steps.
func TestTheWaitsOfStepsThatAreNotRead(t *testing.T) {
	attrs := New().WithConnections(map[string]any{"type": standard}, []emit.Connected{{Target: "notes", Kind: tableKind}})
	if uses := New().EntryUses(attrs); len(uses) != 1 || strings.Join(uses[0].To, "/") != "retries/direct_steps" {
		t.Errorf("%+v", uses)
	}
}

func TestHowAStepWithoutAFunctionTriesAgain(t *testing.T) {
	text := func(action string, waits, express bool) string {
		var out []string
		for _, e := range directRetries(asl.DirectRetries{Action: action, Waits: waits}, express) {
			entry, ok := e.(map[string]any)
			if !ok {
				out = append(out, fmt.Sprint(e))
				continue
			}
			errors := entry["ErrorEquals"].([]any)
			out = append(out, fmt.Sprintf("%v %d/%v %v", errors[0], len(errors), entry["MaxAttempts"], entry["IntervalSeconds"]))
		}
		return strings.Join(out, ", ")
	}
	for _, tt := range []struct {
		action         string
		waits, express bool
		want           string
	}{
		{"dynamodb:putItem", false, false, "DynamoDB.ConditionalCheckFailedException 2/0 <nil>, DynamoDB.ProvisionedThroughputExceededException 8/6 2, @rdk-retry@direct_steps@"},
		{"aws-sdk:dynamodb:query", false, true, "DynamoDb.ConditionalCheckFailedException 2/0 <nil>, DynamoDb.ProvisionedThroughputExceededException 8/3 1, @rdk-retry@direct_steps@"},
		// S3's "there already" has the same name as what S3 has for a moment, so it is tried again, and only soon.
		{"aws-sdk:s3:putObject", false, false, "S3.S3Exception 7/6 2, @rdk-retry@direct_steps@"},
		{"sqs:sendMessage", true, false, "States.HeartbeatTimeout 2/0 <nil>, SQS.InternalServerErrorException 6/6 2, @rdk-retry@direct_steps@"},
		{"apigateway:invoke", false, false, "ApiGateway.400 9/0 <nil>, ApiGateway.429 10/6 2, @rdk-retry@direct_steps@"},
		{"glue:startJobRun", true, false, "States.HeartbeatTimeout 2/0 <nil>, @rdk-retry@direct_steps@"},
		{"sns:publish", false, false, "@rdk-retry@direct_steps@"},
	} {
		if got := text(tt.action, tt.waits, tt.express); got != tt.want {
			t.Errorf("%s: %s", tt.action, got)
		}
	}
	for name, k := range directKinds {
		for action := range k.uses {
			if errorsOf[action[:strings.LastIndex(action, ":")]].prefix == "" {
				t.Errorf("%s: no errors are known for %s", name, action)
			}
		}
	}
}
