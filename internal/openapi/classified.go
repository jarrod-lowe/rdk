package openapi

import "fmt"

// Classified is a data classification that a schema says it has (DD-89), and where it does.
type Classified struct {
	Class string
	At    Place
}

// Classes is every classification that is stated in a schema.
type Classes []StatedIn

// StatedIn is one of them, and the one around it, which is nil if there is none. What has the one is a part of what has the
// other.
type StatedIn struct {
	Classified
	In *Classified
}

// stated is the classification of the schema at n alone, as a list of one or none. walk says what is wrong with one.
func (r *reader) stated(n *node) []Classified {
	if v := n.get(dataKey); !r.published && v.is(stringNode) {
		return []Classified{{v.text, place(v)}}
	}
	return nil
}

// statedAlong is those of n, and of each schema that leads to, if it is only a $ref.
func (r *reader) statedAlong(n *node) []Classified {
	var out []Classified
	for range maxDepth {
		out = append(out, r.stated(n)...)
		ref := n.get("$ref")
		if ref == nil {
			break
		}
		next, ok := r.target(ref)
		if !ok {
			break
		}
		n = next
	}
	return out
}

// checkClassified checks a key about data classifications in a schema. Whether the name is right is for whoever knows the
// project's.
func (r *reader) checkClassified(ext *node) {
	switch {
	case ext.key != dataKey:
		r.reportOnce(ext, RuleExtension, fmt.Sprintf("%s does nothing in a schema: a reason on a connection or a call does not excuse what a schema has in it, and nor does one here", ext.key),
			"remove it. If the data really is of another classification, correct "+dataKey)
	case !ext.is(stringNode) || !definitionName.MatchString(ext.text):
		r.reportOnce(ext, RuleExtension, "this is not the name of a data classification", "write one of the names under classifications in a policy/data-classification")
	}
}

// ClassesIn is every classification that some schemas of the document state, with those in the schemas that they use.
func (d *Document) ClassesIn(schemas ...*Schema) Classes {
	var out Classes
	type visited struct {
		ref string
		in  Classified
	}
	seen := map[visited]bool{}
	told := map[[2]Classified]bool{}
	state := func(c Classified, in *Classified) *Classified {
		key := [2]Classified{c}
		if in != nil {
			key[1] = *in
		}
		if !told[key] {
			told[key] = true
			out = append(out, StatedIn{c, in})
		}
		return &c
	}
	var visit func(s *Schema, in *Classified)
	visit = func(s *Schema, in *Classified) {
		if s == nil {
			return
		}
		for _, c := range s.Stated {
			in = state(c, in)
		}
		if s.Ref != "" {
			key := visited{ref: s.Ref}
			if in != nil {
				key.in = *in
			}
			if !seen[key] {
				seen[key] = true
				visit(d.Schemas[s.Ref], in)
			}
			return
		}
		for _, part := range s.Parts {
			outer := in
			for _, c := range part {
				outer = state(c, outer)
			}
		}
		for _, p := range s.Properties {
			if p.Part != nil {
				visit(p.Schema, p.Part)
			} else {
				visit(p.Schema, in)
			}
		}
		visit(s.Items, in)
	}
	for _, s := range schemas {
		visit(s, nil)
	}
	return out
}

// Sent are the schemas of a call's request, and Answered those of its replies.
func (c Call) Sent() []*Schema {
	var out []*Schema
	for _, p := range c.Parameters {
		out = append(out, p.Schema)
	}
	if c.Body != nil {
		out = append(out, c.Body.Schema)
	}
	return out
}

// Answered are the schemas of a call's replies.
func (c Call) Answered() []*Schema {
	var out []*Schema
	for _, r := range c.Replies {
		for _, h := range r.Headers {
			out = append(out, h.Schema)
		}
		if r.Body != nil {
			out = append(out, r.Body.Schema)
		}
	}
	return out
}
