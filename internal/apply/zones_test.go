package apply

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	aPool = "kind: user-pool\nname: people\ndescription: d\nscopes: { api: Read }\nclients: { web: { description: d, return_to: [https://app.example.com/callback], log_out_to: [https://app.example.com/] } }\n"
	aZone = "kind: dns-zone\nname: main\ndescription: d\n"
	aName = "connections: { main: [{ name: login }] }\n"
)

// aSite is a CDN with its bucket, and alarms that go to nobody. The CDN asks the zone main for the names in
// the list.
func aSite(names string) map[string]string {
	return map[string]string{"rdk/site.yaml": "kind: cdn\nname: site\ndescription: d\nconnections: { files: [{}], main: [" + names + "] }\n",
		"rdk/files.yaml": "kind: s3-bucket\nname: files\ndescription: d\nserved_by: site\n",
		"rdk/quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: d\nsend: { default: false }\n"}
}

func zoneRepo(devZones, prodZones string, more map[string]string) map[string]string {
	files := map[string]string{"rdk/people.yaml": aPool + aName, "rdk/main.yaml": aZone, "rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod"),
		"rdk/deployments/github.com/acme/app.yaml": "github: { repository_id: \"2\", owner_id: \"1\" }\naws: { accounts: { dev: \"123456789012\", prod: \"210987654321\" } }\nenvironments:\n" +
			"  dev: { region: ap-southeast-2, dns_zones: { " + devZones + " } }\n  prod: { region: ap-southeast-2, reviewers: [alice], dns_zones: { " + prodZones + " } }\n"}
	maps.Copy(files, more)
	return files
}

const (
	noDomain = "main: { type: none }"
	ourZone  = "main: { type: route53, domain: example.com }"
)

func TestANameForAPool(t *testing.T) {
	m := repoOf(t, zoneRepo(noDomain, ourZone, nil))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	people, main := moduleInputs(t, m.ReadFile, "people"), moduleInputs(t, m.ReadFile, "main")
	if people["domain_name"] != `${module.main.names["login"]}` || people["domain_proved"] != `${module.main.proved["login"]}` {
		t.Errorf("the pool gets %v", people)
	}
	proofs, _ := main["proofs"].(map[string]any)
	addresses, _ := main["addresses"].(map[string]any)
	providers, _ := main["providers"].(map[string]any)
	if main["zone"] != `${var.deployment.dns_zones["main"]}` || proofs["login"] != "${module.people.domain_proof}" || addresses["login"] != "${module.people.domain_address}" || len(providers) != 1 || providers["aws"] != "aws.dns_main" {
		t.Errorf("the zone gets %v", main)
	}
	// On every apply, and only where there is no domain (rule 6).
	for range 2 {
		var said []diag.Diagnostic
		for _, w := range res.Warnings {
			if w.Code == diag.CodeDeploymentZoneNone {
				said = append(said, w)
			}
		}
		if len(said) != 1 || said[0].Field != "environments.dev.dns_zones.main" || !strings.Contains(said[0].Summary, `stays for "people"`) {
			t.Errorf("%+v", said)
		}
		if res, err = Run(m, "v"); err != nil {
			t.Fatal(err)
		}
	}
}

// A site and a pool that ask one zone for their names: the pool waits for the site's records, and the
// zone gives each the records of its own sort.
func TestANameForASite(t *testing.T) {
	const names = `main: { type: route53, domain: example.com, names: { app: example.com } }`
	m := repoOf(t, zoneRepo(noDomain, names, aSite("{ name: app }")))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	site, people, main := moduleInputs(t, m.ReadFile, "site"), moduleInputs(t, m.ReadFile, "people"), moduleInputs(t, m.ReadFile, "main")
	if site["domain_name"] != `${module.main.names["app"]}` || site["domain_proved"] != `${module.main.proved["app"]}` || site["domain_reached"] != "${module.main.sites}" {
		t.Errorf("the site gets %v", site)
	}
	if people["domain_after"] != "${module.main.sites}" {
		t.Errorf("the pool gets %v", people)
	}
	if want := map[string]any{"app": "${module.site.domain_address}"}; !reflect.DeepEqual(main["site_addresses"], want) {
		t.Errorf("the zone gets the addresses of sites %v, want %v", main["site_addresses"], want)
	}
	if want := map[string]any{"login": "${module.people.domain_address}"}; !reflect.DeepEqual(main["addresses"], want) {
		t.Errorf("the zone gets the addresses %v, want %v", main["addresses"], want)
	}
	// Nothing outside this deployment has to make an address above the login name.
	text, err := m.ReadFile("rdk-managed/deployments/github.com/acme/app.json")
	if err != nil || strings.Count(string(text), `"need_address_above": []`) != 2 {
		t.Errorf("%v:\n%s", err, text)
	}
}

// A site, an API and a login name of one zone. An API is no site, though it has an
// address for IPv6 too: no login name waits for it, and AWS asks for nothing above its name.
func TestASiteAnAPIAndALoginNameInOneZone(t *testing.T) {
	site := aSite("{ name: app }")
	delete(site, "rdk/quiet.yaml") // anAPI has the same
	m := repoOf(t, zoneRepo(noDomain, `main: { type: route53, domain: example.com, names: { api: v1.api.example.com, app: www.example.com } }`, anAPI("api", site)))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	core, people, main := moduleInputs(t, m.ReadFile, "core"), moduleInputs(t, m.ReadFile, "people"), moduleInputs(t, m.ReadFile, "main")
	if core["domain_name"] != `${module.main.names["api"]}` || core["domain_after"] != nil || people["domain_after"] != "${module.main.sites}" {
		t.Errorf("the API gets %v\nand the pool %v", core, people)
	}
	for input, want := range map[string]map[string]any{
		"proofs":         {"api": "${module.core.domain_proof}", "app": "${module.site.domain_proof}", "login": "${module.people.domain_proof}"},
		"addresses":      {"api": "${module.core.domain_address}", "login": "${module.people.domain_address}"},
		"site_addresses": {"app": "${module.site.domain_address}"},
	} {
		if !reflect.DeepEqual(main[input], want) {
			t.Errorf("the zone's %s are %v, want %v", input, main[input], want)
		}
	}
	if got := main["ipv6_names"]; !reflect.DeepEqual(got, []any{"api"}) {
		t.Errorf("the names with an address for IPv6, beside the sites, are %v", got)
	}
	text, err := m.ReadFile("rdk-managed/deployments/github.com/acme/app.json")
	if got := strings.Join(strings.Fields(string(text)), ""); err != nil || !strings.Contains(got, `"need_address_above":["login.example.com"]`) || strings.Contains(got, `"need_address_above":["v1`) {
		t.Errorf("%v:\n%s", err, text)
	}
}

// anAPI is an API that asks the zone for a name, beside the pool of zoneRepo, with its functions.
func anAPI(name string, more map[string]string) map[string]string {
	files := apiFiles(map[string]string{"rdk/core.yaml": apiYAML + "connections: { main: [{ name: " + name + " }] }\n",
		"rdk/alarms.yaml": "kind: policy/alarms\nname: alarms\ndescription: d\nsend: { default: false }\n"})
	maps.Copy(files, more)
	return files
}

// A pool and an API in one zone. The function that answers the API calls it at AWS's address, or
// Terraform would have a cycle.
func TestANameForAnAPI(t *testing.T) {
	m := repoOf(t, zoneRepo(noDomain, ourZone, anAPI("api", map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "connections:\n  core:\n    - calls: [listThreads]\n"})))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	core, main := moduleInputs(t, m.ReadFile, "core"), moduleInputs(t, m.ReadFile, "main")
	if core["domain_name"] != `${module.main.names["api"]}` || core["domain_proved"] != `${module.main.proved["api"]}` {
		t.Errorf("the API gets %v", core)
	}
	for input, want := range map[string]map[string]any{
		"proofs":    {"api": "${module.core.domain_proof}", "login": "${module.people.domain_proof}"},
		"addresses": {"api": "${module.core.domain_address}", "login": "${module.people.domain_address}"},
	} {
		if got, _ := main[input].(map[string]any); !maps.Equal(got, want) {
			t.Errorf("the zone's %s are %v", input, main[input])
		}
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "mail")); !strings.Contains(got, "${module.core.aws_url}") || strings.Contains(got, "${module.core.url}") {
		t.Errorf("the function gets %s", got)
	}
	// bootstrap.sh has to know which names are an API's: they need no A record above, and a role of AWS's.
	script, err := m.ReadFile("rdk-managed/bootstrap/dev/bootstrap.sh")
	if err != nil || !strings.Contains(string(script), `NAME_KINDS='{"main":{"api":"http-api","login":"user-pool"}}'`) {
		t.Errorf("bootstrap.sh does not say what the names are for: %v", err)
	}
}

func TestWhatRdkApplyRefusesOfNames(t *testing.T) {
	role := func(read, write string) string {
		return "main: { type: by-role, domain: example.com, read_role: \"" + read + "\", write_role: \"" + write + "\" }"
	}
	const read, write = "arn:aws:iam::111122223333:role/dns-read", "arn:aws:iam::111122223333:role/dns-write"
	const file, prod = "rdk/deployments/github.com/acme/app.yaml", "environments.prod.dns_zones.main"
	second := strings.Replace(aPool, "name: people", "name: staff", 1)
	for name, tt := range map[string]struct {
		dev, prod         string
		more              map[string]string
		code, file, field string // "" is accepted
		says              string
	}{
		"roles of another account":         {dev: noDomain, prod: role(read, write)},
		"roles of the same account":        {dev: noDomain, prod: role(strings.ReplaceAll(read, "111122223333", "210987654321"), strings.ReplaceAll(write, "111122223333", "210987654321"))},
		"a zone that nobody describes":     {dev: noDomain, prod: "", code: diag.CodeDeploymentZoneMissing, file: file, field: prod, says: "type: none"},
		"an entry without a definition":    {dev: noDomain + ", other: { type: none }", prod: noDomain, code: diag.CodeDeploymentZoneUnknown, file: file, field: "environments.dev.dns_zones.other"},
		"one name twice":                   {dev: ourZone, prod: ourZone, code: diag.CodeDomainNameTwice, file: file, field: prod, says: `in "dev"`},
		"two pairs with one stack":         {dev: strings.NewReplacer("dns-read", "dns.read", "dns-write", "dns-write-2", "example.com", "example.net").Replace(role(read, write)), prod: role(read, write), code: diag.CodeDeploymentZoneRole, file: file, field: prod + ".read_role", says: "rdk-dns-dns-read"},
		"a pair for two environments":      {dev: strings.Replace(role(read, write), "example.com", "dev.example.net", 1), prod: role(read, write)},
		"one read role, two to write":      {dev: strings.NewReplacer("dns-write", "dns-write-2", "example.com", "example.net").Replace(role(read, write)), prod: role(read, write), code: diag.CodeDeploymentZoneRole, file: file, field: prod + ".read_role", says: "rdk-dns-dns-read"},
		"our own plan role":                {dev: noDomain, prod: role("arn:aws:iam::210987654321:role/demo-prod-rdk-plan", write), code: diag.CodeDeploymentZoneRole, file: file, field: prod + ".read_role", says: "the plan role of prod"},
		"another environment's apply role": {dev: noDomain, prod: role(read, "arn:aws:iam::123456789012:role/demo-dev-rdk-apply"), code: diag.CodeDeploymentZoneRole, file: file, field: prod + ".write_role", says: "the apply role of dev"},
		"a role of a module's":             {dev: noDomain, prod: role(read, "arn:aws:iam::210987654321:role/rdk/demo/prod/dns"), code: diag.CodeDeploymentZoneRole, file: file, field: prod + ".write_role", says: "one that a module makes in prod"},
		"two pools that ask for one name, also without a domain": {dev: noDomain, prod: noDomain, more: map[string]string{"rdk/staff.yaml": second + aName},
			code: diag.CodeDomainNameTwice, file: "staff.yaml", field: "connections.main", says: `"staff" asks "main" for the name "login", and so does "people"`},
		"a pool with two names": {dev: noDomain, prod: noDomain, more: map[string]string{"rdk/people.yaml": aPool + "connections: { main: [{ name: login }, { name: signin }] }\n"},
			code: diag.CodeConnectionMultiple, file: "people.yaml", field: "connections.main"},
		"a pool with names in two zones": {dev: noDomain + ", other: { type: none }", prod: noDomain + ", other: { type: none }",
			more: map[string]string{"rdk/people.yaml": aPool + "connections: { main: [{ name: login }], other: [{ name: signin }] }\n", "rdk/other.yaml": strings.Replace(aZone, "main", "other", 1)},
			code: diag.CodeConnectionMultiple, file: "people.yaml", field: "connections.other", says: "one name"},
		"a site and a login name inside it": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { app: example.com } }", more: aSite("{ name: app }")},
		"a site with two names": {dev: noDomain, prod: noDomain, more: aSite("{ name: app }, { name: www }"),
			code: diag.CodeConnectionMultiple, file: "site.yaml", field: "connections.main"},
		"a site that asks for a pool's name": {dev: noDomain, prod: noDomain, more: aSite("{ name: login }"),
			code: diag.CodeDomainNameTwice, file: "site.yaml", field: "connections.main", says: `"site" asks "main" for the name "login", and so does "people"`},
		"a site with a name of 64 characters": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { app: " + strings.Repeat("a", 52) + ".example.com } }", more: aSite("{ name: app }")},
		"a site with a name of 65 characters": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { app: " + strings.Repeat("a", 53) + ".example.com } }", more: aSite("{ name: app }"),
			code: diag.CodeDomainNameTooLong, file: file, field: prod, says: `a site's name of "site" would be`},
		"a name that is no part of a domain name": {dev: noDomain, prod: noDomain, more: map[string]string{"rdk/people.yaml": aPool + "connections: { main: [{ name: log.in }] }\n"},
			code: diag.CodeFieldNotIdentifier, file: "people.yaml", field: "connections.main[0].name"},
		"a pool and an API":                       {dev: noDomain, prod: ourZone, more: anAPI("api", nil)},
		"a pool and an API that ask for one name": {dev: noDomain, prod: noDomain, more: anAPI("login", nil), code: diag.CodeDomainNameTwice, file: "people.yaml", field: "connections.main", says: `and so does "core"`},
		"a pool and an API with one full name": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { api: login.example.com } }", more: anAPI("api", nil),
			code: diag.CodeDomainNameTwice, file: file, field: prod},
		"an API with two names": {dev: noDomain, prod: noDomain, more: anAPI("api }, { name: web", nil), code: diag.CodeConnectionMultiple, file: "core.yaml", field: "connections.main"},
		"an API's name that is too long": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { api: " + strings.Repeat("a", 53) + ".example.com } }", more: anAPI("api", nil),
			code: diag.CodeDomainNameTooLong, file: file, field: prod, says: "a name for an API"},
		"an API's longest name": {dev: noDomain, prod: "main: { type: route53, domain: example.com, names: { api: " + strings.Repeat("a", 52) + ".example.com } }", more: anAPI("api", nil)},
		"a function that asks for a name": {dev: noDomain, prod: noDomain, more: map[string]string{"go.mod": "module example.com/app\n\ngo 1.24\n", "rdk/work.yaml": "kind: lambda\nname: work\ndescription: d\nconnections: { main: [{ name: work }] }\n"},
			code: diag.CodeConnectionCapabilityMissing, file: "work.yaml", field: "connections.main", says: "domain-name"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, zoneRepo(tt.dev, tt.prod, tt.more)), "v")
			if tt.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var found []diag.Diagnostic
			_, _ = diag.MapDiagnostics(err, func(d diag.Error) diag.Error {
				found = append(found, d.Diagnostic)
				return d
			})
			if !slices.ContainsFunc(found, func(d diag.Diagnostic) bool {
				return d.Code == tt.code && d.File == tt.file && d.Field == tt.field && strings.Contains(d.Summary+d.Hint, tt.says)
			}) {
				t.Errorf("want %s at %s %s, with %q: %+v (%v)", tt.code, tt.file, tt.field, tt.says, found, errors.Unwrap(err))
			}
			if len(found) != 1 && name != "a function that asks for a name" { // and what else it lacks
				t.Errorf("want one error: %+v", found)
			}
		})
	}
}
