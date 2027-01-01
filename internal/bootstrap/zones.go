package bootstrap

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The types of zone in a deployment file (DD-55).
const (
	// ZoneRoute53 is a Route 53 zone in the environment's own account, which bootstrap.sh finds.
	ZoneRoute53 = "route53"
	// ZoneManaged is one that bootstrap.sh makes there (DD-77). To the roles and to Terraform it is
	// the same as ZoneRoute53.
	ZoneManaged = "managed"
	// ZoneByRole is one that is reached through two roles.
	ZoneByRole = "by-role"
	// ZoneNone is no domain: nothing is made.
	ZoneNone = "none"
)

// Zone is what a dns-zone definition is in one environment, by the deployment file.
type Zone struct {
	// Definition is the name of the dns-zone definition.
	Definition string
	Type       string
	// ID is the zone's id, if the deployment file has it.
	ID string
	// ReadRole and WriteRole are the ARNs of the roles that a by-role zone is reached through.
	ReadRole, WriteRole string
	// Names is every full name that is in use in the zone.
	Names []string
}

// What the roles stack's parameters have where there is no name. A list may not be empty, and
// none of these matches anything: .invalid is nobody's domain, and no account has that number.
const (
	noName      = "none.invalid"
	noProofName = "_none.none.invalid"
	noZoneIDs   = "none"
)

// ProofPrefix and a full name are the pattern, in IAM's own signs, of the record that proves the
// name to AWS: ACM calls it _<32 characters of 0-9 and a-f>.<name>. With * for the characters, the
// permission for example.com would reach the proofs of login.example.com too (DD-66).
//
// It isn't a perfect wall. A ? matches a dot as well, so a made-up _<28 characters>.dev.example.com
// fits the pattern of example.com. A real proof of dev.example.com has 32 characters before its first
// dot, and doesn't fit.
const ProofPrefix = "_????????????????????????????????."

func noZoneARN(partition string) string { return zoneARN(partition, "NONE") }
func noRole(partition string) string {
	return "arn:" + partition + ":iam::000000000000:role/none"
}
func zoneARN(partition, id string) string {
	return "arn:" + partition + ":route53:::hostedzone/" + id
}

// partition is the AWS partition that a region is in, as pipeline.Partition has it, whose
// package imports nothing of this one.
func partition(region string) string {
	switch {
	case strings.HasPrefix(region, "us-gov-"):
		return "aws-us-gov"
	case strings.HasPrefix(region, "cn-"):
		return "aws-cn"
	}
	return "aws"
}

// zoneParameters is the roles stack's parameters for the environment's zones. A zone's own
// id is in them only if the deployment file has it: bootstrap.sh looks up the others, and
// puts them in DnsZoneArns and DnsZoneIds. It and the pipeline work out the rest from the
// deployment's JSON again, to compare.
func zoneParameters(e Environment) []parameter {
	part := partition(e.Region)
	var arns, names, proofs, certificates, read, write, ids []string
	for _, z := range e.Zones {
		switch z.Type {
		case ZoneRoute53, ZoneManaged:
			if len(z.Names) == 0 {
				continue
			}
			names = append(names, z.Names...)
			for _, n := range z.Names {
				proofs = append(proofs, ProofPrefix+n)
			}
			if z.ID != "" {
				arns = append(arns, zoneARN(part, z.ID))
				ids = append(ids, z.Definition+"="+z.ID)
			}
		case ZoneByRole:
			// Also without a name: the last one's records are deleted through them.
			read, write = append(read, z.ReadRole), append(write, z.WriteRole)
		default:
			continue
		}
		certificates = append(certificates, z.Names...)
	}
	list := func(values []string, none string) string {
		if len(values) == 0 {
			return none
		}
		slices.Sort(values)
		return strings.Join(slices.Compact(values), ",")
	}
	return []parameter{
		{"CertificateNames", list(certificates, noName)},
		{"DnsNames", list(names, noName)},
		{"DnsProofNames", list(proofs, noProofName)},
		{"DnsReadRoles", list(read, noRole(part))},
		{"DnsWriteRoles", list(write, noRole(part))},
		{"DnsZoneArns", list(arns, noZoneARN(part))},
		{"DnsZoneIds", list(ids, noZoneIDs)},
	}
}

var notInStackName = regexp.MustCompile("[^A-Za-z0-9]")

// DNSRolesStack is the name of the stack that dns-roles.sh makes for a pair of roles, by the ARN
// of the one that reads. The script and the pipeline's lib.sh have the same.
func DNSRolesStack(readRole string) string {
	return "rdk-dns-" + notInStackName.ReplaceAllString(readRole[strings.LastIndex(readRole, "/")+1:], "-")
}

// webOwn, planOwn and applyOwn are the lengths of the policies that hold an environment's
// names, as IAM counts them, with the longest of everything else and no name at all. A test
// counts them. IAM takes maxManaged characters of a managed policy, and maxInline of a role's
// inline ones together.
const (
	webOwn   = 3834
	planOwn  = 1069
	applyOwn = 7655

	maxManaged = 6144
	maxInline  = 10240
	// maxParameter is what CloudFormation takes in one parameter, in bytes.
	maxParameter = 4096
)

// CheckZones reports why the environment's names and roles do not fit the policies that hold
// them. AWS would refuse the roles stack, and not say what is too long.
func CheckZones(e Environment) error {
	e.Zones = slices.Clone(e.Zones)
	for i, z := range e.Zones {
		if z.ID == "" { // bootstrap.sh finds it, and Route 53's have at most 32 characters
			e.Zones[i].ID = strings.Repeat("Z", 32)
		}
	}
	params := parametersMap(zoneParameters(e))
	size := func(keys ...string) (n int) {
		for _, k := range keys {
			b, _ := json.Marshal(strings.Split(params[k], ","))
			n += len(b)
		}
		return n
	}
	for _, k := range slices.Sorted(maps.Keys(params)) {
		if len(params[k]) > maxParameter {
			return fmt.Errorf("environment %q has too many or too long domain names or roles: %s would be %d characters, and CloudFormation takes %d", e.Name, k, len(params[k]), maxParameter)
		}
	}
	for _, p := range []struct {
		what   string
		n, max int
	}{
		{"the apply role's policy for websites", webOwn + size("DnsZoneArns", "DnsZoneArns", "DnsZoneArns", "DnsNames", "DnsProofNames", "CertificateNames", "DnsWriteRoles"), maxManaged},
		{"the plan role's policies", planOwn + size("DnsZoneArns", "DnsReadRoles", "DnsReadRoles"), maxInline},
		{"the apply role's policies", applyOwn + size("DnsWriteRoles"), maxInline},
	} {
		if p.n > p.max {
			return fmt.Errorf("environment %q has too many or too long domain names or roles: %s would be %d characters, and IAM takes %d", e.Name, p.what, p.n, p.max)
		}
	}
	return nil
}
