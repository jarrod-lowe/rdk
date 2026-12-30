package bootstrap

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

const (
	readerARN = "arn:aws:iam::111122223333:role/dns-read"
	writerARN = "arn:aws:iam::111122223333:role/dns-write"

	// anyProof is how the names of the records begin that a role may make to prove a name: _, and
	// 32 characters. aProof is how one that AWS asks for begins.
	anyProof = "_????????????????????????????????."
	aProof   = "_0123456789abcdef0123456789abcdef."
)

// Each parameter has what its zones give it, sorted and once, and what matches nothing if
// there is nothing.
func TestZoneParameters(t *testing.T) {
	t.Parallel()
	const none = "arn:aws:iam::000000000000:role/none"
	for name, c := range map[string]struct {
		zones []Zone
		want  map[string]string // what differs from an environment without names
	}{
		"no zone":       {},
		"a type none":   {zones: []Zone{{Definition: "main", Type: ZoneNone}}},
		"no name in it": {zones: []Zone{{Definition: "main", Type: ZoneRoute53, ID: "Z0123"}}},
		"a zone here": {[]Zone{{Definition: "main", Type: ZoneRoute53, ID: "Z0123", Names: []string{"login.example.com", "app.example.com"}}}, map[string]string{
			"CertificateNames": "app.example.com,login.example.com", "DnsNames": "app.example.com,login.example.com",
			"DnsProofNames": anyProof + "app.example.com," + anyProof + "login.example.com", "DnsZoneArns": "arn:aws:route53:::hostedzone/Z0123", "DnsZoneIds": "main=Z0123"}},
		"a zone here that is still to be found": {[]Zone{{Definition: "main", Type: ZoneRoute53, Names: []string{"login.example.com"}}}, map[string]string{
			"CertificateNames": "login.example.com", "DnsNames": "login.example.com", "DnsProofNames": anyProof + "login.example.com"}},
		"a zone reached by role": {[]Zone{{Definition: "main", Type: ZoneByRole, ID: "Z0123", ReadRole: readerARN, WriteRole: writerARN, Names: []string{"login.example.com"}}}, map[string]string{
			"CertificateNames": "login.example.com", "DnsReadRoles": readerARN, "DnsWriteRoles": writerARN}},
		"one name inside another": {[]Zone{{Definition: "main", Type: ZoneRoute53, ID: "Z0123", Names: []string{"login.example.com", "example.com"}}}, map[string]string{
			"CertificateNames": "example.com,login.example.com", "DnsNames": "example.com,login.example.com",
			"DnsProofNames": anyProof + "example.com," + anyProof + "login.example.com", "DnsZoneArns": "arn:aws:route53:::hostedzone/Z0123", "DnsZoneIds": "main=Z0123"}},
		"one with no name any more": {[]Zone{{Definition: "main", Type: ZoneByRole, ReadRole: readerARN, WriteRole: writerARN}}, map[string]string{
			"DnsReadRoles": readerARN, "DnsWriteRoles": writerARN}},
		"several, two with the same roles": {[]Zone{
			{Definition: "other", Type: ZoneRoute53, ID: "Z0456", Names: []string{"login.example.net"}},
			{Definition: "main", Type: ZoneRoute53, ID: "Z0123", Names: []string{"login.example.com"}},
			{Definition: "a", Type: ZoneByRole, ReadRole: readerARN, WriteRole: writerARN, Names: []string{"a.example.org"}},
			{Definition: "b", Type: ZoneByRole, ReadRole: readerARN, WriteRole: writerARN, Names: []string{"b.example.org"}},
		}, map[string]string{
			"CertificateNames": "a.example.org,b.example.org,login.example.com,login.example.net", "DnsNames": "login.example.com,login.example.net",
			"DnsProofNames": anyProof + "login.example.com," + anyProof + "login.example.net", "DnsZoneArns": "arn:aws:route53:::hostedzone/Z0123,arn:aws:route53:::hostedzone/Z0456",
			"DnsZoneIds": "main=Z0123,other=Z0456", "DnsReadRoles": readerARN, "DnsWriteRoles": writerARN}},
	} {
		want := map[string]string{"CertificateNames": "none.invalid", "DnsNames": "none.invalid", "DnsProofNames": "_none.none.invalid",
			"DnsZoneArns": "arn:aws:route53:::hostedzone/NONE", "DnsZoneIds": "none", "DnsReadRoles": none, "DnsWriteRoles": none}
		for k, v := range c.want {
			want[k] = v
		}
		got := parametersMap(zoneParameters(Environment{Zones: c.zones}))
		if len(got) != len(want) {
			t.Errorf("%s: %v", name, got)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s is %q, want %q", name, k, got[k], v)
			}
			// CloudFormation applies the pattern to each value of a list.
			p := at(t, rolesDoc(t), "Parameters."+k).(map[string]any)
			re := regexp.MustCompile(p["AllowedPattern"].(string))
			values := []string{got[k]}
			if p["Type"] == "CommaDelimitedList" {
				values = strings.Split(got[k], ",")
			}
			for _, v := range values {
				if !re.MatchString(v) {
					t.Errorf("%s: %s does not take %q", name, k, v)
				}
			}
		}
	}
	gov := parametersMap(zoneParameters(Environment{Environment: naming.Environment{Region: "us-gov-west-1"}}))
	if gov["DnsZoneArns"] != "arn:aws-us-gov:route53:::hostedzone/NONE" || gov["DnsReadRoles"] != "arn:aws-us-gov:iam::000000000000:role/none" {
		t.Errorf("in GovCloud: %v", gov)
	}
}

// A wildcard in one of them would change what the permissions mean.
func TestTheTemplateTakesNoWildcardForNames(t *testing.T) {
	t.Parallel()
	doc := rolesDoc(t)
	for param, bad := range map[string][]string{
		"DnsZoneArns": {"*", "arn:aws:route53:::hostedzone/*", "arn:aws:route53:::hostedzone/Z?", ""},
		"DnsNames":    {"*", "*.example.com", "login.*", "example", "_*.login.example.com", anyProof + "login.example.com", "Login.example.com", ""},
		"DnsProofNames": {"*", "_*", "_*.com", "*.example.com", "_*.*.example.com", "login.example.com", "",
			"_*.login.example.com", anyProof + "com", anyProof + "*.example.com", anyProof[1:] + "example.com", strings.Replace(anyProof, "?", "", 1) + "example.com", "_?" + anyProof[1:] + "example.com"},
		"CertificateNames": {"*.example.com", ""},
		"DnsReadRoles":     {"*", "arn:aws:iam::*:role/x", "arn:aws:iam::111122223333:role/*", "arn:aws:iam::111122223333:root", ""},
		"DnsWriteRoles":    {"*", "arn:aws:iam::*:role/x", "arn:aws:iam::111122223333:role/*", "arn:aws:iam::111122223333:root", ""},
		"DnsZoneIds":       {"", "main", "main=", "main=*", "main=Z1,", "main=Z1;x=Z2"},
	} {
		re := regexp.MustCompile(at(t, doc, "Parameters."+param+".AllowedPattern").(string))
		for _, v := range bad {
			if re.MatchString(v) {
				t.Errorf("%s takes %q", param, v)
			}
		}
	}
}

// What CheckZones counts is what the template has.
func TestTheRoomForNames(t *testing.T) {
	t.Parallel()
	const around = len(`{"Version":"2012-10-17","Statement":}`)
	measure := func(f fill) (web, plan, apply int) {
		return size(t, webStatements(t, rolesDoc(t), f)) + around, size(t, inlineStatements(t, rolesDoc(t), "PlanRole", f)), size(t, inlineStatements(t, rolesDoc(t), "ApplyRole", f))
	}
	f := longest()
	web, plan, apply := measure(f)
	for what, n := range map[string][2]int{"webOwn": {web, webOwn}, "planOwn": {plan, planOwn}, "applyOwn": {apply, applyOwn}} {
		if n[0] != n[1] {
			t.Errorf("%s is %d, and the template has %d", what, n[1], n[0])
		}
	}
	long := func(n int) string { return strings.Repeat("n", n-len(".example.com")) + ".example.com" }
	zone := func(names ...string) Environment {
		return Environment{Environment: naming.Environment{Name: "dev"}, Zones: []Zone{{Definition: "main", Type: ZoneRoute53, Names: names}}}
	}
	for n, c := range map[string]struct {
		env  Environment
		want string
	}{
		"none":                        {Environment{}, ""},
		"three common names":          {zone(long(30), "x"+long(30), "y"+long(30)), ""},
		"one of the longest":          {zone(long(63)), ""},
		"far too many":                {zone(strings.Split(strings.Repeat(long(60)+" ", 1)+strings.Join(manyNames(40), " "), " ")...), "the apply role's policy for websites would be"},
		"too long for CloudFormation": {zone(manyNames(400)...), "and CloudFormation takes 4096"},
	} {
		err := CheckZones(c.env)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", n, err, c.want)
		}
	}
	// The count may be a little high, never low: what is said to fit does.
	f.dns = withNames()
	web2, plan2, apply2 := measure(f)
	count := func(values ...[]string) (n int) {
		for _, v := range values {
			b, _ := json.Marshal(v)
			n += len(b)
		}
		return n
	}
	d := f.dns
	for what, n := range map[string][2]int{
		"web":   {web2, webOwn + count(d.zones, d.zones, d.zones, d.own, d.proofs, d.certificates, d.writeRoles)},
		"plan":  {plan2, planOwn + count(d.zones, d.readRoles, d.readRoles)},
		"apply": {apply2, applyOwn + count(d.writeRoles)},
	} {
		if n[0] > n[1] {
			t.Errorf("%s: counted %d, and the policy has %d", what, n[1], n[0])
		}
	}
}

func manyNames(n int) []string {
	var out []string
	for i := range n {
		out = append(out, "login-"+strings.Repeat("a", i%20)+string(rune('a'+i%26))+".example.com")
	}
	return out
}
