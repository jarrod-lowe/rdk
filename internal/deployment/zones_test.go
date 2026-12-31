package deployment

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	readRole  = "arn:aws:iam::111122223333:role/dns-read"
	writeRole = "arn:aws:iam::111122223333:role/dns-write"
	anyProof  = "_????????????????????????????????."
	aZoneID   = "Z0123456789ABCDEFGHIJ"
)

func ours() DNSZone { return DNSZone{Type: ZoneRoute53, Domain: "example.com"} }
func byRole() DNSZone {
	return DNSZone{ZoneByRole, "example.com", aZoneID, readRole, writeRole, nil, nil}
}

func loginOf(user, name string) ViewName {
	return ViewName{Name: name, User: user, What: "a login name", MaxLength: 63, Partition: "aws", AddressAbove: true}
}

// zoneFile is checkFile with what the zones are in dev and in prod.
func zoneFile(dev, prod map[string]DNSZone) File {
	f := checkFile()
	f.Environments["dev"] = Environment{Region: "ap-southeast-2", DNSZones: dev}
	f.Environments["prod"] = Environment{Region: "ap-southeast-2", DNSZones: prod}
	return f
}

func TestCheckZones(t *testing.T) {
	none := map[string]DNSZone{"main": {Type: ZoneNone}}
	one := func(change func(*DNSZone)) map[string]DNSZone {
		z := ours()
		change(&z)
		return map[string]DNSZone{"main": z}
	}
	role := func(change func(*DNSZone)) map[string]DNSZone {
		z := byRole()
		change(&z)
		return map[string]DNSZone{"main": z}
	}
	const dev = " environments.dev.dns_zones.main"
	bare := func(z *DNSZone) { z.Names = map[string]string{"site": "example.com"} }
	twoNames := func(first, second string) []ViewName {
		return []ViewName{loginOf("people", first), loginOf("others", second)}
	}
	many := func(n int) (out []ViewName) {
		for i := range n {
			out = append(out, loginOf(fmt.Sprintf("p%d", i), fmt.Sprintf("a-name-of-thirty-letters-or-so%d", i)))
		}
		return out
	}
	for name, tt := range map[string]struct {
		dev, prod map[string]DNSZone
		uses      []ViewName
		region    string // of dev
		want      []string
		says      string // in the first summary or hint
	}{
		"all three types":               {dev: one(func(*DNSZone) {}), prod: none},
		"by role":                       {dev: role(func(*DNSZone) {}), prod: none},
		"by role, with the ID to find":  {dev: role(func(z *DNSZone) { z.ZoneID = "" }), prod: none},
		"a full name of its own":        {dev: one(func(z *DNSZone) { z.Names = map[string]string{"login": "signin.example.net"} }), prod: none},
		"one role for two environments": {dev: role(func(*DNSZone) {}), prod: role(func(z *DNSZone) { z.Domain = "example.net" })},
		"one that rdk makes":            {dev: one(func(z *DNSZone) { z.Type = ZoneManaged }), prod: none},
		"one that rdk makes, with a full name": {dev: one(func(z *DNSZone) {
			z.Type, z.Names = ZoneManaged, map[string]string{"login": "sign.in.example.com"}
		}), prod: none},
		"one that rdk makes, with a name elsewhere": {dev: one(func(z *DNSZone) {
			z.Type, z.Names = ZoneManaged, map[string]string{"login": "myexample.com"}
		}), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".names.login"}, says: "not in example.com"},
		"one that rdk makes, with an ID":     {dev: one(func(z *DNSZone) { z.Type, z.ZoneID = ZoneManaged, aZoneID }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".zone_id"}, says: "a zone of the type managed takes no zone_id"},
		"one that rdk makes, with no domain": {dev: one(func(z *DNSZone) { z.Type, z.Domain = ZoneManaged, "" }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".domain"}, says: "managed needs domain"},
		"no entry":                           {dev: nil, prod: none, want: []string{diag.CodeDeploymentZoneMissing + dev}, says: "type: none"},
		"an entry for no zone":               {dev: map[string]DNSZone{"main": {Type: ZoneNone}, "other": {Type: ZoneNone}}, prod: none, want: []string{diag.CodeDeploymentZoneUnknown + " environments.dev.dns_zones.other"}, says: `"other"`},
		"no domain":                          {dev: one(func(z *DNSZone) { z.Domain = "" }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".domain"}, says: "needs domain"},
		"none with a domain":                 {dev: one(func(z *DNSZone) { z.Type = ZoneNone }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".domain"}, says: "takes no domain"},
		"none with names and an ID":          {dev: map[string]DNSZone{"main": {Type: ZoneNone, ZoneID: aZoneID, Names: map[string]string{"login": "a.example.com"}}}, prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".names", diag.CodeDeploymentZoneSettings + dev + ".zone_id"}},
		"our own zone with roles":            {dev: role(func(z *DNSZone) { z.Type = ZoneRoute53 }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".read_role", diag.CodeDeploymentZoneSettings + dev + ".write_role"}, says: "by-role"},
		"no roles":                           {dev: role(func(z *DNSZone) { z.ReadRole, z.WriteRole = "", "" }), prod: none, want: []string{diag.CodeDeploymentZoneSettings + dev + ".read_role", diag.CodeDeploymentZoneSettings + dev + ".write_role"}},
		"one role for both":                  {dev: role(func(z *DNSZone) { z.WriteRole = readRole }), prod: none, want: []string{diag.CodeDeploymentZoneRole + dev + ".write_role"}, says: "a pull request's plan could change"},
		"another entry writes with the role that reads here": {dev: role(func(*DNSZone) {}), prod: role(func(z *DNSZone) { z.Domain, z.ReadRole, z.WriteRole = "example.net", readRole+"-2", readRole }),
			want: []string{diag.CodeDeploymentZoneRole + dev + ".read_role", diag.CodeDeploymentZoneRole + " environments.prod.dns_zones.main.write_role"}, says: `the write_role of the zone "main" in "prod"`},
		"a role of another partition": {dev: role(func(z *DNSZone) { z.ReadRole = strings.Replace(readRole, "aws", "aws-cn", 1) }), prod: none, want: []string{diag.CodeDeploymentZoneRole + dev + ".read_role"}, says: "aws-cn"},
		"a full name that nothing asks for": {dev: one(func(z *DNSZone) { z.Names = map[string]string{"signin": "signin.example.net"} }), prod: none,
			want: []string{diag.CodeDomainNameUnknown + dev + ".names.signin"}, says: "it is asked for login"},
		"one name in two environments":              {dev: one(func(*DNSZone) {}), prod: one(func(*DNSZone) {}), want: []string{diag.CodeDomainNameTwice + " environments.prod.dns_zones.main"}, says: `and so is the name "login" of the zone "main" in "dev"`},
		"inside another's, in the next environment": {dev: one(func(*DNSZone) {}), prod: one(func(z *DNSZone) { z.Domain = "login.example.com" })},
		"around another's, in the next environment": {dev: one(func(z *DNSZone) { z.Domain = "login.example.com" }), prod: one(func(*DNSZone) {})},
		"one inside the other, in one environment":  {uses: twoNames("site", "login"), dev: one(bare), prod: none},
		"the other way round":                       {uses: twoNames("login", "site"), dev: one(bare), prod: none},
		"one inside the other, by role":             {uses: twoNames("site", "login"), dev: role(bare), prod: none},
		"twice, with one inside it": {uses: append(twoNames("site", "login"), loginOf("staff", "staff")), dev: one(func(z *DNSZone) { z.Names = map[string]string{"site": "example.com", "staff": "example.com"} }), prod: none,
			want: []string{diag.CodeDomainNameTwice + dev}, says: `the name "staff" of the zone "main" in "dev" is example.com, and so is the name "site"`},
		"the same end, and not inside": {dev: one(func(*DNSZone) {}), prod: one(func(z *DNSZone) { z.Names = map[string]string{"login": "prod-login.example.com"} })},
		"63 characters":                {dev: one(func(z *DNSZone) { z.Domain = strings.Repeat("a", 53) + ".com"; z.Names = nil }), prod: none},
		"64 characters": {dev: one(func(z *DNSZone) { z.Domain = strings.Repeat("a", 54) + ".com" }), prod: none,
			want: []string{diag.CodeDomainNameTooLong + dev}, says: "a login name of \"people\" would be login." + strings.Repeat("a", 54) + ".com, which has 64 characters; the limit is 63"},
		"254 characters, for something without a limit": {uses: []ViewName{{Name: "x", User: "u"}}, dev: one(func(z *DNSZone) { z.Domain = strings.Repeat("a.", 124) + "exam" }), prod: none,
			want: []string{diag.CodeDomainNameTooLong + dev}, says: "254 characters; the limit is 253"},
		"China":                            {dev: one(func(*DNSZone) {}), prod: none, region: "cn-north-1", want: []string{diag.CodeDeploymentZonePartition + dev + ".type"}, says: "us-east-1"},
		"China without a domain":           {dev: none, prod: none, region: "cn-north-1"},
		"nothing asks for a name":          {uses: []ViewName{}, dev: one(func(z *DNSZone) { z.Names = map[string]string{"login": "a.example.com"} }), prod: none, region: "cn-north-1", want: []string{diag.CodeDomainNameUnknown + dev + ".names.login"}, says: "nothing asks it for a name"},
		"as many names as a session takes": {uses: many(6), dev: role(func(*DNSZone) {}), prod: none},
		"too many names":                   {uses: many(7), dev: role(func(*DNSZone) {}), prod: none, want: []string{diag.CodeDomainNamesTooMany + dev}, says: "two zones"},
		"as many in our own zone":          {uses: many(7), dev: one(func(*DNSZone) {}), prod: none},
	} {
		t.Run(name, func(t *testing.T) {
			f := zoneFile(tt.dev, tt.prod)
			if tt.region != "" {
				f.Environments["dev"] = Environment{Region: tt.region, DNSZones: tt.dev}
			}
			if tt.uses == nil {
				tt.uses = []ViewName{loginOf("people", "login")}
			}
			v := View{Environments: checkView.Environments, Zones: []ViewZone{{Name: "main", Uses: tt.uses}}}
			got := Check(f, v)
			if !reflect.DeepEqual(codes(got), tt.want) {
				t.Fatalf("got %+v\nwant %q", got, tt.want)
			}
			for _, d := range got {
				if d.File != f.File || d.Summary == "" || d.Hint == "" || !diag.Known(d.Code) || diag.IsWarning(d.Code) {
					t.Errorf("%+v", d)
				}
			}
			if len(got) > 0 && !strings.Contains(got[0].Summary+got[0].Hint, tt.says) {
				t.Errorf("want %q in %+v", tt.says, got[0])
			}
		})
	}
}

// Two zones can have names inside each other, in whichever order, and still no name twice.
func TestCheckTwoZonesWithOneInsideTheOther(t *testing.T) {
	uses := []ViewZone{{Name: "main", Uses: []ViewName{loginOf("people", "login")}}, {Name: "other", Uses: []ViewName{loginOf("staff", "login")}}}
	zone := func(full string) DNSZone {
		z := ours()
		z.Names = map[string]string{"login": full}
		return z
	}
	for _, c := range []struct {
		main, other string
		want        []string
	}{
		{"example.com", "login.example.com", nil},
		{"login.example.com", "example.com", nil},
		{"example.com", "example.com", []string{diag.CodeDomainNameTwice + " environments.dev.dns_zones.other"}},
	} {
		none := DNSZone{Type: ZoneNone}
		f := zoneFile(map[string]DNSZone{"main": zone(c.main), "other": zone(c.other)}, map[string]DNSZone{"main": none, "other": none})
		if got := Check(f, View{Environments: checkView.Environments, Zones: uses}); !reflect.DeepEqual(codes(got), c.want) {
			t.Errorf("%s and %s: %+v, want %q", c.main, c.other, got, c.want)
		}
	}
}

func TestResolvedGivesTheFullNamesInUse(t *testing.T) {
	zones := []ViewZone{{Name: "main", Uses: []ViewName{loginOf("people", "login"), loginOf("staff", "staff")}}, {Name: "spare"}, {Name: "gone", Uses: []ViewName{loginOf("x", "x")}}}
	main := byRole()
	main.Names = map[string]string{"staff": "admin.example.net"}
	e := Environment{DNSZones: map[string]DNSZone{"main": main, "spare": ours(), "gone": {Type: ZoneNone}}}
	got := e.Resolved(zones)
	if diff := cmp.Diff(map[string]map[string]string{"main": {"login": "login.example.com", "staff": "admin.example.net"}, "spare": {}, "gone": {}},
		map[string]map[string]string{"main": got["main"].Names, "spare": got["spare"].Names, "gone": got["gone"].Names}); diff != "" {
		t.Error(diff)
	}
	if got["main"].ReadRole != readRole || len(main.Names) != 1 {
		t.Errorf("%+v, from %+v", got["main"], main)
	}
}

// A login name needs an address above it, and gets it from a site of the same zone.
func TestResolvedSaysWhichNamesNeedAnAddressAbove(t *testing.T) {
	login, site := loginOf("people", "login"), ViewName{Name: "app", User: "site", What: "a site's name", MaxLength: 64, Partition: "aws", Site: true}
	full := func(app, login string) DNSZone {
		z := ours()
		z.Names = map[string]string{"app": app, "login": login}
		return z
	}
	for name, c := range map[string]struct {
		main, other []ViewName
		zone        DNSZone
		want        []string
	}{
		"no site":                       {main: []ViewName{login}, zone: ours(), want: []string{"login.example.com"}},
		"only a site":                   {main: []ViewName{site}, zone: ours()},
		"a site beside it":              {main: []ViewName{login, site}, zone: ours(), want: []string{"login.example.com"}},
		"a site above it":               {main: []ViewName{login, site}, zone: full("example.com", "login.example.com")},
		"a site above that":             {main: []ViewName{login, site}, zone: full("example.com", "login.app.example.com"), want: []string{"login.app.example.com"}},
		"a login above it":              {main: []ViewName{login, loginOf("staff", "app")}, zone: full("example.com", "login.example.com"), want: []string{"example.com", "login.example.com"}},
		"a site above it, another zone": {main: []ViewName{login}, other: []ViewName{site}, zone: full("example.com", "login.example.com"), want: []string{"login.example.com"}},
	} {
		got := Environment{DNSZones: map[string]DNSZone{"main": c.zone, "other": c.zone}}.Resolved([]ViewZone{{Name: "main", Uses: c.main}, {Name: "other", Uses: c.other}})
		if !reflect.DeepEqual(got["main"].NeedAddressAbove, c.want) || got["other"].NeedAddressAbove != nil {
			t.Errorf("%s: %+v, want %q", name, got, c.want)
		}
	}
}

// The JSON has the stack's parameters for the names. internal/bootstrap tests each of them.
func TestOutputHasTheStacksParametersForNames(t *testing.T) {
	d := twoAccounts()
	dev := d.Environments["dev"]
	here := ours()
	here.ZoneID, here.Names = aZoneID, map[string]string{"b": "b.example.com", "a": "a.example.com"}
	dev.DNSZones = map[string]DNSZone{"here": here, "there": byRole(), "gone": {Type: ZoneNone}}
	d.Environments["dev"] = dev
	got := mustOutput(t, d).Environments["dev"].StackParameters
	for k, want := range map[string]string{
		"DnsZoneArns": "arn:aws:route53:::hostedzone/" + aZoneID, "DnsNames": "a.example.com,b.example.com", "DnsProofNames": anyProof + "a.example.com," + anyProof + "b.example.com",
		"CertificateNames": "a.example.com,b.example.com", "DnsReadRoles": readRole, "DnsWriteRoles": writeRole, "DnsZoneIds": "here=" + aZoneID,
	} {
		if got[k] != want {
			t.Errorf("%s is %q, want %q", k, got[k], want)
		}
	}
}

// AWS would refuse the roles stack, and not say why.
func TestCheckRoom(t *testing.T) {
	d := twoAccounts()
	if got := d.CheckRoom(); len(got) != 0 {
		t.Errorf("without names: %+v", got)
	}
	dev, z := d.Environments["dev"], ours()
	z.Names = map[string]string{}
	for i := range 40 {
		z.Names[fmt.Sprint(i)] = fmt.Sprintf("a-name-%d.example.com", i)
	}
	dev.DNSZones = map[string]DNSZone{"main": z}
	d.Environments["dev"] = dev
	got := d.CheckRoom()
	if len(got) != 1 || got[0].Code != diag.CodeDomainNamesTooMany || got[0].File != d.File || got[0].Field != "environments.dev.dns_zones" || !strings.Contains(got[0].Summary, `"dev"`) || !strings.Contains(got[0].Summary, "IAM takes") {
		t.Errorf("%+v", got)
	}
}

// Every key is there, whatever the type.
func TestOutputHasEveryKeyOfAZone(t *testing.T) {
	d := twoAccounts()
	dev := d.Environments["dev"]
	dev.DNSZones = map[string]DNSZone{"main": byRole(), "other": {Type: ZoneNone}}
	main := dev.DNSZones["main"]
	main.Names, main.NeedAddressAbove = map[string]string{"login": "login.example.com"}, []string{"login.example.com"}
	dev.DNSZones["main"] = main
	d.Environments["dev"] = dev
	want := map[string]OutputZone{
		"main":  {Type: "by-role", Domain: "example.com", ZoneID: aZoneID, ReadRole: readRole, WriteRole: writeRole, Names: map[string]string{"login": "login.example.com"}, NeedAddressAbove: []string{"login.example.com"}},
		"other": {Type: "none", Names: map[string]string{}, NeedAddressAbove: []string{}},
	}
	out := mustOutput(t, d)
	if diff := cmp.Diff(want, out.Environments["dev"].DNSZones); diff != "" {
		t.Error(diff)
	}
	if z := out.Environments["prod"].DNSZones; z == nil || len(z) != 0 {
		t.Errorf("prod's zones are %#v, want an empty object", z)
	}
}

func TestZoneNoticesSayWhereThereIsNoDomain(t *testing.T) {
	d := Deployment{File: "f.yaml", Environments: map[string]DeployedEnvironment{
		"dev":  {DNSZones: map[string]DNSZone{"main": {Type: ZoneNone}, "spare": {Type: ZoneNone}}},
		"prod": {DNSZones: map[string]DNSZone{"main": ours(), "spare": {Type: ZoneNone}}},
	}}
	got := d.ZoneNotices([]ViewZone{{Name: "main", Uses: []ViewName{loginOf("staff", "s"), loginOf("people", "login")}}, {Name: "spare"}})
	want := []string{diag.CodeDeploymentZoneNone + " environments.dev.dns_zones.main", diag.CodeDeploymentZoneNone + " environments.dev.dns_zones.spare", diag.CodeDeploymentZoneNone + " environments.prod.dns_zones.spare"}
	if !reflect.DeepEqual(codes(got), want) {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got[0].Summary, `AWS's own address stays for "people", "staff"`) || !strings.Contains(got[1].Summary, "nothing asks it") || !diag.IsWarning(got[0].Code) {
		t.Errorf("%+v", got)
	}
}
