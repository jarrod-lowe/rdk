package generate

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// addressInputs are the inputs of a module that publishes addresses, or that reads those of
// another project (DD-43): references to the names variable and, to publish, to what is
// published. They are nil for any other kind.
func addressInputs(d parse.Definition, node connect.Node) (map[string]any, error) {
	k, _ := kind.Lookup(d.Kind)
	switch k := k.(type) {
	case kind.AddressPublisher:
		parameters := map[string]any{}
		for _, v := range node.Publishes {
			in := offer.AddressInput(v.Address, v.Value)
			parameters[in] = map[string]any{"name": plainName(d.Name, in), "value": v.Rendered}
		}
		if len(parameters) == 0 {
			return nil, fmt.Errorf("%s: internal error: %q publishes nothing in the resolved graph", d.File, d.Name)
		}
		return map[string]any{kind.InputPublished: parameters}, nil
	case kind.AddressReader:
		names := map[string]any{}
		for _, v := range k.Wanted(d.Attrs).Values {
			in := offer.AddressInput(v.Address, v.Value)
			names[in] = plainName(d.Name, in)
		}
		return map[string]any{kind.InputReadPath: plainName(d.Name, kind.InputReadPath), kind.InputReadNames: names}, nil
	}
	return nil, nil
}

// plainName is nameExpression for a name that cannot hold the account or the region: the policy
// was not told them, as two projects have to come to the same name.
func plainName(resource, input string) string {
	return fmt.Sprintf("${var.names[%q][%q]}", resource, input)
}

// addressNames lists the names that addressInputs refers to.
func addressNames(d parse.Definition, node connect.Node) []string {
	var out []string
	for _, v := range node.Publishes {
		out = append(out, offer.AddressInput(v.Address, v.Value))
	}
	k, _ := kind.Lookup(d.Kind)
	if r, ok := k.(kind.AddressReader); ok {
		out = append(out, kind.InputReadPath)
		for _, v := range r.Wanted(d.Attrs).Values {
			out = append(out, offer.AddressInput(v.Address, v.Value))
		}
	}
	return out
}
