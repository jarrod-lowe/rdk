package apply

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// zonesIn is every definition of a zone of domain names (DD-55), with the names that others ask it
// for. A connection that the resolver refused is not there.
func zonesIn(defs []parse.Definition, graph connect.Graph) []deployment.ViewZone {
	var out []deployment.ViewZone
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		zone, ok := k.(kind.ZoneKeeper)
		if !ok {
			continue
		}
		v := deployment.ViewZone{Name: d.Name}
		node, _ := graph.Node(d.Name)
		for _, in := range node.In {
			by, _ := kind.Lookup(in.ConsumerKind)
			user, ok := by.(kind.DomainUser)
			if !ok {
				continue // a test over the registry shows that every kind that can connect is one
			}
			use := user.DomainUse()
			v.Uses = append(v.Uses, deployment.ViewName{Name: zone.AskedName(in.Settings), User: in.Consumer, What: use.What, MaxLength: use.MaxLength, Partition: use.Partition,
				Site: use.Site, AddressAbove: use.AddressAbove})
		}
		out = append(out, v)
	}
	return out
}

// checkZones is what is wrong with the zones, beside what deployment.Check says of one file: two
// definitions that ask for one name, and a role that this project makes itself. It also says which
// environments have no domain.
func checkZones(defs []parse.Definition, deps []deployment.Deployment, zones []deployment.ViewZone, names naming.Table) []diag.Diagnostic {
	fileOf := map[string]string{}
	for _, d := range defs {
		fileOf[d.Name] = d.File
	}
	var ds []diag.Diagnostic
	for _, z := range zones {
		first := map[string]string{}
		for _, u := range z.Uses {
			by, taken := first[u.Name]
			if !taken {
				first[u.Name] = u.User
				continue
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeDomainNameTwice, File: fileOf[u.User], Field: "connections." + z.Name,
				Summary: fmt.Sprintf("%q asks %q for the name %q, and so does %q", u.User, z.Name, u.Name, by),
				Hint:    "a name leads to one thing: ask for another name in one of them"})
		}
	}
	for _, dep := range deps {
		ds = append(ds, ownRoles(dep, names)...)
		ds = append(ds, dep.CheckRoom()...)
		ds = append(ds, dep.CheckRoleStacks()...)
		ds = append(ds, dep.ZoneNotices(zones)...)
	}
	return ds
}

// ownRoles reports each zone that is reached by a role of this project's own. The pipeline's roles
// may use no role but those of the zones, and one of its own would be a way round their limits. It
// would also be deleted before the records that need it.
func ownRoles(dep deployment.Deployment, names naming.Table) []diag.Diagnostic {
	type own struct{ start, exact string }
	mine := map[string]own{} // by environment
	for name, e := range dep.Environments {
		env := bootstrap.Environment{Environment: naming.Environment{Name: name, Account: e.Account, Region: e.Region}}
		if env.FillNames(names) != nil {
			continue // the naming error says so
		}
		mine["one that a module makes in "+name] = own{start: pipeline.RoleARN(e.Region, e.Account, strings.TrimPrefix(env.RolePath, "/"))}
		mine["the plan role of "+name] = own{exact: pipeline.RoleARN(e.Region, e.Account, env.PlanRole)}
		mine["the apply role of "+name] = own{exact: pipeline.RoleARN(e.Region, e.Account, env.ApplyRole)}
	}
	whose := func(arn string) string {
		var found []string
		for says, o := range mine {
			if o.exact == arn && arn != "" || o.start != "" && strings.HasPrefix(arn, o.start) {
				found = append(found, says)
			}
		}
		if len(found) == 0 {
			return ""
		}
		return slices.Min(found)
	}
	var ds []diag.Diagnostic
	for envName, e := range dep.Environments {
		for zone, z := range e.DNSZones {
			for field, arn := range map[string]string{"read_role": z.ReadRole, "write_role": z.WriteRole} {
				if by := whose(arn); arn != "" && by != "" {
					ds = append(ds, diag.Diagnostic{Code: diag.CodeDeploymentZoneRole, File: dep.File, Field: "environments." + envName + ".dns_zones." + zone + "." + field,
						Summary: fmt.Sprintf("the role is one that this project makes itself: it is %s", by),
						Hint:    "name a role that is made outside this project, by whoever owns the zone; or use type: route53, if the zone is in the environment's own account"})
				}
			}
		}
	}
	return ds // rdk apply sorts them
}
