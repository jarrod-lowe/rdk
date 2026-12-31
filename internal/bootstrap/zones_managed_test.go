package bootstrap

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// world is an AWS that remembers its zones and their stacks from one run of the script to the next:
// see testdata/zones-world.sh.
type world struct {
	t   *testing.T
	dir string
}

type worldZone struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Tags map[string]string `json:"tags"`
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return &world{t, t.TempDir()}
}

func (w *world) rules() []rule {
	script, err := filepath.Abs("testdata/zones-world.sh")
	if err != nil {
		w.t.Fatal(err)
	}
	do := "exec bash " + shq(script) + " " + shq(w.dir) + ` "$@"`
	return []rule{{match: "route53 ", do: do}, {match: "resourcegroupstaggingapi ", do: do}, {match: "stack-name acme-zone-", do: do}, {match: ":stack/acme-zone-", do: do}}
}

func (w *world) read(name string, to any) {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.dir, name))
	if os.IsNotExist(err) {
		return
	}
	if err == nil {
		err = json.Unmarshal(b, to)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) write(name string, v any) {
	w.t.Helper()
	b, err := json.Marshal(v)
	if err == nil {
		err = os.WriteFile(filepath.Join(w.dir, name), b, 0o600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) zones() (out []worldZone) { w.t.Helper(); w.read("zones.json", &out); return out }
func (w *world) stacks() (out map[string]map[string]any) {
	w.t.Helper()
	w.read("stacks.json", &out)
	return out
}

// tag changes the tags of the first zone.
func (w *world) tag(change func(map[string]string)) {
	w.t.Helper()
	z := w.zones()
	change(z[0].Tags)
	w.write("zones.json", z)
}

// stack changes the only stack.
func (w *world) stack(change func(map[string]any)) {
	w.t.Helper()
	all := w.stacks()
	for _, s := range all {
		change(s)
	}
	w.write("stacks.json", all)
}

var testZone = Zone{Definition: "main", Type: ZoneManaged, Names: []string{"api.test.example.com"}}

const (
	testZoneStack = "acme-zone-test-example-com-ad92750d"
	changesZones  = `create-stack|update-stack|change-tags|delete-|change-resource-record`
)

// inRegions is a deployment whose environments of the first account have these zones, each in its region.
func inRegions(t *testing.T, regions, domains map[string]string, zones map[string][]Zone) fakeDeployment {
	t.Helper()
	spec := sample()
	for i, e := range spec.Environments {
		if r := regions[e.Name]; r != "" {
			spec.Environments[i].Region, spec.Environments[i].AlarmTopic = r, ""
		}
	}
	doc := docFor(spec)
	for name, zones := range zones {
		// putZones writes dev's.
		part := map[string]any{"environments": map[string]any{"dev": sub(doc, "environments", name)}}
		putZones(part, zones...)
		for _, z := range sub(part, "environments", "dev", "dns_zones") {
			if d := domains[name]; d != "" {
				z.(map[string]any)["domain"] = d
			}
		}
	}
	return fakeDeployment{"github.com/Acme-Org/acme", jsonOf(t, doc)}
}

func (w *world) run(d fakeDeployment, dns map[string]string, args ...string) result {
	w.t.Helper()
	if dns == nil {
		dns = map[string]string{"example.com NS": "ns-7.example.net"}
	}
	return runWith(w.t, options{deployments: []fakeDeployment{d}, args: args, dns: dns}, w.rules()...)
}

func rightTags(region string) map[string]string {
	return map[string]string{"rdk:project": "acme", "rdk:zone-stack": "arn:aws:cloudformation:" + region + ":111111111111:stack/" + testZoneStack + "/0a-1b"}
}

func (w *world) check(region string, more map[string]string) {
	w.t.Helper()
	want := rightTags(region)
	maps.Copy(want, more)
	z := w.zones()
	if len(z) != 1 || z[0].Name != "test.example.com" || !reflect.DeepEqual(z[0].Tags, want) {
		w.t.Errorf("the zones are %+v, and should be one with the tags %v", z, want)
	}
	s := w.stacks()[region+" "+testZoneStack]
	if s == nil || s["EnableTerminationProtection"] != true || !strings.Contains(jsonOf(w.t, map[string]any{"x": s["Tags"]}), `"rdk:project"`) {
		w.t.Errorf("the stack is not as it should be: %v", w.stacks())
	}
}

func contains(t *testing.T, r result, code int, want ...string) {
	t.Helper()
	all := r.stdout + r.stderr
	if r.code != code {
		t.Fatalf("exit %d, want %d:\n%s\n%s", r.code, code, all, r.calls)
	}
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("no %q in:\n%s", w, all)
		}
	}
	for file, text := range r.params {
		if strings.Contains(text, "ZNEWRDK") {
			t.Errorf("%s has what stands for a zone's id: %s", file, text)
		}
	}
}

func changed(r result) []string {
	return regexp.MustCompile(changesZones).FindAllString(r.calls, -1)
}

func TestScriptMakesAZoneOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := withZones(t, testZone)
	r := w.run(d, nil)
	contains(t, r, 1, "+ the public Route 53 zone test.example.com, by the stack "+testZoneStack, "US$0.50 a month", "look there first for records", "There is no terminal")
	if somethingChanged(r.calls) || changed(r) != nil {
		t.Fatalf("something changed without a yes:\n%s", r.calls)
	}
	r = w.run(d, nil, "--allow-new")
	contains(t, r, 0, "the Route 53 zone test.example.com, which this run makes", "+ the new zone test.example.com", "+ api.test.example.com",
		"test.example.com: NOT CONNECTED YET", "name:   test.example.com", "values: ns-1.example.org\n          ns-2.example.org", "Nothing uses it until")
	if strings.Contains(r.stdout+r.stderr, "ZNEWRDK") {
		t.Errorf("it shows what stands for an id:\n%s", r.stdout)
	}
	w.check("ap-southeast-2", nil)
	if p := parameterValues(t, deployedParameters(t, r)); p["DnsZoneIds"] != "main=ZMADE0" || p["DnsZoneArns"] != "arn:aws:route53:::hostedzone/ZMADE0" {
		t.Errorf("the roles have %q, %q", p["DnsZoneIds"], p["DnsZoneArns"])
	}
	if strings.Index(r.calls, "create-stack") > strings.Index(r.calls, "execute-change-set") {
		t.Errorf("the roles come before the zone:\n%s", r.calls)
	}
	r = w.run(d, map[string]string{"example.com NS": "ns-7.example.net", "test.example.com NS": servers}, "--allow-new")
	contains(t, r, 0, "rdk's own zone ZMADE0", "test.example.com: connected")
	if got := changed(r); got != nil || strings.Contains(r.stdout, "changed its tags") {
		t.Errorf("a second run changes %v:\n%s", got, r.stdout)
	}
	w.check("ap-southeast-2", nil)
}

// The environments of a project share the zone of a domain, in whichever regions they are. Its tags name none of
// them, and stay when another one's bootstrap runs.
func TestScriptSharesAZone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := testZone
	other.Names = []string{"stage.test.example.com"}
	regions := map[string]string{"dev": "ap-southeast-2", "stage": "eu-west-1"}
	contains(t, w.run(inRegions(t, regions, nil, map[string][]Zone{"dev": {testZone}}), nil, "--allow-new"), 0)
	r := w.run(inRegions(t, regions, nil, map[string][]Zone{"dev": {testZone}, "stage": {other}}), nil, "--allow-new")
	contains(t, r, 0, "rdk's own zone ZMADE0", "+ stage.test.example.com")
	for env, name := range map[string]string{"dev": "api.test.example.com", "stage": "stage.test.example.com"} {
		if p := parameterValues(t, r.params["roles-"+env+".json"]); p["DnsZoneIds"] != "main=ZMADE0" || p["DnsNames"] != name {
			t.Errorf("%s has %q, %q", env, p["DnsZoneIds"], p["DnsNames"])
		}
	}
	// The region that the stack is in is no longer one of the project's. The tag still says it.
	gone := map[string]string{"dev": "eu-west-1", "stage": "eu-west-1"}
	r2 := w.run(inRegions(t, gone, nil, map[string][]Zone{"stage": {other}}), nil, "--allow-new")
	contains(t, r2, 0, "of the stack "+testZoneStack+" in ap-southeast-2")
	if a, b := changed(r), changed(r2); a != nil || b != nil {
		t.Errorf("it changed %v, %v", a, b)
	}
	w.check("ap-southeast-2", nil)
	// Without the tag nothing says where the stack is, so nothing is certain.
	w.tag(func(tags map[string]string) { delete(tags, "rdk:zone-stack") })
	r = w.run(inRegions(t, gone, nil, map[string][]Zone{"stage": {other}}), nil, "--allow-new")
	contains(t, r, 1, "ZMADE0, with the tags", "no stack of this project that can be found made it", "Find out whose it is", "Nothing was changed")
	if somethingChanged(r.calls) || changed(r) != nil {
		t.Errorf("something changed:\n%s", r.calls)
	}
}

func TestScriptKeepsTheTagsOfAZoneRight(t *testing.T) {
	t.Parallel()
	const stackTags = "Tags"
	mine := map[string]string{"team": "platform"}
	for n, c := range map[string]struct {
		spoil func(*world)
		zone  Zone
		doc   func(map[string]any)
		more  map[string]string // tags of the user's own
		want  []string
		calls []string
	}{
		"the definition has another name": {zone: Zone{Definition: "far", Type: ZoneManaged, Names: testZone.Names}},
		"another state profile":           {doc: func(d map[string]any) { d["state_profile"] = "standard@2" }},
		"the project's tag is changed": {spoil: func(w *world) { w.tag(func(m map[string]string) { m["rdk:project"] = "other" }) },
			want: []string{`rdk:project: it says "other", and should say acme`, "the zone's tags are right"}, calls: []string{"change-tags"}},
		"the project's tag is gone": {spoil: func(w *world) { w.tag(func(m map[string]string) { delete(m, "rdk:project") }) },
			want: []string{"rdk:project: it is gone"}, calls: []string{"change-tags"}},
		"the stack's tag is gone": {spoil: func(w *world) { w.tag(func(m map[string]string) { delete(m, "rdk:zone-stack") }) },
			want: []string{"rdk:zone-stack: it is gone"}, calls: []string{"change-tags"}},
		"the stack's tag is of another": {spoil: func(w *world) {
			w.tag(func(m map[string]string) {
				m["rdk:zone-stack"] = "arn:aws:cloudformation:eu-west-1:999999999999:stack/other/1"
			})
		}, want: []string{"rdk:zone-stack: it says"}, calls: []string{"change-tags"}},
		"all are gone": {spoil: func(w *world) { w.tag(func(m map[string]string) { clear(m) }) }, calls: []string{"change-tags"}},
		"others stay": {spoil: func(w *world) {
			w.tag(func(m map[string]string) { m["team"] = "platform"; m["rdk:project"] = "x" })
		}, more: mine, calls: []string{"change-tags"}},
		"others are no reason": {spoil: func(w *world) { w.tag(func(m map[string]string) { m["team"] = "platform" }) }, more: mine},
		"the tags of the stack itself": {spoil: func(w *world) {
			w.stack(func(s map[string]any) { s[stackTags] = []map[string]string{{"Key": "team", "Value": "platform"}} })
		}, want: []string{"Somebody changed the tags of its stack"}, calls: []string{"update-stack"}},
		"an older template": {spoil: func(w *world) {
			w.stack(func(s map[string]any) {
				s["Outputs"] = []map[string]string{{"OutputKey": "ZoneId", "OutputValue": "ZMADE0"}, {"OutputKey": "ZoneVersion", "OutputValue": "0"}}
			})
		}, want: []string{"from an older version of rdk"}, calls: []string{"update-stack"}},
		"a newer template": {spoil: func(w *world) {
			w.stack(func(s map[string]any) {
				s["Outputs"] = []map[string]string{{"OutputKey": "ZoneId", "OutputValue": "ZMADE0"}, {"OutputKey": "ZoneVersion", "OutputValue": "2"}}
			})
		}},
		"a newer template, and the tags of the stack itself": {spoil: func(w *world) {
			w.stack(func(s map[string]any) {
				s["Outputs"] = []map[string]string{{"OutputKey": "ZoneId", "OutputValue": "ZMADE0"}, {"OutputKey": "ZoneVersion", "OutputValue": "2"}}
				s["Parameters"] = append(s["Parameters"].([]any), map[string]any{"ParameterKey": "FromLater", "ParameterValue": "kept"})
				s["Tags"] = []map[string]string{{"Key": "team", "Value": "platform"}}
			})
		}, want: []string{"Somebody changed the tags of its stack"}, calls: []string{"update-stack"}},
		"no protection": {spoil: func(w *world) { w.stack(func(s map[string]any) { s["EnableTerminationProtection"] = false }) }},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			contains(t, w.run(withZones(t, testZone), nil, "--allow-new"), 0)
			if c.spoil != nil {
				c.spoil(w)
			}
			zone := testZone
			if c.zone.Type != "" {
				zone = c.zone
			}
			r := w.run(theDeployment(t, func(d map[string]any) {
				putZones(d, zone)
				if c.doc != nil {
					c.doc(d)
				}
			}), nil, "--allow-new")
			contains(t, r, 0, c.want...)
			if got := changed(r); !reflect.DeepEqual(got, c.calls) {
				t.Errorf("it changed %v, want %v", got, c.calls)
			}
			w.check("ap-southeast-2", c.more)
			if n == "the tags of the stack itself" && !strings.Contains(jsonOf(t, w.stacks()["ap-southeast-2 "+testZoneStack]), "platform") {
				t.Error("the stack lost a tag of the user's own")
			}
			if strings.HasPrefix(n, "a newer template") {
				after := jsonOf(t, w.stacks()["ap-southeast-2 "+testZoneStack])
				if !regexp.MustCompile(`"OutputValue": ?"2"`).MatchString(after) || strings.Contains(r.calls, "--template-body") {
					t.Error("the stack got this older template")
				}
				if slices.Contains(c.calls, "update-stack") && !strings.Contains(after, `"kept"`) {
					t.Error("the stack lost a parameter of the newer template")
				}
			}
		})
	}
}

// What is not certainly rdk's own stops the script, before anything changes.
func TestScriptTakesOverNoZone(t *testing.T) {
	t.Parallel()
	const internet = "The internet has name servers for test.example.com already: ns-8.example.net"
	foreign := func(tags map[string]string) func(*world) {
		return func(w *world) {
			w.write("zones.json", []worldZone{{"ZTHEIRS", "test.example.com", tags}})
			w.write("stacks.json", map[string]any{})
		}
	}
	for n, c := range map[string]struct {
		spoil func(*world)
		dns   map[string]string
		want  []string
	}{
		"a zone that a person made":   {spoil: foreign(map[string]string{"team": "x"}), want: []string{`ZTHEIRS, with the tags {"team":"x"}`, "type route53", "Find out whose it is", "90 days"}},
		"another project's":           {spoil: foreign(map[string]string{"rdk:project": "other", "rdk:zone-stack": "arn:aws:cloudformation:ap-southeast-2:111111111111:stack/other-zone-x/1"}), want: []string{"no stack of this project"}},
		"our tags, and no stack":      {spoil: foreign(rightTags("ap-southeast-2")), want: []string{"somebody deleted the stack " + testZoneStack}},
		"another repository's stack":  {spoil: func(w *world) { w.stack(setParameter("RepositoryId", "9")) }, want: []string{"belongs to the repository with id 9", "Nothing was changed"}},
		"the stack of another domain": {spoil: func(w *world) { w.stack(setParameter("Domain", "x.example.com")) }, want: []string{"is for the zone x.example.com"}},
		"the zone was deleted":        {spoil: func(w *world) { w.write("zones.json", []worldZone{}) }, want: []string{"made the zone ZMADE0", "no such zone now", "DeleteHostedZone"}},
		"another zone in its place": {spoil: func(w *world) {
			w.write("zones.json", []worldZone{{"ZTHEIRS", "test.example.com", map[string]string{}}})
		}, want: []string{"but it has ZTHEIRS"}},
		"a stack without outputs":   {spoil: func(w *world) { w.stack(func(s map[string]any) { delete(s, "Outputs") }) }, want: []string{"is not as rdk makes it"}},
		"a domain in use elsewhere": {spoil: func(w *world) { w.write("zones.json", []worldZone{}); w.write("stacks.json", map[string]any{}) }, dns: map[string]string{"example.com NS": "ns-7.example.net", "test.example.com NS": "ns-8.example.net"}, want: []string{internet, "No option answers it"}},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			contains(t, w.run(withZones(t, testZone), nil, "--allow-new"), 0)
			c.spoil(w)
			before := w.zones()
			r := w.run(withZones(t, testZone), c.dns, "--allow-new")
			contains(t, r, 1, c.want...)
			if somethingChanged(r.calls) || changed(r) != nil || !reflect.DeepEqual(w.zones(), before) {
				t.Errorf("something changed:\n%s", r.calls)
			}
			if all := r.stdout + r.stderr; strings.Contains(all, "elete it") || strings.Contains(all, "elete the zone") {
				t.Errorf("it says to delete it:\n%s", all)
			}
		})
	}
	// A person can say yes to a domain that has servers, as a new one has its registrar's.
	w := newWorld(t)
	d, dns := withZones(t, testZone), map[string]string{"example.com NS": "ns-7.example.net", "test.example.com NS": "ns-8.example.net"}
	r := runWith(t, options{deployments: []fakeDeployment{d}, args: []string{"--allow-new"}, dns: dns, answers: "yes\n"}, w.rules()...)
	contains(t, r, 0, internet, "The internet has other servers now: ns-8.example.net")
	w.check("ap-southeast-2", nil)
}

func setParameter(key, value string) func(map[string]any) {
	return func(s map[string]any) {
		for _, p := range s["Parameters"].([]any) {
			if p := p.(map[string]any); p["ParameterKey"] == key {
				p["ParameterValue"] = value
			}
		}
	}
}

func TestScriptStopsIfAZoneIsNotMade(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write("fail", 1)
	r := w.run(withZones(t, testZone), nil, "--allow-new")
	contains(t, r, 1, "the zone test.example.com was not made", "Done before it: none", "Not reached:")
	if somethingChanged(r.calls) {
		t.Errorf("the roles were deployed:\n%s", r.calls)
	}
	// Someone made one while the question was open.
	w = newWorld(t)
	rules := append([]rule{{match: "list-hosted-zones-by-name", do: `if [ "$(grep -c list-hosted-zones-by-name "$AWS_CALLS")" -gt 1 ]; then echo '{"HostedZones":[{"Id":"/hostedzone/ZTHEIRS","Name":"test.example.com."}]}'; else echo '{"HostedZones":[]}'; fi`}}, w.rules()...)
	r = runWith(t, options{deployments: []fakeDeployment{withZones(t, testZone)}, args: []string{"--allow-new"}}, rules...)
	contains(t, r, 1, "somebody made a zone called test.example.com since this looked (ZTHEIRS)")
	if somethingChanged(r.calls) || changed(r) != nil {
		t.Errorf("something changed:\n%s", r.calls)
	}
}

// Another environment can have a domain inside the zone, with the type route53, also in the run that makes the zone,
// and also before the zone above points to it.
func TestScriptFindsAZoneThatItMakes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := Zone{Definition: "main", Type: ZoneRoute53, Names: []string{"api.stage.test.example.com"}}
	d := inRegions(t, nil, map[string]string{"stage": "stage.test.example.com"}, map[string][]Zone{"dev": {testZone}, "stage": {in}})
	for _, says := range []string{"main: the Route 53 zone test.example.com, which this run makes", "main: the Route 53 zone test.example.com (ZMADE0) of this account"} {
		r := w.run(d, nil, "--allow-new")
		contains(t, r, 0, "NOT CONNECTED YET")
		if strings.Count(r.stdout, says) != 2 {
			t.Errorf("not twice %q:\n%s", says, r.stdout)
		}
		for _, env := range []string{"dev", "stage"} {
			if p := parameterValues(t, r.params["roles-"+env+".json"]); p["DnsZoneIds"] != "main=ZMADE0" {
				t.Errorf("%s has %q", env, p["DnsZoneIds"])
			}
		}
	}
	w.check("ap-southeast-2", nil)
}

// Nothing deletes a zone. Another type changes nothing of it, and the script says if nothing uses it.
func TestScriptLeavesAnUnusedZone(t *testing.T) {
	t.Parallel()
	const unused = "no environment of this deployment has a domain in them:\n  test.example.com (ZMADE0)"
	connected := map[string]string{"example.com NS": "ns-7.example.net", "test.example.com NS": servers}
	for n, c := range map[string]struct {
		zones []Zone
		says  bool
	}{
		"route53":       {[]Zone{{Definition: "main", Type: ZoneRoute53, Names: testZone.Names}}, false},
		"without names": {[]Zone{{Definition: "main", Type: ZoneManaged}}, false},
		"none":          {[]Zone{{Definition: "main", Type: ZoneNone}}, true},
		"no definition": {nil, true},
	} {
		w := newWorld(t)
		contains(t, w.run(withZones(t, testZone), nil, "--allow-new"), 0)
		r := w.run(withZones(t, c.zones...), connected, "--allow-new", "--allow-removal")
		contains(t, r, 0)
		if strings.Contains(r.stdout, unused) != c.says || changed(r) != nil {
			t.Errorf("%s: changed %v:\n%s", n, changed(r), r.stdout)
		}
		if c.says && !strings.Contains(r.stdout, "First take away the NS record") {
			t.Errorf("%s: it does not say what goes first", n)
		}
		w.check("ap-southeast-2", nil)
	}
}

// Domains that differ only in where the dots are have stacks of their own, and a long one a name that AWS takes.
func TestScriptNamesTheStackOfAZone(t *testing.T) {
	t.Parallel()
	names := map[string]bool{}
	for _, domain := range []string{"a.b-c.example", "a-b.c.example", strings.Repeat("abcdefgh.", 27) + "example"} {
		z := Zone{Definition: "main", Type: ZoneManaged}
		r := newWorld(t).run(theDeployment(t, func(d map[string]any) {
			putZones(d, z)
			sub(d, "environments", "dev", "dns_zones", "main")["domain"] = domain
		}), nil, "--allow-new")
		contains(t, r, 0)
		m := regexp.MustCompile(`create-stack --region \S+ --stack-name ([a-z][a-z0-9-]*) `).FindStringSubmatch(r.calls)
		if m == nil || len(m[1]) > 128 {
			t.Fatalf("%s: %v in\n%s", domain, m, r.calls)
		}
		names[m[1]] = true
	}
	if len(names) != 3 {
		t.Errorf("the names are %v", names)
	}
}

func TestZoneTemplate(t *testing.T) {
	t.Parallel()
	var doc struct {
		Resources map[string]struct {
			Type                string
			DeletionPolicy      string `yaml:"DeletionPolicy"`
			UpdateReplacePolicy string `yaml:"UpdateReplacePolicy"`
			Properties          struct {
				HostedZoneTags []struct {
					Key string `yaml:"Key"`
				} `yaml:"HostedZoneTags"`
			} `yaml:"Properties"`
		} `yaml:"Resources"`
		Outputs map[string]struct{ Value string } `yaml:"Outputs"`
	}
	plain := regexp.MustCompile(`!(Ref|Sub) `).ReplaceAllString(zoneTemplate, "")
	if err := yaml.Unmarshal([]byte(plain), &doc); err != nil {
		t.Fatal(err)
	}
	zone := doc.Resources["Zone"]
	if len(doc.Resources) != 1 || zone.DeletionPolicy != "RetainExceptOnCreate" || zone.UpdateReplacePolicy != "Retain" {
		t.Errorf("the zone can go with its stack: %+v", doc.Resources)
	}
	var keys []string
	for _, tag := range zone.Properties.HostedZoneTags {
		keys = append(keys, tag.Key)
	}
	if !reflect.DeepEqual(keys, []string{TagProject, TagZoneStack}) {
		t.Errorf("the tags are %v", keys)
	}
	if !strings.Contains(zoneTemplate, "ZoneVersion:\n    Value: \"1\"\n") || ZoneVersion != 1 {
		t.Error("the template's version is not ZoneVersion")
	}
	const known = "44c3f0ba89ede475c90bbf0ad5bdcd10dd34cdaea1900fd4d167527c8fd75807"
	if got := hashOf([]byte(zoneTemplate)); got != known {
		t.Errorf("the template changed (%s): raise ZoneVersion, here and there, so that stacks get it", got)
	}
}
