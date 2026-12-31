package generate

import (
	"fmt"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// zonesOf is the names of the definitions that are zones of domain names, sorted.
func zonesOf(defs []parse.Definition) []string {
	var out []string
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, ok := k.(kind.ZoneKeeper); ok {
			out = append(out, d.Name)
		}
	}
	slices.Sort(out)
	return out
}

// nameKinds is the kind of what asks each zone for each name, by the zone and the name.
func nameKinds(defs []parse.Definition, graph connect.Graph) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		zone, ok := k.(kind.ZoneKeeper)
		if !ok {
			continue
		}
		kinds := map[string]string{}
		node, _ := graph.Node(d.Name)
		for _, in := range node.In {
			kinds[zone.AskedName(in.Settings)] = in.ConsumerKind
		}
		out[d.Name] = kinds
	}
	return out
}

// zoneProvider is the alias of a zone's provider. No other alias starts like this.
func zoneProvider(zone string) string { return "dns_" + zone }

// zoneInputs are the inputs of a zone's module: what the zone is, from the deployment, and the
// records of each definition that asks it for a name.
func zoneInputs(d parse.Definition, zone kind.ZoneKeeper, node connect.Node) (map[string]any, error) {
	asked, ipv6 := []string{}, []string{}
	proofs, addresses, sites := map[string]string{}, map[string]string{}, map[string]string{}
	for _, in := range node.In {
		name := zone.AskedName(in.Settings)
		if name == "" || proofs[name] != "" { // rdk apply has refused two of the same
			return nil, fmt.Errorf("%s: internal error: %q asks %q for the name %q, which it cannot have", d.File, in.Consumer, d.Name, name)
		}
		asked = append(asked, name)
		proofs[name] = "${module." + in.Consumer + "." + kind.OutputDomainProof + "}"
		by, _ := kind.Lookup(in.ConsumerKind)
		user, ok := by.(kind.DomainUser)
		if !ok {
			return nil, fmt.Errorf("%s: internal error: %q asks %q for a name, and the kind %q cannot have one", d.File, in.Consumer, d.Name, in.ConsumerKind)
		}
		address := "${module." + in.Consumer + "." + kind.OutputDomainAddress + "}"
		use := user.DomainUse()
		if use.Site {
			sites[name] = address
			continue
		}
		addresses[name] = address
		if use.IPv6 {
			ipv6 = append(ipv6, name)
		}
	}
	slices.Sort(asked)
	slices.Sort(ipv6)
	return map[string]any{
		kind.InputZone:          fmt.Sprintf("${var.deployment.dns_zones[%q]}", d.Name),
		kind.InputAsked:         asked,
		kind.InputProofs:        proofs,
		kind.InputAddresses:     addresses,
		kind.InputSiteAddresses: sites,
		kind.InputIPv6Names:     ipv6,
	}, nil
}

// zonesType is the zones in the deployment variable. role is empty where the zone is in the
// environment's own account, and otherwise the role to use: one that reads in a plan, and one that
// writes in a deployment. The scripts choose. leaving is the full names that this environment no longer
// has, and whose records Terraform is to delete in this deployment.
const zonesType = "dns_zones=map(object({type=string,zone_id=string,role=string,names=map(string),leaving=list(string)}))"

// zonesValidation refuses a zone that the module would do something wrong with. The ID can be
// missing only where no name needs it.
func zonesValidation() map[string]any {
	return map[string]any{
		"condition": "${alltrue([for zone in values(var.deployment.dns_zones) : contains([\"route53\", \"managed\", \"by-role\", \"none\"], zone.type) && " +
			"(zone.type == \"by-role\" ? can(regex(\"^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=.@_/-]+$\", zone.role)) : zone.role == \"\") && " +
			"(zone.type == \"none\" || length(zone.names) + length(zone.leaving) == 0 ? true : can(regex(\"^Z[A-Z0-9]+$\", zone.zone_id))) && " +
			"alltrue([for name in concat(values(zone.names), zone.leaving) : zone.type != \"none\" && can(regex(\"^[a-z0-9-]+([.][a-z0-9-]+)+$\", name))])])}",
		"error_message": "Each of the deployment's dns_zones must have a type, an ID if it has names, a role if its type is by-role, and full names in small letters, and none if its type is none: pass the variables file written from the deployment's JSON (see the README).",
	}
}

// zonesSizeValidation refuses more names than fit in the policy of a session: internal/deployment has
// counted those in use, and not those that are leaving.
func zonesSizeValidation() map[string]any {
	none, one := deployment.SessionPolicySize(nil), deployment.SessionPolicySize([]string{""})
	return map[string]any{
		"condition": fmt.Sprintf("${alltrue([for zone in values(var.deployment.dns_zones) : zone.type != \"by-role\" || "+
			"%d + sum(concat([0], [for name in concat(values(zone.names), zone.leaving) : %d + 2 * length(name)])) <= %d])}", none, one-none, deployment.MaxSessionPolicy),
		"error_message": fmt.Sprintf("A zone of the type by-role has too many names in one deployment: those in use, and the old ones whose records are to be deleted, do not fit in the %d characters that AWS takes for a session's policy. "+
			"Change or remove fewer names at a time: give some of them their old names back, deploy, and then change the rest.", deployment.MaxSessionPolicy),
	}
}

const (
	zoneRoles    = "dns_roles"
	zoneNames    = "dns_names"
	zonePolicies = "dns_session_policies"
)

// zoneLocals is the role to use for each zone that has one, and the policy of the session with it,
// by zone. A zone without a name has them too, as Terraform reads the records of the last one with
// the role before it deletes them.
//
// The policy is the most that the session may do, whatever the role may: it reads this zone, and
// changes the records of this environment's names, and of those that are leaving. One role can be for several environments, and
// this stops a mistake in one from reaching another. A plan's role can only read. AWS takes 2,048
// characters: see zonesSizeValidation.
func zoneLocals(project string, zones []string) map[string]any {
	const (
		names = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
		types = "route53:ChangeResourceRecordSetsRecordTypes"
	)
	policies := map[string]any{}
	for _, name := range zones {
		zone := fmt.Sprintf("var.deployment.dns_zones[%q]", name)
		// The role is empty, and the policy unused, where the zone is in the environment's account.
		allowed := fmt.Sprintf("local.%s[%q]", zoneNames, name)
		// Only a zone with no names can be without an ID here.
		arn := fmt.Sprintf(`arn:${try(split(":", %s.role)[1], "aws")}:route53:::`, zone)
		change := func(condition map[string]any) map[string]any {
			// ForAllValues passes without the key, so each has to be there.
			condition["Null"] = map[string]any{names: "false", types: "false"}
			return map[string]any{"Effect": "Allow", "Action": "route53:ChangeResourceRecordSets",
				"Resource": arn + "hostedzone/${coalesce(" + zone + ".zone_id, \"*\")}", "Condition": condition}
		}
		policies[name] = map[string]any{"Version": "2012-10-17", "Statement": []any{
			map[string]any{"Effect": "Allow", "Action": []string{"route53:GetHostedZone", "route53:ListResourceRecordSets"}, "Resource": arn + "hostedzone/${coalesce(" + zone + ".zone_id, \"*\")}"},
			map[string]any{"Effect": "Allow", "Action": "route53:GetChange", "Resource": arn + "change/*"},
			change(map[string]any{"ForAllValues:StringEquals": map[string]any{names: "${" + allowed + "}", types: []string{"A", "AAAA"}}}),
			change(map[string]any{"ForAllValues:StringLike": map[string]any{names: "${[for name in " + allowed + " : \"" + bootstrap.ProofPrefix + "${name}\"]}"},
				"ForAllValues:StringEquals": map[string]any{types: []string{"CNAME"}}}),
		}}
	}
	return map[string]any{
		zoneRoles: `${{ for name, zone in var.deployment.dns_zones : name => zone.role if zone.role != "" }}`,
		// IAM is given a name that nothing has in place of an empty list.
		zoneNames:    `${{ for name, zone in var.deployment.dns_zones : name => coalescelist(distinct(concat(values(zone.names), zone.leaving)), ["none.invalid"]) }}`,
		zonePolicies: policies,
		// CloudTrail in the zone's account shows it, so that its owner can see whose change it was.
		"dns_session_name": `${substr("rdk-` + project + `-${var.environment.name}", 0, 64)}`,
	}
}

// zoneProviderDoc is the provider of one zone. It uses the zone's role if it has one, and then only
// in that role's account. It has no tags to give, as a record takes none.
func zoneProviderDoc(zone string) map[string]any {
	role := fmt.Sprintf("local.%s[%q]", zoneRoles, zone)
	has := fmt.Sprintf("contains(keys(local.%s), %q)", zoneRoles, zone)
	return map[string]any{
		"alias":               zoneProvider(zone),
		"region":              "${var.deployment.region}",
		"allowed_account_ids": []string{fmt.Sprintf(`${%s ? split(":", %s)[4] : var.deployment.account}`, has, role)},
		"dynamic": map[string]any{"assume_role": map[string]any{
			"for_each": fmt.Sprintf("${[for name, role in local.%s : role if name == %q]}", zoneRoles, zone),
			"content": map[string]any{
				"role_arn":     "${assume_role.value}",
				"session_name": "${local.dns_session_name}",
				"policy":       fmt.Sprintf("${jsonencode(local.%s[%q])}", zonePolicies, zone),
			},
		}},
	}
}

// zonesOfTheJSON is the part of the README's jq that makes dns_zones for a deployment by hand,
// where $ids is the IDs that the JSON does not have, and $leaving the old names.
const zonesOfTheJSON = "dns_zones: (.environments[$e].dns_zones | with_entries(.key as $zone | .value |= {type, names, role: .write_role, " +
	"zone_id: (if .zone_id != \"\" then .zone_id else ([$ids | split(\",\")[] | split(\"=\") | select(.[0] == $zone) | .[1]][0] // \"\") end), " +
	"leaving: [$leaving | split(\",\")[] | split(\"=\") | select(.[0] == $zone) | .[1]] | sort})), "
