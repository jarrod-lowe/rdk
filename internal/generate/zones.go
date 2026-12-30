package generate

import (
	"fmt"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/connect"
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

// zoneProvider is the alias of a zone's provider. No other alias starts like this.
func zoneProvider(zone string) string { return "dns_" + zone }

// zoneInputs are the inputs of a zone's module: what the zone is, from the deployment, and the
// records of each definition that asks it for a name.
func zoneInputs(d parse.Definition, zone kind.ZoneKeeper, node connect.Node) (map[string]any, error) {
	asked, proofs, addresses := []string{}, map[string]string{}, map[string]string{}
	for _, in := range node.In {
		name := zone.AskedName(in.Settings)
		if name == "" || proofs[name] != "" { // rdk apply has refused two of the same
			return nil, fmt.Errorf("%s: internal error: %q asks %q for the name %q, which it cannot have", d.File, in.Consumer, d.Name, name)
		}
		asked = append(asked, name)
		proofs[name] = "${module." + in.Consumer + "." + kind.OutputDomainProof + "}"
		addresses[name] = "${module." + in.Consumer + "." + kind.OutputDomainAddress + "}"
	}
	slices.Sort(asked)
	return map[string]any{
		kind.InputZone:      fmt.Sprintf("${var.deployment.dns_zones[%q]}", d.Name),
		kind.InputAsked:     asked,
		kind.InputProofs:    proofs,
		kind.InputAddresses: addresses,
	}, nil
}

// zonesType is the zones in the deployment variable. role is empty where the zone is in the
// environment's own account, and otherwise the role to use: one that reads in a plan, and one that
// writes in a deployment. The scripts choose.
const zonesType = "dns_zones=map(object({type=string,zone_id=string,role=string,names=map(string)}))"

// zonesValidation refuses a zone that the module would do something wrong with. The ID can be
// missing only where no name needs it.
func zonesValidation() map[string]any {
	return map[string]any{
		"condition": "${alltrue([for zone in values(var.deployment.dns_zones) : contains([\"route53\", \"by-role\", \"none\"], zone.type) && " +
			"(zone.type == \"by-role\" ? can(regex(\"^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$\", zone.role)) : zone.role == \"\") && " +
			"(zone.type == \"none\" || length(zone.names) == 0 ? true : can(regex(\"^Z[A-Z0-9]+$\", zone.zone_id))) && " +
			"alltrue([for name in values(zone.names) : zone.type != \"none\" && can(regex(\"^[a-z0-9-]+([.][a-z0-9-]+)+$\", name))])])}",
		"error_message": "Each of the deployment's dns_zones must have a type, an ID if it has names, a role if its type is by-role, and full names in small letters: pass the variables file written from the deployment's JSON (see the README).",
	}
}

const (
	zoneRoles    = "dns_roles"
	zonePolicies = "dns_session_policies"
)

// zoneLocals is the role to use for each zone that has one and any name, and the policy of the
// session with it, by zone. Without a name there is nothing to do in the zone, and the pipeline's
// roles may not use its roles.
//
// The policy is the most that the session may do, whatever the role may: it reads this zone, and
// changes the records of this environment's names. One role can be for several environments, and
// this stops a mistake in one from reaching another. A plan's role can only read. AWS takes 2,048
// characters: internal/deployment refuses more names than fit.
func zoneLocals(project string, zones []string) map[string]any {
	const (
		names = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
		types = "route53:ChangeResourceRecordSetsRecordTypes"
	)
	policies := map[string]any{}
	for _, name := range zones {
		zone := fmt.Sprintf("var.deployment.dns_zones[%q]", name)
		// The role is empty, and the policy unused, where the zone is in the environment's account.
		arn := fmt.Sprintf(`arn:${try(split(":", %s.role)[1], "aws")}:route53:::`, zone)
		change := func(condition map[string]any) map[string]any {
			// ForAllValues passes without the key, so each has to be there.
			condition["Null"] = map[string]any{names: "false", types: "false"}
			return map[string]any{"Effect": "Allow", "Action": "route53:ChangeResourceRecordSets",
				"Resource": arn + "hostedzone/${" + zone + ".zone_id}", "Condition": condition}
		}
		policies[name] = map[string]any{"Version": "2012-10-17", "Statement": []any{
			map[string]any{"Effect": "Allow", "Action": []string{"route53:GetHostedZone", "route53:ListResourceRecordSets"}, "Resource": arn + "hostedzone/${" + zone + ".zone_id}"},
			map[string]any{"Effect": "Allow", "Action": "route53:GetChange", "Resource": arn + "change/*"},
			change(map[string]any{"ForAllValues:StringEquals": map[string]any{names: "${values(" + zone + ".names)}", types: []string{"A", "AAAA"}}}),
			change(map[string]any{"ForAllValues:StringLike": map[string]any{names: "${[for name in values(" + zone + ".names) : \"_*.${name}\"]}"},
				"ForAllValues:StringEquals": map[string]any{types: []string{"CNAME"}}}),
		}}
	}
	return map[string]any{
		zoneRoles:    `${{ for name, zone in var.deployment.dns_zones : name => zone.role if zone.role != "" && length(zone.names) > 0 }}`,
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
// where $ids is the IDs that the JSON does not have.
const zonesOfTheJSON = "dns_zones: (.environments[$e].dns_zones | with_entries(.key as $zone | .value |= {type, names, role: .write_role, " +
	"zone_id: (if .zone_id != \"\" then .zone_id else ([$ids | split(\",\")[] | split(\"=\") | select(.[0] == $zone) | .[1]][0] // \"\") end)})), "
