package generate

import (
	"cmp"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// keyInputs is the inputs of a key's module for its policy: those that the stores which use it need there, as nothing of the
// project's own can say so for them (schema.KeyGrants). One that there is no use for is left out.
//
// They make no loop. Only the policy takes them, and no store waits for that but an event bus, which is here by its name.
func keyInputs(key string, defs []parse.Definition) map[string]any {
	var cdns, buses, senders []string
	defs = slices.SortedFunc(slices.Values(defs), func(a, b parse.Definition) int { return cmp.Compare(a.Name, b.Name) })
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		user, ok := k.(kind.KeyUser)
		if !ok {
			continue
		}
		current, grants := encryptionkey.Of(d.Attrs) == key, user.KeyGrants(d.Attrs)
		// A CDN also reads the files that still need a key from before. The others only write.
		if grants.CDN != "" && (current || slices.Contains(encryptionkey.Old(d.Attrs), key)) {
			cdns = append(cdns, "${module."+grants.CDN+".arn}")
		}
		if !current {
			continue
		}
		if grants.EventBus {
			buses = append(buses, nameExpression(d.Name, "name"))
		}
		if grants.Senders {
			senders = append(senders, "${module."+d.Name+"."+kind.OutputSenders+"}")
		}
	}
	out := map[string]any{}
	for input, values := range map[string][]string{encryptionkey.InputCDNs: cdns, encryptionkey.InputBuses: buses, encryptionkey.InputSenders: senders} {
		if len(values) > 0 {
			out[input] = values
		}
	}
	return out
}
