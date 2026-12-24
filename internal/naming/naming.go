// Package naming holds the vocabulary for asking for a physical name (a
// request), the default policy that answers, the policy-independent check of
// every answer, and the tracker that finds clashes. It is a leaf package
// (it imports no other internal package) because kinds build requests and
// apply runs the namer; either owning these types would be an import cycle.
// It returns plain errors; the caller turns them into diagnostics.
//
// A request has three groups of values that do not reach into each other:
// NameData is what the name is made from, NameShape is what it must look
// like, and the namespace is which other names it must differ from.
package naming

import (
	"errors"
	"fmt"
	"strings"
)

// AccountPlaceholder stands for the account number inside a global name. A
// name is a function of the definitions alone, and an account number is
// per-deployment data, so the name carries this text and the Terraform root
// replaces it with var.deployment.account when it runs. Everything that
// measures or compares a name works on the name with the placeholder
// replaced (see WithStandInAccount and ExpandAccount), never on the
// placeholder's own length.
const AccountPlaceholder = "{account}"

// standInAccount is any 12-digit number: an AWS account number is always
// twelve digits, so a name measured with these is the length it will really
// have, whichever account it is deployed to.
const standInAccount = "000000000000"

// ExpandAccount replaces the placeholder with account. A caller that wants the
// name's real form for a particular deployment uses it; the tracker uses it to
// tell apart global names in different accounts.
func ExpandAccount(name, account string) string {
	return strings.ReplaceAll(name, AccountPlaceholder, account)
}

// WithStandInAccount replaces the placeholder with a 12-digit number, for
// measuring a name's length and checking its characters.
func WithStandInAccount(name string) string { return ExpandAccount(name, standInAccount) }

// Environment is a deployment target, as far as naming cares. Type is one of
// development, stage or production; it is carried for policies and unused by
// the default one.
type Environment struct {
	Name    string
	Type    string
	Account string // the account's name in a definition-only run, its number in a deployment's
	Region  string
}

// NameData is what a name is made from. All values are generate-time literals.
type NameData struct {
	Project     string
	Environment Environment
	Resource    string // the definition's logical name
	// Qualifier tells apart two names one resource needs in one namespace
	// ("reader", "writer"). Optional.
	Qualifier string
}

// Style is the lexical form a name must take. Its zero value is deliberately
// invalid, so a forgotten Style is caught by Shape.Valid.
type Style int

const (
	// Flat is lowercase letters and digits in groups joined by single dashes.
	Flat Style = iota + 1
	// Path is "/"-separated segments, each of them Flat.
	Path
)

func (s Style) String() string {
	switch s {
	case Flat:
		return "flat"
	case Path:
		return "path"
	}
	return fmt.Sprintf("style(%d)", int(s))
}

// Affix is text a provider reserves at one end of a name. A single struct with
// a Prefix flag keeps a shape one list, in the order the kind wrote it, rather
// than two slices that must be read together.
type Affix struct {
	Prefix bool // true: name may not start with Text; false: may not end with it
	Text   string
}

// NameShape is what a name must look like.
type NameShape struct {
	Style Style
	// Global asks for a name unique across everything, not just this repo:
	// other repos, organisations and providers. No policy can promise that
	// outright; it must make a collision implausible. It does not affect clash
	// detection, which uses the namespace alone.
	Global    bool
	MinLength int
	MaxLength int
	Forbidden []Affix
}

// Valid reports the first way the shape cannot be satisfied by any name.
func (s NameShape) Valid() error {
	switch {
	case s.Style != Flat && s.Style != Path:
		return fmt.Errorf("unknown style %v", s.Style)
	case s.MinLength < 1:
		return fmt.Errorf("minimum length %d is below 1", s.MinLength)
	case s.MinLength > s.MaxLength:
		return fmt.Errorf("minimum length %d is above maximum length %d", s.MinLength, s.MaxLength)
	}
	for _, a := range s.Forbidden {
		if a.Text == "" {
			return errors.New("forbidden affix has no text")
		}
	}
	return nil
}

// NameRequest asks for one name.
type NameRequest struct {
	Data  NameData
	Shape NameShape
	// Namespace is opaque and only compared: two names clash only when their
	// namespaces are equal strings. The kind, which knows the provider, builds
	// it to include whatever the provider's own uniqueness depends on.
	Namespace string
	// Tag is for the caller's messages only: the policy never reads it. The
	// tracker carries it into a Clash, so the caller can say which request
	// (for example which label of which resource) each side was.
	Tag string
}

// Namer is one naming run: one per rdk apply. It is not safe for concurrent
// use.
type Namer interface {
	// Name answers one request at once, so a caller can use the name straight
	// away; nothing needs collecting first. It returns an error rather than a
	// name that does not meet the shape.
	Name(req NameRequest) (string, error)
	// Clashes is called once, after every request, and reports every pair of
	// equal names in one namespace, in a fixed order.
	Clashes() []Clash
}

// Policy decides how names are made.
type Policy interface {
	NewNamer() Namer
}

// Need is one physical name a kind needs: what it is for, what it must
// satisfy and which names it must differ from. The spine adds the project,
// environment and resource to make a NameRequest. It lives here, not in
// package kind, because kinds import naming and kind imports the kinds.
type Need struct {
	// Input is the module input that receives the name.
	Input string
	// Label says what the name is, in messages and the README ("function",
	// "execution role"). It becomes NameRequest.Tag, which the policy never
	// reads.
	Label string
	Shape NameShape
	// Namespace is which other names this one must differ from; see AWS.
	Namespace string
	// Qualifier tells apart two needs of one resource in one namespace.
	Qualifier string
}
