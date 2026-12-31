package apply

import (
	"errors"
	"fmt"
	"maps"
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
