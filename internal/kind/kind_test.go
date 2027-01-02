package kind

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestLookupConfig(t *testing.T) {
	k, ok := Lookup("config")
	if !ok {
		t.Fatal(`Lookup("config"): not found`)
	}
	if k.Name() != "config" {
		t.Errorf("Name() = %q, want config", k.Name())
	}
}

func TestLookupUnknown(t *testing.T) {
	if _, ok := Lookup("volcano"); ok {
		t.Error("Lookup(volcano): want not found")
	}
}

func TestConfigIsNotAResource(t *testing.T) {
	k, _ := Lookup("config")
	if _, ok := k.(Resource); ok {
		t.Error("config must implement Kind but not Resource (it produces no module)")
	}
}

func TestAllSortedAndDocumented(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("All() is empty")
	}
	names := make([]string, len(all))
	for i, k := range all {
		names[i] = k.Name()
		// DD-13: a kind without complete field docs is unfinished.
		s := k.Schema()
		if s.Description == "" {
			t.Errorf("%s: empty kind description", k.Name())
		}
		for _, p := range undocumented(k.Name(), s.Fields) {
			t.Error(p)
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("All() not sorted by name: %v", names)
	}
}

// undocumented lists every field lacking a description or an example,
// reaching nested object fields and list items (DD-13).
func undocumented(owner string, fields []schema.Field) []string {
	var out []string
	for _, f := range fields {
		path := owner + "." + f.Name
		if f.Description == "" {
			out = append(out, path+": empty field description (DD-13)")
		}
		if f.Example == "" {
			out = append(out, path+": empty field example (DD-13)")
		}
		out = append(out, undocumented(path, f.Fields)...)
		if f.Item != nil {
			item := *f.Item
			item.Name = "[item]"
			out = append(out, undocumented(path, []schema.Field{item})...)
		}
	}
	return out
}

func TestDocumentationCheckReachesNestedFields(t *testing.T) {
	got := undocumented("k", []schema.Field{
		{Name: "o", Description: "d", Example: "e", Fields: []schema.Field{{Name: "n", Description: "d"}}},
		{Name: "l", Description: "d", Example: "e", Item: &schema.Field{Description: "d"}},
	})
	if len(got) != 2 {
		t.Errorf("undocumented = %v, want the nested field and the list item", got)
	}
}

func TestBuildRegistryRejectsDuplicates(t *testing.T) {
	if _, err := buildRegistry(named("x"), named("x")); err == nil {
		t.Error("buildRegistry: want error on duplicate name")
	}
}

func TestBuildRegistryIndexesByName(t *testing.T) {
	reg, err := buildRegistry(named("a"), named("b"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg["a"]; !ok {
		t.Error(`buildRegistry: missing "a"`)
	}
	if len(reg) != 2 {
		t.Errorf("len = %d, want 2", len(reg))
	}
}

func TestValidateNilForRealRegistry(t *testing.T) {
	if err := Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for the real registry", err)
	}
}

func TestS3BucketIsAResource(t *testing.T) {
	k, ok := Lookup("s3-bucket")
	if !ok {
		t.Fatal(`Lookup("s3-bucket"): not found`)
	}
	if _, ok := k.(Resource); !ok {
		t.Error("s3-bucket must implement Resource")
	}
}

// named is a minimal Kind stub for registry tests.
type named string

func (n named) Name() string      { return string(n) }
func (named) Schema() schema.Kind { return schema.Kind{} }

func TestTheKindsThatGenerateCode(t *testing.T) {
	for _, k := range All() {
		_, isCodeGen := k.(CodeGen)
		if want := k.Name() == "lambda" || k.Name() == "dynamodb-table" || k.Name() == "deploy-tests" || k.Name() == "scheduled-tests" || k.Name() == "browser-tests" || k.Name() == "typescript"; isCodeGen != want {
			t.Errorf("%s implements CodeGen = %v, want %v", k.Name(), isCodeGen, want)
		}
		_, isCaller := k.(FunctionCaller)
		if want := k.Name() == "http-api" || k.Name() == "live-updates" || k.Name() == "queue" || k.Name() == "schedule" || k.Name() == "stepfunction"; isCaller != want {
			t.Errorf("%s implements FunctionCaller = %v, want %v", k.Name(), isCaller, want)
		}
	}
}

func TestEnvironmentIsAKindNotAResource(t *testing.T) {
	k, ok := Lookup("environment")
	if !ok {
		t.Fatal("environment is not registered")
	}
	if _, ok := k.(Resource); ok {
		t.Error("environment must not implement Resource: it has no module")
	}
	if _, ok := k.(Consumer); ok {
		t.Error("environment must not implement Consumer")
	}
	if _, ok := k.(Offerer); ok {
		t.Error("environment must not implement Offerer")
	}
}

func TestOnlyModulesAreNamed(t *testing.T) {
	for _, k := range All() {
		_, isNamed := k.(Named)
		if want := k.Name() == "ai-model" || k.Name() == "alarms" || k.Name() == "browser-tests" || k.Name() == "cdn" || k.Name() == "dashboard" || k.Name() == "deploy-tests" || k.Name() == "encryption-key" || k.Name() == "event-bus" || k.Name() == "http-api" || k.Name() == "lambda" || k.Name() == "live-updates" || k.Name() == "queue" || k.Name() == "s3-bucket" || k.Name() == "schedule" || k.Name() == "scheduled-tests" || k.Name() == "secret" || k.Name() == "stepfunction" || k.Name() == "dynamodb-table" || k.Name() == "terraform" || k.Name() == "user-pool" || k.Name() == "vector-bucket"; isNamed != want {
			t.Errorf("%s implements Named = %v, want %v", k.Name(), isNamed, want)
		}
	}
}

// The apply role may create a role only in the environment's path and with its
// permissions boundary, so every role in every kind's module has both, from the
// inputs the spine fills. A kind that gains a role and forgets would be refused
// by AWS, part of the way through a deploy.
func TestEveryRoleInAModuleHasThePathAndTheBoundary(t *testing.T) {
	role := regexp.MustCompile(`(?ms)^resource "aws_iam_role" "[^"]*" \{\n(.*?)^\}`)
	type module struct {
		name    string
		files   fs.FS
		creates bool
	}
	var modules []module
	for _, k := range All() {
		if r, ok := k.(Resource); ok {
			_, creates := k.(RoleCreator)
			modules = append(modules, module{k.Name(), r.ModuleFS(), creates})
		}
	}
	for _, h := range HelpersOf(All()) { // the spine gives each both
		modules = append(modules, module{h.Name, h.Module, true})
	}
	found := 0
	for _, k := range modules {
		var text strings.Builder
		if err := fs.WalkDir(k.files, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(k.files, p)
			text.Write(b)
			text.WriteString("\n")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		roles := role.FindAllStringSubmatch(text.String(), -1)
		if n := strings.Count(text.String(), `"aws_iam_role"`); n != len(roles) {
			t.Errorf("%s: %d mentions of aws_iam_role and %d resources this test can read", k.name, n, len(roles))
		}
		if k.creates != (len(roles) > 0) {
			t.Errorf("%s: RoleCreator is %v, and its module has %d roles", k.name, k.creates, len(roles))
		}
		for _, m := range roles {
			found++
			if !regexp.MustCompile(`(?m)^  path +?= var\.role_path$`).MatchString(m[1]) || !regexp.MustCompile(`(?m)^  permissions_boundary += .*:policy/\$\{var\.role_boundary_name\}"$`).MatchString(m[1]) {
				t.Errorf("%s has a role without the path or the boundary:\n%s", k.name, m[0])
			}
		}
		// Roles made some other way would escape the check above, and users,
		// groups and policies are nothing the apply role may create.
		for _, other := range []string{"aws_iam_user", "aws_iam_group", "aws_iam_policy\"", "aws_iam_instance_profile", "aws_iam_service_linked_role"} {
			if strings.Contains(text.String(), `resource "`+other) {
				t.Errorf("%s creates an %s, which the apply role may not", k.name, strings.Trim(other, `"`))
			}
		}
	}
	if found == 0 {
		t.Error("no kind's module has a role, so this tested nothing")
	}
}

// Every alarm in every kind's module sends to the topic that the spine gives, both when it goes off
// and when it is over, unless policy/alarms says that alarms do not send. And no numbers is no
// alarm, as AWS gives none for what is not used. But for set-aside messages and a stopped queue it
// changes nothing: they are still there, and it is still stopped, when SQS gives no numbers.
func TestEveryAlarmInAModuleSends(t *testing.T) {
	resource := regexp.MustCompile(`(?ms)^resource "aws_cloudwatch_metric_alarm" "([^"]*)" \{\n(.*?)^\}`)
	found := 0
	for _, k := range All() {
		r, ok := k.(Resource)
		if !ok {
			continue
		}
		files, err := fs.Glob(r.ModuleFS(), "*.tf")
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, name := range files {
			b, err := fs.ReadFile(r.ModuleFS(), name)
			if err != nil {
				t.Fatal(err)
			}
			text.Write(b)
		}
		alarms := resource.FindAllStringSubmatch(text.String(), -1)
		if n := strings.Count(text.String(), `resource "aws_cloudwatch_`); n-strings.Count(text.String(), `resource "aws_cloudwatch_log_`)-strings.Count(text.String(), `resource "aws_cloudwatch_dashboard"`) != len(alarms) {
			t.Errorf("%s has an alarm that this test cannot read", k.Name())
		}
		if _, makes := k.(Alarmer); makes != (len(alarms) > 0) {
			t.Errorf("%s: Alarmer is %v, and its module has %d alarms", k.Name(), makes, len(alarms))
		}
		for _, m := range alarms {
			found++
			body := strings.Join(strings.Fields(m[2]), " ")
			missing := "notBreaching"
			if m[1] == "set_aside" || m[1] == "unsent" || m[1] == "undelivered" || m[1] == "stopped" {
				missing = "ignore"
			}
			// Runs that stop have to be told of, and a new environment has had none yet (DD-82).
			counts := k.Name() == "scheduled-tests"
			if counts {
				missing = "missing"
			}
			// An environment has no topic if its alarms send nothing (DD-58).
			topic := "var." + InputAlarmTopic + ` == "" ? [] : [var.` + InputAlarmTopic + "]"
			for _, want := range []string{
				"actions_enabled = var." + InputAlarm + "." + AlarmSend + " ", "alarm_actions = " + topic, "ok_actions = " + topic,
				`treat_missing_data = "` + missing + `"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s: want %s in\n%s", k.Name(), want, m[0])
				}
			}
			// One that asks a function has no data when that does not answer, and would say nothing. Nor would
			// one that counts runs which passed, when there are none.
			if asks := strings.Contains(body, "LAMBDA(") || counts; asks != strings.Contains(body, "insufficient_data_actions = "+topic) {
				t.Errorf("%s: an alarm has to say when it has no data: %v, and no other alarm has to:\n%s", k.Name(), asks, m[0])
			}
		}
	}
	if found == 0 {
		t.Error("no kind's module has an alarm, so this tested nothing")
	}
}

// The numbers of the default policy are in the module and in the schema, which rdk explain and the
// documentation go by.
func TestTheDefaultPolicyForAlarmsIsTheModules(t *testing.T) {
	want := map[string]map[string]any{
		"queue":        {"set_aside": 1, "oldest_minutes": 15},
		"lambda":       {"errors": 1},
		"http-api":     {"errors": 1},
		"live-updates": {"errors": 5},
		"schedule":     {"errors": 1},
		"stepfunction": {"failed": 1},
		"cdn":          {"errors": 5},

		"scheduled-tests": {"failures_in_a_row": 2},
	}
	for _, k := range All() {
		f, has := k.Schema().Field("alarm_policy")
		for _, c := range k.Schema().CallFields {
			if c.Name == "alarm_policy" {
				f, has = c, true
			}
		}
		if has != (want[k.Name()] != nil) {
			t.Errorf("%s has alarm_policy: %v", k.Name(), has)
		}
		if !has {
			continue
		}
		b, err := fs.ReadFile(k.(Resource).ModuleFS(), "variables.tf")
		if err != nil {
			t.Fatal(err)
		}
		_, block, _ := strings.Cut(strings.Join(strings.Fields(string(b)), " "), `variable "alarm" { `)
		got := map[string]any{}
		for _, s := range f.Entry {
			got[s.Name] = s.RdkDefault
			if text := fmt.Sprintf("%s = optional(number, %v)", s.Name, s.RdkDefault); !strings.Contains(block, text) {
				t.Errorf("%s: the module does not have %s", k.Name(), text)
			}
			if s.Min == nil || *s.Min != 1 {
				t.Errorf("%s: %s could be less than 1, which is always an alarm", k.Name(), s.Name)
			}
		}
		if !reflect.DeepEqual(got, want[k.Name()]) {
			t.Errorf("%s: the default policy is %v, want %v", k.Name(), got, want[k.Name()])
		}
		if !strings.Contains(block, "send = optional(bool, true)") {
			t.Errorf("%s: alarms do not send by default", k.Name())
		}
	}
}

// What the default policy is for logs and traces (DD-90) is in the schema of the two policies, and in each module.
func TestTheDefaultPolicyForLogsAndTracesIsTheModules(t *testing.T) {
	check := func(name string, module fs.FS, levels, traces bool) {
		b, err := fs.ReadFile(module, "variables.tf")
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(b)), " ")
		want := map[string]bool{"keep_days = optional(number, 30)": true, `lowest_level = optional(string, "info")`: levels, "record = optional(bool, true)": traces}
		for line, has := range want {
			if strings.Contains(text, line) != has {
				t.Errorf("%s: the module has %q: %v, want %v", name, line, !has, has)
			}
		}
	}
	got := map[string]any{}
	for _, f := range append(policy.LogField().Entry, policy.TraceField().Entry...) {
		got[f.Name] = f.RdkDefault
	}
	if want := map[string]any{"keep_days": 30, "lowest_level": "info", "record": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("the default policies are %v, want %v", got, want)
	}
	recorders := 0
	for _, k := range All() {
		r, ok := k.(Recorder)
		if !ok {
			continue
		}
		recorders++
		has := r.Records(map[string]any{})
		check(k.Name(), r.ModuleFS(), has.Levels, has.Traces)
	}
	if recorders != 5 {
		t.Errorf("%d kinds have logs", recorders)
	}
	for _, h := range HelpersOf(All()) {
		check(h.Name, h.Module, false, false)
	}
}

// A kind says which policies it accepts, and each of those exists, about that kind.
func TestEveryPolicyThatAKindAcceptsExists(t *testing.T) {
	accepted := map[string]bool{}
	for _, k := range All() {
		g, ok := k.(Governed)
		if !ok {
			continue
		}
		for _, name := range g.Policies() {
			accepted[name] = true
			if _, ok := Lookup(name); !ok || name != policy.Prefix+k.Name() {
				t.Errorf("%s accepts %q, which exists: %v", k.Name(), name, ok)
			}
		}
	}
	accepted[policy.Alarms] = true             // about the alarms of every kind
	accepted[policy.Logs] = true               // about the logs of every kind
	accepted[policy.Traces] = true             // about the traces of every kind
	accepted[policy.Audit] = true              // about the pipeline of the project
	accepted[policy.DataClassification] = true // about the data of every kind
	accepted[policy.Rollout] = true            // about every deployment of functions
	accepted[policy.PullRequest] = true        // about the pipeline
	accepted[policy.Schemas] = true            // about the connections of every kind
	for _, k := range All() {
		if policy.Is(k.Name()) != accepted[k.Name()] {
			t.Errorf("%s is a policy, or is accepted, and not both", k.Name())
		}
	}
	if _, ok := Lookup("policy"); ok {
		t.Error("there is a plain policy")
	}
}

// A helper is a module beside those of the kinds, so it can have no kind's name. Its module takes what the
// spine gives it and no more, and says when it is ready.
func TestTheHelpersThatKindsNeed(t *testing.T) {
	helpers := HelpersOf(append(All(), All()...))
	if len(helpers) != 1 || helpers[0].Name != "cdn-numbers" || helpers[0].Call() != "rdk_cdn_numbers" {
		t.Fatalf("%+v", helpers)
	}
	for _, h := range helpers {
		if _, ok := Lookup(h.Name); ok {
			t.Errorf("%s is a kind too", h.Name)
		}
		if h.Does == "" {
			t.Errorf("%s does not say what it is for", h.Name)
		}
		needs, err := h.NameNeeds(naming.Environment{Name: "dev", Account: "a", Region: "ap-southeast-2"})
		if err != nil {
			t.Fatal(err)
		}
		var needed, given []string
		for _, n := range needs {
			needed = append(needed, n.Input)
			if n.Qualifier != h.Name {
				t.Errorf("%s: the %s has the qualifier %q", h.Name, n.Label, n.Qualifier)
			}
		}
		slices.Sort(needed)
		if !slices.Equal(needed, helper.NameInputs()) {
			t.Errorf("%v and %v", needed, helper.NameInputs())
		}
		given = append(needed, InputRolePath, InputRoleBoundaryName, InputClassification, schema.InputLogs)
		slices.Sort(given)
		var variables []string
		ready := false
		for _, b := range blocksOf(t, h.Module) {
			switch {
			case b.Type == "variable":
				variables = append(variables, b.Labels[0])
			case b.Type == "output" && b.Labels[0] == helper.Output:
				ready = b.Body.Attributes["depends_on"] != nil
			}
		}
		slices.Sort(variables)
		if !slices.Equal(variables, given) {
			t.Errorf("%s takes %v, and gets %v", h.Name, variables, given)
		}
		if !ready {
			t.Errorf("%s has no output %s that waits for what the function needs", h.Name, helper.Output)
		}
		if _, err := h.NameNeeds(naming.Environment{Name: "x"}); err == nil {
			t.Errorf("%s has names without an account", h.Name)
		}
	}
}

// Every kind says whether it handles data, and one that does has the field for its classification. A kind
// that forgets would otherwise keep data that nobody has to classify.
func TestEveryKindSaysWhetherItHandlesData(t *testing.T) {
	for _, k := range All() {
		for _, problem := range dataProblems(k.Schema()) {
			t.Error(problem)
		}
	}
	// What the design's table says.
	want := []string{"ai-model", "browser-tests", "cdn", "deploy-tests", "dynamodb-table", "event-bus", "external-api", "http-api",
		"lambda", "live-updates", "queue", "s3-bucket", "scheduled-tests", "secret", "stepfunction", "terraform", "user-pool", "vector-bucket"}
	var got []string
	for _, k := range All() {
		if k.Schema().Data == schema.HandlesData {
			got = append(got, k.Name())
			if _, ok := k.(Module); !ok {
				t.Errorf("%s handles data, and is no resource that could be named in an exception", k.Name())
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the kinds that handle data are %v, want %v", got, want)
	}
}

func dataProblems(k schema.Kind) []string {
	var out []string
	f, has := k.Field(schema.DataClassification)
	if k.Data == schema.DataNotSaid {
		out = append(out, k.Name+" does not say whether it handles data: set Data in its schema (DD-78)")
	}
	if has != (k.Data == schema.HandlesData) {
		out = append(out, fmt.Sprintf("%s has the field %s: %v, and handles data: %v", k.Name, schema.DataClassification, has, !has))
	}
	if has && !reflect.DeepEqual(f, schema.DataClassificationField()) {
		out = append(out, k.Name+" has a field of its own in the place of schema.DataClassificationField")
	}
	return out
}

func TestAKindThatDoesNotSayIsFound(t *testing.T) {
	field := []schema.Field{schema.DataClassificationField()}
	for _, tc := range []struct {
		kind schema.Kind
		want int
	}{
		{schema.Kind{}, 1},
		{schema.Kind{Fields: field}, 2},
		{schema.Kind{Data: schema.HandlesData}, 1},
		{schema.Kind{Data: schema.HandlesNoData, Fields: field}, 1},
		{schema.Kind{Data: schema.HandlesData, Fields: []schema.Field{{Name: schema.DataClassification}}}, 1},
		{schema.Kind{Data: schema.HandlesData, Fields: field}, 0},
		{schema.Kind{Data: schema.HandlesNoData}, 0},
	} {
		if got := dataProblems(tc.kind); len(got) != tc.want {
			t.Errorf("%+v: %v, want %d", tc.kind, got, tc.want)
		}
	}
}

// Data that goes along a field or a document, and not a connection, has to be compared too (DD-78). So a field that
// names something says whether that is another definition, and whether data goes there.
func TestEveryFieldThatNamesSomethingSaysWhatItLinks(t *testing.T) {
	for _, k := range All() {
		for _, problem := range linkProblems(k) {
			t.Error(problem)
		}
	}
	for _, f := range schema.DataStatementFields() {
		if f.Type == schema.IdentifierType && f.Link != schema.LinkNone {
			t.Errorf("%s names a classification", f.Name)
		}
	}
}

func linkProblems(k Kind) []string {
	var out []string
	carries := false
	var look func(path string, fields []schema.Field)
	look = func(path string, fields []schema.Field) {
		for _, f := range fields {
			at := path + f.Name
			ofPolicy := strings.HasSuffix(f.Name, "_policy") || f.Entry != nil || f.EntriesIn != ""
			known := f.Name == "name" || f.Name == schema.DataClassification || ofPolicy
			if f.Type == schema.IdentifierType && !known && f.Link == schema.LinkNotSaid {
				out = append(out, k.Name()+": "+at+" does not say whether it links to another definition, and whether data goes there: set Link (DD-78)")
			}
			carries = carries || f.Link == schema.LinkData
			look(at+".", f.Fields)
			if f.Item != nil {
				look(at+"[]", []schema.Field{*f.Item})
			}
		}
	}
	look("", k.Schema().Fields)
	_, links := k.(DataLinker)
	if carries && !links {
		out = append(out, k.Name()+" has a field that carries data, and is no DataLinker")
	}
	_, calls := k.(FunctionCaller)
	_, connects := k.(FunctionConnector)
	if calls && !connects && !links {
		out = append(out, k.Name()+" calls functions with no connection to them, and is no DataLinker")
	}
	return out
}

type fakeFields struct {
	named
	fields []schema.Field
}

func (f fakeFields) Schema() schema.Kind { return schema.Kind{Name: "fake", Fields: f.fields} }

func TestAFieldThatDoesNotSayWhatItLinksIsFound(t *testing.T) {
	other := schema.Field{Name: "other", Type: schema.IdentifierType}
	for name, tc := range map[string]struct {
		field schema.Field
		want  int
	}{
		"not said":        {other, 1},
		"in a list":       {schema.Field{Name: "others", Type: schema.ListType, Item: &schema.Field{Type: schema.IdentifierType}}, 1},
		"in a map":        {schema.Field{Name: "m", Type: schema.MapType, Item: &schema.Field{Type: schema.ObjectType, Fields: []schema.Field{other}}}, 1},
		"said":            {schema.Field{Name: "other", Type: schema.IdentifierType, Link: schema.LinkNoData}, 0},
		"data, unhandled": {schema.Field{Name: "other", Type: schema.IdentifierType, Link: schema.LinkData}, 1},
		"a policy's":      {schema.Field{Name: "size_policy", Type: schema.IdentifierType}, 0},
	} {
		if got := linkProblems(fakeFields{"fake", []schema.Field{tc.field}}); len(got) != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A login of tests carries what every API answers, unless a kind says that its calls are connections (DD-78).
func TestWhichTestsNameTheirCalls(t *testing.T) {
	var got []string
	for _, k := range All() {
		if _, ok := k.(CallNamer); ok {
			got = append(got, k.Name())
			if !slices.Contains(k.(CallNamer).TargetKinds(), "http-api") {
				t.Errorf("%s cannot connect to an API, so it cannot name a call", k.Name())
			}
		}
	}
	if !slices.Equal(got, []string{"deploy-tests", "scheduled-tests"}) {
		t.Errorf("%v name their calls", got)
	}
}

func TestWhichKindsKeepDataAndServeEveryone(t *testing.T) {
	var keep, serve []string
	for _, k := range All() {
		if k.Schema().KeepsData {
			keep = append(keep, k.Name())
		}
		if k.Schema().ServesEveryone {
			serve = append(serve, k.Name())
		}
	}
	if !slices.Equal(keep, []string{"dynamodb-table", "s3-bucket", "vector-bucket"}) || !slices.Equal(serve, []string{"cdn"}) {
		t.Errorf("%v keep data, and %v serve everyone", keep, serve)
	}
}
