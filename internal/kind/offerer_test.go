package kind

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// offerProblems reports every documentation gap in the offers of kinds that
// implement Offerer (DD-13). Kinds that do not are skipped.
func offerProblems(kinds []Kind) []string {
	var out []string
	for _, k := range kinds {
		o, ok := k.(Offerer)
		if !ok {
			continue
		}
		for _, offers := range OffersOf(o) {
			if err := offers.Validate(); err != nil {
				out = append(out, k.Name()+": "+err.Error())
			}
		}
	}
	return out
}

func TestRegisteredOffersAreDocumented(t *testing.T) {
	for _, p := range offerProblems(All()) {
		t.Error(p)
	}
}

// fakeOfferer proves the check above can fail: it passes vacuously while no
// real kind offers anything.
type fakeOfferer struct {
	name  string
	offer offer.Offer
}

func (f fakeOfferer) Name() string        { return f.name }
func (f fakeOfferer) Schema() schema.Kind { return schema.Kind{Name: f.name} }
func (f fakeOfferer) Offer() offer.Offer  { return f.offer }
func (f fakeOfferer) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "fake", Description: "uses", Data: offer.DataToTarget, Carries: offer.CarriesData}
}
func (f fakeOfferer) Effects(string, map[string]any, map[string]any, []string, []offer.Capability) ([]offer.Effect, error) {
	return nil, nil
}

func TestOfferProblemsDetectsGaps(t *testing.T) {
	good := schema.Field{Name: "profile", Description: "d", Example: "e"}
	cases := map[string]offer.Offer{
		"no example":     {Description: "x", Settings: []schema.Field{{Name: "a", Description: "d"}}},
		"no description": {Description: "x", Settings: []schema.Field{{Name: "a", Example: "e"}}},
		"bad requires":   {Description: "x", Requires: []offer.Capability{"nope"}},
		"duplicate name": {Description: "x", Settings: []schema.Field{good, good}},
	}
	for name, o := range cases {
		if got := offerProblems([]Kind{fakeOfferer{"fake", o}}); len(got) != 1 {
			t.Errorf("%s: problems = %v, want exactly one", name, got)
		}
	}
	if got := offerProblems([]Kind{fakeOfferer{"fake", offer.Offer{Description: "x", Settings: []schema.Field{good}}}}); len(got) != 0 {
		t.Errorf("good offer: problems = %v", got)
	}
	// A kind that does not offer is not checked.
	if got := offerProblems([]Kind{named("plain")}); len(got) != 0 {
		t.Errorf("non-offerer: problems = %v", got)
	}
}

type fakeConsumer struct{ named }

func (fakeConsumer) Capabilities() []offer.Capability { return []offer.Capability{offer.Principal} }
func (fakeConsumer) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}
func (fakeConsumer) DeliveredKey(_, key string) string { return key }
func (fakeConsumer) CheckKey(string) error             { return nil }
func (fakeConsumer) ConnectionInputs([]offer.Rendered) (map[string]any, error) {
	return nil, nil
}

func TestInterfacesAreOptional(t *testing.T) {
	var k Kind = fakeOfferer{}
	if _, ok := k.(Offerer); !ok {
		t.Error("fakeOfferer should be an Offerer")
	}
	var c Kind = fakeConsumer{named("c")}
	if _, ok := c.(Consumer); !ok {
		t.Error("fakeConsumer should be a Consumer")
	}
	for name, want := range map[string]struct{ offerer, consumer bool }{
		"config":              {false, false},
		"ai-model":            {true, false},
		"alarms":              {false, false},
		"browser-tests":       {false, true},
		"cdn":                 {true, true},
		"dashboard":           {false, false},
		"deploy-tests":        {false, true},
		"dynamodb-table":      {true, true},
		"vector-bucket":       {true, false},
		"http-api":            {true, true},
		"s3-bucket":           {true, false},
		"lambda":              {true, true},
		"terraform":           {false, true},
		"user-pool":           {true, true},
		"dns-zone":            {true, false},
		"published-addresses": {false, false},
		"external-addresses":  {true, false},
		"external-api":        {true, false},
		"external-user-pool":  {true, false},
		"queue":               {true, true},
		"event-bus":           {true, false},
		"schedule":            {false, true},
		"scheduled-tests":     {false, true},
		"stepfunction":        {true, true},
		"secret":              {true, false},
		"live-updates":        {true, false},
	} {
		k, _ := Lookup(name)
		if _, ok := k.(Offerer); ok != want.offerer {
			t.Errorf("%s: Offerer = %v, want %v", name, ok, want.offerer)
		}
		if _, ok := k.(Consumer); ok != want.consumer {
			t.Errorf("%s: Consumer = %v, want %v", name, ok, want.consumer)
		}
	}
}

func TestRegisteredConsumerCapabilitiesAreValidAndUnique(t *testing.T) {
	n := 0
	for _, k := range All() {
		c, ok := k.(Consumer)
		if !ok {
			continue
		}
		n++
		var seen []offer.Capability
		for _, cap := range c.Capabilities() {
			if err := cap.Valid(); err != nil {
				t.Errorf("%s: %v", k.Name(), err)
			}
			if offer.Has(seen, cap) {
				t.Errorf("%s: capability %q listed twice", k.Name(), cap)
			}
			seen = append(seen, cap)
		}
		if len(seen) == 0 {
			t.Errorf("%s: a Consumer with no capabilities can receive nothing", k.Name())
		}
	}
	if n == 0 {
		t.Error("no registered Consumer: the check is vacuous")
	}
}

// settingCombinations lists every settings map worth trying: each choice of
// each setting with choices (or its default when it has none), crossed, plus
// the empty map (every default applies).
func settingCombinations(t *testing.T, o offer.Offer) []map[string]any {
	t.Helper()
	combos := []map[string]any{{}}
	for _, f := range o.Settings {
		var vals []any
		switch {
		case len(f.Choices) > 0:
			for _, c := range f.Choices {
				vals = append(vals, c)
			}
		case f.Default != nil:
			vals = append(vals, f.Default)
		case f.Required && f.Type == schema.ListType:
			vals = append(vals, []string{f.Item.Example})
		case f.Required:
			vals = append(vals, f.Example)
		default:
			continue
		}
		var next []map[string]any
		for _, c := range combos {
			for _, v := range vals {
				n := map[string]any{f.Name: v}
				for k, x := range c {
					n[k] = x
				}
				next = append(next, n)
			}
		}
		if f.Required {
			combos = next // parse refuses one without it
			continue
		}
		combos = append(combos, next...)
	}
	return combos
}

// Every output an offer can refer to must be declared by the target's module,
// or the generated Terraform refers to something that does not exist.
func TestOfferedRefsExistInModuleOutputs(t *testing.T) {
	checked := 0
	for _, k := range All() {
		off, isOfferer := k.(Offerer)
		res, isResource := k.(Resource)
		if !isOfferer {
			continue
		}
		if !isResource {
			t.Errorf("%s offers connections but has no module to refer to", k.Name())
			continue
		}
		b, err := fs.ReadFile(res.ModuleFS(), "outputs.tf")
		if err != nil {
			t.Errorf("%s: %v", k.Name(), err)
			continue
		}
		declared := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^output\s+"([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
			declared[m[1]] = true
		}
		for _, settings := range settingCombinations(t, off.Offer()) {
			for _, caps := range [][]offer.Capability{{offer.Principal}, {offer.Principal, offer.KeyValue}, {offer.Principal, offer.KeyValue, offer.Service}} {
				effects, err := off.Effects("target-x", withDocument(t, k, map[string]any{"name": "target-x", "addresses": map[string]any{"api": []string{"url"}}, "openapi": "https://core.example/openapi.json"}), withDefaults(off.Offer(), settings), []string{"target-x"}, caps)
				if err != nil {
					t.Errorf("%s %v %v: %v", k.Name(), settings, caps, err)
					continue
				}
				checked += len(effects)
				for _, e := range effects {
					var vals []offer.Value
					if p, ok := e.Policy(); ok {
						vals = p.Resources
					}
					if kv, ok := e.Pair(); ok {
						vals = append(vals, kv.Value)
					}
					if d, ok := e.Document(); ok {
						vals = append(vals, offer.RefTo(d.Output, ""))
					}
					if p, ok := e.Permission(); ok {
						vals = append(vals, offer.RefTo(p.Output, "")) // its Source is the consumer's
					}
					if d, ok := e.Domain(); ok {
						vals = append(vals, d.Name, d.Proof, d.Sites)
					}
					for _, v := range vals {
						out, _, ok := v.Ref()
						out, _, _ = strings.Cut(out, "[") // an entry of an output that is a map
						if ok && !declared[out] {
							t.Errorf("%s %v refers to output %q, not declared in outputs.tf (have %v)", k.Name(), settings, out, declared)
						}
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Error("no effects checked: the test is vacuous")
	}
}

// The spine wires a zone's module and the module of what uses a name to each other by these inputs
// and outputs, so each kind has to have its half.
func TestZonesAndWhatUsesTheirNamesFitTogether(t *testing.T) {
	has := func(k Resource, file, block string, names ...string) {
		t.Helper()
		b, err := fs.ReadFile(k.ModuleFS(), file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if !strings.Contains(string(b), "\n"+block+" \""+name+"\" {") && !strings.HasPrefix(string(b), block+" \""+name+"\" {") {
				t.Errorf("the module of %s has no %s %q", k.Name(), block, name)
			}
		}
	}
	users, zones := 0, 0
	for _, k := range All() {
		if c, ok := k.(Consumer); ok && offer.Has(c.Capabilities(), offer.DomainName) {
			users++
			u, ok := k.(DomainUser)
			if !ok {
				t.Errorf("%s can have a domain name, and is no DomainUser", k.Name())
				continue
			}
			has(u, "outputs.tf", "output", OutputDomainProof, OutputDomainAddress)
			if use := u.DomainUse(); use.What == "" || use.MaxLength < 0 {
				t.Errorf("%s: %+v", k.Name(), use)
			}
		} else if _, ok := k.(DomainUser); ok {
			t.Errorf("%s is a DomainUser, and cannot have a domain name", k.Name())
		}
		if z, ok := k.(ZoneKeeper); ok {
			zones++
			has(z, "variables.tf", "variable", InputZone, InputAsked, InputProofs, InputAddresses, InputSiteAddresses)
			if got := z.AskedName(map[string]any{"name": "login"}); got != "login" {
				t.Errorf("%s asks for %q", k.Name(), got)
			}
		}
	}
	if users == 0 || zones == 0 {
		t.Errorf("%d kinds use names, of %d kinds of zone", users, zones)
	}
}

// withDefaults fills in the offer's defaults, as parse does before Effects.
func withDefaults(o offer.Offer, settings map[string]any) map[string]any {
	out := map[string]any{}
	for _, f := range o.Settings {
		if f.Default != nil {
			out[f.Name] = f.Default
		}
	}
	for k, v := range settings {
		out[k] = v
	}
	return out
}

// What a kind publishes for other projects is among the outputs that it lets others refer to, and
// each name is one that a policy can put in a parameter's.
func TestWhatAKindPublishesExists(t *testing.T) {
	sources := map[string]bool{}
	for _, k := range All() {
		s, ok := k.(AddressSource)
		if !ok {
			continue
		}
		sources[k.Name()] = true
		attrs := map[string]any{"name": "x", "clients": map[string]any{"web": nil, "phone-app": nil}}
		p := s.Publishable(attrs)
		var values []string
		for _, v := range p.Values {
			values = append(values, v.Name+"="+v.Ref().Render(func(output, _ string) string { return output }))
		}
		// These are contracts with the projects that read them, so a change breaks those.
		if want := map[string][]string{
			"cdn":          {"url=url"},
			"http-api":     {"arn=execution_arn", "url=url"},
			"live-updates": {"channels=channels", "host=host", "url=url"},
			"queue":        {"arn=arn", "url=url"},
			"user-pool":    {"issuer=issuer", "login-url=login_url", `phone-app-client-id=client_ids["phone-app"]`, `web-client-id=client_ids["web"]`},
		}[k.Name()]; !slices.Equal(values, want) {
			t.Errorf("%s publishes %q, want %q", k.Name(), values, want)
		}
		if p.Chosen && len(p.Values) > 0 {
			t.Errorf("%s has values, and lets the definition choose them", k.Name())
		}
		for _, v := range p.Values {
			if !naming.IsFlat(v.Name) || !slices.Contains(s.Outputs(attrs), v.Output) {
				t.Errorf("%s publishes %+v", k.Name(), v)
			}
		}
	}
	// A bucket, a table, a function or a model is not an entry point for other projects (DD-43).
	if len(sources) != 6 || !sources["live-updates"] || !sources["terraform"] || !sources["cdn"] || !sources["http-api"] || !sources["queue"] || !sources["user-pool"] {
		t.Errorf("the kinds that can be published are %v", sources)
	}
}

func TestWhichKindsPublishAndReadAddresses(t *testing.T) {
	for _, k := range All() {
		_, publishes := k.(AddressPublisher)
		_, reads := k.(AddressReader)
		if publishes != (k.Name() == "published-addresses") || reads != (k.Name() == "external-addresses" || k.Name() == "external-api" || k.Name() == "external-user-pool") {
			t.Errorf("%s: publishes %v, reads %v", k.Name(), publishes, reads)
		}
	}
}

// anAPI has the call that the example of a connection to an http-api names.
const anAPI = `{"openapi": "3.1.0", "info": {"title": "t", "version": "1"}, "x-rdk-function": "api", "security": [{"aws": []}],
"components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256", "x-rdk-auth": "iam"}}},
"paths": {"/threads": {"get": {"operationId": "listThreads", "responses": {"200": {"description": "d"}}}}}}`

// withDocument is what rdk apply does for a kind that needs a file.
func withDocument(t *testing.T, k Kind, attrs map[string]any) map[string]any {
	t.Helper()
	if f, ok := k.(Fetcher); ok {
		files := map[string][]byte{}
		for _, file := range f.Fetches(attrs) {
			files[file.Name] = []byte(anAPI)
		}
		out, wrong := f.WithFetched(attrs, files)
		if len(wrong) > 0 {
			t.Fatalf("%s: %v", k.Name(), wrong)
		}
		return out
	}
	r, ok := k.(DocumentReader)
	if !ok {
		return attrs
	}
	text := anAPI
	if k.Name() == "stepfunction" {
		text = "StartAt: Done\nStates: { Done: { Type: Succeed } }\n"
	}
	out, ds := r.WithDocument(attrs, []byte(text))
	if len(ds) > 0 {
		t.Fatalf("%s: %v", k.Name(), ds)
	}
	return out
}

// Which connections carry no data is for each kind to say (DD-78), and this is what the design has. A new kind has to be
// added here.
func TestEveryConnectionSaysWhetherItCarriesData(t *testing.T) {
	none := map[string]bool{"address": true, "addresses": true, "apps": true, "domain-name": true, "starts": true}
	n := 0
	check := func(k Kind, e offer.Edge) {
		n++
		want := offer.CarriesData
		switch {
		case none[e.Type]:
			want = offer.CarriesNoData
		case e.Type == "test-login":
			want = offer.CarriesAnswers
		}
		if e.Carries != want {
			t.Errorf("%s: a connection of the type %q says %d, want %d", k.Name(), e.Type, e.Carries, want)
		}
	}
	for _, k := range All() {
		if c, ok := k.(FunctionConnector); ok {
			check(k, c.CallEdge())
		}
		target, ok := k.(Target)
		if !ok {
			continue
		}
		combinations := []map[string]any{{}, {"test_login": "tester"}, {"apps": []string{"web"}}, {"events": []string{"placed"}}}
		if o, offers := k.(Offerer); offers {
			combinations = append(combinations, settingCombinations(t, o.Offer())...)
		}
		for _, settings := range combinations {
			check(k, target.Edge(map[string]any{}, settings))
		}
	}
	if n < 40 {
		t.Errorf("only %d connections were looked at", n)
	}
}

// A service that takes an answer is not left out of the list by accident: only those that never do are in it.
func TestWhichServicesTakeAFunctionsAnswer(t *testing.T) {
	k, _ := Lookup("lambda")
	for service, want := range map[string]bool{
		"cognito-idp.amazonaws.com": true, "apigateway.amazonaws.com": true, "elasticloadbalancing.amazonaws.com": true, "config.amazonaws.com": true,
		"s3.amazonaws.com": false, "s3.ap-southeast-2.amazonaws.com": false, "s3-object-lambda.amazonaws.com": true,
		"events.amazonaws.com": false, "sns.amazonaws.com": false, "scheduler.amazonaws.com": false, "logs.ap-southeast-2.amazonaws.com": false,
	} {
		if e := k.(Target).Edge(nil, map[string]any{"service": service}); e.Returns != want {
			t.Errorf("%s takes an answer: %v, want %v", service, e.Returns, want)
		}
	}
}
