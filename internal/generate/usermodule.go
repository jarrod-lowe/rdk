package generate

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// permissionModule is the module that lets a service call a function. It belongs
// to no kind: it is the edge between two resources (DD-6), called once for each
// connection that needs it.
const permissionModule = "invoke-permission"

//go:embed static/invoke-permission
var permissionFiles embed.FS

// rootToRepo leads from the generated root module to the repository's root.
const rootToRepo = "../.."

// definitionsDir is where a definition's file name is relative to.
const definitionsDir = "rdk"

// userModule returns d's kind as a UserModule, if it is one.
func userModule(d parse.Definition) (kind.UserModule, bool) {
	k, ok := kind.Lookup(d.Kind)
	if !ok {
		return nil, false
	}
	u, ok := k.(kind.UserModule)
	return u, ok
}

// RootModule is the generated file that calls every module, relative to the
// managed directory.
const RootModule = "terraform/main.tf.json"

// CallsUserModule reports whether root, a RootModule that an earlier apply
// published, calls the module of the user's in dir. It is an error if root cannot be
// read as one, such as when a merge left conflict markers in it.
func CallsUserModule(root []byte, dir string) (bool, error) {
	var doc struct {
		Module map[string]struct {
			Source string `json:"source"`
		} `json:"module"`
	}
	if err := json.Unmarshal(root, &doc); err != nil {
		return false, err
	}
	for _, call := range doc.Module {
		if call.Source == userModuleSource(dir) {
			return true, nil
		}
	}
	return false, nil
}

func userModuleSource(dir string) string { return rootToRepo + "/" + dir }

// moduleSource is where the root finds d's module: vendored by rdk, or the user's
// own directory.
func moduleSource(d parse.Definition) string {
	if u, ok := userModule(d); ok {
		return userModuleSource(u.ModuleDir(d.Name))
	}
	return moduleDir(d.Kind)
}

// moduleDir is where the root finds a module of rdk's own.
func moduleDir(name string) string { return "./modules/" + name }

// helpersOf is the functions of rdk's own that the definitions need (DD-65).
func helpersOf(defs []parse.Definition) []helper.Helper {
	var kinds []kind.Kind
	for _, d := range defs {
		if k, ok := kind.Lookup(d.Kind); ok {
			kinds = append(kinds, k)
		}
	}
	return kind.HelpersOf(kinds)
}

// rdkInput is what every module of the user's is given: the name the policy chose
// and what an IAM role in the environment must have. The partition is asked of the
// provider, since only the deployment says which region, and so which partition.
func rdkInput(name string) map[string]any {
	return map[string]any{rawterraform.RdkInput: map[string]any{
		"name":                     nameExpression(name, "name"),
		"log_group_name":           nameExpression(name, "log_group_name"),
		"environment":              "${var.environment.name}",
		"environment_type":         "${var.environment.type}",
		"role_path":                "${var.roles.path}",
		"permissions_boundary_arn": "arn:${data.aws_partition.current.partition}:iam::${var.deployment.account}:policy/${var.roles.boundary}",
		"parameter_path":           "${var.roles.parameter_path}",
	}}
}

// userModuleInputs is everything the root passes to a module of the user's besides
// its values and connections: rdk's own input, and the references.
func userModuleInputs(d parse.Definition, node connect.Node) map[string]any {
	out := rdkInput(d.Name)
	for _, u := range node.Uses {
		out[u.Input] = u.Rendered
	}
	return out
}

// permissionCalls is one module call for each permission that the node's
// connections make, by name.
func permissionCalls(node connect.Node) (map[string]moduleCall, error) {
	out := map[string]moduleCall{}
	for _, l := range node.Out {
		for _, r := range l.Rendered {
			p, ok := r.Permission()
			if !ok {
				continue
			}
			name := connect.PermissionModule(node.Name, l.Target)
			if _, dup := out[name]; dup {
				return nil, fmt.Errorf("internal error: two permissions for the connection from %q to %q", node.Name, l.Target)
			}
			if p.Action != "lambda:InvokeFunction" {
				return nil, fmt.Errorf("internal error: no module here gives a service %s", p.Action)
			}
			inputs := map[string]any{"consumer": node.Name, "function_arn": p.TargetARN, "service": p.Service, "source_arn": p.Source}
			if p.SourceAccount {
				inputs["source_account"] = "${var.deployment.account}"
			}
			call, err := newModuleCall("./modules/"+permissionModule, inputs)
			if err != nil {
				return nil, err
			}
			out[name] = call
		}
	}
	return out, nil
}

// rootOutputs is a root output for each output the user's module declares, named
// for both. A resource's name has no underscore, so no two can be the same. Those in
// inPolicies may not be null.
func rootOutputs(u kind.UserModule, d parse.Definition, inPolicies map[string]bool) map[string]any {
	out := map[string]any{}
	for name, description := range u.OutputDescriptions(d.Attrs) {
		value := "module." + d.Name + "." + name
		o := map[string]any{"value": "${" + value + "}", "description": description}
		if inPolicies[name] {
			// AWS would refuse "Resource": null, without saying which output it was.
			o["precondition"] = []map[string]string{{
				"condition":     "${" + value + " != null && " + value + ` != ""}`,
				"error_message": "The output " + name + " of the module " + d.Name + " is null or empty, and the policy of what connects to " + d.Name + " needs its ARN: give the output a value in every environment.",
			}}
		}
		out[d.Name+"_"+name] = o
	}
	return out
}

// outputsInPolicies is, by definition, the outputs that a policy names which something
// gets by `access`.
func outputsInPolicies(graph connect.Graph) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, n := range graph.Nodes() {
		for _, r := range n.Rendered() {
			statements, _ := r.Access()
			for _, u := range perm.Outputs(statements) {
				if out[r.Source()] == nil {
					out[r.Source()] = map[string]bool{}
				}
				out[r.Source()][u.Name] = true
			}
		}
	}
	return out
}

// addUserModules adds what repositories with a module of the user's have and no
// other does: the first content of each such module's directory, and, if a
// connection needs one, the module that makes permissions.
func addUserModules(defs []parse.Definition, graph connect.Graph, set *repofs.FileSet) error {
	permissions := false
	for _, d := range defs {
		node, _ := graph.Node(d.Name)
		for _, r := range node.Rendered() {
			if _, ok := r.Permission(); ok {
				permissions = true
			}
		}
		u, ok := userModule(d)
		if !ok {
			continue
		}
		files := u.Skeleton(path.Join(definitionsDir, d.File), d.Attrs, node.Rendered())
		if err := set.SeedDir(repofs.AtRepoRoot(u.ModuleDir(d.Name)), files); err != nil {
			return fmt.Errorf("%s: %w", d.File, err)
		}
	}
	if !permissions {
		return nil
	}
	files, err := fs.Sub(permissionFiles, "static/"+permissionModule)
	if err != nil {
		return err
	}
	return vendorModule(permissionModule, files, set)
}
