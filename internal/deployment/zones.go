package deployment

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// ViewZone is one definition of a zone (kind: dns-zone), with the names that others ask it for.
type ViewZone struct {
	Name string
	Uses []ViewName
}

// ViewName is a name that a definition asks a zone for, and what it has to be there.
type ViewName struct {
	Name string // as asked for, such as login
	User string // the definition that asks
	What string // what the name is for, in words: a login name
	// MaxLength is the longest full name that AWS takes for it, and Partition the only one
	// that it can be made in. 0 and "" are no limit.
	MaxLength int
	Partition string
	// Site is so if the name is a site's: its records are there before any name that needs an
	// address above it. AddressAbove is so if AWS refuses the name without one (DD-66).
	Site, AddressAbove bool
}

// FullNames is the full name of each name that is asked for, by that name: the one that the
// entry gives, or the name, a dot and the domain. The type none has none.
func (z DNSZone) FullNames(uses []ViewName) map[string]string {
	out := map[string]string{}
	if z.Type == ZoneNone {
		return out
	}
	for _, u := range uses {
		full, given := z.Names[u.Name]
		if !given {
			full = u.Name + "." + z.Domain
		}
		out[u.Name] = full
	}
	return out
}

// Resolved is each zone of e with the full names in use (see DNSZone.Names).
func (e Environment) Resolved(zones []ViewZone) map[string]DNSZone {
	out := map[string]DNSZone{}
	for _, v := range zones {
		if z, ok := e.DNSZones[v.Name]; ok {
			z.Names = z.FullNames(v.Uses)
			z.NeedAddressAbove = needAddressAbove(z.Names, v.Uses)
			out[v.Name] = z
		}
	}
	return out
}

// needAddressAbove is the full names, of these uses of one zone, that AWS refuses until the name
// above them has an A record, and where this zone does not make that record first. A site in
// another zone does not count, as two zones cannot wait for each other.
func needAddressAbove(full map[string]string, uses []ViewName) []string {
	sites := map[string]bool{}
	for _, u := range uses {
		if u.Site {
			sites[full[u.Name]] = true
		}
	}
	var out []string
	for _, u := range uses {
		_, above, _ := strings.Cut(full[u.Name], ".")
		if u.AddressAbove && above != "" && !sites[above] {
			out = append(out, full[u.Name])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// checkZones is Check for the zones: each environment describes every zone and no other, with the
// settings of its type, and every full name can be made and is there once.
func checkZones(f File, v View) []diag.Diagnostic {
	var out []diag.Diagnostic
	bad := func(code, field, summary, hint string) {
		out = append(out, diag.Diagnostic{Code: code, File: f.File, Field: field, Summary: summary, Hint: hint})
	}
	zones := slices.Clone(v.Zones)
	slices.SortFunc(zones, func(a, b ViewZone) int { return strings.Compare(a.Name, b.Name) })
	defined := map[string]bool{}
	for _, z := range zones {
		defined[z.Name] = true
	}
	var made []madeName
	reads, writes := zoneRoles(f)
	for _, envName := range sortedKeys(f.Environments) {
		env, at := f.Environments[envName], "environments."+envName+".dns_zones"
		for _, name := range sortedKeys(env.DNSZones) {
			if !defined[name] {
				bad(diag.CodeDeploymentZoneUnknown, at+"."+name, fmt.Sprintf("dns_zones has an entry for %q, but no definition of the kind dns-zone has that name", name),
					"correct the name, define the zone, or remove the entry")
			}
		}
		for _, zone := range zones {
			at := at + "." + zone.Name
			z, ok := env.DNSZones[zone.Name]
			if !ok {
				bad(diag.CodeDeploymentZoneMissing, at, fmt.Sprintf("the zone %q is defined, and the environment %q does not say what it is there", zone.Name, envName),
					fmt.Sprintf("add %s: { type: route53, domain: <domain> } under dns_zones, or { type: none } if this environment has no domain", zone.Name))
				continue
			}
			wrong := zoneSettings(z)
			for _, w := range wrong {
				bad(w.code, at+"."+w.field, w.summary, w.hint)
			}
			if len(wrong) > 0 {
				continue // what follows would only repeat it
			}
			if part := pipeline.Partition(env.Region); z.Type == ZoneByRole {
				for _, r := range []struct{ field, arn string }{{"read_role", z.ReadRole}, {"write_role", z.WriteRole}} {
					if got := strings.Split(r.arn, ":")[1]; got != part {
						bad(diag.CodeDeploymentZoneRole, at+"."+r.field, fmt.Sprintf("the role is in the partition %s, and the environment %q in %s (%s), which cannot use a role of another partition", got, envName, env.Region, part),
							"name a role in the environment's partition")
					}
				}
				if by := writes[z.ReadRole]; by != "" {
					bad(diag.CodeDeploymentZoneRole, at+".read_role", fmt.Sprintf("the role is also the write_role of %s, so a pull request's plan could change records there", by),
						"name a role here that can only read, or another write_role there")
				} else if by := reads[z.WriteRole]; by != "" {
					bad(diag.CodeDeploymentZoneRole, at+".write_role", fmt.Sprintf("the role is also the read_role of %s, so a pull request's plan could change records here", by),
						"name another write_role here, or a role there that can only read")
				}
			}
			full := z.FullNames(zone.Uses)
			for _, asked := range sortedKeys(z.Names) {
				if _, used := full[asked]; !used {
					bad(diag.CodeDomainNameUnknown, at+".names."+asked, fmt.Sprintf("names gives a full name for %q, and no definition asks the zone %q for that", asked, zone.Name),
						"correct the name, or remove the line"+askedFor(full))
				}
			}
			for i, u := range zone.Uses {
				name, ok := full[u.Name]
				if !ok || slices.ContainsFunc(zone.Uses[:i], func(o ViewName) bool { return o.Name == u.Name }) {
					continue // rdk apply refuses two definitions that ask for one name, whatever the deployment
				}
				// The other types can have a domain that is inside their zone, so nothing here knows what is in that.
				if z.Type == ZoneManaged && name != z.Domain && !strings.HasSuffix(name, "."+z.Domain) {
					bad(diag.CodeDeploymentZoneSettings, at+".names."+u.Name, fmt.Sprintf("%s is not in %s, and a zone of the type managed has only names in its domain", name, z.Domain),
						fmt.Sprintf("give a full name that ends in .%s, or use another dns-zone for this one", z.Domain))
					continue
				}
				if u.MaxLength > 0 && len(name) > u.MaxLength {
					bad(diag.CodeDomainNameTooLong, at, fmt.Sprintf("%s of %q would be %s, which has %d characters; the limit is %d", u.What, u.User, name, len(name), u.MaxLength),
						fmt.Sprintf("give it a shorter one with names: { %s: <full name> }, or use a shorter domain", u.Name))
				} else if len(name) > maxDomain {
					bad(diag.CodeDomainNameTooLong, at, fmt.Sprintf("the full name of %q would have %d characters; the limit is %d", u.Name, len(name), maxDomain),
						fmt.Sprintf("give it a shorter one with names: { %s: <full name> }, or use a shorter domain", u.Name))
				}
				if part := pipeline.Partition(env.Region); u.Partition != "" && part != u.Partition {
					bad(diag.CodeDeploymentZonePartition, at+".type", fmt.Sprintf("the environment %q is in %s (%s), and AWS can make %s only in the partition %s, as its certificate has to be in us-east-1", envName, env.Region, part, u.What, u.Partition),
						"use type: none for this environment, which keeps AWS's own address")
				}
				made = append(made, madeName{name, envName, zone.Name, u.Name, at})
			}
			if over := SessionPolicySize(slices.Collect(maps.Values(full))) - MaxSessionPolicy; z.Type == ZoneByRole && over > 0 {
				bad(diag.CodeDomainNamesTooMany, at, fmt.Sprintf("the %d names of this zone make the policy of the pipeline's session %d characters too long: AWS takes %d", len(full), over, MaxSessionPolicy),
					"split the names over two zones, which can have the same domain and roles, or use shorter names")
			}
		}
	}
	return append(out, clashes(f.File, made)...)
}

// zoneRoles is the first entry of the file that reads, and that writes, with each role.
func zoneRoles(f File) (reads, writes map[string]string) {
	reads, writes = map[string]string{}, map[string]string{}
	for _, env := range sortedKeys(f.Environments) {
		zones := f.Environments[env].DNSZones
		for _, name := range sortedKeys(zones) {
			z := zones[name]
			if z.Type != ZoneByRole {
				continue
			}
			says := fmt.Sprintf("the zone %q in %q", name, env)
			if reads[z.ReadRole] == "" {
				reads[z.ReadRole] = says
			}
			if writes[z.WriteRole] == "" {
				writes[z.WriteRole] = says
			}
		}
	}
	return reads, writes
}

func askedFor(full map[string]string) string {
	if len(full) == 0 {
		return "; nothing asks it for a name"
	}
	return "; it is asked for " + strings.Join(slices.Sorted(maps.Keys(full)), ", ")
}

type wrongSetting struct{ code, field, summary, hint string }

// zoneSettings is what is wrong with the settings of one entry, for its type.
func zoneSettings(z DNSZone) []wrongSetting {
	var out []wrongSetting
	for _, s := range []struct {
		field   string
		given   bool
		needs   []string // the types that need it
		takes   []string // and the others that take it
		example string
	}{
		{"domain", z.Domain != "", []string{ZoneRoute53, ZoneManaged, ZoneByRole}, nil, "example.com"},
		{"names", len(z.Names) > 0, nil, []string{ZoneRoute53, ZoneManaged, ZoneByRole}, ""},
		{"read_role", z.ReadRole != "", []string{ZoneByRole}, nil, "arn:aws:iam::111122223333:role/dns-read"},
		{"write_role", z.WriteRole != "", []string{ZoneByRole}, nil, "arn:aws:iam::111122223333:role/dns-write"},
		{"zone_id", z.ZoneID != "", nil, []string{ZoneRoute53, ZoneByRole}, ""},
	} {
		switch needs := slices.Contains(s.needs, z.Type); {
		case needs && !s.given:
			out = append(out, wrongSetting{diag.CodeDeploymentZoneSettings, s.field, fmt.Sprintf("a zone of the type %s needs %s", z.Type, s.field), fmt.Sprintf("add it, such as %s: %s", s.field, s.example)})
		case s.given && !needs && !slices.Contains(s.takes, z.Type):
			out = append(out, wrongSetting{diag.CodeDeploymentZoneSettings, s.field, fmt.Sprintf("a zone of the type %s takes no %s", z.Type, s.field),
				fmt.Sprintf("remove it, or choose the type that it is for: %s", strings.Join(append(slices.Clone(s.needs), s.takes...), " or "))})
		}
	}
	if z.Type == ZoneByRole && z.ReadRole != "" && z.ReadRole == z.WriteRole {
		out = append(out, wrongSetting{diag.CodeDeploymentZoneRole, "write_role", "read_role and write_role are the same role, so a pull request's plan could change the zone's records",
			"name two roles: one that can only read the zone, for plans, and one that can change its records, for deployments"})
	}
	return out
}

// madeName is a full name that this deployment makes.
type madeName struct{ full, env, zone, asked, field string }

// clashes reports each full name that is there twice. One name may be inside another: see
// bootstrap.ProofPrefix.
func clashes(file string, made []madeName) []diag.Diagnostic {
	var out []diag.Diagnostic
	says := func(m madeName) string {
		return fmt.Sprintf("the name %q of the zone %q in %q", m.asked, m.zone, m.env)
	}
	seen := map[string]madeName{}
	for _, m := range made {
		first, twice := seen[m.full]
		if !twice {
			seen[m.full] = m
			continue
		}
		out = append(out, diag.Diagnostic{Code: diag.CodeDomainNameTwice, File: file, Field: m.field,
			Summary: fmt.Sprintf("%s is %s, and so is %s", says(m), m.full, says(first)),
			Hint:    fmt.Sprintf("each name has to be its own: give one of them another domain, or names: { %s: <full name> }", m.asked)})
	}
	return out
}

// MaxSessionPolicy is the longest policy that AWS takes for a session of a role, in characters:
// https://docs.aws.amazon.com/STS/latest/APIReference/API_AssumeRole.html
const MaxSessionPolicy = 2048

// SessionPolicySize is a little more than the length of the policy that Terraform asks for with a
// session of a zone's role, for these full names, each of which is in it twice. What writes it is
// zoneLocals in internal/generate, and TestALoginNameInAnotherAccountsZone compares the two.
func SessionPolicySize(names []string) int {
	size := 1210
	for _, name := range names {
		size += 2*len(name) + len(`"",`) + len(bootstrap.ProofPrefix) + len(`"",`)
	}
	return size
}

// ZoneNotices is a warning for each environment where a zone is no domain (rule 6). users are the
// definitions that ask each zone for a name.
func (d Deployment) ZoneNotices(zones []ViewZone) []diag.Diagnostic {
	users := map[string][]string{}
	for _, z := range zones {
		for _, u := range z.Uses {
			users[z.Name] = append(users[z.Name], fmt.Sprintf("%q", u.User))
		}
		slices.Sort(users[z.Name])
	}
	var out []diag.Diagnostic
	for _, envName := range sortedKeys(d.Environments) {
		for _, name := range sortedKeys(d.Environments[envName].DNSZones) {
			if d.Environments[envName].DNSZones[name].Type != ZoneNone {
				continue
			}
			what := "nothing asks it for a name yet"
			if who := slices.Compact(users[name]); len(who) > 0 {
				what = "AWS's own address stays for " + strings.Join(who, ", ")
			}
			out = append(out, diag.Diagnostic{Code: diag.CodeDeploymentZoneNone, File: d.File, Field: "environments." + envName + ".dns_zones." + name,
				Summary: fmt.Sprintf("the environment %q has no domain for the zone %q (type: none): %s", envName, name, what),
				Hint:    "nothing, if that is what you want; if not, choose the type route53, managed or by-role, with a domain"})
		}
	}
	return out
}

// OutputZone is one zone in the deployment's JSON. Every key is always there.
type OutputZone struct {
	Domain string            `json:"domain"`
	Names  map[string]string `json:"names"` // the full name of each name in use
	// Which of the names AWS refuses until the name above has an address, which someone else has to make.
	NeedAddressAbove []string `json:"need_address_above"`
	ReadRole         string   `json:"read_role"`
	Type             string   `json:"type"`
	WriteRole        string   `json:"write_role"`
	ZoneID           string   `json:"zone_id"`
}

func outputZones(e DeployedEnvironment) map[string]OutputZone {
	out := map[string]OutputZone{}
	for name, z := range e.DNSZones {
		names := maps.Clone(z.Names)
		if names == nil {
			names = map[string]string{}
		}
		out[name] = OutputZone{Type: z.Type, Domain: z.Domain, ZoneID: z.ZoneID, ReadRole: z.ReadRole, WriteRole: z.WriteRole, Names: names, NeedAddressAbove: append([]string{}, z.NeedAddressAbove...)}
	}
	return out
}

// bootstrapZones is the zones as the roles stack's parameters need them.
func bootstrapZones(e DeployedEnvironment) []bootstrap.Zone {
	var out []bootstrap.Zone
	for _, name := range sortedKeys(e.DNSZones) {
		z := e.DNSZones[name]
		out = append(out, bootstrap.Zone{Definition: name, Type: z.Type, ID: z.ZoneID, ReadRole: z.ReadRole, WriteRole: z.WriteRole, Names: slices.Sorted(maps.Values(z.Names))})
	}
	return out
}

// CheckRoom reports each environment whose names and roles do not fit the policies of the roles stack.
// Check says what else is wrong with them.
func (d Deployment) CheckRoom() []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, envName := range sortedKeys(d.Environments) {
		e := d.Environments[envName]
		env := bootstrap.Environment{Environment: naming.Environment{Name: envName, Account: e.Account, Region: e.Region}, Zones: bootstrapZones(e)}
		if err := bootstrap.CheckZones(env); err != nil {
			out = append(out, diag.Diagnostic{Code: diag.CodeDomainNamesTooMany, File: d.File, Field: "environments." + envName + ".dns_zones",
				Summary: err.Error(), Hint: "use shorter names or role names, or move some of the names to another project"})
		}
	}
	return out
}

// CheckRoleStacks reports two pairs of roles that dns-roles.sh would make in one stack: it is named
// after the role that reads, without its signs. Neither IAM nor CloudFormation lets two names in one
// account differ only in capitals. Roles of the owner's own, with a zone_id, are in no such stack.
func (d Deployment) CheckRoleStacks() []diag.Diagnostic {
	type first struct{ read, write, says string }
	stacks := map[string]first{}
	var out []diag.Diagnostic
	for _, envName := range sortedKeys(d.Environments) {
		zones := d.Environments[envName].DNSZones
		for _, name := range sortedKeys(zones) {
			z := zones[name]
			arn := strings.Split(z.ReadRole, ":")
			if z.Type != ZoneByRole || z.ZoneID != "" || len(arn) != 6 {
				continue
			}
			stack := bootstrap.DNSRolesStack(z.ReadRole)
			key := arn[4] + " " + strings.ToLower(stack)
			was, there := stacks[key]
			if !there {
				stacks[key] = first{z.ReadRole, z.WriteRole, fmt.Sprintf("the zone %q in %q", name, envName)}
			} else if was.read != z.ReadRole || was.write != z.WriteRole {
				out = append(out, diag.Diagnostic{Code: diag.CodeDeploymentZoneRole, File: d.File, Field: "environments." + envName + ".dns_zones." + name + ".read_role",
					Summary: fmt.Sprintf("the roles would be in the stack %s, and so would the other pair, of %s", stack, was.says),
					Hint:    "name the same two roles in both places, or give each pair a read_role that differs in its letters or digits; or, with roles of your own, give the zone_id"})
			}
		}
	}
	return out
}
