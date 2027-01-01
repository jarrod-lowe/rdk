package offer

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

func targetRef(o, s string) string   { return "${module.fn." + o + "}" + s }
func consumerRef(o, s string) string { return "${module.cron." + o + "}" + s }

func goodPermission() ServicePermission {
	return ServicePermission{Output: "function_arn", Action: "lambda:InvokeFunction", Service: "events.amazonaws.com", Source: RefTo("rule_arn", ""), First: true}
}

func TestPermissionNeedsTheServiceCapability(t *testing.T) {
	if got := Permission(goodPermission()).Needs(); got != Service {
		t.Errorf("Needs = %q, want %q", got, Service)
	}
	if err := Service.Valid(); err != nil {
		t.Error(err)
	}
}

func TestPermissionRendersItsSourceFromTheConsumer(t *testing.T) {
	p := goodPermission()
	p.Source, p.SourceAccount = RefTo("execution_arn", "/*/*"), true
	r, err := Permission(p).RenderWith(targetRef, consumerRef)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := r.Permission()
	want := RenderedPermission{Output: "function_arn", TargetARN: "${module.fn.function_arn}", Action: "lambda:InvokeFunction", Service: "events.amazonaws.com",
		Source: "${module.cron.execution_arn}/*/*", SourceAccount: true, First: true}
	if !ok || got != want {
		t.Errorf("rendered = %+v (%v), want %+v", got, ok, want)
	}
	if err := r.Valid(); err != nil {
		t.Error(err)
	}
	if _, isPolicy := r.Policy(); isPolicy {
		t.Error("also a policy")
	}
	if _, isPair := r.Pair(); isPair {
		t.Error("also a pair")
	}
}

// Without the consumer's side the source cannot be written, and guessing the
// target's would grant the wrong thing.
func TestPermissionCannotRenderWithoutTheConsumer(t *testing.T) {
	if _, err := Permission(goodPermission()).Render(targetRef); err == nil {
		t.Error("rendered with no consumer")
	}
}

func TestInvalidPermissions(t *testing.T) {
	for name, change := range map[string]func(*ServicePermission){
		"no output":      func(p *ServicePermission) { p.Output = "" },
		"no service":     func(p *ServicePermission) { p.Service = "" },
		"no action":      func(p *ServicePermission) { p.Action = "" },
		"literal source": func(p *ServicePermission) { p.Source = Literal("arn:aws:s3:::x") },
		"no source":      func(p *ServicePermission) { p.Source = Value{} },
	} {
		p := goodPermission()
		change(&p)
		if err := Permission(p).Valid(); err == nil {
			t.Errorf("%s: valid", name)
		}
	}
}

func TestRenderedKeepsItsSourceAndTakesAKey(t *testing.T) {
	pol, err := Policy("Allow", []string{"s3:GetObject"}, []Value{RefTo("arn", "")}).Render(targetRef)
	if err != nil {
		t.Fatal(err)
	}
	if got := pol.WithSource("photos").Source(); got != "photos" {
		t.Errorf("policy source = %q", got)
	}
	pair, err := Pair("bucket_name", RefTo("name", ""), Exactly(3)).Render(targetRef)
	if err != nil {
		t.Fatal(err)
	}
	renamed := pair.WithSource("photos").WithKey("PHOTOS_BUCKET_NAME")
	if p, _ := renamed.Pair(); p.Key != "PHOTOS_BUCKET_NAME" || p.Source != "photos" || renamed.Source() != "photos" {
		t.Errorf("renamed = %+v", p)
	}
	if p, _ := pair.Pair(); p.Key != "bucket_name" {
		t.Error("WithKey changed the original")
	}
}

// description is reserved on every connection entry, for the author's own words
// about why the connection exists, so no offer may take the name.
func TestOfferMayNotHaveASettingCalledDescription(t *testing.T) {
	for _, name := range []string{"description", "data_classification", "classification_reason", "classification_lowered_from"} {
		err := Offer{Description: "d", Settings: []schema.Field{{Name: name, Description: "d", Example: "e"}}}.Validate()
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestEdgeValid(t *testing.T) {
	if err := (Edge{Type: "invoke", Description: "d", Data: DataToTarget, Carries: CarriesData}).Valid(); err != nil {
		t.Error(err)
	}
	for name, e := range map[string]Edge{
		"no type":        {Description: "d", Data: DataToTarget, Carries: CarriesData},
		"no description": {Type: "x", Data: DataToTarget, Carries: CarriesData},
		"no direction":   {Type: "x", Description: "d", Carries: CarriesData},
		"no data or not": {Type: "x", Description: "d", Data: DataToTarget},
	} {
		if e.Valid() == nil {
			t.Errorf("%s: valid", name)
		}
	}
}

func TestAReferenceSaysWhetherItCarriesData(t *testing.T) {
	if (Reference{Field: "bucket"}).Valid() == nil {
		t.Error("one that does not say is valid")
	}
	if err := (Reference{Field: "bucket", Carries: CarriesNoData}).Valid(); err != nil {
		t.Error(err)
	}
}
