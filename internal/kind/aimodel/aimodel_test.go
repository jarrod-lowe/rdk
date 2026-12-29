package aimodel

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	rerank = "cohere.rerank-v3-5:0"
	haiku  = "au.anthropic.claude-haiku-4-5-20251001-v1:0"
)

func moduleFile(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(New().ModuleFS(), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheSourceOfAModel(t *testing.T) {
	for model, want := range map[string]source{
		rerank:                         foundationModel,
		"amazon.nova-lite-v1:0:24k":    foundationModel,
		"amazon.titan-embed-text-v2:0": foundationModel,
		"openai.gpt-oss-120b-1:0":      foundationModel,
		// A dot in a version is not one more part of a profile's ID.
		"deepseek.v3.2": foundationModel,
		"zai.glm-4.7":   foundationModel,
		// A provider that rdk has not heard of.
		"newcomer.some-model-v1:0":           foundationModel,
		"newcomer.v1.5":                      foundationModel,
		haiku:                                crossRegion,
		"global.anthropic.claude-sonnet-4-6": crossRegion,
		"us-gov.anthropic.claude-3-haiku-20240307-v1:0": crossRegion,
		"apac.amazon.nova-lite-v1:0":                    crossRegion,
		"us.deepseek.r1-v1:0":                           crossRegion,
		"eu.newcomer.some-model-v1.5:0":                 crossRegion,
	} {
		if !regexp.MustCompile(modelPattern).MatchString(model) {
			t.Errorf("%s does not have the shape of an ID", model)
		}
		if got, problem := sourceOf(model); got != want || problem != nil {
			t.Errorf("%s: source %v, want %v (%+v)", model, got, want, problem)
		}
	}
	for model, code := range map[string]string{
		"mx.anthropic.claude-haiku-4-5": diag.CodeModelSourceUnclear, // perhaps a new geography
		"africa.amazon.nova-lite-v1:0":  diag.CodeModelSourceUnclear,
		"mx.newcomer.model":             diag.CodeModelSourceUnclear,
		"mx.model":                      diag.CodeModelSourceUnclear,
		"au.claude-haiku-4-5":           diag.CodeFieldBadFormat, // no provider
	} {
		_, problem := sourceOf(model)
		if problem == nil || problem.Code != code || problem.Field != "model" || problem.Hint == "" {
			t.Errorf("%s: %+v, want %s", model, problem, code)
		}
		if _, err := New().ModuleCall(map[string]any{"name": "x", "description": "d", "model": model}); err == nil {
			t.Errorf("%s: the module was called", model)
		}
	}
	for _, g := range geographies {
		if slices.Contains(providers, g) {
			t.Errorf("%s is a geography and a provider", g)
		}
	}
}

func TestWhatIsNoModelID(t *testing.T) {
	f, _ := New().Schema().Field("model")
	for _, bad := range []string{
		"arn:aws:bedrock:us-west-2::foundation-model/cohere.rerank-v3-5:0", "foundation-model/cohere.rerank-v3-5:0",
		"cohere.*", "cohere.rerank-v3-5:?", "*", "${var.model}", "cohere.${x}", "cohere", "cohere.", ".rerank", "Cohere.rerank",
		"cohere.rerank v3", "cohere.rerank\n", "cohere.rerank:0:1:2", "cohere..rerank", `cohere.rerank"`,
	} {
		if regexp.MustCompile(f.Pattern).MatchString(bad) {
			t.Errorf("%q is taken", bad)
		}
	}
	r, _ := New().Schema().Field("region")
	for _, bad := range []string{"Sydney", "us", "us-west-2a", "*", "${var.region}", "us-west-2 ", ""} {
		if regexp.MustCompile(r.Pattern).MatchString(bad) {
			t.Errorf("the region %q is taken", bad)
		}
	}
}

func TestModuleCall(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{"name": "x", "description": "d", "model": rerank, "region": "us-west-2"})
	if err != nil || len(got) != 4 || got["cross_region"] != false || got["region"] != "us-west-2" || got["model"] != rerank || got["description"] != "d" {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ModuleCall(map[string]any{"name": "x", "description": "d", "model": haiku})
	if err != nil || len(got) != 3 || got["cross_region"] != true {
		t.Errorf("%v, %v", got, err)
	}
	variables := moduleFile(t, "variables.tf")
	for _, in := range append(New().NameInputs(), "description", "model", "cross_region", "region") {
		if !strings.Contains(variables, `variable "`+in+`"`) {
			t.Errorf("the module has no input %s", in)
		}
	}
}

// Another model has another name, as its profile is made while the old one is there.
func TestTheNameIsTheModels(t *testing.T) {
	env := naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"}
	suffixes := map[string]bool{}
	for _, model := range []string{rerank, haiku} {
		needs, err := New().NameNeeds(map[string]any{"model": model}, env)
		if err != nil {
			t.Fatal(err)
		}
		if len(needs) != 1 || needs[0].Input != New().NameInputs()[0] || needs[0].Shape.MaxLength != 64 {
			t.Errorf("%+v", needs)
		}
		if err := needs[0].Shape.Valid(); err != nil {
			t.Error(err)
		}
		if !regexp.MustCompile(`^-[0-9a-f]{8}$`).MatchString(needs[0].Suffix) {
			t.Errorf("suffix %q", needs[0].Suffix)
		}
		suffixes[needs[0].Suffix] = true
	}
	if len(suffixes) != 2 {
		t.Errorf("two models have the names %v", suffixes)
	}
}

func TestEffects(t *testing.T) {
	attrs := map[string]any{"name": "x", "model": rerank, "region": "us-west-2"}
	effects, err := New().Effects("x", attrs, nil, nil, []offer.Capability{offer.Principal})
	if err != nil || len(effects) != 1 {
		t.Fatalf("%+v, %v", effects, err)
	}
	d, ok := effects[0].Document()
	if !ok || d.Output != "policy" {
		t.Errorf("%+v", d)
	}
	// What rdk says of the policy is what the module puts in it.
	m := regexp.MustCompile(`(?m)^  actions = \[(.*)\]$`).FindStringSubmatch(moduleFile(t, "main.tf"))
	if m == nil || m[1] != `"`+strings.Join(d.Actions, `", "`)+`"` {
		t.Errorf("rdk says that the policy has %v, and the module has %v", d.Actions, m)
	}

	effects, err = New().Effects("x", attrs, nil, nil, []offer.Capability{offer.Principal, offer.KeyValue})
	if err != nil || len(effects) != 3 {
		t.Fatalf("%+v, %v", effects, err)
	}
	region, _ := effects[2].Pair()
	if n, known := region.ValueLength.Max(); region.Key != "region" || !known || n != len("us-west-2") {
		t.Errorf("%+v", region)
	}
	if big := policySize(map[string]any{"model": haiku}); big <= d.Size {
		t.Errorf("a cross-Region profile's policy is taken to be %d characters, and one model's %d", big, d.Size)
	}
}

func TestCatalogueItem(t *testing.T) {
	for model, want := range map[string][]schema.Fact{
		rerank: {{Name: "Model", Value: rerank, Code: true}, {Name: "Region", Value: "us-west-2", Code: true}},
		haiku:  {{Name: "Cross-Region profile", Value: haiku, Code: true}, {Name: "Region", Value: "each environment's own"}},
	} {
		attrs := map[string]any{"model": model}
		if model == rerank {
			attrs["region"] = "us-west-2"
		}
		if got := New().CatalogueItem(attrs); !slices.Equal(got, want) {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}
