package offer

import (
	"fmt"
	"strings"
)

// Publishable is what a definition has for other projects (DD-43): each value's name, in
// naming.IsFlat's form, and the output of the definition's module that holds it. The names are
// a contract with the projects that read them, so they need not be the outputs' own.
type Publishable struct {
	Values map[string]string
	// Chosen says that rdk does not know which outputs are addresses, as in a module of the
	// user's. The definition that publishes then names each value itself, and Values is empty.
	Chosen bool
}

// Empty says that there is nothing to publish.
func (p Publishable) Empty() bool { return !p.Chosen && len(p.Values) == 0 }

// Publication is one address that a definition publishes.
type Publication struct {
	Address string
	// Target is the definition that the address is of.
	Target string
	// Values is as in Publishable, for a target whose values are Chosen. It is nil where the
	// definition has none.
	Values map[string]string
}

// Wanted is what a definition reads of another project.
type Wanted struct {
	Project string
	Values  []WantedValue // sorted
}

// WantedValue is one value of one address.
type WantedValue struct{ Address, Value string }

// AddressInput is what a module's inputs and the names table call one value.
func AddressInput(address, value string) string { return address + "/" + value }

// AddressKey is the key that a consumer receives one value by. Two values can have one key,
// such as api-v1's url and api's v1-url, so whoever takes them has to look for that.
func AddressKey(address, value string) string {
	return strings.ReplaceAll(address+"_"+value, "-", "_")
}

// RefToEntry is RefTo for one entry of an output that is a map.
func RefToEntry(output, key string) Value { return RefTo(fmt.Sprintf("%s[%q]", output, key), "") }
