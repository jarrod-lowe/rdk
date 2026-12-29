package generate

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// publishedModule is the root's name for the one call that publishes the addresses of every
// definition (DD-43). Its own name is in the Terraform address of each, and a definition's is
// not, so that an address that moves to another definition is still the same resource. No
// definition can have this name, as theirs have no underscore. The pipeline's lib.sh and
// plan-summary.sh know it too.
const publishedModule = "rdk_published_addresses"

// publish adds what d publishes to parameters, which is the input of that call. Each says whose it is,
// for messages only.
func publish(parameters map[string]any, d parse.Definition, node connect.Node) error {
	if len(node.Publishes) == 0 {
		return fmt.Errorf("%s: internal error: %q publishes nothing in the resolved graph", d.File, d.Name)
	}
	for _, v := range node.Publishes {
		in := offer.AddressInput(v.Address, v.Value)
		if _, dup := parameters[in]; dup {
			return fmt.Errorf("%s: internal error: %q publishes %s, which another definition does too", d.File, d.Name, in)
		}
		parameters[in] = map[string]any{"definition": d.Name, "name": plainName(d.Name, in), "value": v.Rendered}
	}
	return nil
}

// readInputs are the inputs of a module that reads the addresses of another project (DD-43):
// references to the names variable. They are nil for any other kind.
func readInputs(d parse.Definition) map[string]any {
	k, _ := kind.Lookup(d.Kind)
	r, ok := k.(kind.AddressReader)
	if !ok {
		return nil
	}
	names := map[string]any{}
	for _, v := range r.Wanted(d.Attrs).Values {
		in := offer.AddressInput(v.Address, v.Value)
		names[in] = plainName(d.Name, in)
	}
	return map[string]any{kind.InputReadPath: plainName(d.Name, kind.InputReadPath), kind.InputReadNames: names}
}

// plainName is nameExpression for a name that cannot hold the account or the region: the policy
// was not told them, as two projects have to come to the same name.
func plainName(resource, input string) string {
	return fmt.Sprintf("${var.names[%q][%q]}", resource, input)
}

// addressNames lists the names that publish and readInputs refer to.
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
