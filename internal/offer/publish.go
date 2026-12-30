package offer

import (
	"fmt"
	"strings"
)

// Publishable is what a definition has for other projects (DD-43).
type Publishable struct {
	Values []PublishableValue
	// Chosen says that rdk does not know which outputs are addresses, as in a module of the
	// user's. The definition that publishes then names each value itself, and Values is empty.
	Chosen bool
}

// PublishableValue is one value, and the output of the definition's module that holds it.
type PublishableValue struct {
	// Name is a contract with the projects that read it, so it need not be the output's own. A
	// kind that makes it from text of the author's puts that in naming.IsFlat's form. The
	// resolver refuses one that is still not, and two that come out the same.
	Name   string
	Output string
	// Key is the entry of Output that is meant, if that is a map.
	Key string
}

// Ref refers to the output, or to the entry of it.
func (v PublishableValue) Ref() Value {
	if v.Key != "" {
		return RefToEntry(v.Output, v.Key)
	}
	return RefTo(v.Output, "")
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
	// Address is the one address that a definition is about, if its kind has one. Others can then
	// read the rest of the project's, and otherwise one definition has all that is read of a project.
	Address string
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
