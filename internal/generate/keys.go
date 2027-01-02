package generate

import (
	"cmp"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/sharedbus"
)

// keyInputs is the inputs of a key's module for its policy: those that the stores which use it need there, as nothing of the
// project's own can say so for them (schema.KeyGrants). One that there is no use for is left out.
//
// The event buses are all of the project's, whichever key they name. When a bus leaves a key, EventBridge still has to decrypt
// with that one, and the definitions don't say which it was (DD-84). A bus uses no key but the one that it names.
//
// The logs are all of the project's too, as the old lines of one that leaves a key stay under it (DD-90). They are here as the
// names that the roles stack lets the apply role make, so a log of the user's own Terraform can have the key as well.
//
// They make no loop. Only the policy takes them, and nothing waits for that but an event bus and a log, which are here by
// their names.
func keyInputs(key string, defs []parse.Definition) map[string]any {
	var cdns, buses, senders []string
	shared := false
	defs = slices.SortedFunc(slices.Values(defs), func(a, b parse.Definition) int { return cmp.Compare(a.Name, b.Name) })
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		user, ok := k.(kind.KeyUser)
		if !ok {
			continue
		}
		current, grants := encryptionkey.Of(d.Attrs) == key, user.KeyGrants(d.Attrs)
		// A CDN also reads the files that still need a key from before. Senders only write.
		if grants.CDN != "" && (current || slices.Contains(encryptionkey.Old(d.Attrs), key)) {
			cdns = append(cdns, "${module."+grants.CDN+".arn}")
		}
		if grants.EventBus {
			buses = append(buses, nameExpression(d.Name, "name"))
		}
		shared = shared || current && len(sharedbus.Of(d)) > 0
		if grants.Senders && current {
			senders = append(senders, "${module."+d.Name+"."+kind.OutputSenders+"}")
		}
	}
	out := map[string]any{encryptionkey.InputLogs: "/" + projectOf(defs) + "/${var.environment.name}/*"}
	for input, values := range map[string][]string{encryptionkey.InputCDNs: cdns, encryptionkey.InputBuses: buses, encryptionkey.InputSenders: senders} {
		if len(values) > 0 {
			out[input] = values
		}
	}
	if shared {
		out[encryptionkey.InputShared] = true
	}
	return out
}
