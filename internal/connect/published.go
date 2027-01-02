package connect

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// PublishedValue is one value that a definition publishes for other projects (DD-43).
type PublishedValue struct {
	Address, Value     string
	Target, TargetKind string
	// Rendered is the target's output as a Terraform expression.
	Rendered string
}

// PublishedAs is a PublishedValue, as seen from its target.
type PublishedAs struct{ Publisher, Address, Value string }

// Published resolves what each definition publishes, by its name, each list sorted by address
// and value. A value with a problem is left out, and the problem is returned.
func Published(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) (map[string][]PublishedValue, []diag.Diagnostic) {
	byName := map[string]parse.Definition{}
	var names, sources []string
	for _, d := range defs {
		if d.Kind == "config" {
			continue
		}
		byName[d.Name] = d
		names = append(names, d.Name)
		if !publishable(d, lookup).Empty() {
			sources = append(sources, d.Name)
		}
	}
	slices.Sort(names)
	slices.Sort(sources)

	out := map[string][]PublishedValue{}
	var ds []diag.Diagnostic
	owners := map[string]string{} // address to the file that publishes it
	keys := map[string]string{}   // offer.AddressKey to the value that has it
	// A bus that other projects may subscribe to publishes itself. They come first, so that an error is about what the
	// author can change.
	shared := map[string]bool{}
	for _, name := range names {
		d := byName[name]
		k, _ := lookup(d.Kind)
		s, ok := k.(kind.EventSharer)
		if !ok || len(s.SubscribePermissions(d.Attrs)) == 0 {
			continue
		}
		if !naming.IsFlat(name) {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeAddressValueName, File: d.File, Field: "name",
				Summary: fmt.Sprintf("rdk publishes the ARN of %q for other projects, as it has %s, and an address can have only lowercase letters and digits, in words joined by single dashes", name, events.PermissionsField),
				Hint:    "rename the bus"})
			continue
		}
		owners[name], shared[name] = d.File, true
		keys[offer.AddressKey(name, kind.ValueShared)] = fmt.Sprintf("%q of the address %q", kind.ValueShared, name)
		out[name] = append(out[name], PublishedValue{Address: name, Value: kind.ValueShared, Target: name, TargetKind: d.Kind, Rendered: renderRef(name, kind.OutputShared, "")})
	}
	for _, name := range names {
		d := byName[name]
		k, _ := lookup(d.Kind)
		p, ok := k.(kind.AddressPublisher)
		if !ok {
			continue
		}
		for _, pub := range p.Publications(d.Attrs) {
			field := "addresses." + pub.Address
			bad := func(code, field, summary, hint string) {
				ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: field, Summary: summary, Hint: hint})
			}
			if shared[pub.Address] {
				bad(diag.CodeAddressDuplicate, field, fmt.Sprintf("the address %q is that of the event bus %q, which rdk publishes by itself, as it has %s in %s", pub.Address, pub.Address, events.PermissionsField, owners[pub.Address]),
					"give this address another name")
				continue
			}
			if first, dup := owners[pub.Address]; dup {
				bad(diag.CodeAddressDuplicate, field, fmt.Sprintf("the address %q is published in %s already", pub.Address, first),
					"publish it in one file; if they are two addresses, give one another name")
				continue
			}
			owners[pub.Address] = d.File
			t, ok := byName[pub.Target]
			if !ok {
				hint := "name a resource defined in rdk/"
				if best, near := parse.Nearest(pub.Target, names); near {
					hint = fmt.Sprintf("did you mean %q?", best)
				}
				bad(diag.CodeReferenceResourceUnknown, field+".target", fmt.Sprintf("%q names %q, which is not a defined resource", field+".target", pub.Target), hint)
				continue
			}
			from := publishable(t, lookup)
			if from.Empty() {
				hint := "publish an entry point that you mean for other projects, such as an http-api, a queue, live-updates, a user-pool, a cdn, or an output of a module of your own (kind: terraform)"
				if len(sources) > 0 {
					hint += "; what can be a target here: " + strings.Join(sources, ", ")
				}
				bad(diag.CodeAddressTargetUnsupported, field+".target",
					fmt.Sprintf("%q names %q, and a definition of the kind %q is not an entry point for other projects", field+".target", t.Name, t.Kind), hint)
				continue
			}
			tk, _ := lookup(t.Kind)
			outputs := tk.(kind.AddressSource).Outputs(t.Attrs)
			values := from.Values
			if from.Chosen {
				values = nil
				for _, value := range slices.Sorted(maps.Keys(pub.Values)) {
					values = append(values, offer.PublishableValue{Name: value, Output: pub.Values[value]})
				}
				if len(values) == 0 {
					hint := fmt.Sprintf("give each value a name and one of the outputs of %q, such as values: { url: <output> }", t.Name)
					if len(outputs) > 0 {
						hint += "; it has " + strings.Join(outputs, ", ")
					} else {
						hint += "; it declares none yet, so add one under outputs in " + t.File
					}
					bad(diag.CodeAddressValues, field, fmt.Sprintf("%q does not say what to publish: rdk cannot tell which outputs of the kind %q are addresses", field, t.Kind), hint)
					continue
				}
			} else {
				values = slices.SortedStableFunc(slices.Values(values), func(a, b offer.PublishableValue) int { return strings.Compare(a.Name, b.Name) })
				if pub.Values != nil {
					var fixed []string
					for _, v := range values {
						fixed = append(fixed, v.Name)
					}
					bad(diag.CodeAddressValues, field+".values", fmt.Sprintf("%q cannot be chosen: a target of the kind %q always publishes %s", field+".values", t.Kind, strings.Join(fixed, ", ")),
						"remove values")
					continue
				}
			}
			for i, v := range values {
				value := v.Name
				if !slices.Contains(outputs, v.Output) {
					if !from.Chosen {
						bad(diag.CodeInternal, field, fmt.Sprintf("kind %q publishes the output %q as %q, and it has no such output", t.Kind, v.Output, value), "this is an rdk bug: report it")
						continue
					}
					_, hint := publishes(t, v.Output, lookup)
					bad(diag.CodeReferenceOutputUnknown, field+".values."+value, fmt.Sprintf("%q names the output %q of %q (kind %q), which has no such output", field+".values."+value, v.Output, t.Name, t.Kind), hint)
					continue
				}
				// A kind can make names from what the author wrote in the target's definition.
				why := ""
				if !naming.IsFlat(value) {
					why = "and a value's name can have only lowercase letters and digits, in words joined by single dashes"
				} else if i > 0 && values[i-1].Name == value {
					why = "and so would another of its values"
				}
				if why != "" {
					bad(diag.CodeAddressValueName, field, fmt.Sprintf("%q would publish a value of %q (kind %q) as %q, %s", field, t.Name, t.Kind, value, why),
						"rename what that name is made from, in "+t.File)
					continue
				}
				key, which := offer.AddressKey(pub.Address, value), fmt.Sprintf("%q of the address %q", value, pub.Address)
				if first, clash := keys[key]; clash {
					bad(diag.CodeAddressVariableClash, field, fmt.Sprintf("%s and %s would be one variable, ending in %s, in a function that gets both", first, which, strings.ToUpper(key)),
						"rename an address, or a value that you name")
					continue
				}
				keys[key] = which
				out[name] = append(out[name], PublishedValue{Address: pub.Address, Value: value, Target: t.Name, TargetKind: t.Kind, Rendered: v.Ref().Render(func(output, suffix string) string { return renderRef(t.Name, output, suffix) })})
			}
		}
	}
	return out, ds
}

// publishable is what d has to publish: nothing, for a kind that is no kind.AddressSource.
func publishable(d parse.Definition, lookup func(string) (kind.Kind, bool)) offer.Publishable {
	k, _ := lookup(d.Kind)
	if s, ok := k.(kind.AddressSource); ok {
		return s.Publishable(d.Attrs)
	}
	return offer.Publishable{}
}

// checkReaders checks what the definitions that read another project's addresses say together:
// none reads this project, no two read all that they want of the same one, and no two are about the
// same address of it.
func checkReaders(defs []parse.Definition, lookup func(string) (kind.Kind, bool), project string) []diag.Diagnostic {
	var ds []diag.Diagnostic
	readers := map[string]string{} // project, or address of one, to the file that reads it
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		r, ok := k.(kind.AddressReader)
		if !ok {
			continue
		}
		from := r.Wanted(d.Attrs)
		if from.Project == project {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeExternalOwnProject, File: d.File, Field: "project",
				Summary: fmt.Sprintf("%q is this project itself", from.Project),
				Hint:    "connect to the definition here that has the address, and remove this one"})
			continue
		}
		if from.Address != "" {
			key := from.Project + "/" + from.Address // neither has a slash
			if first, dup := readers[key]; dup {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeExternalAPIDuplicate, File: d.File, Field: "address",
					Summary: fmt.Sprintf("the address %q of the project %q is in %s already", from.Address, from.Project, first),
					Hint:    "keep one definition, and connect to that, as many times as you like"})
				continue
			}
			readers[key] = d.File
			continue
		}
		if first, dup := readers[from.Project]; dup {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeExternalProjectDuplicate, File: d.File, Field: "project",
				Summary: fmt.Sprintf("the addresses of the project %q are read in %s already", from.Project, first),
				Hint:    "put all that you want of one project in one definition, and connect to that"})
			continue
		}
		readers[from.Project] = d.File
	}
	return ds
}

// checkSharedLogins checks what a user pool says of the other projects whose tests may use its test
// logins (DD-63): none is this one, and they can find the login, as a definition publishes the pool.
func checkSharedLogins(defs []parse.Definition, lookup func(string) (kind.Kind, bool), project string) []diag.Diagnostic {
	published := map[string]bool{}
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		if p, ok := k.(kind.AddressPublisher); ok {
			for _, pub := range p.Publications(d.Attrs) {
				published[pub.Target] = true
			}
		}
	}
	var ds []diag.Diagnostic
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		pool, ok := k.(kind.TestLoginIssuer)
		if !ok {
			continue
		}
		shared := pool.ForProjects(d.Attrs)
		logins := slices.Sorted(maps.Keys(shared))
		field := func(login string) string { return "test_logins." + login + ".used_by_projects" }
		for _, login := range logins {
			if slices.Contains(shared[login], project) {
				ds = append(ds, diag.Diagnostic{Code: diag.CodePoolLoginOwnProject, File: d.File, Field: field(login),
					Summary: fmt.Sprintf("%q is this project itself, whose tests can use every test login of %q", project, d.Name),
					Hint:    "remove it from the list, and the list too if nothing else is in it"})
			}
		}
		if len(logins) > 0 && !published[d.Name] {
			ds = append(ds, diag.Diagnostic{Code: diag.CodePoolLoginUnpublished, File: d.File, Field: field(logins[0]),
				Summary: fmt.Sprintf("the test login %q is for other projects too, and nothing here publishes %q, so they cannot find it", logins[0], d.Name),
				Hint:    fmt.Sprintf("add a published-addresses with addresses: { login: { target: %s } }, or remove used_by_projects", d.Name)})
		}
	}
	return ds
}
