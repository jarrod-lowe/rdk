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
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Graph is the resolved set of connections. It holds a Node for every
// resource that takes part in one, sorted by name (DD-1).
type Graph struct{ nodes []Node }

// Node is one resource's connections: Out are the connections it makes (it is
// the consumer), In are those made to it (it is the target). Both are sorted
// by the other end's name. Uses are the values it takes by reference, and UsedBy
// those others take from it.
type Node struct {
	Name, Kind string
	Out        []Link
	In         []Incoming
	Uses       []Use
	UsedBy     []UsedBy
	Limits     []offer.Limit // what one caller may do through Out, sorted by name
	// ForLimits is what Limits need of the role themselves, which no connection gives.
	ForLimits []offer.Rendered
	// Publishes is what it publishes for other projects, sorted by address and value, and
	// PublishedAs what others publish of it.
	Publishes   []PublishedValue
	PublishedAs []PublishedAs
	// Records is its connections to its log and to its traces, for what has them (DD-90). It has them without a word.
	Records []Record
}

// Record is the connection of a definition to its log or to its traces.
type Record struct {
	To string // $logs or $traces
	// Policy is the entry of a policy/logs or a policy/traces that it names, or empty for the default policy.
	Policy string
	// Class is the classification that it says they have, or empty for its own.
	Class string
	// Key is the encryption-key that it names, or empty for one of AWS's.
	Key string
}

func recordsOf(d parse.Definition, k kind.Kind) []Record {
	has, ok := kind.RecordsOf(k, d.Attrs)
	if !ok {
		return nil
	}
	var out []Record
	add := func(to string, there bool, r *parse.Recording) {
		if !there {
			return
		}
		record := Record{To: to}
		if r != nil {
			record.Policy, record.Key = r.Policy, r.Key
			if r.Stated != nil {
				record.Class = r.Stated.Class
			}
		}
		out = append(out, record)
	}
	add(schema.LogsName, has.Logs, d.Logs)
	add(schema.TracesName, has.Traces, d.Traces)
	return out
}

// Link is one resolved connection, as seen from the consumer.
type Link struct {
	Target, TargetKind string
	Entry              int // which of the entries for the target it is, from 0
	// Settings are the validated settings with the offer's defaults applied.
	Settings map[string]any
	// Effects are what the target's offer returned, valid, in the order
	// Rendered follows: policies first, then key-value pairs, each by content.
	// The size check reads these, since it needs each reference's maximum
	// length, which rendering discards.
	Effects []offer.Effect
	// Rendered is Effects with every reference turned into a Terraform
	// expression, ready for Consumer.ConnectionInputs. Each has the target as its
	// Source, and each pair the name the consumer receives it by.
	Rendered []offer.Rendered
	// Edge is what the connection means, from the target's kind.
	Edge offer.Edge
	// Grants are the permissions the connection makes, in Rendered's order.
	Grants []Grant
}

// Grant is one permission that a connection makes: who may do what to what, and
// whether rdk creates it or only hands it to a module of the user's.
type Grant struct {
	// Holder is who has the permission: the consumer's name, for its IAM role, or
	// an AWS service.
	Holder string
	// Service says that Holder is an AWS service, which may act only For this:
	// a reference to the consumer's output that holds the ARN of what it acts for.
	Service bool
	For     string
	// ForAccount says that For must also belong to the deployment's own account,
	// which its ARN does not name.
	ForAccount bool
	// Actions are IAM actions, and Resources what they are allowed on. There are no
	// Resources for a policy that the target's module writes: only it knows them.
	Actions, Resources []string
	// Effect is Allow or Deny.
	Effect string
	// Condition is IAM's. Approved is the id of the entry that an administrator
	// approved, for what a module's `access` gives. There, their text, and a resource's that
	// is not an output, has the placeholders of perm.
	Condition []perm.Operator
	Approved  string
	// ByRdk is false when the permission is only handed to the user's module,
	// which may or may not use it.
	ByRdk bool
}

// Incoming is one connection made to a resource, as seen from the target.
type Incoming struct {
	Consumer, ConsumerKind string
	Settings               map[string]any
	Edge                   offer.Edge // the Link's
}

// Use is one value taken by reference (DD-12).
type Use struct {
	offer.Reference
	TargetKind string
	// Rendered is the reference as a Terraform expression.
	Rendered string
	// Connected is true if a connection joins the two resources, in either
	// direction. If none does, what the value is for is not declared anywhere.
	Connected bool
}

// UsedBy is a Use, as seen from the resource whose output it is.
type UsedBy struct {
	User, UserKind string
	Output         string
	Purpose        string // as in offer.Reference
	Connected      bool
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
// target order, and then what its limits need: what its kind's ConnectionInputs receives.
func (n Node) Rendered() []offer.Rendered {
	var out []offer.Rendered
	for _, l := range n.Out {
		out = append(out, l.Rendered...)
	}
	return append(out, n.ForLimits...)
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
	return ResolveWith(defs, kind.Lookup, names)
}

// Names is what resolution needs to know about physical names: the answers,
// and the environments to read them in. The environments are passed in
// because the table lists only those that have a name.
type Names struct {
	Table        naming.Table
	Environments []string
	project      string // from the definitions, as is envs
	envs         []naming.Environment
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
	return ResolveWith(defs, lookup, Names{})
}

// ResolveWith is Resolve with the kind lookup passed in, so that a test of another package can
// supply a kind, too.
func ResolveWith(defs []parse.Definition, lookup func(string) (kind.Kind, bool), pn Names) (Graph, []diag.Diagnostic) {
	byName := map[string]parse.Definition{}
	var names []string
	for _, d := range defs {
		if d.Kind == "config" { // not a resource: it is never a target
			pn.project, _ = d.Attrs["name"].(string)
			continue
		}
		if d.Kind == "environment" {
			pn.envs = append(pn.envs, environment.FromAttrs(d.Attrs))
		}
		byName[d.Name] = d
		names = append(names, d.Name)
	}
	sort.Strings(names)
	slices.SortFunc(pn.envs, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })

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
		if k, _ := lookup(c.Kind); len(c.Connections) == 0 {
			if only, ok := k.(kind.OnlyConnector); ok {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeConnectionMissing, File: c.File, Field: "connections",
					Summary: fmt.Sprintf("%q (kind %q) has no connections, and does nothing without one", c.Name, c.Kind),
					Hint:    "connect it to a resource of the kind " + strings.Join(only.TargetKinds(), " or ") + hintTargets(offerers(c, only.Capabilities(), byName, names, lookup))})
				continue
			}
		}
		links, problems := resolveConsumer(c, byName, names, lookup, pn)
		ds = append(ds, problems...)
		if !slices.ContainsFunc(problems, func(d diag.Diagnostic) bool { return !d.IsWarning() }) {
			ds = append(ds, checkLinks(c, links, byName, lookup)...)
		}
		limits, needed, problems := resolveLimits(c, links, byName, lookup, pn)
		ds = append(ds, problems...)
		if len(links) == 0 {
			continue
		}
		node(c).Out, node(c).Limits, node(c).ForLimits = links, limits, needed
		for _, l := range links {
			t := node(byName[l.Target])
			t.In = append(t.In, Incoming{Consumer: c.Name, ConsumerKind: c.Kind, Settings: maps.Clone(l.Settings), Edge: l.Edge})
		}
	}

	for _, d := range consumers {
		uses, problems := resolveReferences(d, byName, names, lookup)
		ds = append(ds, problems...)
		for _, u := range uses {
			u.Connected = connected(nodes[d.Name], u.Resource) || connected(nodes[u.Resource], d.Name)
			n, t := node(d), node(byName[u.Resource])
			n.Uses = append(n.Uses, u)
			t.UsedBy = append(t.UsedBy, UsedBy{User: d.Name, UserKind: d.Kind, Output: u.Output, Purpose: u.Purpose, Connected: u.Connected})
		}
	}

	published, problems := Published(consumers, lookup)
	ds = append(ds, problems...)
	for _, d := range consumers {
		k, _ := lookup(d.Kind)
		if records := recordsOf(d, k); len(records) > 0 {
			node(d).Records = records
		}
		for _, v := range published[d.Name] {
			n, t := node(d), node(byName[v.Target])
			n.Publishes = append(n.Publishes, v)
			if n == t { // a bus publishes itself
				continue
			}
			t.PublishedAs = append(t.PublishedAs, PublishedAs{Publisher: d.Name, Address: v.Address, Value: v.Value})
		}
	}
	ds = append(ds, checkReaders(consumers, lookup, pn.project)...)
	ds = append(ds, checkSharedLogins(consumers, lookup, pn.project)...)
	ds = append(ds, checkEventNames(consumers, lookup)...)
	ds = append(ds, checkListeners(consumers, lookup)...)
	ds = append(ds, checkPermissions(consumers, lookup)...)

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

// connected reports whether n makes a connection to target.
func connected(n *Node, target string) bool {
	return n != nil && slices.ContainsFunc(n.Out, func(l Link) bool { return l.Target == target })
}

// referencesOf is each value that d takes by reference: those of its kind, and the key of its log (DD-90).
func referencesOf(d parse.Definition, lookup func(string) (kind.Kind, bool)) []offer.Reference {
	var out []offer.Reference
	k, _ := lookup(d.Kind)
	if r, ok := k.(kind.Referrer); ok {
		out = r.References(d.Attrs)
	}
	if ref, ok := d.Logs.KeyReference(); ok {
		out = append(out, ref)
	}
	return out
}

// resolveReferences checks each value that d takes by reference: the resource
// exists, is not d, and publishes the output. A cycle is not looked for: two
// modules may use each other's outputs, since Terraform orders single resources,
// and only Terraform can tell that from a real cycle.
func resolveReferences(d parse.Definition, byName map[string]parse.Definition, names []string, lookup func(string) (kind.Kind, bool)) ([]Use, []diag.Diagnostic) {
	refs := referencesOf(d, lookup)
	var uses []Use
	var ds []diag.Diagnostic
	for _, ref := range refs {
		bad := func(code, summary, hint string) {
			ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: ref.Field, Summary: summary, Hint: hint})
		}
		if err := ref.Valid(); err != nil {
			bad(diag.CodeInternal, fmt.Sprintf("kind %q does not say what %q means: %v", d.Kind, ref.Field, err), "this is an rdk bug: report it")
			continue
		}
		if ref.Resource == d.Name {
			bad(diag.CodeReferenceSelf, fmt.Sprintf("%q refers to an output of %q itself", ref.Field, d.Name),
				"use the value inside the module, or refer to another resource")
			continue
		}
		t, ok := byName[ref.Resource]
		if !ok {
			hint := "refer to a resource defined in rdk/"
			if best, near := parse.Nearest(ref.Resource, names); near {
				hint = fmt.Sprintf("did you mean %q?", best)
			}
			bad(diag.CodeReferenceResourceUnknown, fmt.Sprintf("%q refers to %q, which is not a defined resource", ref.Field, ref.Resource), hint)
			continue
		}
		if ref.Kind != "" && t.Kind != ref.Kind {
			bad(diag.CodeReferenceKind, fmt.Sprintf("%q names %q, which has the kind %s, and it has to be a %s", ref.Field, t.Name, t.Kind, ref.Kind),
				"name a definition with kind: "+ref.Kind)
			continue
		}
		if known, hint := publishes(t, ref.Output, lookup); !known {
			bad(diag.CodeReferenceOutputUnknown, fmt.Sprintf("%q refers to the output %q of %q (kind %q), which has no such output", ref.Field, ref.Output, t.Name, t.Kind), hint)
			continue
		}
		uses = append(uses, Use{Reference: ref, TargetKind: t.Kind, Rendered: renderRef(ref.Resource, ref.Output, "")})
	}
	return uses, ds
}

// publishes reports whether d's kind lets others refer to output, and if not,
// what they may refer to.
func publishes(d parse.Definition, output string, lookup func(string) (kind.Kind, bool)) (bool, string) {
	var outputs []string
	k, _ := lookup(d.Kind)
	if p, ok := k.(kind.Publisher); ok {
		outputs = p.Outputs(d.Attrs)
	}
	if slices.Contains(outputs, output) {
		return true, ""
	}
	if len(outputs) == 0 {
		return false, fmt.Sprintf("%q has no outputs to refer to", d.Name)
	}
	hint := fmt.Sprintf("outputs of %q: %s", d.Name, strings.Join(outputs, ", "))
	if best, near := parse.Nearest(output, outputs); near {
		hint = fmt.Sprintf("did you mean %q? %s", best, hint)
	}
	return false, hint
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
	for rest := c.Connections; len(rest) > 0; { // sorted by target, then by entry, by parse
		n := 1
		for n < len(rest) && rest[n].Target == rest[0].Target {
			n++
		}
		entries := rest[:n]
		rest = rest[n:]
		target, d, bad := resolveTarget(c, entries, caps, byName, names, lookup)
		if bad {
			ds = append(ds, d)
			continue
		}
		var given []map[string]any
		for _, cn := range entries {
			link, d, bad := resolveEntry(c, cn, target, cons, caps, lookup, pn, internal)
			if bad {
				ds = append(ds, d)
				continue
			}
			for i, settings := range given {
				if reflect.DeepEqual(settings, link.Settings) {
					first, field := fmt.Sprintf("connections.%s[%d]", cn.Target, i), fmt.Sprintf("connections.%s[%d]", cn.Target, cn.Entry)
					ds = append(ds, diag.Diagnostic{Code: diag.CodeConnectionMultiple, File: c.File, Field: field,
						Summary: fmt.Sprintf("%q asks for the same as %q", field, first), Hint: "remove one of them"})
					bad = true
				}
			}
			given = append(given, link.Settings)
			if !bad {
				links = append(links, link)
			}
		}
	}
	sort.SliceStable(links, func(i, j int) bool { return links[i].Target < links[j].Target })

	// One diagnostic per pair of targets, listing every key they clash on.
	type pairKey struct{ first, second string }
	keyOwner := map[string]string{}
	clashes := map[pairKey][]string{}
	var order []pairKey
	for i, l := range links {
		for _, r := range l.Rendered {
			p, ok := r.Pair()
			if !ok {
				continue
			}
			first, dup := keyOwner[p.Key]
			if !dup {
				keyOwner[p.Key] = l.Target
				continue
			}
			if first == l.Target && i > 0 && links[i-1].Target == first {
				continue // two entries for one target may both give a value of it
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
		// a size check can over-count next to a collision report. So can one next
		// to a collision with the definition's own variables, which the kind reports.
		var received []offer.Rendered
		for _, l := range links {
			for _, r := range l.Rendered {
				if p, ok := r.Pair(); ok && slices.ContainsFunc(received, func(have offer.Rendered) bool {
					h, ok := have.Pair()
					return ok && h.Source == p.Source && h.Key == p.Key && h.Value == p.Value
				}) {
					continue // the same value, through another entry for the target
				}
				received = append(received, r)
			}
		}
		unnamed := false
		for _, l := range links {
			tk, _ := lookup(l.TargetKind)
			_, named := tk.(kind.Named)
			unnamed = unnamed || named && pn.unnamed(l.Target)
		}
		for _, fe := range cons.CheckReceived(c.Attrs, received, pn.envs) {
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
			if fe.File != "" {
				if fe.Connection == "" || !slices.ContainsFunc(c.Connections, func(cn parse.Connection) bool { return cn.Target == fe.Connection }) {
					ds = append(ds, diag.Diagnostic{Code: fe.Code, File: fe.File, At: fe.At, Summary: fe.Summary, Hint: fe.Hint})
				}
				continue
			}
			ds = append(ds, diag.Diagnostic{Code: fe.Code, File: c.File, Field: field, Summary: fe.Summary, Hint: fe.Hint})
		}
	}
	return links, ds
}

// checkLinks asks a consumer's kind what is wrong with its connections together.
func checkLinks(c parse.Definition, links []Link, byName map[string]parse.Definition, lookup func(string) (kind.Kind, bool)) []diag.Diagnostic {
	k, _ := lookup(c.Kind)
	checker, ok := k.(kind.LinksChecker)
	if !ok {
		return nil
	}
	var to []emit.Connected
	for _, l := range links {
		to = append(to, emit.Connected{Target: l.Target, Kind: l.TargetKind, Entry: l.Entry, Attrs: byName[l.Target].Attrs, Settings: l.Settings})
	}
	fe := checker.CheckLinks(to)
	if fe == nil {
		return nil
	}
	if !diag.Known(fe.Code) {
		return []diag.Diagnostic{{Code: diag.CodeInternal, File: c.File, Field: "connections", Hint: "this is an rdk bug: report it",
			Summary: fmt.Sprintf("kind %q reported %q, which is not a registered diagnostic code: %s", c.Kind, fe.Code, fe.Summary)}}
	}
	return []diag.Diagnostic{{Code: fe.Code, File: c.File, Field: fe.Field, Summary: fe.Summary, Hint: fe.Hint}}
}

// WithoutRole reports whether d is of a kind whose definitions have a role only for some connections,
// and d has none of those.
func WithoutRole(d parse.Definition, defs []parse.Definition, lookup func(string) (kind.Kind, bool)) bool {
	k, _ := lookup(d.Kind)
	c, ok := k.(kind.ConnectedRole)
	return ok && !slices.ContainsFunc(d.Connections, func(to parse.Connection) bool {
		return slices.ContainsFunc(defs, func(t parse.Definition) bool {
			return t.Name == to.Target && slices.Contains(c.RoleForKinds(), t.Kind)
		})
	})
}

// offered is a connection's target with what it offers.
type offered struct {
	parse.Definition
	kind.Target
	offer.Offer
}

// offerers is every resource that c could connect to, sorted.
func offerers(c parse.Definition, caps []offer.Capability, byName map[string]parse.Definition, names []string, lookup func(string) (kind.Kind, bool)) []string {
	ck, _ := lookup(c.Kind)
	only, limited := ck.(kind.Connector)
	var out []string
	for _, n := range names {
		k, ok := lookup(byName[n].Kind)
		if !ok || n == c.Name || limited && !slices.Contains(only.TargetKinds(), k.Name()) {
			continue
		}
		if _, o, offers := kind.OfferTo(ck, k, byName[n].Attrs); offers && !slices.ContainsFunc(o.Requires, func(need offer.Capability) bool { return !offer.Has(caps, need) }) {
			out = append(out, n)
		}
	}
	return out
}

// hintTargets is the end of a hint that lists them.
func hintTargets(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "; resources that offer connections: " + strings.Join(names, ", ")
}

// resolveTarget checks what is common to all entries for one target: that it exists,
// and offers something that c can take, and as many times.
func resolveTarget(c parse.Definition, entries []parse.Connection, caps []offer.Capability,
	byName map[string]parse.Definition, names []string, lookup func(string) (kind.Kind, bool)) (offered, diag.Diagnostic, bool) {

	cn := entries[0]
	field := "connections." + cn.Target
	fail := func(d diag.Diagnostic) (offered, diag.Diagnostic, bool) { return offered{}, d, true }
	t, ok := byName[cn.Target]
	if !ok {
		hint := "connect to a resource defined in rdk/"
		hint += hintTargets(offerers(c, caps, byName, names, lookup))
		if best, near := parse.Nearest(cn.Target, names); near {
			hint = fmt.Sprintf("did you mean %q?", best)
		}
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetUnknown, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q, which is not a defined resource", field, cn.Target),
			Hint:    hint,
		})
	}
	ck, _ := lookup(c.Kind)
	if only, limited := ck.(kind.Connector); limited && !slices.Contains(only.TargetKinds(), t.Kind) {
		hint := "remove the connection" + hintTargets(offerers(c, caps, byName, names, lookup))
		if tk, _ := lookup(t.Kind); tk != nil {
			if _, o, _ := kind.OfferOf(tk, t.Attrs); offer.Has(o.Requires, offer.Secret) {
				hint = "connect a lambda to it: only the code of a function can read a secret"
			}
		}
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetRefused, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q (kind %q), and %q (kind %q) connects only to the kind %s",
				field, cn.Target, t.Kind, c.Name, c.Kind, strings.Join(only.TargetKinds(), " or ")),
			Hint: hint,
		})
	}
	tk, _ := lookup(t.Kind)
	off, o, ok := kind.OfferTo(ck, tk, t.Attrs)
	if _, each := tk.(kind.DefinitionOfferer); each && !ok {
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetNoOffer, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q, which offers no access", field, cn.Target),
			Hint:    fmt.Sprintf("add access to rdk/%s, with a profile that says what %q may do", t.File, c.Name),
		})
	}
	if !ok {
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionTargetNoOffer, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q connects to %q, whose kind %q offers no connections", field, cn.Target, t.Kind),
			Hint:    "connect to a resource whose kind offers connections, such as s3-bucket, dynamodb-table or vector-bucket",
		})
	}
	for _, need := range o.Requires {
		if !offer.Has(caps, need) {
			hint := "connect from a kind that has the capability, or remove the connection"
			if need == offer.Secret {
				hint = "connect a lambda to it: only the code of a function can read a secret"
			}
			return fail(diag.Diagnostic{
				Code: diag.CodeConnectionCapabilityMissing, File: c.File, Field: field,
				Summary: fmt.Sprintf("%q connects %q (kind %q) to %q (kind %q), whose offer needs the consumer to have the %q capability",
					field, c.Name, c.Kind, cn.Target, t.Kind, string(need)),
				Hint: hint,
			})
		}
	}
	if len(entries) > 1 && !o.Several {
		hint := "keep one; a bucket, a table, a vector bucket or an event bus can have several, and so can a module with access"
		if _, others, _ := kind.OfferOf(tk, t.Attrs); others.Several { // it takes several from another kind
			hint = fmt.Sprintf("keep one, which is all that a %s can have", c.Kind)
		}
		return fail(diag.Diagnostic{
			Code: diag.CodeConnectionMultiple, File: c.File, Field: field,
			Summary: fmt.Sprintf("%q has %d entries, and %q (kind %q) takes one", field, len(entries), cn.Target, t.Kind),
			Hint:    hint,
		})
	}
	return offered{t, off, o}, diag.Diagnostic{}, false
}

// resolveEntry resolves one entry for a target.
func resolveEntry(c parse.Definition, cn parse.Connection, t offered, cons kind.Consumer, caps []offer.Capability,
	lookup func(string) (kind.Kind, bool), pn Names,
	internal func(field, format string, args ...any) diag.Diagnostic) (Link, diag.Diagnostic, bool) {

	field := "connections." + cn.Target
	entry := fmt.Sprintf("%s[%d]", field, cn.Entry)
	fail := func(d diag.Diagnostic) (Link, diag.Diagnostic, bool) { return Link{}, d, true }
	settings, err := parse.ValidateSettings(c.File, entry, t.Settings, cn.Settings)
	if err != nil {
		var de *diag.Error
		if errors.As(err, &de) {
			return fail(forAnotherKind(de.Diagnostic, entry, c, t, lookup))
		}
		return fail(internal(entry, "validating settings: %v", err))
	}
	if checker, ok := t.Target.(kind.ConnectionChecker); ok {
		if fe := checker.CheckConnection(cn.Target, t.Attrs, settings, caps); fe != nil {
			at := entry
			if fe.Field != "" {
				at += "." + fe.Field
			}
			if !diag.Known(fe.Code) {
				return fail(internal(at, "kind %q reported %q, which is not a registered diagnostic code: %s", t.Kind, fe.Code, fe.Summary))
			}
			return fail(diag.Diagnostic{Code: fe.Code, File: c.File, Field: at, Summary: fmt.Sprintf("%q %s", at, fe.Summary), Hint: fe.Hint})
		}
	}
	effects, err := t.Effects(cn.Target, t.Attrs, settings, pn.primary(cn.Target), caps)
	if err != nil {
		return fail(internal(field, "kind %q failed to compute the effects of connecting to %q: %v", t.Kind, cn.Target, err))
	}

	type pair struct {
		e   offer.Effect
		r   offer.Rendered
		key string
	}
	// What a permission is for reaches the consumer through the permission, so
	// that the consumer waits for it, unless the connection says otherwise.
	waitFor := ""
	for _, e := range effects {
		if p, ok := e.Permission(); ok {
			output, _, _ := p.Source.Ref()
			if known, hint := publishes(c, output, lookup); !known {
				return fail(diag.Diagnostic{
					Code: diag.CodeReferenceOutputUnknown, File: c.File, Field: entry + ".source",
					Summary: fmt.Sprintf("%q names the output %q, which %q does not declare", entry+".source", output, c.Name),
					Hint:    "declare it under outputs; it must hold the ARN of what calls the target. " + hint,
				})
			}
			if p.First {
				waitFor = p.Output
			}
		}
	}
	targetRef := func(output, suffix string) string { return renderRef(cn.Target, output, suffix) }
	refFn := func(output, suffix string) string {
		if output == waitFor {
			return renderRef(PermissionModule(c.Name, cn.Target), output, suffix)
		}
		return targetRef(output, suffix)
	}
	consumerRef := func(output, suffix string) string { return renderRef(c.Name, output, suffix) }
	pairs := make([]pair, 0, len(effects))
	for i, e := range effects {
		ref := refFn
		if _, ok := e.Permission(); ok {
			ref = targetRef // the permission itself is on the real thing
		}
		r, err := e.RenderWith(ref, consumerRef) // validates e first
		if err != nil {
			return fail(internal(field, "kind %q returned an invalid effect (#%d) for %q: %v", t.Kind, i, cn.Target, err))
		}
		if need := e.Needs(); !offer.Has(caps, need) {
			return fail(internal(field, "kind %q returned an effect needing the %q capability, which %q (kind %q) lacks",
				t.Kind, string(need), c.Name, c.Kind))
		}
		r = r.WithSource(cn.Target).WithProject(pn.project)
		if kv, ok := r.Pair(); ok {
			r = r.WithKey(cons.DeliveredKey(cn.Target, kv.Key))
			kv, _ = r.Pair()
			if err := cons.CheckKey(kv.Key); err != nil {
				return fail(diag.Diagnostic{
					Code: diag.CodeConnectionBadKey, File: c.File, Field: field,
					Summary: fmt.Sprintf("%q connects to %q, which would give %q (kind %q) the key %q, and it cannot take it: %v", field, cn.Target, c.Name, c.Kind, kv.Key, err),
					Hint:    fmt.Sprintf("the key is built from the target's name and that of what it gives; rename %q, or what it gives, to something the receiving kind accepts", cn.Target),
				})
			}
		}
		pairs = append(pairs, pair{e, r, sortKey(r)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })

	l := Link{Target: cn.Target, TargetKind: t.Kind, Entry: cn.Entry, Settings: settings, Edge: t.Edge(t.Attrs, settings)}
	if err := l.Edge.Valid(); err != nil {
		return fail(internal(field, "kind %q does not say what connecting to %q means: %v", t.Kind, cn.Target, err))
	}
	_, usersModule := cons.(kind.UserModule)
	for _, p := range pairs {
		l.Effects = append(l.Effects, p.e)
		l.Rendered = append(l.Rendered, p.r)
		if statements, ok := p.r.Access(); ok {
			grants, err := accessGrants(statements, c.Name, targetRef, usersModule)
			if err != nil {
				return fail(internal(field, "writing what %q gives: %v", cn.Target, err))
			}
			l.Grants = append(l.Grants, grants...)
		}
		if g, ok := grantOf(p.r, c.Name, usersModule); ok {
			l.Grants = append(l.Grants, g)
		}
	}
	return l, diag.Diagnostic{}, false
}

// forAnotherKind says more of an unknown setting that is right in a connection from c to a target of another kind. A
// queue has its function and its buses in one list, so it is easy to write a setting in the wrong one.
func forAnotherKind(d diag.Diagnostic, entry string, c parse.Definition, t offered, lookup func(string) (kind.Kind, bool)) diag.Diagnostic {
	ck, _ := lookup(c.Kind)
	only, limited := ck.(kind.Connector)
	if d.Code != diag.CodeUnknownField || !limited {
		return d
	}
	setting := strings.TrimPrefix(d.Field, entry+".")
	for _, name := range only.TargetKinds() {
		k, known := lookup(name)
		if name == t.Kind || !known {
			continue
		}
		_, o, _ := kind.OfferTo(ck, k, nil)
		if !slices.ContainsFunc(o.Settings, func(f schema.Field) bool { return f.Name == setting }) {
			continue
		}
		var takes []string
		for _, f := range t.Settings {
			takes = append(takes, f.Name)
		}
		d.Summary = fmt.Sprintf("%q is a setting of a connection to the kind %s, and %q is of the kind %s", d.Field, name, t.Definition.Name, t.Kind)
		can := "takes " + strings.Join(takes, ", ")
		if len(takes) == 0 {
			can = "has no settings"
		}
		d.Hint = fmt.Sprintf("move it to such a connection, or remove it; a connection to the kind %s %s", t.Kind, can)
		return d
	}
	return d
}

// PermissionModule is the root's name for the call that creates the permission of
// consumer's connection to target. No resource can have it: their names have no
// underscore, so it also tells the two apart.
func PermissionModule(consumer, target string) string {
	return "rdk_invoke_" + consumer + "_" + target
}

// grantOf is the permission in a rendered effect, if it is one.
func grantOf(r offer.Rendered, consumer string, usersModule bool) (Grant, bool) {
	if p, ok := r.Policy(); ok {
		return Grant{Holder: consumer, Actions: p.Actions, Resources: p.Resources, Effect: p.Effect, Condition: p.Condition, ByRdk: !usersModule}, true
	}
	if d, ok := r.Document(); ok {
		return Grant{Holder: consumer, Actions: d.Actions, Effect: "Allow", ByRdk: !usersModule}, true
	}
	if p, ok := r.Permission(); ok {
		return Grant{Holder: p.Service, Service: true, For: p.Source, ForAccount: p.SourceAccount, Actions: []string{p.Action},
			Resources: []string{p.TargetARN}, Effect: "Allow", ByRdk: true}, true
	}
	return Grant{}, false
}

// accessGrants is what statements of a module's `access` give, one for each action.
func accessGrants(statements []perm.Statement, consumer string, ref func(output, suffix string) string, usersModule bool) ([]Grant, error) {
	policy, err := perm.ConsumerPolicy(statements)
	if err != nil {
		return nil, err
	}
	var out []Grant
	for _, s := range policy {
		g := Grant{Holder: consumer, Actions: s.Actions, Effect: "Allow", Condition: s.Condition, Approved: s.Sid, ByRdk: !usersModule}
		for _, r := range s.Resources {
			if output, ending, ok := perm.OutputOf(r); ok {
				r = ref(output, ending)
			}
			g.Resources = append(g.Resources, r)
		}
		out = append(out, g)
	}
	return out, nil
}

// sortKey orders rendered effects: policies, permissions, then pairs, each by
// content.
func sortKey(r offer.Rendered) string {
	if p, ok := r.Permission(); ok {
		return "0z\x00" + p.Service + "\x00" + p.Source
	}
	if _, ok := r.Access(); ok {
		return "0"
	}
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
		if d.IsWarning() {
			warns = append(warns, d)
		} else {
			errs = append(errs, d)
		}
	}
	return errs, warns
}
