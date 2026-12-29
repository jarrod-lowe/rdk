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
	"slices"
	"strings"
)

// AccountPlaceholder stands for the account number inside a global name. A
// name is a function of the definitions alone, and an account number is
// per-deployment data, so the name carries this text and the Terraform root
// replaces it with var.deployment.account when it runs. Everything that
// measures or compares a name works on the name with the placeholders
// replaced (see WithStandIns and Expand), never on a placeholder's own length.
const AccountPlaceholder = "{account}"

// RegionPlaceholder stands for the region code inside a name, as
// AccountPlaceholder does for the account number: the region is per-deployment
// data too.
const RegionPlaceholder = "{region}"

// MaxRegionLength is the longest region code rdk accepts, in characters
// (ap-southeast-2, cn-northwest-1). A name that holds a region is always
// measured with one this long, so a definition is valid in every region or in
// none; the deployment file's schema refuses a longer code, so nothing gets past
// that measurement.
const MaxRegionLength = 14

// AlarmTopic is the name of the SNS topic that bootstrap.sh makes in each account and region, for
// the alarms of every rdk project there. No naming policy chooses it, as projects share it.
const AlarmTopic = "rdk-alarms"

// standInAccount is any 12-digit number: an AWS account number is always
// twelve digits, so a name measured with these is the length it will really
// have, whichever account it is deployed to.
const standInAccount = "000000000000"

// Regions as long as the longest rdk accepts and as short as the shortest AWS
// has (us-east-1).
const (
	standInLongRegion  = "xx-xxxxxxxxx-0"
	standInShortRegion = "xx-xxxx-0"
)

// Expand replaces the placeholders with account and region. A caller that wants
// the name's real form for a particular deployment uses it; the tracker uses it
// to tell apart equal names in different accounts or regions.
func Expand(name, account, region string) string {
	return strings.NewReplacer(AccountPlaceholder, account, RegionPlaceholder, region).Replace(name)
}

// WithStandIns replaces the placeholders with a 12-digit number and a region of
// MaxRegionLength characters, for measuring a name at its longest and checking
// its characters.
func WithStandIns(name string) string { return Expand(name, standInAccount, standInLongRegion) }

// WithShortStandIns is WithStandIns with the shortest region AWS has, for a
// caller that also needs the name at its shortest. The two are equal for a name
// that holds no region.
func WithShortStandIns(name string) string {
	return Expand(name, standInAccount, standInShortRegion)
}

// The types of environment. The pipeline's scripts and github.sh have them too, and
// stop at any other.
const (
	TypeDev   = "dev"
	TypeStage = "stage"
	TypeProd  = "prod"
)

// Environment is a deployment target, as far as naming cares. Type is TypeDev,
// TypeStage or TypeProd; it is carried for policies and unused by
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
	// Words are texts that the name may not have anywhere, in a longer word either.
	Words []string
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
	if slices.Contains(s.Words, "") {
		return errors.New("forbidden word has no text")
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
	// RolePath decides the IAM path that every role rdk's modules create in an
	// environment has: one path for them all, whatever kind asks. It is a
	// question of its own, not a Name, because a path holds roles instead of
	// naming one, and because the deployment's permissions are built on it: the
	// apply role may create roles nowhere else. So CheckRolePath and
	// PathsOverlap say what an answer must be, and the caller checks it.
	// The answer may depend on the project and on the environment's name and
	// type alone; rdk passes no account or region, which are the deployment's.
	RolePath(project string, env Environment) (string, error)
	// ParameterPath decides the path in SSM's Parameter Store that is this
	// environment's own. Like RolePath it is no Name, and permissions are built on
	// it: the deploy roles may be let read plain parameters nowhere else. So
	// CheckParameterPath and PathsOverlap say what an answer must be.
	ParameterPath(project string, env Environment) (string, error)
	// PublishedPath decides the path in Parameter Store of every address that projects publish
	// for each other in an environment (DD-43). Each project there may read all of it, so it may
	// hold nothing else, and it is a function of the environment alone.
	PublishedPath(env Environment) (string, error)
	// ProjectPublishedPath decides the path inside PublishedPath that is one project's: the only
	// one that it may write in.
	ProjectPublishedPath(project string, env Environment) (string, error)
	// PublishedName decides the full name of one value of one address, inside
	// ProjectPublishedPath. A project that reads another's asks with the name of that one, and
	// its own environment, so both need the same policy. Both names are Flat.
	// CheckPublishedPath, PathsOverlap and CheckPublishedName say what the three answers must be.
	PublishedName(project string, env Environment, address, value string) (string, error)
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
	// Suffix is text the provider requires at the end of the name, and may hold
	// placeholders. It is the provider's rule, not a choice, so the policy is
	// not told of it: the caller asks for a name that leaves room (PolicyShape)
	// and appends it. Shape describes the whole name, suffix included.
	Suffix string
	// LengthHint is the kind's own advice for a name that is too long, added to
	// the general advice. Optional.
	LengthHint string
	// Namespace is which other names this one must differ from; see AWS.
	Namespace string
	// Qualifier tells apart two needs of one resource in one namespace.
	Qualifier string
}

// PolicyShape is the shape to ask the policy for: Shape itself, or, when the
// need has a Suffix, Shape with the suffix's length (at its longest) taken off
// the limits and without the reserved suffixes, which are about the end of the
// whole name.
func (n Need) PolicyShape() NameShape {
	s := n.Shape
	if n.Suffix == "" {
		return s
	}
	l := len(WithStandIns(n.Suffix))
	s.MinLength = max(1, s.MinLength-l)
	s.MaxLength -= l
	s.Forbidden = nil
	for _, a := range n.Shape.Forbidden {
		if a.Prefix {
			s.Forbidden = append(s.Forbidden, a)
		}
	}
	return s
}
