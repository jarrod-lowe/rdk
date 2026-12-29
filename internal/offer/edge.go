package offer

import "errors"

// Data is which way data goes along a connection, as far as rdk knows.
type Data int

const (
	dataUnset Data = iota // the zero value, deliberately invalid
	// DataToTarget: the consumer sends data to the target, or starts it.
	DataToTarget
	// DataToConsumer: the consumer reads from the target.
	DataToConsumer
	// DataBothWays: the consumer reads and writes.
	DataBothWays
	// DataNotSaid: rdk does not know, as nothing in the definition says it.
	DataNotSaid
)

func (d Data) String() string {
	switch d {
	case DataToTarget:
		return "to the target"
	case DataToConsumer:
		return "to the consumer"
	case DataBothWays:
		return "both ways"
	case DataNotSaid:
		return "not said"
	}
	return "unknown"
}

// Edge is what one connection means, stated by the target's kind: the part of
// it that the effects do not say. The graph keeps it for the README, and for
// the documentation, diagrams and tests of IAM planned for later.
type Edge struct {
	// Type is a short name for the connection, such as invoke or read-only.
	Type string
	// Description says in words what the consumer does to the target, after
	// their names: "calls", "reads objects in".
	Description string
	Data        Data
}

// Valid reports the first part of the edge that its kind left out.
func (e Edge) Valid() error {
	switch {
	case e.Type == "":
		return errors.New("edge has no type")
	case e.Description == "":
		return errors.New("edge has no description")
	case e.Data == dataUnset:
		return errors.New("edge does not say which way data goes")
	}
	return nil
}

// Reference is one use of another definition's output by a definition's own
// field (DD-12). It carries a value and no meaning; a connection carries both.
type Reference struct {
	// Field is the field's path in the file, such as inputs.bucket.ref.
	Field string
	// Input is the module input that receives the value.
	Input string
	// Resource and Output are what is referred to.
	Resource, Output string
	// Kind is the only kind that Resource can be, if the field is for no other.
	Kind string
	// Purpose is what the value is for, if the kind that has the field knows: to watch the log. It
	// is empty for a value that an author uses in a module of their own.
	Purpose string
}
