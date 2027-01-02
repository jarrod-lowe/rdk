package offer

import (
	"errors"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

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

// Carries is whether a connection carries any data of the project's, for its data classifications (DD-78).
// Data says which way it goes, or which way the connection is used if it carries none.
type Carries int

const (
	carriesUnset Carries = iota // the zero value, deliberately invalid
	// CarriesData: data of the sender's classification goes along it.
	CarriesData
	// CarriesNoData: only an address, a name, a login or a start goes along it.
	CarriesNoData
	// CarriesAnswers: it is a login for tests. A consumer that opens pages with it reads what everything that takes
	// the target's logins answers. If each of its calls is a connection (kind.CallNamer), the login carries no data.
	CarriesAnswers
)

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
	Carries     Carries
	// Returns says that the target's answer goes back to the consumer, too, which Data does not say as it is not what
	// the connection is for. What a function answers can have a classification of its own ($output).
	Returns bool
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
	case e.Carries == carriesUnset:
		return errors.New("edge does not say whether it carries data")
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
	// Carries says whether the use of the value carries data of the project's, too.
	Carries Carries
}

// Valid reports what the reference leaves out.
func (r Reference) Valid() error {
	if r.Carries == carriesUnset {
		return errors.New("reference does not say whether it carries data")
	}
	return nil
}

// DataLink is data that goes between a definition and another one that a field or a document of it names, and not
// a connection (DD-78).
type DataLink struct {
	Other string
	Edge  Edge
	// Open says that everyone gets what the link carries, with no login.
	Open bool
	// File is where the link is, if not in the definition's own file, and At where in it.
	File string
	At   schema.Place
	// What is a name for it, such as the call getClient.
	What string
	// Stated is which data it carries, if the author says so. CanState is false where there is no place to say it.
	Stated   *schema.DataStatement
	CanState bool
	// Sent and Answered are the classifications in the schemas of what goes to Other, and of what comes back (DD-89).
	Sent, Answered openapi.Classes
}
