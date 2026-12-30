package bootstrap

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

const (
	servers = "ns-1.example.org ns-2.example.org"
)

// zoneRules make the fake aws hold one zone, and no records. The first two may be changed.
func zoneRules(name, id string) []rule {
	return []rule{
		{match: "list-hosted-zones-by-name --region ap-southeast-2 --dns-name " + name + " ", out: `{"HostedZones":[{"Id":"/hostedzone/` + id + `","Name":"` + name + `.","Config":{"PrivateZone":false}},{"Id":"/hostedzone/ZPRIVATE","Name":"` + name + `.","Config":{"PrivateZone":true}},{"Id":"/hostedzone/ZOTHER","Name":"zz.example.org.","Config":{"PrivateZone":false}}]}`},
		{match: "list-hosted-zones-by-name", out: `{"HostedZones":[{"Id":"/hostedzone/ZOTHER","Name":"zz.example.org.","Config":{"PrivateZone":false}}]}`},
		{match: "get-hosted-zone --region ap-southeast-2 --id " + id, out: `{"HostedZone":{"Name":"` + name + `.","Config":{"PrivateZone":false}},"DelegationSet":{"NameServers":["ns-1.example.org","NS-2.example.org"]}}`},
		{match: "list-resource-record-sets", out: `{"ResourceRecordSets":[]}`},
	}
}

// withZones gives the environment dev of the sample these zones, as the deployment's JSON has
// them, and the stack parameters that rdk works out.
func withZones(t *testing.T, zones ...Zone) fakeDeployment {
	t.Helper()
	return theDeployment(t, func(doc map[string]any) { putZones(doc, zones...) })
}

func putZones(doc map[string]any, zones ...Zone) {
	env := sub(doc, "environments", "dev")
	all := map[string]any{}
	for _, z := range zones {
		names, domain := map[string]any{}, "test.example.com"
		for i, n := range z.Names {
			names[strings.Repeat("n", i+1)] = n
		}
		if z.Type == ZoneNone {
			domain = ""
		}
		all[z.Definition] = map[string]any{"type": z.Type, "domain": domain, "zone_id": z.ID, "read_role": z.ReadRole, "write_role": z.WriteRole, "names": names}
	}
	env["dns_zones"] = all
	e := sample().Environments[0]
	e.Region, e.Zones = env["region"].(string), zones
	params := env["stack_parameters"].(map[string]any)
	for k, v := range parametersMap(zoneParameters(e)) {
		params[k] = v
	}
}

func deployedParameters(t *testing.T, r result) string {
	t.Helper()
	return r.params["roles-dev.json"]
}

func parameterValues(t *testing.T, text string) map[string]string {
	t.Helper()
	var list []struct{ ParameterKey, ParameterValue string }
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	out := map[string]string{}
	for _, p := range list {
		out[p.ParameterKey] = p.ParameterValue
	}
	return out
}

func TestScriptFindsTheZone(t *testing.T) {
	t.Parallel()
	local := Zone{Definition: "main", Type: ZoneRoute53, Names: []string{"login.test.example.com"}}
	withID := local
	withID.ID = "Z0123"
	there := Zone{Definition: "far", Type: ZoneByRole, ReadRole: "arn:aws:iam::111122223333:role/dns-read", WriteRole: "arn:aws:iam::111122223333:role/dns-write", Names: []string{"login.example.net"}}
	good := map[string]string{"test.example.com NS": servers, "example.com NS": servers, "test.example.com A": "198.51.100.1", "example.net A": "198.51.100.1"}
	but := func(k, v string) map[string]string {
		m := maps.Clone(good)
		m[k] = v
		if v == "" {
			delete(m, k)
		}
		return m
	}
	record := func(name, more string) []rule {
		return append([]rule{{match: "list-resource-record-sets", out: `{"ResourceRecordSets":[{"Name":"` + name + `.",` + more + `},{"Name":"z.example.com.","Type":"A","ResourceRecords":[{"Value":"192.0.2.1"}]}]}`}}, zoneRules("test.example.com", "Z0123")...)
	}
	for n, tc := range map[string]struct {
		zones []Zone
		rules []rule
		dns   map[string]string
		code  int
		want  []string // in stdout or stderr
		not   []string
		ids   string
	}{
		"the zone of the domain": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), good, 0,
			[]string{"the Route 53 zone test.example.com (Z0123) of this account", "name: login.test.example.com", "+ login.test.example.com", "+ arn:aws:route53:::hostedzone/Z0123", "Allowed by --allow-new"}, []string{"warning: login", "warning: test", "ZPRIVATE"}, "main=Z0123"},
		"one above it": {[]Zone{local}, zoneRules("example.com", "Z0456"), good, 0,
			[]string{"the Route 53 zone example.com (Z0456)"}, nil, "main=Z0456"},
		"none": {[]Zone{local}, zoneRules("example.org", "Z0123"), good, 1,
			[]string{"no public Route 53 zone for test.example.com", "by-role", "dns_zones.main of environment dev"}, nil, ""},
		"several": {[]Zone{local}, append([]rule{{match: "--dns-name test.example.com ", out: `{"HostedZones":[{"Id":"/hostedzone/Z1","Name":"test.example.com.","Config":{"PrivateZone":false}},{"Id":"/hostedzone/Z2","Name":"test.example.com.","Config":{"PrivateZone":false}}]}`}}, zoneRules("x.example.com", "Z3")...), good, 1,
			[]string{"more than one public Route 53 zone called test.example.com: Z1 Z2", "zone_id"}, nil, ""},
		"its id": {[]Zone{withID}, zoneRules("test.example.com", "Z0123"), good, 0, []string{"(Z0123)"}, nil, "main=Z0123"},
		"the id of another": {[]Zone{withID}, zoneRules("prod.example.com", "Z0123"), good, 1,
			[]string{"is for prod.example.com, and test.example.com is not in that"}, nil, ""},
		"the id of one with the same end": {[]Zone{withID}, zoneRules("st.example.com", "Z0123"), good, 1, []string{"is not in that"}, nil, ""},
		"the id of a private one": {[]Zone{withID}, append([]rule{{match: "get-hosted-zone ", out: `{"HostedZone":{"Name":"test.example.com.","Config":{"PrivateZone":true}}}`}}, zoneRules("x.example.com", "Z3")...), good, 1,
			[]string{"is private"}, nil, ""},
		"the lookup fails": {[]Zone{local}, []rule{{match: "list-hosted-zones-by-name", err: "AccessDenied", rc: 254}}, good, 1, []string{"AccessDenied", "cannot look for"}, nil, ""},
		"nonsense":         {[]Zone{local}, []rule{{match: "list-hosted-zones-by-name", out: "x"}}, good, 1, []string{"unexpected output"}, nil, ""},
		"no answer for it": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), but("test.example.com NS", ""), 1,
			[]string{"knows no name servers for test.example.com", "Add an NS record", "ns-1.example.org"}, nil, ""},
		"another zone in use": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), but("test.example.com NS", "ns-8.example.org ns-9.example.org"), 1,
			[]string{"uses other name servers", "ns-8.example.org"}, nil, ""},
		"some others": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), but("test.example.com NS", "ns-1.example.org ns-9.example.org"), 0,
			[]string{"some other name servers"}, nil, "main=Z0123"},
		"no DNS to ask": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), nil, 0,
			[]string{"cannot ask the internet which name servers", "cannot ask the internet whether test.example.com has an A record"}, nil, "main=Z0123"},
		"DNS fails": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), but("test.example.com NS", "SERVFAIL"), 0,
			[]string{"cannot ask the internet which name servers"}, nil, "main=Z0123"},
		"nothing above the name": {[]Zone{local}, zoneRules("test.example.com", "Z0123"), but("test.example.com A", ""), 0,
			[]string{"test.example.com has no A record", "Cognito refuses login.test.example.com", "Add one before you deploy", "198.51.100.1"}, nil, "main=Z0123"},
		"a record already": {[]Zone{local}, record("login.test.example.com", `"Type":"A","AliasTarget":{"DNSName":"d1.example.org."}`), good, 0,
			[]string{"login.test.example.com already has a record in this zone: A d1.example.org.", "perhaps on purpose", "Find out whose", "90 days", "choose another name"}, []string{"elete it", "elete the"}, "main=Z0123"},
		"a record of another kind": {[]Zone{local}, record("login.test.example.com", `"Type":"TXT","ResourceRecords":[{"Value":"x"}]`), good, 0, nil, []string{"already has"}, "main=Z0123"},
		"records unread":           {[]Zone{local}, append([]rule{{match: "list-resource-record-sets", err: "no", rc: 1}}, zoneRules("test.example.com", "Z0123")...), good, 0, []string{"cannot see whether"}, nil, "main=Z0123"},
		"by role": {[]Zone{there}, nil, good, 0,
			[]string{"to read:  arn:aws:iam::111122223333:role/dns-read", "to write: arn:aws:iam::111122223333:role/dns-write", "dns-roles.sh", "name: login.example.net", "+ arn:aws:iam::111122223333:role/dns-write"}, nil, "none"},
		"nothing uses it": {[]Zone{{Definition: "main", Type: ZoneRoute53}}, nil, good, 0, []string{"nothing has a name in"}, []string{"Allow what"}, "none"},
		"no domain":       {[]Zone{{Definition: "main", Type: ZoneNone}}, nil, nil, 0, nil, []string{"domain names", "Allow what"}, "none"},
		"both":            {[]Zone{local, there}, zoneRules("test.example.com", "Z0123"), good, 0, []string{"main: the Route 53", "far: a Route 53"}, nil, "main=Z0123"},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			r := runWith(t, options{deployments: []fakeDeployment{withZones(t, tc.zones...)}, args: []string{"--allow-new"}, dns: tc.dns}, tc.rules...)
			all := r.stdout + r.stderr
			if r.code != tc.code {
				t.Fatalf("exit %d, want %d:\n%s", r.code, tc.code, all)
			}
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("no %q in:\n%s", w, all)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(all, w) {
					t.Errorf("%q is in:\n%s", w, all)
				}
			}
			if strings.Contains(r.calls, "hosted-zone ") && strings.Contains(r.calls, "create-hosted-zone") || strings.Contains(r.calls, "change-resource-record-sets") {
				t.Errorf("it changes a zone:\n%s", r.calls)
			}
			if tc.code != 0 {
				if strings.Contains(r.calls, "cloudformation deploy") {
					t.Error("something was deployed")
				}
				return
			}
			p := parameterValues(t, deployedParameters(t, r))
			if p["DnsZoneIds"] != tc.ids {
				t.Errorf("DnsZoneIds is %q, want %q", p["DnsZoneIds"], tc.ids)
			}
			want := "arn:aws:route53:::hostedzone/NONE"
			if _, id, ok := strings.Cut(tc.ids, "="); ok {
				want = "arn:aws:route53:::hostedzone/" + id
			}
			if p["DnsZoneArns"] != want {
				t.Errorf("DnsZoneArns is %q, want %q", p["DnsZoneArns"], want)
			}
		})
	}
}

// It asks when something comes or goes, and not when the stack has it already.
func TestScriptAsksAboutNames(t *testing.T) {
	t.Parallel()
	name := "login.test.example.com"
	local := Zone{Definition: "main", Type: ZoneRoute53, Names: []string{name}}
	dns := map[string]string{"test.example.com NS": servers, "test.example.com A": "198.51.100.1"}
	stack := func(zones ...Zone) []rule {
		e := sample().Environments[0]
		e.Zones = zones
		var list []map[string]string
		for k, v := range parametersMap(zoneParameters(e)) {
			list = append(list, map[string]string{"ParameterKey": k, "ParameterValue": v})
		}
		b, _ := json.Marshal(list)
		// "A record there" would be a warning on a first run only.
		return append([]rule{
			{match: "--stack-name acme-dev-rdk-bootstrap --query Stacks[0].StackStatus", out: "UPDATE_COMPLETE"},
			{match: "--stack-name acme-dev-rdk-bootstrap --query Stacks[0].Parameters --output json", out: string(b)},
			{match: "list-resource-record-sets", out: `{"ResourceRecordSets":[{"Name":"` + name + `.","Type":"A","ResourceRecords":[{"Value":"192.0.2.1"}]}]}`},
		}, zoneRules("test.example.com", "Z0123")...)
	}
	had := local
	had.ID = "Z0123"
	more := had
	more.Names = []string{name, "old.test.example.com"}
	for n, tc := range map[string]struct {
		zones []Zone
		rules []rule
		args  []string
		code  int
		want  []string
		not   []string
	}{
		"new":                   {[]Zone{local}, stack(), nil, 1, []string{"+ " + name, "There is no terminal", "--allow-new", "already has a record"}, nil},
		"as deployed":           {[]Zone{local}, stack(had), nil, 0, []string{"These are as deployed"}, []string{"Allow", "already has a record"}},
		"one goes":              {[]Zone{local}, stack(more), nil, 1, []string{"- old.test.example.com", "--allow-removal", "destroyed first"}, []string{"+ "}},
		"one goes, allowed":     {[]Zone{local}, stack(more), []string{"--allow-removal"}, 0, nil, nil},
		"removal is not adding": {[]Zone{local}, stack(), []string{"--allow-removal"}, 1, []string{"--allow-new"}, nil},
		"all go":                {nil, stack(had), nil, 1, []string{"- " + name, "--allow-removal"}, nil},
		"never any":             {nil, stack(), nil, 0, nil, []string{"domain names"}},
		"another zone":          {[]Zone{local}, stack(Zone{Definition: "main", Type: ZoneRoute53, ID: "Z9", Names: []string{name}}), []string{"--allow-new"}, 1, []string{"+ arn:aws:route53:::hostedzone/Z0123", "- arn:aws:route53:::hostedzone/Z9"}, nil},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			r := runWith(t, options{deployments: []fakeDeployment{withZones(t, tc.zones...)}, args: tc.args, dns: dns}, tc.rules...)
			all := r.stdout + r.stderr
			if r.code != tc.code {
				t.Fatalf("exit %d, want %d:\n%s", r.code, tc.code, all)
			}
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("no %q in:\n%s", w, all)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(all, w) {
					t.Errorf("%q is in:\n%s", w, all)
				}
			}
			if tc.code != 0 && strings.Contains(r.calls, "cloudformation deploy") {
				t.Error("something was deployed")
			}
		})
	}
}

func TestScriptRefusesMalformedZones(t *testing.T) {
	t.Parallel()
	const reader, writer = "arn:aws:iam::111122223333:role/dns-read", "arn:aws:iam::111122223333:role/dns-write"
	zones := []Zone{
		{Definition: "main", Type: ZoneRoute53, Names: []string{"login.test.example.com"}},
		{Definition: "far", Type: ZoneByRole, ReadRole: reader, WriteRole: writer, Names: []string{"login.test.example.net"}},
	}
	zone := func(doc map[string]any, name string) map[string]any {
		return sub(doc, "environments", "dev", "dns_zones", name)
	}
	for want, spoil := range map[string]func(map[string]any){
		"malformed dns_zones":                                  func(d map[string]any) { sub(d, "environments", "dev")["dns_zones"] = "x" },
		"a type that this rdk does not know":                   func(d map[string]any) { zone(d, "main")["type"] = "managed" },
		"main for the environment dev that is not well formed": func(d map[string]any) { delete(zone(d, "main"), "zone_id") },
		"a malformed zone_id":                                  func(d map[string]any) { zone(d, "main")["zone_id"] = "Z1/../x" },
		"a malformed domain":                                   func(d map[string]any) { zone(d, "main")["domain"] = "*.example.com" },
		"a missing or malformed role":                          func(d map[string]any) { zone(d, "far")["read_role"] = "arn:aws:iam::111122223333:role/*" },
		"the same role for reading and writing":                func(d map[string]any) { zone(d, "far")["read_role"] = writer },
		"a malformed name":                                     func(d map[string]any) { zone(d, "main")["names"] = map[string]any{"n": "*.example.com"} },
		"whose name is not well formed":                        func(d map[string]any) { sub(d, "environments", "dev", "dns_zones")["M=x"] = zone(d, "main") },
		"DnsNames for the environment dev": func(d map[string]any) {
			sub(d, "environments", "dev", "stack_parameters")["DnsNames"] = "other.example.com"
		},
		"DnsWriteRoles for the environment dev":    func(d map[string]any) { sub(d, "environments", "dev", "stack_parameters")["DnsWriteRoles"] = reader },
		"CertificateNames for the environment dev": func(d map[string]any) { delete(sub(d, "environments", "dev", "stack_parameters"), "CertificateNames") },
	} {
		r := runWith(t, options{deployments: []fakeDeployment{theDeployment(t, func(d map[string]any) { putZones(d, zones...); spoil(d) })}, args: []string{"--allow-new"}})
		if r.code == 0 || !strings.Contains(r.stderr, want) || strings.Contains(r.calls, "deploy ") {
			t.Errorf("exit %d, want %q:\n%s", r.code, want, r.stderr)
		}
	}
}
