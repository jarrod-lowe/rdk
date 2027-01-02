package apply

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// addressNamer asks the policy where the addresses are that projects publish for each other
// (DD-43), and holds each answer to what permissions and other projects need of it.
type addressNamer struct {
	namer     naming.Namer
	project   string
	resources []parse.Definition
	lookup    func(string) (kind.Kind, bool)
	published map[string][]connect.PublishedValue
	config    string // the config's file, where a problem with the project's own paths is reported
	table     *naming.Table
	report    func(diag.Diagnostic)
	internal  func(file, format string, args ...any)
	paths     map[string]string // environment to the path of all that is published there
}

// name fills the table with the names in env. Whether the project uses addresses or not, it
// checks the paths: the permissions of its deploy roles are built on them.
func (a *addressNamer) name(env naming.Environment) {
	env = pathEnvironment(env)
	all, own, ok := a.projectPath(env, a.project, a.config, "name")
	if !ok {
		return
	}
	if other, err := a.namer.ProjectPublishedPath(probe(a.project), env); err == nil && (naming.PathsOverlap(own, other) || !strings.HasPrefix(other, all)) {
		a.internal(a.config, "naming policy returned a bad path of published addresses for environment %q: %q for project %q and %q for another project overlap, or are not both inside %q, so one project could write the addresses of another, or not find them", env.Name, own, a.project, other, all)
		return
	}
	for _, other := range slices.Sorted(maps.Keys(a.paths)) {
		if naming.PathsOverlap(all, a.paths[other]) {
			a.internal(a.config, "naming policy returned the path of published addresses %q for environment %q and %q for environment %q; one holds the other, so one environment could take the other's addresses for its own", a.paths[other], other, all, env.Name)
		}
	}
	a.paths[env.Name] = all
	a.table.Set(env.Name, bootstrap.Resource, naming.Item{Input: bootstrap.InputPublishedPath, Label: "path of the addresses that projects publish for each other", Name: all, Order: rolePathOrder + 2})
	a.table.Set(env.Name, bootstrap.Resource, naming.Item{Input: bootstrap.InputProjectPublishedPath, Label: "path of the addresses that it publishes", Name: own, Order: rolePathOrder + 3})

	for _, d := range a.resources {
		k, _ := a.lookup(d.Kind)
		if values := a.published[d.Name]; len(values) > 0 {
			wanted := make([]offer.WantedValue, len(values))
			for i, v := range values {
				wanted[i] = offer.WantedValue{Address: v.Address, Value: v.Value}
			}
			field, order := "", 0
			if _, bus := k.(kind.EventSharer); bus { // it publishes itself, at its name
				field, order = "name", 1
			}
			a.values(d, env, a.project, own, wanted, field, order)
		}
		if r, ok := k.(kind.AddressReader); ok {
			w := r.Wanted(d.Attrs)
			if w.Project == a.project {
				continue // refused, by connect
			}
			if _, path, ok := a.projectPath(env, w.Project, d.File, "project"); ok {
				a.table.Set(env.Name, d.Name, naming.Item{Input: kind.InputReadPath, Label: "path of all that " + w.Project + " publishes", Name: path, Theirs: true})
				field := "" // of each address: see values
				if w.Address != "" {
					field = "address"
				}
				a.values(d, env, w.Project, path, w.Values, field, 1)
			}
		}
	}
}

// projectPath is the path of all that is published in env, and the part of it that is project's. A problem is
// reported in the field of file that has the project's name.
func (a *addressNamer) projectPath(env naming.Environment, project, file, field string) (all, own string, ok bool) {
	all, err := a.namer.PublishedPath(env)
	if err == nil {
		own, err = a.namer.ProjectPublishedPath(project, env)
	}
	if err != nil {
		a.report(diag.Diagnostic{Code: diag.CodeNameNotPossible, File: file, Field: field,
			Summary: fmt.Sprintf("environment %q: cannot make the path of the addresses that project %q publishes: %v", env.Name, project, err),
			Hint:    "shorten or correct the project name or the environment name"})
		return "", "", false
	}
	err = naming.CheckPublishedPath(all)
	if err == nil {
		err = naming.CheckPublishedPath(own)
	}
	if err == nil && (own == all || !strings.HasPrefix(own, all)) {
		err = fmt.Errorf("the path %q of project %q is not inside the environment's %q", own, project, all)
	}
	if err != nil {
		a.internal(file, "naming policy returned a bad path of published addresses for environment %q: %v", env.Name, err)
		return "", "", false
	}
	return all, own, true
}

// values asks for the name of each value that project publishes, and d publishes or reads. field is
// where d says the address, if it is not among its addresses.
func (a *addressNamer) values(d parse.Definition, env naming.Environment, project, path string, values []offer.WantedValue, field string, order int) {
	names := map[string]string{} // name to the value that has it
	for i, v := range values {
		field, input := cmp.Or(field, "addresses."+v.Address), offer.AddressInput(v.Address, v.Value)
		name, err := a.namer.PublishedName(project, env, v.Address, v.Value)
		if err != nil {
			a.report(diag.Diagnostic{Code: diag.CodeNameNotPossible, File: d.File, Field: field,
				Summary: fmt.Sprintf("environment %q: cannot name the parameter for %q of the address %q: %v", env.Name, v.Value, v.Address, err),
				Hint:    "shorten the name of the address, its value, the project or the environment"})
			continue
		}
		if err := naming.CheckPublishedName(path, name); err != nil {
			a.internal(d.File, "naming policy returned a bad name for %q of the address %q in environment %q: %v", v.Value, v.Address, env.Name, err)
			continue
		}
		if first, dup := names[name]; dup {
			a.internal(d.File, "naming policy returned %q in environment %q for both %s and %s", name, env.Name, first, input)
			continue
		}
		names[name] = input
		a.table.Set(env.Name, d.Name, naming.Item{Input: input, Label: input, Name: name, Order: order + i, Theirs: project != a.project})
	}
}

// checkParameters compares the published paths with those of the project's own parameters, which
// may be secret, and which no other project may read. own is by environment.
func (a *addressNamer) checkParameters(envs []naming.Environment, own map[string]string) {
	for _, e := range envs {
		all, ok := a.paths[e.Name]
		if !ok {
			continue
		}
		for _, other := range envs {
			params, ok := own[other.Name]
			if !ok || !naming.PathsOverlap(all, params) {
				continue
			}
			// If any project would have this, the policy is at fault, and not the name.
			if q, err := a.namer.ParameterPath(probe(a.project), pathEnvironment(other)); err == nil && naming.PathsOverlap(all, q) {
				a.internal(a.config, "naming policy returned %q for the published addresses of environment %q and %q for the project's own SSM parameters in environment %q; one holds the other, so other projects could read what is only this one's", all, e.Name, params, other.Name)
				continue
			}
			a.report(diag.Diagnostic{Code: diag.CodeNameNotPossible, File: a.config, Field: "name",
				Summary: fmt.Sprintf("the project's own SSM parameters in environment %q would be in %q, and what projects publish for each other in environment %q is in %q", other.Name, params, e.Name, all),
				Hint:    "rename the project: with this name others could read its parameters"})
		}
	}
}
