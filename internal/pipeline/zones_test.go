package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	zoneReader  = "arn:aws:iam::333333333333:role/dns-read"
	zoneWriter  = "arn:aws:iam::333333333333:role/dns/dns-write"
	signIn      = "login.example.com"
	signInFar   = "login.example.net"
	anyProof    = "_????????????????????????????????."
	recordAt    = "module.main.aws_route53_record.this[\"login\"]"
	loginDomain = "module.people.aws_cognito_user_pool_domain.name[0]"
)

func ownZone(id string, names ...string) depZone {
	z := depZone{Type: "route53", Domain: "example.com", ZoneID: id, Names: map[string]string{}}
	for i, n := range names {
		z.Names[strings.Repeat("n", i+1)] = n
	}
	return z
}

func farZone(id string, names ...string) depZone {
	z := ownZone(id, names...)
	z.Type, z.Domain, z.ReadRole, z.WriteRole = "by-role", "example.net", zoneReader, zoneWriter
	return z
}

func noZone() depZone { return depZone{Type: "none", Names: map[string]string{}} }

func ref(z depZone) *depZone { return &z }

// setZones gives the environment dev these zones.
func (s *sandbox) setZones(zones map[string]depZone) {
	s.t.Helper()
	s.changeDeployment(func(d *depDoc) {
		e := d.Environments["dev"]
		e.DNSZones = zones
		d.Environments["dev"] = e
	})
}

// setNames gives the roles stack parameters for domain names.
func (s *sandbox) setNames(params map[string]string) {
	s.setStack(stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, params))
}

func dnsStackDoc(change map[string]string) string {
	params := map[string]string{"ZoneId": "Z0FAR", "Names": signInFar + ",login.test.example.net", "RepositoryId": "1508062318", "ReadRoleName": "dns-read", "WriteRoleName": "dns-write"}
	maps.Copy(params, change)
	var list []map[string]string
	for k, v := range params {
		if v != "" {
			list = append(list, map[string]string{"ParameterKey": k, "ParameterValue": v})
		}
	}
	b, _ := json.Marshal(map[string]any{"Stacks": []any{map[string]any{"StackStatus": "CREATE_COMPLETE", "Parameters": list}}})
	return string(b)
}

func TestTheDeploymentVariableHasTheZones(t *testing.T) {
	t.Parallel()
	type zone = map[string]any
	names := func(n string) zone { return zone{"n": n} }
	for n, c := range map[string]struct {
		zones map[string]depZone
		stack map[string]string
		far   string
		setup []string
		plan  map[string]any // nil: it stops
		apply string         // the role in an apply
		want  []string       // what it says when it stops
	}{
		"none in the project": {nil, nil, "", nil, map[string]any{}, "", nil},
		"no domain":           {map[string]depZone{"main": noZone()}, nil, "", nil, map[string]any{"main": zone{"type": "none", "zone_id": "", "role": "", "names": zone{}}}, "", nil},
		"the id in the stack": {map[string]depZone{"main": ownZone("", signIn)}, map[string]string{"DnsZoneIds": "other=Z9,main=Z0123"}, "", nil,
			map[string]any{"main": zone{"type": "route53", "zone_id": "Z0123", "role": "", "names": names(signIn)}}, "", nil},
		"the id in the file": {map[string]depZone{"main": ownZone("Z7", signIn)}, map[string]string{"DnsZoneIds": "main=Z0123"}, "", nil,
			map[string]any{"main": zone{"type": "route53", "zone_id": "Z7", "role": "", "names": names(signIn)}}, "", nil},
		"no id":                  {map[string]depZone{"main": ownZone("", signIn)}, map[string]string{"DnsZoneIds": "none"}, "", nil, nil, "", []string{"does not know the zone of dns_zones.main", "bootstrap.sh"}},
		"an older stack":         {map[string]depZone{"main": ownZone("", signIn)}, nil, "", nil, nil, "", []string{"bootstrap.sh"}},
		"a zone called none":     {map[string]depZone{"none": ownZone("")}, map[string]string{"DnsZoneIds": "none"}, "", nil, map[string]any{"none": zone{"type": "route53", "zone_id": "", "role": "", "names": zone{}}}, "", nil},
		"and with a name":        {map[string]depZone{"none": ownZone("", signIn)}, map[string]string{"DnsZoneIds": "none"}, "", nil, nil, "", []string{"does not know the zone of dns_zones.none"}},
		"no id, and none used":   {map[string]depZone{"main": ownZone("")}, map[string]string{"DnsZoneIds": "none"}, "", nil, map[string]any{"main": zone{"type": "route53", "zone_id": "", "role": "", "names": zone{}}}, "", nil},
		"rdk's roles":            {map[string]depZone{"far": farZone("", signInFar)}, nil, dnsStackDoc(nil), nil, map[string]any{"far": zone{"type": "by-role", "zone_id": "Z0FAR", "role": zoneReader, "names": names(signInFar)}}, zoneWriter, nil},
		"roles of one's own":     {map[string]depZone{"far": farZone("Z5", signInFar)}, nil, "", nil, map[string]any{"far": zone{"type": "by-role", "zone_id": "Z5", "role": zoneReader, "names": names(signInFar)}}, zoneWriter, nil},
		"a role that is closed":  {map[string]depZone{"far": farZone("", signInFar)}, nil, dnsStackDoc(nil), []string{"FAKE_ASSUME=denied"}, nil, "", []string{"cannot read the stack rdk-dns-dns-read", "dns-roles.sh", "bootstrap.sh", "AssumeRole"}},
		"no stack":               {map[string]depZone{"far": farZone("", signInFar)}, nil, "", nil, nil, "", []string{"dns-roles.sh"}},
		"a stack without a zone": {map[string]depZone{"far": farZone("", signInFar)}, nil, dnsStackDoc(map[string]string{"ZoneId": ""}), nil, nil, "", []string{"has no zone for dns_zones.far"}},
	} {
		for _, script := range []string{"plan.sh", "apply.sh"} {
			t.Run(n+"/"+script, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, sample())
				s.setZones(c.zones)
				s.setNames(c.stack)
				s.set(c.setup...)
				if c.far != "" {
					s.set("FAKE_DNS_STACK=" + s.write("far.json", c.far))
				}
				code, out := s.run(script, "dev")
				mustNotContain(t, "output", out, "hunter2")
				if c.plan == nil {
					if code == 0 || strings.Contains(s.log(), "terraform") {
						t.Fatalf("exit %d:\n%s\n%s", code, out, s.log())
					}
					mustContain(t, "output", out, append(c.want, "::error::")...)
					return
				}
				if code != 0 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				var doc struct{ Deployment map[string]any }
				if err := json.Unmarshal([]byte(s.file(filepath.Join(s.tmp, "rdk-deployment-dev.tfvars.json"))), &doc); err != nil {
					t.Fatal(err)
				}
				got, has := doc.Deployment["dns_zones"].(map[string]any)
				if has != (len(c.plan) > 0) {
					t.Fatalf("dns_zones is there: %v", has)
				}
				if script == "apply.sh" && c.apply != "" {
					for _, z := range got {
						if z.(map[string]any)["role"] != c.apply {
							t.Errorf("the role is %v, want %s", z, c.apply)
						}
						z.(map[string]any)["role"] = zoneReader
					}
				}
				for _, z := range got { // see TestNamesThatAreLeaving
					if l, ok := z.(map[string]any)["leaving"].([]any); !ok || len(l) != 0 {
						t.Errorf("leaving is not an empty list: %v", z)
					}
					delete(z.(map[string]any), "leaving")
				}
				if has && !reflect.DeepEqual(got, c.plan) {
					t.Errorf("got  %v\nwant %v", got, c.plan)
				}
			})
		}
	}
}

// A name on its way out has records to delete, which Terraform's state knows and the deployment
// no longer does. A plan only reads, so it has none.
func TestNamesThatAreLeaving(t *testing.T) {
	t.Parallel()
	in := func(module, typ string, values map[string]any) map[string]any {
		return map[string]any{"address": module + "." + typ + ".x", "mode": "managed", "type": typ, "values": values}
	}
	of := func(module string, resources ...map[string]any) map[string]any {
		return map[string]any{"address": module, "resources": resources}
	}
	rr := func(module, name, typ string) map[string]any {
		return in(module, "aws_route53_record", recordOf("Z5", name, typ))
	}
	const far, main = "module.far", "module.main"
	state := func(modules ...map[string]any) string {
		b, _ := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{"child_modules": modules}}})
		return string(b)
	}
	full := state(
		of(far, rr(far, signInFar, "A"), rr(far, "old.example.net", "A"), rr(far, "old.example.net", "AAAA"), rr(far, "App.example.net.", "AAAA"),
			rr(far, "_0f.proof.example.net", "CNAME"), rr(far, "text.example.net", "TXT"), in(far, "aws_sqs_queue", map[string]any{"name": "hunter2"})),
		of("module.raw", rr("module.raw", "raw.example.net", "A")),
		of("module.off", rr("module.off", "off.example.com", "A")),
		of(main, rr(main, "gone.example.com", "A")))
	for n, c := range map[string]struct {
		state     string
		fail, ids string
		far, main []any
	}{
		"some":      {full, "", "main=Z0123", []any{"app.example.net", "old.example.net", "proof.example.net"}, []any{"gone.example.com"}},
		"no state":  {"", "", "none", []any{}, []any{}},
		"nonsense":  {`{"values": "hunter2"}`, "", "none", nil, nil},
		"no answer": {full, "show", "main=Z0123", nil, nil},
		"no zone":   {full, "", "none", nil, nil},
	} {
		for _, script := range []string{"plan.sh", "apply.sh"} {
			s := newSandbox(t, sample())
			s.setZones(map[string]depZone{"far": farZone("Z5", signInFar), "main": ownZone(""), "off": noZone()})
			s.setNames(map[string]string{"DnsZoneIds": c.ids})
			if c.state != "" {
				s.set("FAKE_STATE_JSON=" + s.write("state.json", c.state))
			}
			if c.fail != "" && script == "apply.sh" {
				s.set("FAKE_TF_FAIL="+c.fail, "FAKE_TF_STDERR="+s.write("err", "no\n"))
			}
			code, out := s.run(script, "dev")
			mustNotContain(t, "output", out, "hunter2", "old.example.net")
			if script == "apply.sh" && c.far == nil {
				if code == 0 || strings.Contains(s.log(), "terraform plan") || !strings.Contains(out, "::error::") {
					t.Errorf("%s: exit %d:\n%s", n, code, out)
				}
				continue
			}
			if code != 0 {
				t.Errorf("%s/%s: exit %d:\n%s", n, script, code, out)
				continue
			}
			want := map[string][]any{"far": c.far, "main": c.main, "off": {}}
			if script == "plan.sh" {
				want = map[string][]any{"far": {}, "main": {}, "off": {}}
			}
			var doc struct {
				Deployment struct {
					Account string
					Zones   map[string]struct {
						Type    string
						Leaving []any
					} `json:"dns_zones"`
				}
			}
			if err := json.Unmarshal([]byte(s.file(filepath.Join(s.tmp, "rdk-deployment-dev.tfvars.json"))), &doc); err != nil {
				t.Fatal(err)
			}
			for zone, w := range want {
				if z := doc.Deployment.Zones[zone]; !reflect.DeepEqual(z.Leaving, w) || z.Type == "" || doc.Deployment.Account == "" {
					t.Errorf("%s/%s: %s: %v, want %v", n, script, zone, z, w)
				}
			}
		}
	}
}

// One name is inside the other, and only one of them goes. The proof of the inner one is not the
// outer one's.
func TestLeavingNamesInsideEachOther(t *testing.T) {
	t.Parallel()
	const outer, inner = "example.net", "login.example.net"
	var records []map[string]any
	for _, n := range []string{outer, inner} {
		records = append(records, map[string]any{"mode": "managed", "type": "aws_route53_record", "values": recordOf("Z5", n, "A")},
			map[string]any{"mode": "managed", "type": "aws_route53_record", "values": recordOf("Z5", "_0f."+n, "CNAME")})
	}
	b, _ := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{"child_modules": []any{map[string]any{"address": "module.far", "resources": records}}}}})
	for _, c := range []struct{ names, leaving []string }{
		{[]string{inner}, []string{outer}}, {[]string{outer}, []string{inner}}, {[]string{outer, inner}, []string{}}, {nil, []string{outer, inner}},
	} {
		s := newSandbox(t, sample())
		s.setZones(map[string]depZone{"far": farZone("Z5", c.names...)})
		s.setNames(nil)
		s.set("FAKE_STATE_JSON=" + s.write("state.json", string(b)))
		if code, out := s.run("apply.sh", "dev"); code != 0 {
			t.Fatalf("%v: exit %d:\n%s", c.names, code, out)
		}
		var doc struct {
			Deployment struct {
				Zones map[string]struct{ Leaving []string } `json:"dns_zones"`
			}
		}
		if err := json.Unmarshal([]byte(s.file(filepath.Join(s.tmp, "rdk-deployment-dev.tfvars.json"))), &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc.Deployment.Zones["far"].Leaving; !reflect.DeepEqual(got, c.leaving) {
			t.Errorf("with %v in use, %v leave, want %v", c.names, got, c.leaving)
		}
	}
}

func TestMalformedZonesAreRefused(t *testing.T) {
	t.Parallel()
	for n, change := range map[string]func(*depZone){
		"type": func(z *depZone) { z.Type = "by-hand" }, "zone id": func(z *depZone) { z.ZoneID = "Z1/x" },
		"domain": func(z *depZone) { z.Domain = "*.example.net" }, "a wildcard": func(z *depZone) { z.Names = map[string]string{"n": "*.example.net"} },
		"role": func(z *depZone) { z.ReadRole = "arn:aws:iam::333333333333:role/*" }, "no role": func(z *depZone) { z.WriteRole = "" },
		"one role": func(z *depZone) { z.WriteRole = z.ReadRole }, "no names": func(z *depZone) { z.Names = nil },
		"names of none": func(z *depZone) { z.Type = "none" },
	} {
		s := newSandbox(t, sample())
		z := farZone("", signInFar)
		change(&z)
		s.setZones(map[string]depZone{"far": z})
		code, out := s.run("plan.sh", "dev")
		if code == 0 || !strings.Contains(out, "missing or malformed dns_zones") {
			t.Errorf("%s: exit %d:\n%s", n, code, out)
		}
	}
}

func TestBootstrapCheckDomainNames(t *testing.T) {
	t.Parallel()
	own := map[string]string{"DnsZoneIds": "main=Z0123", "DnsNames": signIn, "DnsProofNames": anyProof + signIn, "CertificateNames": signIn, "DnsZoneArns": "arn:aws:route53:::hostedzone/Z0123"}
	but := func(k, v string) map[string]string {
		m := maps.Clone(own)
		m[k] = v
		return m
	}
	far := map[string]string{"DnsZoneIds": "none", "DnsNames": "none.invalid", "CertificateNames": signInFar, "DnsReadRoles": zoneReader, "DnsWriteRoles": zoneWriter}
	const lacks, allows = "lacks domain names, zones or roles that the deployment file has: ", "that this branch does not have: "
	for n, c := range map[string]struct {
		zones       map[string]depZone
		stack       map[string]string
		far         string
		setup       []string
		plan, apply int
		want, not   []string
	}{
		"no names":                            {nil, nil, "", nil, 0, 0, nil, []string{"::"}},
		"nothing, by fillers":                 {map[string]depZone{"main": noZone()}, map[string]string{"DnsNames": "none.invalid", "DnsProofNames": "_none.none.invalid", "CertificateNames": "none.invalid", "DnsReadRoles": "arn:aws:iam::000000000000:role/none", "DnsWriteRoles": "arn:aws:iam::000000000000:role/none", "DnsZoneIds": "none"}, "", nil, 0, 0, nil, []string{"::"}},
		"as deployed":                         {map[string]depZone{"main": ownZone("", signIn)}, own, "", nil, 0, 0, nil, []string{"::error", "::warning", allows}},
		"a name is lacking":                   {map[string]depZone{"main": ownZone("", signIn, "app.example.com")}, own, "", nil, 0, 1, []string{lacks + "app.example.com", "bootstrap.sh"}, []string{"different parameters"}},
		"only its proof is":                   {map[string]depZone{"main": ownZone("", signIn)}, but("DnsProofNames", "_none.none.invalid"), "", nil, 0, 1, []string{lacks + signIn}, nil},
		"its proof is as an older rdk had it": {map[string]depZone{"main": ownZone("", signIn)}, but("DnsProofNames", "_*."+signIn), "", nil, 0, 1, []string{lacks + signIn}, []string{"?"}},
		"a name inside it is lacking":         {map[string]depZone{"main": ownZone("", signIn, "dev."+signIn)}, own, "", nil, 0, 1, []string{lacks + "dev." + signIn + ": ", "bootstrap.sh"}, []string{"?"}},
		"all of it is":                        {map[string]depZone{"main": ownZone("", signIn)}, nil, "", nil, 0, 1, []string{lacks + signIn}, nil},
		"another zone's id":                   {map[string]depZone{"main": ownZone("Z0999", signIn)}, own, "", nil, 0, 1, []string{lacks + "main=Z0999"}, nil},
		"the same id":                         {map[string]depZone{"main": ownZone("Z0123", signIn)}, own, "", nil, 0, 0, nil, []string{"::error", "::warning"}},
		"a name more":                         {map[string]depZone{"main": ownZone("", signIn)}, but("DnsNames", signIn+",old.example.com"), "", nil, 0, 0, []string{"::notice::", allows + "old.example.com", "bootstrap.sh again", "deployed"}, []string{"::error", "::warning"}},
		"by role":                             {map[string]depZone{"far": farZone("", signInFar)}, far, dnsStackDoc(nil), nil, 0, 0, nil, []string{"::error", "::warning"}},
		"the roles lack it":                   {map[string]depZone{"far": farZone("", signInFar, "x.example.net")}, map[string]string{"CertificateNames": signInFar + ",x.example.net", "DnsReadRoles": zoneReader, "DnsWriteRoles": zoneWriter}, dnsStackDoc(nil), nil, 0, 1, []string{"lack these names: x.example.net", "dns-roles.sh"}, nil},
		"the roles have more":                 {map[string]depZone{"far": farZone("", signInFar)}, far, dnsStackDoc(map[string]string{"Names": signInFar + ",old.example.net"}), nil, 0, 0, []string{"::notice::", "allow names that no environment of this branch has: old.example.net", "dns-roles.sh again", "deployed"}, []string{"::error", "::warning"}},
		"another project's":                   {map[string]depZone{"far": farZone("", signInFar)}, far, dnsStackDoc(map[string]string{"RepositoryId": "7"}), nil, 1, 1, []string{"is for another repository"}, nil},
		"another pair":                        {map[string]depZone{"far": farZone("", signInFar)}, far, dnsStackDoc(map[string]string{"WriteRoleName": "x"}), nil, 1, 1, []string{"another pair of roles"}, nil},
		"no roles there":                      {map[string]depZone{"far": farZone("", signInFar)}, far, "", []string{"FAKE_ASSUME=denied"}, 1, 1, []string{"cannot read the stack rdk-dns-dns-read", "dns-roles.sh"}, nil},
		"roles of one's own":                  {map[string]depZone{"far": farZone("Z5", signInFar)}, far, "", []string{"FAKE_ASSUME=denied"}, 0, 0, nil, []string{"::error", "::warning"}},
		"the role is lacking":                 {map[string]depZone{"far": farZone("", signInFar)}, map[string]string{"CertificateNames": signInFar}, "", []string{"FAKE_ASSUME=denied"}, 0, 1, []string{lacks + zoneReader + ", " + zoneWriter}, nil},
	} {
		for job, code := range map[string]int{"plan": c.plan, "apply": c.apply} {
			t.Run(n+"/"+job, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, sample())
				s.setZones(c.zones)
				s.setNames(c.stack)
				s.set(c.setup...)
				if c.far != "" {
					s.set("FAKE_DNS_STACK=" + s.write("far.json", c.far))
				}
				// The stack has no times, so an apply would wait for IAM.
				s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n")
				got, out := s.run("check-bootstrap.sh", "dev", job)
				if got != code {
					t.Fatalf("exit %d, want %d:\n%s", got, code, out)
				}
				out = strings.ReplaceAll(out, "::notice::cannot tell when", "(cannot tell when")
				mustContain(t, "output", out, c.want...)
				mustNotContain(t, "output", out, append(c.not, "hunter2")...)
				if c.far != "" && code == 0 {
					role := map[string]string{"plan": zoneReader, "apply": zoneWriter}[job]
					mustContain(t, "calls", s.log(), "describe-stacks --region us-east-1 --stack-name rdk-dns-dns-read --output json (as "+role+")")
				}
			})
		}
	}
}

// IAM takes minutes to use a role's new policy, also that of a role elsewhere.
func TestBootstrapCheckWaitsForTheRolesOfAZone(t *testing.T) {
	t.Parallel()
	at := func(age time.Duration) string {
		return time.Now().Add(-age).UTC().Format("2006-01-02T15:04:05.000000+00:00")
	}
	for n, c := range map[string]struct {
		created, updated, job string
		waits                 bool
	}{
		"just updated": {at(48 * time.Hour), at(time.Minute), "apply", true}, "just made": {at(time.Minute), "", "apply", true},
		"long ago": {at(48 * time.Hour), at(time.Hour), "apply", false}, "no time": {"", "", "apply", false}, "a plan": {at(time.Minute), "", "plan", false},
	} {
		s := newSandbox(t, sample())
		s.setZones(map[string]depZone{"far": farZone("", signInFar)})
		own := stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, map[string]string{"CertificateNames": signInFar, "DnsReadRoles": zoneReader, "DnsWriteRoles": zoneWriter})
		s.setStack(strings.Replace(own, `"StackStatus"`, `"CreationTime": "2020-01-01T00:00:00Z", "StackStatus"`, 1))
		far := dnsStackDoc(nil)
		if c.created != "" {
			far = strings.Replace(far, `"StackStatus"`, `"CreationTime": "`+c.created+`", "StackStatus"`, 1)
		}
		if c.updated != "" {
			far = strings.Replace(far, `"StackStatus"`, `"LastUpdatedTime": "`+c.updated+`", "StackStatus"`, 1)
		}
		s.set("FAKE_DNS_STACK=" + s.write("far.json", far))
		s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n")
		code, out := s.run("check-bootstrap.sh", "dev", c.job)
		if code != 0 || strings.Contains(s.log(), "sleep ") != c.waits || strings.Contains(out, "stack rdk-dns-dns-read changed") != c.waits {
			t.Errorf("%s: exit %d:\n%s\n%s", n, code, out, s.log())
		}
	}
}

// change is one resource change of a plan. A side that is nil is not there.
func change(address, typ string, before, after map[string]any, actions ...string) string {
	b, _ := json.Marshal(map[string]any{"address": address, "type": typ, "change": map[string]any{"actions": actions, "before": before, "after": after}})
	return string(b)
}

func recordOf(zone, name, typ string) map[string]any {
	return map[string]any{"zone_id": zone, "name": name, "type": typ}
}

func recordsDoc(records ...string) string {
	return `{"ResourceRecordSets": [` + strings.Join(records, ",") + `]}`
}

func record(name, typ, value string) string {
	return fmt.Sprintf(`{"Name": "%s.", "Type": "%s", "TTL": 300, "ResourceRecords": [{"Value": "%s"}]}`, name, typ, value)
}

func TestCheckRecords(t *testing.T) {
	t.Parallel()
	const rr, cert = "aws_route53_record", "aws_acm_certificate"
	makes := func(typ string) string { return change(recordAt, rr, nil, recordOf("Z0123", signIn, typ), "create") }
	has := func(zone, typ string) map[string]any { return recordOf(zone, signIn, typ) }
	certificate := change("module.people.aws_acm_certificate.name", cert, nil, map[string]any{"domain_name": signIn}, "create")
	alias := `{"Name": "` + signIn + `.", "Type": "A", "AliasTarget": {"DNSName": "d1.example.org."}}`
	proof := record("_0f."+signIn, "CNAME", "_1a.acm-validations.aws")
	const taken, moved = "makes a DNS record where there is one already", "changes the zone, or the type of zone, of a name"
	for n, c := range map[string]struct {
		plan    []string
		records string
		zone    *depZone
		stops   bool
		want    []string
		not     []string
	}{
		"free":                        {[]string{makes("A"), certificate}, recordsDoc(record("z.example.com", "A", "192.0.2.1")), nil, false, nil, []string{"::"}},
		"an alias there":              {[]string{makes("A")}, recordsDoc(alias), nil, true, []string{taken, signIn + " A an alias for d1.example.org", "perhaps on purpose", "Find out whose", "90 days", "choose another name", "Nothing has been changed"}, []string{"elete it", "remove it"}},
		"an address there":            {[]string{makes("A")}, recordsDoc(record(signIn, "A", "192.0.2.1")), nil, true, []string{signIn + " A 192.0.2.1"}, nil},
		"the other sort of address":   {[]string{makes("A")}, recordsDoc(record(signIn, "AAAA", "2001:db8::1")), nil, true, []string{taken}, nil},
		"a CNAME there":               {[]string{makes("A")}, recordsDoc(record(signIn, "CNAME", "shop.example.net")), nil, true, []string{signIn + " CNAME shop.example.net"}, nil},
		"a text there":                {[]string{makes("A")}, recordsDoc(record(signIn, "TXT", "x")), nil, false, nil, []string{"::"}},
		"a text where a CNAME goes":   {[]string{makes("CNAME")}, recordsDoc(record(signIn, "TXT", "x")), nil, true, []string{taken}, nil},
		"another name's":              {[]string{makes("A")}, recordsDoc(record("x."+signIn, "A", "192.0.2.1")), nil, false, nil, []string{"::"}},
		"our own, replaced":           {[]string{change(recordAt, rr, has("Z0123", "A"), has("Z0123", "A"), "delete", "create")}, recordsDoc(alias), nil, false, nil, []string{"::"}},
		"our own, unchanged":          {[]string{change(recordAt, rr, has("Z0123", "A"), has("Z0123", "A"), "no-op")}, recordsDoc(alias), nil, false, nil, []string{"::"}},
		"AAAA beside our own A":       {[]string{change(recordAt, rr, has("Z0123", "A"), has("Z0123", "A"), "no-op"), change("module.main.aws_route53_record.six", rr, nil, has("Z0123", "AAAA"), "create")}, recordsDoc(alias), nil, false, nil, []string{"::"}},
		"another's AAAA beside our A": {[]string{change(recordAt, rr, has("Z0123", "A"), has("Z0123", "A"), "no-op"), change("module.main.aws_route53_record.address_ipv6[\"api\"]", rr, nil, has("Z0123", "AAAA"), "create")}, recordsDoc(alias, record(signIn, "AAAA", "2001:db8::1")), nil, true, []string{taken, signIn + " AAAA 2001:db8::1", "never takes over"}, []string{"an alias for"}},
		"another's zone":              {[]string{change("module.raw.aws_route53_record.x", rr, nil, has("Z9", "A"), "create")}, "", nil, false, nil, []string{"::"}},
		"a name that is not known":    {[]string{change(recordAt, rr, nil, map[string]any{"zone_id": "Z0123", "type": "CNAME"}, "create")}, "", nil, false, nil, []string{"::"}},
		"a proof there":               {[]string{certificate}, recordsDoc(proof), nil, false, []string{"::warning::", "_0f." + signIn, "Find out who made this one"}, []string{"::error::"}},
		"our own proof":               {[]string{certificate, change("module.main.aws_route53_record.proof", rr, recordOf("Z0123", "_0f."+signIn+".", "CNAME"), nil, "no-op")}, recordsDoc(proof), nil, false, nil, []string{"::"}},
		"a proof of a name inside it": {[]string{certificate}, recordsDoc(record("_0f.dev."+signIn, "CNAME", "_1a.acm-validations.aws")), nil, false, nil, []string{"::"}},
		"a proof there, and our own of a name inside it": {[]string{certificate, change("module.main.aws_route53_record.proof", rr, recordOf("Z0123", "_1f.dev."+signIn, "CNAME"), nil, "no-op")}, recordsDoc(proof), nil, false,
			[]string{"::warning::", "_0f." + signIn}, []string{"::error::"}},
		"records that cannot be read": {[]string{makes("A")}, "", nil, true, []string{"cannot read the records of the zone Z0123", "Nothing has been changed"}, nil},
		"another zone now":            {[]string{change(recordAt, rr, has("Z0OLD", "A"), has("Z0123", "A"), "delete", "create")}, recordsDoc(), nil, true, []string{moved, signIn + " A, which is " + recordAt, "takes two deployments"}, nil},
		"from a login to a site":      {[]string{change("module.main.aws_route53_record.address[\"app\"]", rr, has("Z0123", "A"), nil, "delete"), change("module.main.aws_route53_record.site[\"app\"]", rr, nil, has("Z0123", "A"), "create")}, recordsDoc(alias), nil, true, []string{moved, "a different kind", "takes two deployments"}, nil},
		"no domain now":               {[]string{change(recordAt, rr, has("Z0123", "A"), nil, "delete")}, "", ref(noZone()), true, []string{moved}, nil},
		"the name goes":               {[]string{change(recordAt, rr, has("Z0123", "A"), nil, "delete")}, "", ref(ownZone("Z0123")), false, nil, []string{"::"}},
		"the name goes, and no id":    {[]string{change(recordAt, rr, has("Z0123", "A"), nil, "delete")}, "", ref(ownZone("")), false, nil, []string{"::"}},
		"another dns-zone":            {[]string{change("module.old.aws_route53_record.x", rr, has("Z0123", "A"), nil, "delete"), change("module.main.aws_route53_record.x", rr, has("Z0123", "A"), nil, "delete"), change("module.site.aws_route53_record.x", rr, nil, has("Z0123", "A"), "create")}, recordsDoc(alias), nil, true, []string{moved}, []string{taken}},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, sample())
			zone := ownZone("Z0123", signIn)
			if c.zone != nil {
				zone = *c.zone
			}
			if c.records == "" {
				s.set("FAKE_RECORDS_ERR=x")
			}
			s.setZones(map[string]depZone{"main": zone})
			s.setNames(nil)
			s.set("FAKE_RECORDS="+s.write("records.json", c.records), "FAKE_PLAN_JSON="+s.write("p.json", planOf(c.plan...)))
			s.connected("example.com", "ns-1.example.org ns-2.example.org")
			code, out := s.run("apply.sh", "dev")
			if (code != 0) != c.stops {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, append(c.not, "jq:")...)
			if strings.Contains(s.log(), "terraform apply") == c.stops {
				t.Errorf("calls:\n%s", s.log())
			}
		})
	}
}

// AWS gives one page, from a name on. Other names below this one can fill it, so the look for a
// proof begins where proofs are.
func TestCheckRecordsLooksForAProofWhereProofsAre(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.setZones(map[string]depZone{"main": ownZone("Z0123", "example.com", signIn)})
	s.set("FAKE_RECORDS="+s.write("records.json", recordsDoc()), "FAKE_PLAN_JSON="+s.write("p.json", planOf(
		change("module.people.aws_acm_certificate.name", "aws_acm_certificate", nil, map[string]any{"domain_name": "example.com"}, "create"))))
	s.connected("example.com", "ns-1.example.org ns-2.example.org")
	if code, out := s.run("plan.sh", "dev"); code != 0 || strings.Contains(out, "::") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "--hosted-zone-id Z0123 --start-record-name _.example.com ")
}

// connected makes the fake aws have the zone, and the zone above it name these servers for it.
func (s *sandbox) connected(zone, servers string) {
	s.set("FAKE_ZONE="+zone, "FAKE_NS="+s.write("ns", "com ns.nic.example\n"+zone+" "+servers+"\n"))
}

// AWS proves no certificate in a zone that the internet does not use, and Terraform waits half an hour
// for it. So a plan warns, and a deployment stops.
func TestCheckRecordsLooksWhetherTheZoneIsConnected(t *testing.T) {
	t.Parallel()
	const cert, waits, isnt = "aws_acm_certificate", "aws_acm_certificate_validation", "example.com isn't connected yet"
	named := map[string]any{"domain_name": signIn}
	makes := []string{change("module.people."+cert+".name[0]", cert, nil, named, "create"), change("module.people."+waits+".name[0]", waits, nil, map[string]any{}, "create")}
	managed := ownZone("Z0123", signIn)
	managed.Type = "managed"
	outside := ownZone("Z0123", "login.example.net") // of another definition, and not in the plan
	for n, c := range map[string]struct {
		zone    depZone
		plan    []string
		servers string // what the zone above has; - is that nobody answers
		noZone  bool
		stops   bool
		want    []string
		not     []string
	}{
		"connected":             {zone: managed, plan: makes, servers: "ns-1.example.org ns-2.example.org", not: []string{"::"}},
		"one of its servers":    {zone: managed, plan: makes, servers: "ns-2.example.org ns-9.example.org", not: []string{"::"}},
		"not connected":         {zone: managed, plan: makes, stops: true, want: []string{isnt, "add an NS record for example.com", "ns-1.example.org ns-2.example.org"}, not: []string{"other servers"}},
		"another zone in use":   {zone: managed, plan: makes, servers: "ns-8.example.org", stops: true, want: []string{isnt, "other servers for it now: ns-8.example.org", "Find out what is in that zone"}},
		"route53 too":           {zone: ownZone("Z0123", signIn), plan: makes, stops: true, want: []string{isnt}},
		"by role, not looked":   {zone: farZone("Z0123", signIn), plan: makes, not: []string{isnt}},
		"it waits since before": {zone: managed, plan: []string{change("module.people."+cert+".name[0]", cert, named, named, "no-op"), makes[1]}, stops: true, want: []string{isnt}},
		"proved long ago":       {zone: managed, plan: []string{change("module.people."+cert+".name[0]", cert, named, named, "no-op")}, not: []string{"::"}},
		"another module's":      {zone: managed, plan: []string{change("module.people."+cert+".name[0]", cert, named, named, "no-op"), change("module.other."+waits+".x", waits, nil, map[string]any{}, "create")}, not: []string{"::"}},
		"a name elsewhere":      {zone: outside, plan: makes, not: []string{"::"}},
		"nobody answers":        {zone: managed, plan: makes, servers: "-", want: []string{"::warning::nobody could say", "NS record for example.com, with: ns-1.example.org ns-2.example.org"}},
		"the zone is not read":  {zone: managed, plan: makes, noZone: true, want: []string{"::warning::cannot read the name servers of the zone Z0123"}, not: []string{"AccessDenied"}},
	} {
		for _, script := range []string{"plan.sh", "apply.sh"} {
			t.Run(n+", "+script, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, sample())
				s.setZones(map[string]depZone{"main": c.zone})
				s.set("FAKE_RECORDS="+s.write("records.json", recordsDoc()), "FAKE_PLAN_JSON="+s.write("p.json", planOf(c.plan...)))
				if c.servers == "" {
					s.connected("example.com", "")
					s.set("FAKE_NS=" + s.write("ns", "com ns.nic.example\n"))
				} else if c.servers != "-" {
					s.connected("example.com", c.servers)
				} else {
					s.set("FAKE_ZONE=example.com")
				}
				if c.noZone {
					s.set("FAKE_ZONE=")
				}
				code, out := s.run(script, "dev")
				if stops := c.stops && script == "apply.sh"; (code != 0) != stops {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				mustContain(t, "output", out, c.want...)
				mustNotContain(t, "output", out, append(c.not, "jq:")...)
				switch {
				case c.stops && script == "apply.sh":
					mustContain(t, "output", out, "::error::", "Nothing has been changed. Then run this deployment again.")
					mustNotContain(t, "calls", s.log(), "terraform apply")
				case c.stops:
					mustContain(t, "output", out, "::warning::", "The deployment of dev stops until then")
				}
				if c.zone.Type == "managed" && len(c.plan) == 2 && c.servers != "-" && !c.noZone && c.stops {
					mustContain(t, "calls", s.log(), "+norecurse +time=3 +tries=1 @ns.nic.example example.com. NS")
				}
			})
		}
	}
}

// A zone elsewhere is read with its role, and the plan's is the one that reads.
func TestCheckRecordsTakesOnTheRole(t *testing.T) {
	t.Parallel()
	for script, role := range map[string]string{"plan.sh": zoneReader, "apply.sh": zoneWriter} {
		s := newSandbox(t, sample())
		s.setZones(map[string]depZone{"far": farZone("Z5", signInFar)})
		s.set("FAKE_RECORDS="+s.write("records.json", recordsDoc(record(signInFar, "A", "192.0.2.1"))),
			"FAKE_PLAN_JSON="+s.write("p.json", planOf(change("module.far.aws_route53_record.x", "aws_route53_record", nil, recordOf("Z5", signInFar, "A"), "create"))))
		code, out := s.run(script, "dev")
		if code == 0 {
			t.Errorf("%s passes:\n%s", script, out)
		}
		mustContain(t, "output", out, signInFar+" A 192.0.2.1")
		mustNotContain(t, "output", out, "hunter2")
		mustContain(t, "calls", s.log(), "--hosted-zone-id Z5 --start-record-name "+signInFar+" --no-paginate --output json (as "+role+")")
	}
}

// Cognito refuses a login name until the name above it has an A record.
func TestCheckRecordsLooksAboveALoginName(t *testing.T) {
	t.Parallel()
	login := func(domain string) string {
		return change(loginDomain, "aws_cognito_user_pool_domain", nil, map[string]any{"domain": domain}, "create")
	}
	record := func(resource, name, typ string, actions ...string) []string {
		var before, after map[string]any
		if actions[0] != "create" {
			before = recordOf("Z0123", name, typ)
		}
		if actions[0] != "delete" {
			after = recordOf("Z0123", name, typ)
		}
		return []string{change("module."+resource+"[\"app\"]", "aws_route53_record", before, after, actions...)}
	}
	const site, none, warned = "main.aws_route53_record.site", "example.org 192.0.2.1\n", "::warning::example.com has no A record"
	for n, c := range map[string]struct {
		domain, dns string
		want        string
		more        []string
	}{
		"there":         {signIn, "example.com 192.0.2.1\n", "", nil},
		"not there":     {signIn, "example.org 192.0.2.1\n", warned, nil},
		"nobody says":   {signIn, "", "::notice::nobody could say whether example.com", nil},
		"Cognito's own": {"acme-dev-people", "example.org 192.0.2.1\n", "", nil},
		// The pool waits for the record of a site of its own zone, and for no other.
		"a new site above it":         {signIn, none, "", record(site, "example.com", "A", "create")},
		"a site above it, there":      {signIn, none, "", record(site, "Example.com.", "A", "no-op")},
		"a site above it, that goes":  {signIn, none, warned, record(site, "example.com", "A", "delete")},
		"a site beside it":            {signIn, none, warned, record(site, "www.example.com", "A", "create")},
		"a site further up":           {"login.app.example.com", none, "::warning::app.example.com has no A record", record(site, "example.com", "A", "create")},
		"only IPv6 above it":          {signIn, none, warned, record(site+"_ipv6", "example.com", "AAAA", "create")},
		"a login name above it":       {signIn, none, warned, record("main.aws_route53_record.address", "example.com", "A", "create")},
		"a site above it, other zone": {signIn, none, warned, record("other.aws_route53_record.site", "example.com", "A", "create")},
		"a record of the user's own":  {signIn, none, warned, record("mine.aws_route53_record.x", "example.com", "A", "create")},
		"an API's":                    {"", none, "", nil},
	} {
		s := newSandbox(t, sample())
		s.setZones(map[string]depZone{"main": ownZone("Z0123", signIn, "example.com", "login.app.example.com"), "other": ownZone("Z0123")})
		s.set("FAKE_RECORDS=" + s.write("records.json", recordsDoc()))
		if c.dns != "" {
			s.set("FAKE_DNS=" + s.write("dns", c.dns))
		}
		plan := login(c.domain)
		if c.domain == "" { // API Gateway asks for nothing above a name
			plan = change("module.core.aws_apigatewayv2_domain_name.this[0]", "aws_apigatewayv2_domain_name", nil, map[string]any{"domain_name": signIn}, "create")
		}
		s.set("FAKE_PLAN_JSON=" + s.write("p.json", planOf(append([]string{plan}, c.more...)...)))
		code, out := s.run("apply.sh", "dev")
		if code != 0 || c.want == "" && strings.Contains(out, "::") || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d, want %q:\n%s", n, code, c.want, out)
		}
	}
}

// callsPool is a plan in which the module people has that source.
func callsPool(plan, source string) string {
	return strings.Replace(plan, `"resource_changes"`, `"configuration": {"root_module": {"module_calls": {"people": {"source": "`+source+`"}}}}, "resource_changes"`, 1)
}

// A passkey belongs to the name that people log in at. So a protected pool that is there keeps it.
func TestCheckDeletionsKeepsALoginName(t *testing.T) {
	t.Parallel()
	const refused = "adds, changes or removes the domain name of the login pages"
	domain := func(pool, name string) map[string]any {
		d := map[string]any{"domain": name}
		if pool != "" {
			d["user_pool_id"] = pool
		}
		return d
	}
	pool := func(typ, protection, was, will string, actions ...string) string {
		side := func(name string) map[string]any {
			if typ == ordinaryPoolType {
				d := map[string]any{"id": "ours", "deletion_protection": protection, "web_authn_configuration": []any{}}
				if name != "" {
					d["web_authn_configuration"] = []any{map[string]any{"relying_party_id": name}}
				}
				return d
			}
			props := map[string]any{"DeletionProtection": protection}
			if name != "" {
				props["WebAuthnRelyingPartyID"] = name
			}
			b, _ := json.Marshal(props)
			return map[string]any{"id": "ours", "type_name": "AWS::Cognito::UserPool", "desired_state": string(b), "properties": string(b)}
		}
		var before, after map[string]any
		if actions[0] != "create" {
			before = side(was)
		}
		if actions[0] != "delete" {
			after = side(will)
		}
		return change("module.people."+typ+".pool", typ, before, after, actions...)
	}
	const dt = "aws_cognito_user_pool_domain"
	for _, typ := range []string{cloudControlType, ordinaryPoolType} {
		for n, c := range map[string]struct {
			plan  []string
			stops bool
			says  string
		}{
			"added":                         {[]string{pool(typ, "ACTIVE", "", signIn, "update"), change(loginDomain, dt, nil, domain("ours", signIn), "create")}, true, signIn + ", of the pool"},
			"only the domain":               {[]string{pool(typ, "ACTIVE", "", "", "no-op"), change(loginDomain, dt, nil, domain("ours", signIn), "create")}, true, signIn},
			"its pool is not known":         {[]string{pool(typ, "ACTIVE", "", "", "update"), change(loginDomain, dt, nil, domain("", signIn), "create")}, true, signIn},
			"only the passkeys":             {[]string{pool(typ, "ACTIVE", "", signIn, "update")}, true, signIn},
			"changed":                       {[]string{pool(typ, "ACTIVE", signIn, "in.example.com", "update"), change(loginDomain, dt, domain("ours", signIn), domain("ours", "in.example.com"), "delete", "create")}, true, "in.example.com and " + signIn},
			"removed":                       {[]string{pool(typ, "ACTIVE", signIn, "", "update"), change(loginDomain, dt, domain("ours", signIn), nil, "delete")}, true, signIn},
			"the pool is new":               {[]string{pool(typ, "ACTIVE", "", signIn, "create"), change(loginDomain, dt, nil, domain("", signIn), "create")}, false, ""},
			"not protected":                 {[]string{pool(typ, "INACTIVE", "", signIn, "update"), change(loginDomain, dt, nil, domain("ours", signIn), "create")}, false, ""},
			"a retry, as the domain failed": {[]string{pool(typ, "ACTIVE", signIn, signIn, "no-op"), change(loginDomain, dt, nil, domain("ours", signIn), "create")}, false, ""},
			"and the pool changes too":      {[]string{pool(typ, "ACTIVE", signIn, signIn, "update"), change(loginDomain, dt, nil, domain("", signIn), "create")}, false, ""},
			"another name than passkeys'":   {[]string{pool(typ, "ACTIVE", signIn, signIn, "no-op"), change(loginDomain, dt, domain("ours", signIn), domain("ours", signIn), "no-op"), change("module.people.aws_cognito_user_pool_domain.more", dt, nil, domain("ours", "in.example.com"), "create")}, true, "in.example.com"},
			// Only rdk's own module says that nobody can have used the name without these.
			"given up, never made":      {[]string{pool(typ, "ACTIVE", signIn, "", "update")}, typ == ordinaryPoolType, signIn},
			"another, first never made": {[]string{pool(typ, "ACTIVE", signIn, "in.example.com", "update"), change(loginDomain, dt, nil, domain("ours", "in.example.com"), "create")}, typ == ordinaryPoolType, signIn},
			"given up, an address left": {[]string{pool(typ, "ACTIVE", signIn, "", "update"), change(recordAt, "aws_route53_record", recordOf("Z1", signIn, "A"), nil, "delete")}, true, signIn},
			"given up, a domain left":   {[]string{pool(typ, "ACTIVE", signIn, "", "update"), change("aws_cognito_user_pool_domain.x", dt, domain("theirs", signIn), domain("theirs", signIn), "no-op")}, true, signIn},
			"another pool's":            {[]string{pool(typ, "ACTIVE", "", "", "no-op"), change("module.staff.aws_cognito_user_pool_domain.name[0]", dt, nil, domain("", signIn), "create")}, false, ""},
			"unchanged":                 {[]string{pool(typ, "ACTIVE", signIn, signIn, "update"), change(loginDomain, dt, domain("ours", signIn), domain("ours", signIn), "no-op")}, false, ""},
			"another setting of it":     {[]string{pool(typ, "ACTIVE", signIn, signIn, "no-op"), change(loginDomain, dt, domain("ours", signIn), domain("ours", signIn), "update")}, false, ""},
			"an address of Cognito's":   {[]string{pool(typ, "ACTIVE", "", "", "no-op"), change(loginDomain, dt, nil, domain("ours", "acme-dev-people"), "create")}, false, ""},
		} {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", callsPool(planOf(c.plan...), "./modules/user-pool")))
			if (code != 0) != c.stops || strings.Contains(out, refused) != c.stops || c.stops && strings.Count(out, "::error::") != 1 || !c.stops && strings.Contains(out, "::") {
				t.Errorf("%s/%s: exit %d:\n%s", n, typ, code, out)
				continue
			}
			if c.stops {
				mustContain(t, n, out, c.says, "passkeys", "deletion_protection: false", "Nothing has been changed", "module.people."+typ+".pool")
			}
		}
	}
}

// Somebody deleted the domain by hand: people had passkeys for it.
func TestCheckDeletionsSeesADomainThatWasDeletedByHand(t *testing.T) {
	t.Parallel()
	side := func(rp string) map[string]any {
		return map[string]any{"id": "ours", "type_name": "AWS::Cognito::UserPool", "properties": `{"DeletionProtection": "ACTIVE"}`, "desired_state": `{"WebAuthnRelyingPartyID": "` + rp + `"}`}
	}
	plan := callsPool(planOf(change("module.people.aws_cloudcontrolapi_resource.pool", cloudControlType, side(signIn), side(""), "update")), "./modules/user-pool")
	drift := change("module.people.aws_cognito_user_pool_domain.own[0]", "aws_cognito_user_pool_domain", map[string]any{"domain": signIn}, nil, "delete")
	for text, stops := range map[string]bool{plan: false, strings.Replace(plan, `"resource_changes"`, `"resource_drift": [`+drift+`], "resource_changes"`, 1): true} {
		s := newSandbox(t, sample())
		if code, out := s.run("check-deletions.sh", "dev", s.write("p.json", text)); (code != 0) != stops {
			t.Errorf("exit %d, want it to stop: %v\n%s", code, stops, out)
		}
	}
}

// Only rdk's own module keeps a pool, its domain and its records in one state. A pool of somebody's own
// Terraform can have them elsewhere, so a plan without them does not say that nobody used the name.
func TestCheckDeletionsKeepsTheNameOfAPoolOfYourOwn(t *testing.T) {
	t.Parallel()
	side := func(rp string) map[string]any {
		return map[string]any{"id": "ours", "type_name": "AWS::Cognito::UserPool", "properties": `{"DeletionProtection": "ACTIVE"}`, "desired_state": `{"WebAuthnRelyingPartyID": "` + rp + `"}`}
	}
	pool := func(address string) string {
		return planOf(change(address, cloudControlType, side(signIn), side(""), "update"))
	}
	const ours, rdks = "module.people.aws_cloudcontrolapi_resource.pool", "./modules/user-pool"
	for n, c := range map[string]struct {
		plan  string
		stops bool
	}{
		"rdk's":                       {callsPool(pool(ours), rdks), false},
		"a module of your own":        {callsPool(pool(ours), "../terraform/people"), true},
		"in a module of a module":     {callsPool(pool("module.mine."+ours), rdks), true},
		"another module":              {callsPool(pool("module.news.aws_cloudcontrolapi_resource.pool"), rdks), true},
		"in no module":                {callsPool(pool("aws_cloudcontrolapi_resource.pool"), rdks), true},
		"the plan does not say whose": {pool(ours), true},
	} {
		s := newSandbox(t, sample())
		if code, out := s.run("check-deletions.sh", "dev", s.write("p.json", c.plan)); (code != 0) != c.stops || strings.Contains(out, "cannot read the plan") {
			t.Errorf("%s: exit %d, want it to stop: %v\n%s", n, code, c.stops, out)
		}
	}
}

func TestPlanSummaryOfALoginName(t *testing.T) {
	t.Parallel()
	const dt = "aws_cognito_user_pool_domain"
	there := change("module.people.aws_cognito_user_pool.pool", ordinaryPoolType, map[string]any{"id": "ours", "deletion_protection": "INACTIVE"}, map[string]any{"id": "ours", "deletion_protection": "INACTIVE"}, "no-op")
	named := map[string]any{"id": "ours", "deletion_protection": "ACTIVE", "web_authn_configuration": []any{map[string]any{"relying_party_id": signIn}}}
	retried := change("module.people.aws_cognito_user_pool.pool", ordinaryPoolType, named, named, "no-op")
	made := change(loginDomain, dt, nil, map[string]any{"domain": signIn, "user_pool_id": "ours"}, "create")
	gone := []string{
		change("module.old.aws_route53_record.x", "aws_route53_record", recordOf("Z1", signIn, "A"), nil, "delete"),
		change("module.old.aws_acm_certificate.y", "aws_acm_certificate", map[string]any{"domain_name": signIn}, nil, "delete"),
		change("module.old.aws_acm_certificate_validation.z", "aws_acm_certificate_validation", map[string]any{"id": "x"}, nil, "delete"),
	}
	const warning = "gives the login pages of a user pool a domain name"
	for n, c := range map[string]struct {
		plan []string
		want bool
	}{"a pool that is there": {[]string{there, made}, true}, "a retry": {[]string{retried, made}, false}, "a new pool": {[]string{made}, false}, "what a name needs goes": {gone, false}} {
		s := newSandbox(t, sample())
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", planOf(c.plan...)))
		if code != 0 || strings.Contains(out, warning) != c.want || strings.Contains(out, "resources of your own") || strings.Contains(out, signIn) {
			t.Errorf("%s: exit %d:\n%s", n, code, out)
		}
	}
}

// Whoever has an API's name finds nothing there once it is changed or removed. No data goes with it, so
// the plan says it, and nothing stops.
func TestPlanSummaryOfAnAPIsName(t *testing.T) {
	t.Parallel()
	const at, dt = "module.core.aws_apigatewayv2_domain_name.this[0]", "aws_apigatewayv2_domain_name"
	const name, warning = "api.example.com", "changes or removes the name of an API: `" + at + "`"
	was, will := map[string]any{"domain_name": name}, map[string]any{"domain_name": "api2.example.com"}
	mapping := func(actions ...string) string {
		return change("module.core.aws_apigatewayv2_api_mapping.this[0]", "aws_apigatewayv2_api_mapping", was, will, actions...)
	}
	rest := []string{
		change("module.core.aws_acm_certificate.name[0]", "aws_acm_certificate", was, nil, "delete"),
		change("module.core.aws_acm_certificate_validation.name[0]", "aws_acm_certificate_validation", map[string]any{"id": "x"}, nil, "delete"),
		mapping("delete"),
	}
	for n, c := range map[string]struct {
		plan []string
		want bool
	}{
		"a new one":        {[]string{change(at, dt, nil, was, "create"), mapping("create")}, false},
		"another setting":  {[]string{change(at, dt, was, was, "update")}, false},
		"another name":     {[]string{change(at, dt, was, will, "create", "delete"), mapping("delete", "create")}, true},
		"no name any more": {append([]string{change(at, dt, was, nil, "delete")}, rest...), true},
	} {
		s := newSandbox(t, sample())
		plan := s.write("p.json", planOf(c.plan...))
		code, out := s.run("plan-summary.sh", "dev", "false", plan)
		if code != 0 || strings.Contains(out, warning) != c.want || strings.Contains(out, "resources of your own") || strings.Contains(out, "example.com") {
			t.Errorf("%s: exit %d:\n%s", n, code, out)
		}
		if code, out := s.run("check-deletions.sh", "dev", plan); code != 0 {
			t.Errorf("%s: the deployment stops: exit %d:\n%s", n, code, out)
		}
	}
}
