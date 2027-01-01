package policy

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var low = 128

// function is a kind with one of each sort of setting.
var function = schema.Kind{Name: "function", Fields: []schema.Field{
	{Name: "handler", Type: schema.StringType},
	{Name: "memory", Type: schema.IntType, Required: true, Sized: true, RdkDefault: 128, Min: &low, Example: "256"},
	{Name: "logs", Type: schema.IntType, RdkDefault: 30, IntChoices: []int{7, 30}, Example: "30"},
}}

func TestAPolicyIsAboutOneKind(t *testing.T) {
	k := New("policy/function", function)
	if k.Name() != "policy/function" || k.Schema().Name != "policy/function" || !Is(k.Name()) || Is("function") || Is("policy") {
		t.Errorf("the name is %q", k.Name())
	}
}

func TestOnlySizedSettingsCanBeInASize(t *testing.T) {
	sizes, ok := New("policy/function", function).Schema().Field("sizes")
	if !ok {
		t.Fatal("no sizes")
	}
	if len(sizes.Item.Fields) != 1 || sizes.Item.Fields[0].Name != "memory" || !sizes.Item.Fields[0].Required {
		t.Fatalf("the settings in a size are %+v", sizes.Item.Fields)
	}
	if value := sizes.Item.Fields[0].Item; value.Type != schema.IntType || value.Min == nil || *value.Min != low {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
	if _, ok := New("policy/plain", schema.Kind{Name: "plain", Fields: function.Fields[2:]}).Schema().Field("sizes"); ok {
		t.Error("a policy about a kind with no sizes has the block")
	}
}

func TestOnlySettingsWithAnRdkDefaultCanHaveADefault(t *testing.T) {
	defaults, _ := New("policy/function", function).Schema().Field("defaults")
	settings := defaults.Fields
	if len(settings) != 2 || settings[0].Name != "memory" || settings[1].Name != "logs" || settings[0].Required || settings[1].Required {
		t.Fatalf("the settings with defaults are %+v", settings)
	}
	if value := settings[1].Item; value.Type != schema.IntType || len(value.IntChoices) != 2 {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
}

func TestAPolicyThatSaysNothingIsRefused(t *testing.T) {
	validate := New("policy/function", function).Schema().Validate
	for name, attrs := range map[string]map[string]any{
		"nothing":    {},
		"no size":    {"sizes": map[string]any{}},
		"no default": {"defaults": map[string]any{}},
	} {
		if fe := validate(attrs); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "sizes" || fe.Summary != "the policy has no sizes and no defaults, so it says nothing" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for name, attrs := range map[string]map[string]any{
		"only sizes":    {"sizes": map[string]any{"large": map[string]any{}}},
		"only defaults": {"defaults": map[string]any{"memory": map[string]any{"prod": 256}}},
	} {
		if fe := validate(attrs); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// Beside others too, where it would otherwise be passed over in silence.
func TestADefaultWithNoValueIsRefused(t *testing.T) {
	validate := New("policy/function", function).Schema().Validate
	empty := map[string]any{}
	for name, settings := range map[string]map[string]any{
		"alone":          {"logs": empty},
		"beside another": {"logs": empty, "memory": map[string]any{"default": 256}},
	} {
		fe := validate(map[string]any{"defaults": settings})
		if fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "defaults.logs" || fe.Summary != `"defaults.logs" has no value` {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// bucket has fields that name an entry of a policy, and no sizes.
var bucket = schema.Kind{Name: "bucket", Fields: []schema.Field{
	{Name: "retention_policy", Type: schema.IdentifierType, Description: "d", Example: "keep", Entry: []schema.Field{
		{Name: "files", Type: schema.IntType, Words: []string{"never"}, RdkDefault: "never", Description: "d", Example: "90"},
		{Name: "versions", Type: schema.IntType, RdkDefault: 30, Description: "d", Example: "30"},
	}},
	{Name: "other", Type: schema.BoolType, Description: "d", Example: "true"},
}}

func TestAPolicyHasABlockForEachFieldThatNamesAnEntry(t *testing.T) {
	s := New("policy/bucket", bucket).Schema()
	block, ok := s.Field("retention")
	if !ok || block.Type != schema.MapType || len(block.Item.Fields) != 2 {
		t.Fatalf("%+v", block)
	}
	files := block.Item.Fields[0]
	if files.Required || files.Type != schema.MapType || files.Item.Type != schema.IntType || files.Item.RdkDefault != nil || len(files.Item.Words) != 1 {
		t.Errorf("a setting of an entry is %+v", files)
	}
	defaults, ok := s.Field("defaults")
	if !ok || len(defaults.Fields) != 1 || defaults.Fields[0].Name != "retention" || defaults.Fields[0].Item.Type != schema.IdentifierType || defaults.Fields[0].Item.Entry != nil {
		t.Errorf("defaults is %+v", defaults)
	}
	if _, ok := s.Field("sizes"); ok {
		t.Error("it has sizes, and nothing has a size")
	}
	if fe := s.Validate(map[string]any{}); fe == nil || fe.Summary != "the policy has no retention and no defaults, so it says nothing" {
		t.Errorf("%+v", fe)
	}
	empty := map[string]any{"retention": map[string]any{"keep": map[string]any{}}}
	if fe := s.Validate(empty); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "retention.keep" || fe.Summary != `"retention.keep" says nothing` {
		t.Errorf("%+v", fe)
	}
}

// What a connection to a kind asks for is in the policy about the kind too.
func TestAPolicyHasABlockForWhatAConnectionNames(t *testing.T) {
	bus := bucket
	bus.ConnectionFields = []schema.Field{{Name: "retry_policy", Type: schema.IdentifierType, EntriesIn: "retries", Description: "d", Example: "patient", Entry: []schema.Field{
		{Name: "minutes", Type: schema.IntType, RdkDefault: 5, Description: "d", Example: "5"},
	}}}
	s := New("policy/bucket", bus).Schema()
	if block, ok := s.Field("retries"); !ok || len(block.Item.Fields) != 1 || block.Item.Fields[0].Name != "minutes" ||
		block.Description != "What a connection to a bucket can ask for with retry_policy, by the names that you choose." {
		t.Errorf("%+v", block)
	}
	defaults, _ := s.Field("defaults")
	if len(defaults.Fields) != 2 || defaults.Fields[1].Name != "retry" {
		t.Errorf("defaults is %+v", defaults)
	}
	if fe := s.Validate(map[string]any{}); fe == nil || fe.Summary != "the policy has no retention, no retries and no defaults, so it says nothing" {
		t.Errorf("%+v", fe)
	}
}

// What a definition says in its connection to the function that it calls is in the policy about its own
// kind, before the rest.
func TestAPolicyHasABlockForWhatACallNames(t *testing.T) {
	caller := bucket
	caller.CallFields = []schema.Field{
		{Name: "retry_policy", Type: schema.IdentifierType, EntriesIn: "retries", Description: "d", Example: "patient", Entry: []schema.Field{
			{Name: "minutes", Type: schema.IntType, RdkDefault: 5, Description: "d", Example: "5"},
		}},
		{Name: "most", Type: schema.IntType, RdkDefault: 5, Description: "d", Example: "5"},
		{Name: "message", Type: schema.TypeRefType, Required: true, Description: "d", Example: "{ type: Job }"},
	}
	s := New("policy/bucket", caller).Schema()
	if block, ok := s.Field("retries"); !ok || block.Description != "What a bucket's connection to its function can ask for with retry_policy, by the names that you choose." {
		t.Errorf("%+v", block)
	}
	var names []string
	defaults, _ := s.Field("defaults")
	for _, f := range defaults.Fields {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, " "); got != "retry most retention" {
		t.Errorf("the defaults are for %s", got)
	}
}

// A kind may have settings for one block only, and the message still reads as a sentence.
func TestAPolicyWithOneBlockThatSaysNothing(t *testing.T) {
	fe := New("policy/plain", schema.Kind{Name: "plain", Fields: function.Fields[2:]}).Schema().Validate(map[string]any{})
	if fe == nil || fe.Summary != "the policy has no defaults, so it says nothing" {
		t.Errorf("got %+v", fe)
	}
}

// A setting that counts only beside a value of another one is checked where the environments
// are known, and an example of one that would do nothing is no example.
func TestASettingThatDoesNotAlwaysCount(t *testing.T) {
	table := schema.Kind{Name: "table", Fields: []schema.Field{
		{Name: "capacity_policy", Type: schema.IdentifierType, Description: "d", Example: "small", Entry: []schema.Field{
			{Name: "mode", Type: schema.StringType, Choices: []string{"a", "b"}, RdkDefault: "a", Description: "d", Example: "a"},
			{Name: "top", Type: schema.IntType, RdkDefault: 5, When: &schema.When{Setting: "mode", Is: "a"}, Description: "d", Example: "9"},
			{Name: "level", Type: schema.IntType, Required: true, When: &schema.When{Setting: "mode", Is: "b"}, Description: "d", Example: "7"},
		}},
	}}
	block, _ := New("policy/table", table).Schema().Field("capacity")
	if want := "{ mode: { default: a }, top: { default: 9 } }"; block.Item.Example != want {
		t.Errorf("the example is %s, want %s", block.Item.Example, want)
	}
	table.Fields[0].Entry[1].When = &schema.When{Setting: "mode", Not: "b"}
	table.Fields[0].Entry[2].When = &schema.When{Setting: "mode", Not: "c"}
	other, _ := New("policy/table", table).Schema().Field("capacity")
	if want := "{ mode: { default: a }, top: { default: 9 }, level: { default: 7 } }"; other.Item.Example != want {
		t.Errorf("the example is %s, want %s", other.Item.Example, want)
	}
	if len(block.Item.Fields) != 3 || block.Item.Fields[2].Required || block.Item.Fields[2].Item.When != nil {
		t.Errorf("%+v", block.Item.Fields)
	}
}

// A setting for the whole project is at the top, by type of environment, with the kind's own rules for its values.
func TestASettingForTheWholeProject(t *testing.T) {
	least := 2
	k := New("policy/function", schema.Kind{Name: "function", ForAll: []schema.Field{{Name: "kept", Type: schema.IntType, Min: &least, RdkDefault: 10, Example: "10", Description: "How many."}}}).Schema()
	kept, ok := k.Field("kept")
	if !ok || kept.Type != schema.MapType || kept.Required || kept.Item.Type != schema.IntType || *kept.Item.Min != 2 || kept.Item.RdkDefault != nil || !strings.HasPrefix(kept.Description, "How many. ") {
		t.Fatalf("%+v", kept)
	}
	if fe := k.Validate(map[string]any{"kept": map[string]any{"prod": 20}}); fe != nil {
		t.Errorf("%+v", fe)
	}
	if fe := k.Validate(map[string]any{"kept": map[string]any{}}); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "kept" {
		t.Errorf("no value: %+v", fe)
	}
	if fe := k.Validate(map[string]any{}); fe == nil || !strings.Contains(fe.Summary, "no kept") {
		t.Errorf("nothing: %+v", fe)
	}
}
