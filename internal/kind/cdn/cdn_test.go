package cdn

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

// served is attrs with a connection to the bucket files.
func served(attrs map[string]any) map[string]any {
	return New().WithConnections(attrs, []emit.Connected{{Target: "files", Kind: "s3-bucket"}})
}

func TestModuleCall(t *testing.T) {
	got, err := New().ModuleCall(served(map[string]any{"name": "site", "description": "d", "unknown_paths": "start-page"}))
	want := map[string]any{"description": "d", "unknown_paths": "start-page",
		"bucket_domain_name": "${module.files.regional_domain_name}"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ModuleCall(served(map[string]any{"name": "site", "description": "d", "unknown_paths": "not-found",
		"plan": "pay-as-you-go", "requests_per_address": 50, "deletion_protection": false}))
	want = map[string]any{"description": "d", "unknown_paths": "not-found", "plan": "pay-as-you-go", "requests_per_address": 50, "deletion_protection": false,
		"bucket_domain_name": "${module.files.regional_domain_name}"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README go by.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{planField, requestsField, protectionField} {
		f, _ := New().Schema().Field(name)
		_, block, ok := strings.Cut(string(b), `variable "`+name+`" {`)
		block, _, _ = strings.Cut(block, "\n}")
		value := fmt.Sprint(f.RdkDefault)
		if s, text := f.RdkDefault.(string); text {
			value = fmt.Sprintf("%q", s)
		}
		if !ok || f.RdkDefault == nil || !regexp.MustCompile(`default +=\s`+value+"\n").MatchString(block) {
			t.Errorf("%s is not %v in the module", name, value)
		}
	}
	for _, name := range append(New().NameInputs(), "description", unknownField, "bucket_domain_name", "alarm_topic", "helper_function") {
		_, block, ok := strings.Cut(string(b), `variable "`+name+`" {`)
		if block, _, _ = strings.Cut(block, "\n}"); !ok || strings.Contains(block, "default ") {
			t.Errorf("the module has no variable %s, or a default that rdk never uses", name)
		}
	}
}

// The bucket is a connection, so it is no reference beside that.
func TestTheBucketOfTheConnections(t *testing.T) {
	zone, files, more := emit.Connected{Target: "main", Kind: "dns-zone"}, emit.Connected{Target: "files", Kind: "s3-bucket"}, emit.Connected{Target: "more", Kind: "s3-bucket"}
	for name, tt := range map[string]struct {
		to   []emit.Connected
		want string
	}{
		"none":         {nil, ""},
		"a name alone": {[]emit.Connected{zone}, ""},
		"one":          {[]emit.Connected{files, zone}, "files"},
		"twice":        {[]emit.Connected{files, files}, "files"}, // refused as two entries for one target
		"two":          {[]emit.Connected{files, more}, ""},
	} {
		attrs := map[string]any{"name": "site"}
		if got := BucketOf(New().WithConnections(attrs, tt.to)); got != tt.want || len(attrs) != 1 {
			t.Errorf("%s: %q, and the attributes are %v", name, got, attrs)
		}
	}
}

func TestMoved(t *testing.T) {
	if got := moved(map[string]any{"name": "site", "plan": "free", "connections": map[string]any{}}); got != nil {
		t.Errorf("%+v", got)
	}
	for name, tt := range map[string]struct {
		value any
		hint  string
	}{
		"a bucket":      {"files", "  connections:\n    files:\n      - {}"},
		"a wrong value": {3, "  connections:\n    <bucket>:\n      - {}"}, // it was wrong before, too
	} {
		got := moved(map[string]any{"bucket": tt.value})
		if len(got) != 1 || got[0].Code != diag.CodeFieldMoved || got[0].Field != "bucket" || !strings.HasSuffix(got[0].Hint, ":\n"+tt.hint) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	short := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}
	want := []naming.Need{
		{Input: "function_name", Label: "CloudFront function", Namespace: "aws/cloudfront-function/123456789012", Shape: short},
		{Input: "access_name", Label: "origin access control", Namespace: "aws/cloudfront-origin-access-control/123456789012", Shape: short},
		{Input: "firewall_name", Label: "firewall", Namespace: "aws/wafv2-global-web-acl/123456789012", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 101}},
		{Input: "errors_alarm_name", Label: "alarm for errors", Namespace: "aws/cloudwatch-alarm/123456789012/ap-southeast-2", Qualifier: "errors", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	var inputs []string
	for _, n := range got {
		inputs = append(inputs, n.Input)
	}
	slices.Sort(inputs)
	if !slices.Equal(inputs, New().NameInputs()) {
		t.Errorf("%v and %v", inputs, New().NameInputs())
	}
}

// AWS refuses a rate outside its limits only when the firewall is made.
func TestTheRateIsOneThatTheFirewallTakes(t *testing.T) {
	f, _ := New().Schema().Field(requestsField)
	if f.Min == nil || *f.Min != 10 || f.Max == nil || *f.Max != 2_000_000_000 {
		t.Errorf("%v to %v", f.Min, f.Max)
	}
}

func TestCatalogueItem(t *testing.T) {
	for paths, want := range map[string]string{"not-found": "404", "start-page": "index.html"} {
		got := New().CatalogueItem(served(map[string]any{"unknown_paths": paths}))
		if len(got) != 2 || got[0].Value != "files" || !strings.Contains(got[1].Value, want) {
			t.Errorf("%s: %+v", paths, got)
		}
	}
}

// The owner finds "public" confusing for this, so it is in nothing that a user reads.
func TestTheTextNeverSaysPublic(t *testing.T) {
	s := New().Schema()
	text := s.Description + catalogueText
	for _, f := range s.Fields {
		text += f.Description + f.Example
	}
	if strings.Contains(strings.ToLower(text), "public") {
		t.Error("the text says public")
	}
}

func TestACDNTakesOneDomainName(t *testing.T) {
	render := func(target string) offer.Rendered {
		r, err := offer.DomainEffect(offer.Domain{Name: offer.RefTo("names", ""), Proof: offer.RefTo("proved", ""), Sites: offer.RefTo("sites", "")}).Render(func(output, _ string) string { return target + "." + output })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, err := New().ConnectionInputs([]offer.Rendered{render("main")})
	// Not the sites, which would be itself: a cycle.
	if err != nil || !reflect.DeepEqual(got, map[string]any{"domain_name": "main.names", "domain_proved": "main.proved", "domain_reached": "main.sites"}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := New().ConnectionInputs(nil); err != nil || len(got) != 0 {
		t.Errorf("without a name: %v, %v", got, err)
	}
	pair, _ := offer.Pair("K", offer.Literal("v"), offer.Exactly(1)).Render(nil)
	for name, effects := range map[string][]offer.Rendered{"two names": {render("main"), render("other")}, "a pair": {pair}} {
		if _, err := New().ConnectionInputs(effects); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	main, other, files := emit.Connected{Target: "main", Kind: "dns-zone"}, emit.Connected{Target: "other", Kind: "dns-zone"}, emit.Connected{Target: "files", Kind: "s3-bucket"}
	if fe := New().CheckLinks([]emit.Connected{files, main}); fe != nil {
		t.Errorf("one name: %+v", fe)
	}
	if fe := New().CheckLinks([]emit.Connected{files, main, other}); fe == nil || fe.Code != diag.CodeConnectionMultiple || fe.Field != "connections.other" || !strings.Contains(fe.Summary, `in "main" and in "other"`) {
		t.Errorf("two names: %+v", fe)
	}
	if use := New().DomainUse(); use != (offer.DomainUse{What: "a site's name", MaxLength: 64, Partition: "aws", Site: true}) {
		t.Errorf("%+v", use)
	}
}
