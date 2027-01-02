package audit

import (
	"cmp"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// The values of Connection.How.
const (
	connected = "connection" // an entry of `connections`
	calls     = "call"       // a document or a field names a function, which is then called
	refers    = "reference"  // a field takes another definition's output
	publishes = "published"  // another project can find it at an address
	records   = "record"     // its log or its traces, which it has without saying so (DD-90)
)

// Connection is one way in which a definition has to do with another.
type Connection struct {
	How  string `json:"how"`
	From string `json:"from"`
	// To is empty for a call that nothing of the project answers. It is $logs or $traces for what rdk records.
	To   string `json:"to"`
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	// Type and Description say what it is, such as invoke, and "calls".
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	// What is which call or step it is, or which output and for what.
	What string `json:"what,omitempty"`
	// Data is which way data goes. It is empty if none of the project's does, or if rdk does not know.
	Data string `json:"data,omitempty"`
	// Open says that anyone can use it, with no login.
	Open bool `json:"open,omitempty"`
	// Settings have rdk's defaults in them, where the author left one out.
	Settings       map[string]any  `json:"settings,omitempty"`
	Classification *Classification `json:"data_classification,omitempty"`
	// Permissions are those that the connection makes in AWS.
	Permissions []Grant `json:"permissions,omitempty"`
}

// Classification is what the project says of the data of a connection. It is there only if the project has data
// classifications.
type Classification struct {
	// From and To are those of the two ends. What handles no data, or has no classification yet, has none.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Stated, Reason and LoweredFrom are what the connection says of its own data.
	Stated      string   `json:"stated,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	LoweredFrom []string `json:"lowered_from,omitempty"`
}

// Grant is a permission in AWS that a connection makes.
type Grant struct {
	Holder    string                         `json:"holder"`
	Service   bool                           `json:"is_service,omitempty"` // the holder is a service of AWS
	Effect    string                         `json:"effect"`
	Actions   []string                       `json:"actions"`
	Resources []string                       `json:"resources,omitempty"`
	Condition map[string]map[string][]string `json:"condition,omitempty"`
}

func (b *builder) connections() {
	nodes := map[string]connect.Node{}
	for _, n := range b.project.Connections.Nodes() {
		nodes[n.Name] = n
	}
	callers := generate.Callers(b.project.Definitions)
	for _, d := range b.project.Definitions {
		said := map[string]bool{} // the functions that the lines so far have it call
		for _, l := range nodes[d.Name].Out {
			c := Connection{How: connected, From: d.Name, To: l.Target, File: fileOf(d),
				Classification: b.classes(d.Name, l.Target, stated(d, l))}
			c.edge(l.Edge)
			c.Settings, _ = plain(l.Settings, nil, "").(map[string]any)
			for _, g := range l.Grants {
				c.Permissions = append(c.Permissions, Grant{Holder: g.Holder, Service: g.Service, Effect: g.Effect, Actions: g.Actions, Resources: g.Resources, Condition: condition(g.Condition)})
			}
			said[l.Target] = true
			b.report.Connections = append(b.report.Connections, c)
		}
		for _, r := range nodes[d.Name].Records {
			b.report.Connections = append(b.report.Connections, b.record(d, r))
		}
		k, _ := kind.Lookup(d.Kind)
		if l, ok := k.(kind.DataLinker); ok {
			for _, l := range l.DataLinks(d.Attrs) {
				c := Connection{How: calls, From: d.Name, To: l.Other, File: cmp.Or(l.File, fileOf(d)), Line: l.At.Line, What: l.What, Open: l.Open,
					Classification: b.classes(d.Name, l.Other, l.Stated)}
				c.edge(l.Edge)
				said[l.Other] = true
				b.report.Connections = append(b.report.Connections, c)
			}
		}
		for _, function := range slices.Sorted(maps.Keys(callers)) {
			for _, c := range callers[function] {
				if c.Name != d.Name || said[function] {
					continue
				}
				file := c.File
				if file == d.File {
					file = fileOf(d)
				}
				b.report.Connections = append(b.report.Connections, Connection{How: calls, From: d.Name, To: function, File: file, Line: c.Line, What: c.Step,
					Classification: b.classes(d.Name, function, nil)})
			}
		}
		for _, u := range nodes[d.Name].Uses {
			what := "its output " + u.Output
			if u.Purpose != "" {
				what += ", " + u.Purpose
			}
			b.report.Connections = append(b.report.Connections, Connection{How: refers, From: d.Name, To: u.Resource, File: fileOf(d), What: what})
		}
		for _, p := range nodes[d.Name].Publishes {
			b.report.Connections = append(b.report.Connections, Connection{How: publishes, From: d.Name, To: p.Target, File: fileOf(d), What: "its " + p.Value + ", at " + p.Address})
		}
	}
}

func (c *Connection) edge(e offer.Edge) {
	c.Type, c.Description = e.Type, e.Description
	if e.Carries == offer.CarriesData && e.Data != offer.DataNotSaid {
		c.Data = e.Data.String()
	}
}

// record is the connection of a definition to its log or to its traces. What the policy comes to is among the definition's
// settings. It is there also if the definition says nothing of it.
func (b *builder) record(d parse.Definition, r connect.Record) Connection {
	out := Connection{How: records, From: d.Name, To: r.To, File: fileOf(d), Description: "writes", Data: offer.DataToTarget.String()}
	said, field := d.Logs, policy.LogField().Name
	if r.To == schema.TracesName {
		out.Description, said, field = "sends", d.Traces, policy.TraceField().Name
	}
	var states *schema.DataStatement
	if said != nil {
		states = said.Stated
	}
	for name, value := range map[string]string{field: r.Policy, schema.EncryptionKey: r.Key} {
		if value != "" {
			if out.Settings == nil {
				out.Settings = map[string]any{}
			}
			out.Settings[name] = value
		}
	}
	if out.Classification = b.classes(d.Name, "", states); out.Classification != nil {
		// What is recorded has the definition's own classification, unless it says another.
		if out.Classification.To = out.Classification.From; states != nil {
			out.Classification.To = states.Class
		}
	}
	return out
}

// stated is what the definition says of the data of one of its connections.
func stated(d parse.Definition, l connect.Link) *schema.DataStatement {
	for _, c := range d.Connections {
		if c.Target == l.Target && c.Entry == l.Entry {
			return c.Stated
		}
	}
	return nil
}

func (b *builder) classes(from, to string, stated *schema.DataStatement) *Classification {
	if !b.project.Classes.Any() {
		return nil
	}
	of := func(name string) string {
		class := b.project.Classes.Of(name)
		if class == policy.Unclassified {
			return ""
		}
		return class
	}
	out := Classification{From: of(from), To: of(to)}
	if stated != nil {
		out.Stated, out.Reason, out.LoweredFrom = stated.Class, stated.Reason, stated.LoweredFrom
	}
	return &out
}
