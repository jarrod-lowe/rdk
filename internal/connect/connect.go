// Package connect resolves every definition's `connections:` into a validated
// graph. Parse can check only the shape of one file; connections span files,
// so this is where targets are looked up, offers consulted, settings
// validated and defaulted, effects computed and rendered, and collisions
// found (DD-6). Generate then reads the graph and never the raw definitions.
package connect

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// Graph is the resolved set of connections. It holds a Node for every
// resource that takes part in one, sorted by name (DD-1).
type Graph struct{ nodes []Node }

// Node is one resource's connections: Out are the connections it makes (it is
// the consumer), In are those made to it (it is the target). Both are sorted
// by the other end's name.
type Node struct {
	Name, Kind string
	Out        []Link
	In         []Incoming
}

// Link is one resolved connection, as seen from the consumer.
type Link struct {
	Target, TargetKind string
	// Settings are the validated settings with the offer's defaults applied.
	Settings map[string]any
	// Effects are what the target's offer returned, valid, in the order
	// Rendered follows: policies first, then key-value pairs, each by content.
	// The size check reads these, since it needs each reference's maximum
	// length, which rendering discards.
	Effects []offer.Effect
	// Rendered is Effects with every reference turned into a Terraform
	// expression, ready for Consumer.ConnectionInputs.
	Rendered []offer.Rendered
}

// Incoming is one connection made to a resource, as seen from the target.
type Incoming struct {
	Consumer, ConsumerKind string
	Settings               map[string]any
}

// Nodes returns every connected resource, sorted by name.
func (g Graph) Nodes() []Node { return slices.Clone(g.nodes) }

// Node returns the named resource's connections, if it has any.
func (g Graph) Node(name string) (Node, bool) {
	i := sort.Search(len(g.nodes), func(i int) bool { return g.nodes[i].Name >= name })
	if i < len(g.nodes) && g.nodes[i].Name == name {
		return g.nodes[i], true
	}
	return Node{}, false
}

// Rendered is every rendered effect of the node's outgoing connections, in
// target order: what its kind's ConnectionInputs receives.
func (n Node) Rendered() []offer.Rendered {
	var out []offer.Rendered
	for _, l := range n.Out {
		out = append(out, l.Rendered...)
	}
	return out
}

// renderRef is the one place that knows how a reference to a target's output
// is written in generated Terraform.
func renderRef(target, output, suffix string) string {
	return "${module." + target + "." + output + "}" + suffix
}

// Resolve checks every connection in defs against the registered kinds. It
// reports every problem it finds, not just the first, sorted by file then
// field; the graph is meaningful only when there are none.
func Resolve(defs []parse.Definition, names Names) (Graph, []diag.Diagnostic) {
	return resolveWith(defs, kind.Lookup, names)
}

// Names is what resolution needs to know about physical names: the answers,
// and the environments to read them in. The environments are passed in
// because the table lists only those that have a name.
type Names struct {
	Table        naming.Table
	Environments []string
}

// primary is the target's "name" input in each environment, sorted. An
// environment where the target has no name (naming failed for it) is an empty
// entry, so the offer knows the list is incomplete. A name that holds the region
// is listed twice, with the shortest and the longest region code, because the
// region is the deployment's data: the list then spans every length the name
// can have. With no environments the list is empty.
func (n Names) primary(target string) []string {
	var out []string
	for _, env := range n.Environments {
		name, _ := n.Table.Get(env, target, "name")
		// A placeholder's own length means nothing: the name's size is that
		// with a real account number and region in it.
		long, short := naming.WithStandIns(name), naming.WithShortStandIns(name)
		out = append(out, long)
		if short != long {
			out = append(out, short)
		}
	}
	slices.Sort(out)
	return out
}

// unnamed reports whether the target lacks its name in some environment. The
// naming error already reports that, so a consumer of such a target does not
// also warn that its size cannot be checked: the warning would only repeat it.
// A "will exceed" or "could exceed" error is still reported, since it stands
// without the missing name.
func (n Names) unnamed(target string) bool {
	return slices.Contains(n.primary(target), "")
}

// resolve is Resolve with the kind lookup passed in, so tests supply fake kinds
// with no package-level seam.
func resolve(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) (Graph, []diag.Diagnostic) {
	return resolveWith(defs, lookup, Names{})
}

// resolveWith is resolve with the physical names.
func resolveWith(defs []parse.Definition, lookup func(string) (kind.Kind, bool), pn Names) (Graph, []diag.Diagnostic) {
	byName := map[string]parse.Definition{}
	var names []string
	for _, d := range defs {
		if d.Kind == "config" { // not a resource: it is never a target
			continue
		}
		byName[d.Name] = d
		names = append(names, d.Name)
	}
	sort.Strings(names)

	consumers := slices.Clone(defs)
	sort.SliceStable(consumers, func(i, j int) bool { return consumers[i].Name < consumers[j].Name })

	var ds []diag.Diagnostic
	nodes := map[string]*Node{}
	node := func(d parse.Definition) *Node {
		if nodes[d.Name] == nil {
			nodes[d.Name] = &Node{Name: d.Name, Kind: d.Kind}
		}
		return nodes[d.Name]
	}

	for _, c := range consumers {
		// Every consumer is asked what it receives, even with no connections:
		// a kind may have things to check (its own variables) without them.
		if len(c.Connections) == 0 {
			if k, ok := lookup(c.Kind); !ok {
				continue
			} else if _, isConsumer := k.(kind.Consumer); !isConsumer {
				continue
			}
		}
		links, problems := resolveConsumer(c, byName, names, lookup, pn)
		ds = append(ds, problems...)
		if len(links) == 0 {
			continue
		}
		node(c).Out = links
		for _, l := range links {
			t := node(byName[l.Target])
			t.In = append(t.In, Incoming{Consumer: c.Name, ConsumerKind: c.Kind, Settings: maps.Clone(l.Settings)})
		}
	}

	g := Graph{}
	for _, n := range nodes {
		sort.SliceStable(n.In, func(i, j int) bool { return n.In[i].Consumer < n.In[j].Consumer })
		g.nodes = append(g.nodes, *n)
	}
	sort.Slice(g.nodes, func(i, j int) bool { return g.nodes[i].Name < g.nodes[j].Name })

	sort.SliceStable(ds, func(i, j int) bool {
		if ds[i].File != ds[j].File {
			return ds[i].File < ds[j].File
		}
		return ds[i].Field < ds[j].Field
	})
	return g, ds
}

// resolveConsumer resolves one definition's connections, collecting one
// diagnostic per entry that fails, then looks for key collisions among those
// that did not.
func resolveConsumer(c parse.Definition, byName map[string]parse.Definition, names []string, lookup func(string) (kind.Kind, bool), pn Names) ([]Link, []diag.Diagnostic) {
	internal := func(field, format string, args ...any) diag.Diagnostic {
		return diag.Diagnostic{
			Code: diag.CodeInternal, File: c.File, Field: field,
			Summary: fmt.Sprintf(format, args...),
			Hint:    "this is an rdk bug: report it",
		}
	}
	ck, _ := lookup(c.Kind)
	cons, ok := ck.(kind.Consumer)
	if !ok {
		return nil, []diag.Diagnostic{internal("connections", "kind %q has connections but cannot receive them; parse should have rejected this", c.Kind)}
	}
	caps := cons.Capabilities()

	var links []Link
	var ds []diag.Diagnostic
	for _, cn := range c.Connections { // sorted by target by parse
		field := "connections." + cn.Target
		link, d, bad := resolveEntry(c, cn, field, cons, caps, byName, names, lookup, pn, internal)
		if bad {
			ds = append(ds, d)
			continue
		}
		links = append(links, link)
	}
	sort.SliceStable(links, func(i, j int) bool { return links[i].Target < links[j].Target })

	// One diagnostic per pair of targets, listing every key they clash on.
	type pairKey struct{ first, second string }
	keyOwner := map[string]string{}
	clashes := map[pairKey][]string{}
	var order []pairKey
	for _, l := range links {
		for _, e := range l.Effects {
			p, ok := e.Pair()
			if !ok {
				continue
			}
			first, dup := keyOwner[p.Key]
			if !dup {
				keyOwner[p.Key] = l.Target
				continue
			}
			pk := pairKey{first, l.Target}
			if _, seen := clashes[pk]; !seen {
				order = append(order, pk)
			}
			clashes[pk] = append(clashes[pk], p.Key)
		}
	}
	for _, pk := range order {
		keys := clashes[pk]
		sort.Strings(keys)
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeConnectionKeyCollision, File: c.File, Field: "connections." + pk.second,
			Summary: fmt.Sprintf("connections to %q and %q both set the key(s) %s", pk.first, pk.second, strings.Join(keys, ", ")),
			Hint:    "remove one of the connections; the receiving kind cannot hold two values under one key",
		})
	}

	{
		// Clashing keys (see connection-key-collision) are all counted here, so
		// a size check can over-count next to a collision report. When override
		// and removal of variables land, de-duplicate by key first, the
		// explicit choice winning.
		var received []offer.Rendered
		for _, l := range links {
			for _, r := range l.Rendered {
				received = append(received, r.WithSource(l.Target))
			}
		}
		unnamed := false
		for _, l := range links {
			unnamed = unnamed || pn.unnamed(l.Target)
		}
		for _, fe := range cons.CheckReceived(c.Attrs, received) {
			if unnamed && fe.Code == diag.CodeEnvironmentSizeUnchecked {
				continue
			}
			if !diag.Known(fe.Code) {
				ds = append(ds, internal("connections", "kind %q reported %q, which is not a registered diagnostic code: %s", c.Kind, fe.Code, fe.Summary))
				continue
			}
			field := fe.Field
			if field == "" {
				field = "connections"
			}
			ds = append(ds, diag.Diagnostic{Code: fe.Code, File: c.File, Field: field, Summary: fe.Summary, Hint: fe.Hint})
		}
	}
	return links, ds
}

func resolveEntry(c parse.Definition, cn parse.Connection, field string, cons kind.Consumer, caps []offer.Capability,
	byName map[string]parse.Definition, names []string, lookup func(string) (kind.Kind, bool), pn Names,
	internal func(field, format string, args ...any) diag.Diagnostic) (Link, diag.Diagnostic, bool) {

	fail := func(d diag.Diagnostic) (Link, diag.Diagnostic, bool) { return Link{}, d, true }
	t, ok := byName[cn.Target]
	if !ok {
		hint := "connect to a resource defined in rdk/"
		var offerers []string
		for _, n := range names {
			if k, ok := lookup(byName[n].Kind); ok && n != c.Name {
				if _, offers := k.(kind.Offerer); offers {
					offerers = append(offerers, n)
				}
			}
		}
		if len(offerers) > 0 {
			hint += "; resources that offer connections: " + strings.Join(offerers, ", ")
		}
		if best, near := parse.Nearest(cn.Target, names); near {
			hint = fmt.Sprintf("did you mean %q?", best)
		}
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetUnknown, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q, which is not a defined resource", field, cn.Target),
			Hint:    hint,
		})
	}
	tk, _ := lookup(t.Kind)
	off, ok := tk.(kind.Offerer)
	if !ok {
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetNoOffer, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q, whose kind %q offers no connections", field, cn.Target, t.Kind),
			Hint:    "connect to a resource whose kind offers connections, such as s3-bucket",
		})
	}
	o := off.Offer()
	for _, need := range o.Requires {
		if !offer.Has(caps, need) {
			return fail(diag.Diagnostic{
				Code: diag.CodeConnectionCapabilityMissing, File: c.File, Field: field,
				Summary: fmt.Sprintf("%q connects %q (kind %q) to %q (kind %q), whose offer needs the consumer to have the %q capability",
					field, c.Name, c.Kind, cn.Target, t.Kind, string(need)),
				Hint: "connect from a kind that has the capability, or remove the connection",
			})
		}
	}
	settings, err := parse.ValidateSettings(c.File, field+"[0]", o.Settings, cn.Settings)
	if err != nil {
		var de *diag.Error
		if errors.As(err, &de) {
			return fail(de.Diagnostic)
		}
		return fail(internal(field+"[0]", "validating settings: %v", err))
	}
	effects, err := off.Effects(cn.Target, t.Attrs, settings, pn.primary(cn.Target), caps)
	if err != nil {
		return fail(internal(field, "kind %q failed to compute the effects of connecting to %q: %v", t.Kind, cn.Target, err))
	}

	type pair struct {
		e   offer.Effect
		r   offer.Rendered
		key string
	}
	refFn := func(output, suffix string) string { return renderRef(cn.Target, output, suffix) }
	pairs := make([]pair, 0, len(effects))
	for i, e := range effects {
		r, err := e.Render(refFn) // validates e first
		if err != nil {
			return fail(internal(field, "kind %q returned an invalid effect (#%d) for %q: %v", t.Kind, i, cn.Target, err))
		}
		if need := e.Needs(); !offer.Has(caps, need) {
			return fail(internal(field, "kind %q returned an effect needing the %q capability, which %q (kind %q) lacks",
				t.Kind, string(need), c.Name, c.Kind))
		}
		if kv, ok := r.Pair(); ok {
			if err := cons.CheckKey(kv.Key); err != nil {
				return fail(diag.Diagnostic{
					Code: diag.CodeConnectionBadKey, File: c.File, Field: field,
					Summary: fmt.Sprintf("%q connects to %q, which would give %q (kind %q) the key %q, and it cannot take it: %v", field, cn.Target, c.Name, c.Kind, kv.Key, err),
					Hint:    fmt.Sprintf("the key is built from the target's name; rename %q to something the receiving kind accepts", cn.Target),
				})
			}
		}
		pairs = append(pairs, pair{e, r, sortKey(r)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })

	l := Link{Target: cn.Target, TargetKind: t.Kind, Settings: settings}
	for _, p := range pairs {
		l.Effects = append(l.Effects, p.e)
		l.Rendered = append(l.Rendered, p.r)
	}
	return l, diag.Diagnostic{}, false
}

// sortKey orders rendered effects: policies before pairs, then by content.
func sortKey(r offer.Rendered) string {
	if p, ok := r.Policy(); ok {
		return "0\x00" + p.Effect + "\x00" + strings.Join(p.Actions, "\x01") + "\x00" + strings.Join(p.Resources, "\x01")
	}
	p, _ := r.Pair()
	return "1\x00" + p.Key + "\x00" + p.Value
}

// Error turns the errors among diagnostics into one error carrying all of
// them, or nil for none; warnings (see Split) are left out. Each is a
// *diag.Error, so the exit code classification is that of the first, and the
// logger reports every one.
func Error(ds []diag.Diagnostic) error {
	ds, _ = Split(ds)
	if len(ds) == 0 {
		return nil
	}
	errs := make([]error, len(ds))
	for i, d := range ds {
		errs[i] = diag.New(d)
	}
	return errors.Join(errs...)
}

// Split separates the diagnostics Resolve returns into errors and warnings.
func Split(ds []diag.Diagnostic) (errs, warns []diag.Diagnostic) {
	for _, d := range ds {
		if diag.IsWarning(d.Code) {
			warns = append(warns, d)
		} else {
			errs = append(errs, d)
		}
	}
	return errs, warns
}
