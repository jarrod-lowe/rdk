// Package folders has a bucket whose connections can be for one folder, for the tests of
// `limits:` (DD-37). No real kind can be narrowed yet. Take this out when s3-bucket can.
package folders

import (
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// bucket is s3-bucket with the setting folder.
type bucket struct{ s3bucket.Kind }

func (b bucket) Offer() offer.Offer {
	o := b.Kind.Offer()
	o.Settings = append(o.Settings, schema.Field{Name: "folder", Type: schema.StringType, InLimit: true, Default: "",
		Pattern: `^([^/]+/)*$`, PatternHint: "names that each end with /", Description: "The only folder that is allowed.", Example: "reports/"})
	return o
}

func (b bucket) Effects(target string, attrs, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	effects, err := b.Kind.Effects(target, attrs, settings, names, consumer)
	folder, _ := settings["folder"].(string)
	if err != nil || folder == "" {
		return effects, err
	}
	var out []offer.Effect
	for _, e := range effects {
		p, ok := e.Policy()
		if !ok {
			out = append(out, e)
			continue
		}
		if _, suffix, _ := p.Resources[0].Ref(); suffix == "/*" {
			out = append(out, offer.Policy(p.Effect, p.Actions, []offer.Value{offer.RefTo("arn", "/"+folder+"*")}))
			continue
		}
		out = append(out, offer.PolicyWith(p.Effect, p.Actions, p.Resources,
			offer.Condition{Operator: "StringLike", Key: "s3:prefix", Values: []offer.Value{offer.Literal(folder + "*")}}))
	}
	return out, nil
}

// Resolve is connect.Resolve, with folders in every bucket.
func Resolve(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
	return connect.ResolveWith(defs, func(name string) (kind.Kind, bool) {
		if name == "s3-bucket" {
			return bucket{s3bucket.New()}, true
		}
		return kind.Lookup(name)
	}, names)
}
