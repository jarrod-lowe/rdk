// Package kind is the registry of definition kinds. Each kind owns its schema,
// its Terraform module, and its definition->module-input mapping in a
// sub-package; the spine (parse, generate) dispatches through this registry
// rather than special-casing kinds. Philosophy rule 7: one mechanism, reused.
package kind

import (
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Kind is any kind writable in a definition file: it carries a schema, so it
// can be validated and projected into authoring aids (DD-13).
type Kind interface {
	Name() string
	Schema() schema.Kind
}

// Module is a kind whose definitions each become a call to a Terraform module
// and join the connection graph. Whose module it is depends on which of the next
// two the kind is: Resource (rdk's) or UserModule (the user's).
type Module interface {
	Kind
	ModuleCall(attrs map[string]any) (map[string]any, error) // attrs -> module inputs; home for kind-specific mapping
}

// Resource is a Module that rdk ships: only these are vendored.
type Resource interface {
	Module
	ModuleFS() fs.FS // embedded HCL subtree, rooted at the module dir
}

// UserModule is a Module that the user writes, in a directory of their own
// (DD-5). rdk calls it, passes it the `rdk` input (name, environment, and what an
// IAM role in it needs), and gives the root an output for each of its own.
type UserModule interface {
	Named
	Consumer
	Publisher
	Referrer
	// ModuleDir is the directory, relative to the repository's root, of the
	// module of the definition with this name.
	ModuleDir(name string) string
	// Skeleton is the module's first content, by file name, which rdk writes
	// once, when ModuleDir does not exist. file is the definition's path, and
	// effects what its connections deliver, as for ConnectionInputs.
	Skeleton(file string, attrs map[string]any, effects []offer.Rendered) map[string][]byte
	// OutputDescriptions is what each of Outputs holds, in the author's words.
	OutputDescriptions(attrs map[string]any) map[string]string
}

// Governed is an optional capability of a Module: the kinds of policy that it accepts,
// such as policy/lambda (DD-36). Only those have a say in its definitions.
type Governed interface {
	Module
	Policies() []string
}

// Catalogued is an optional capability of a Module: the README has a section that lists its
// definitions, with what the definition says of each and what connects to it.
type Catalogued interface {
	Module
	// Catalogue is the section's title, what one definition is called there, and an
	// introduction.
	Catalogue() (title, item, text string)
	CatalogueItem(attrs map[string]any) []schema.Fact
}

// Publisher is an optional capability of a Module: outputs that other
// definitions may refer to (DD-12). Not every output of the module is one: those
// listed are a contract, and a test checks that the module has them.
type Publisher interface {
	Module
	Outputs(attrs map[string]any) []string // sorted
}

// AddressSource is an optional capability of a Publisher: its definitions can be the target of
// an address that is published for other projects (DD-43). It is for an entry point that other
// projects are meant to use, such as an API, and not for a bucket or a table: what those hold
// is their own project's.
type AddressSource interface {
	Publisher
	// Publishable is what the definition with these attributes has to publish, so a kind can
	// have more values for a definition that lists more. Each output in it is one of Outputs.
	// The empty answer means nothing.
	Publishable(attrs map[string]any) offer.Publishable
}

// The module inputs that the spine fills for an AddressPublisher and an AddressReader, from the
// naming policy's answers and what the resolver found.
const (
	// InputPublished is an AddressPublisher's: a map from offer.AddressInput to an object with
	// the name of the parameter, the value for it, and the definition that publishes it.
	InputPublished = "parameters"
	// InputReadPath is an AddressReader's: the path of all that the other project publishes in
	// this environment.
	InputReadPath = "path"
	// InputReadNames is an AddressReader's: a map from offer.AddressInput to the parameter's name.
	InputReadNames = "names"
)

// AddressPublisher is an optional capability of a Resource: its definitions publish addresses
// for other projects. The resolver checks each. The spine calls the module once for all the
// definitions together, with InputPublished only, so that an address can move between them.
type AddressPublisher interface {
	Resource
	Publications(attrs map[string]any) []offer.Publication // sorted by address
}

// AddressReader is an optional capability of a Resource: its definitions read the addresses that
// another project publishes. The spine gives the module InputReadPath and InputReadNames.
type AddressReader interface {
	Resource
	Wanted(attrs map[string]any) offer.Wanted
}

// Referrer is an optional capability of a kind: what takes another definition's
// output. For a Module that is an input, and the spine writes the Terraform. For a
// TypeScriptApp it is the bucket that the pipeline publishes it to. The resolver checks each.
type Referrer interface {
	Kind
	References(attrs map[string]any) []offer.Reference
}

// Accessor is an optional capability of a Module: profiles of what functions, and the
// module's own roles, may do in AWS when they run (DD-23). An administrator approves
// each, at the bootstrap. The caller fills in the definition's name and file.
type Accessor interface {
	Module
	Access(attrs map[string]any) []perm.Profile // sorted by name
}

// Permitter is an optional capability of a Module: IAM statements that its
// definitions need the deployment's apply role to have (DD-23). An administrator
// approves each, at the bootstrap.
type Permitter interface {
	Module
	Permissions(attrs map[string]any) []perm.Statement
}

// CodeChecker is an optional capability of a kind: the standard code checks that suit
// what a definition of it puts in the repository, generated or written by the user. A
// repository runs those that its kinds ask for, and no others.
type CodeChecker interface {
	Kind
	CodeChecks() []codecheck.Name
}

// CodeGen is an optional capability of a kind: it generates source code in
// addition to (or instead of) a Terraform module. Apply asks for the module
// path from go.mod only when a definition's kind implements it.
//
// Generate takes the definition's validated attrs rather than a
// parse.Definition: parse imports this package, so naming its type here would
// be an import cycle. The name is attrs["name"], as for ModuleCall.
type CodeGen interface {
	Kind
	Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error
}

// OwnGoModule is an optional capability of a CodeGen kind whose Go code is a module of its own in
// rdk-managed/, so the repository needs no go.mod for it.
type OwnGoModule interface {
	CodeGen
	OwnGoModule()
}

// TypeScriptApp is an optional capability of a CodeGen kind whose code is an app in TypeScript,
// and not Go: the pipeline checks and builds it, and the repository needs no go.mod for it.
type TypeScriptApp interface {
	CodeGen
	TypeScriptApp(attrs map[string]any) codecheck.TypeScriptApp
	// PublishedApp is where the pipeline publishes the app after a deployment (DD-59). ok is false
	// for one that is only checked and built.
	PublishedApp(attrs map[string]any) (app schema.PublishedApp, ok bool)
}

// GoRequirer is an optional capability of a CodeGen kind: the modules its
// generated code imports directly. Apply tells the user when go.mod lacks any
// (it never edits go.mod).
type GoRequirer interface {
	CodeGen
	GoRequires() []emit.GoRequire
}

// Named is an optional capability of a Module: the physical names it needs.
// A kind never builds a name; it states what each must satisfy and the naming
// policy answers. The spine fills in the project, environment and resource, so
// a kind never sees the project name.
type Named interface {
	Module
	// NameInputs lists the module inputs the names fill, sorted. The root
	// module wires each to the names variable, and that must be the same in
	// every environment (a module call cannot differ per environment), which
	// is why it is stated here rather than read off NameNeeds, which needs an
	// environment and so cannot be asked when none is defined. A test per kind
	// checks it against NameNeeds.
	NameInputs() []string
	// NameNeeds lists the names the kind needs in env. It errors only when
	// the kind cannot describe a need (a malformed namespace), which is an rdk
	// bug, not the author's.
	NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error)
}

// EntryNamer is an optional capability of a Resource that is Named: beside the names of
// NameInputs, there is one for each of several entries that its definition has, which the author
// names. NameNeeds has them too, each with the Input naming.EntryInput(EntryNamesInput(), entry).
// The module gets them together, in a map by entry.
type EntryNamer interface {
	Resource
	Named
	EntryNamesInput() string
	EntryNames(attrs map[string]any) []string // sorted
}

// NameInputsOf is the Input of every name that a definition of kind k with these attributes needs.
func NameInputsOf(k Named, attrs map[string]any) []string {
	out := k.NameInputs()
	if e, ok := k.(EntryNamer); ok {
		for _, entry := range e.EntryNames(attrs) {
			out = append(out, naming.EntryInput(e.EntryNamesInput(), entry))
		}
	}
	return out
}

// The module inputs that place a RoleCreator's IAM roles. The spine fills them
// from the naming policy's answers: no kind builds a path.
const (
	InputRolePath         = "role_path"
	InputRoleBoundaryName = "role_boundary_name"
)

// RoleCreator is an optional capability of a Resource: its module creates IAM
// roles. The apply role may create one only in the environment's path and with
// its permissions boundary (DD-22), so the module takes InputRolePath and
// InputRoleBoundaryName and uses them on every role. A test over every
// registered kind checks that a module with a role does.
type RoleCreator interface {
	Resource
	CreatesRoles()
}

// SometimesRole is an optional capability of a RoleCreator: only some of its definitions have a role.
// Any other gets no place for one.
type SometimesRole interface {
	RoleCreator
	MakesRole(attrs map[string]any) bool
}

// MakesRole reports whether the module of a definition of kind k with these attributes makes a role.
// A ConnectedRole's also depends on its connections.
func MakesRole(k Kind, attrs map[string]any) bool {
	if s, ok := k.(SometimesRole); ok {
		return s.MakesRole(attrs)
	}
	_, ok := k.(RoleCreator)
	return ok
}

// ConnectedRole is an optional capability of a RoleCreator that is Named and a Consumer: only a
// definition that connects to one of these kinds has a role. Any other gets neither names nor a place
// for one (connect.WithoutRole), and its module makes none.
type ConnectedRole interface {
	RoleCreator
	Named
	Consumer
	RoleForKinds() []string // sorted
}

// InputProject is the module input that receives the project's name.
const InputProject = "project"

// ProjectUser is an optional capability of a Resource: its module has the project's name in
// what it makes, beside the names that the naming policy gives. The spine fills InputProject.
type ProjectUser interface {
	Resource
	UsesProject()
}

// InputClassification is the module input that receives the classification of a definition's data, or
// policy.Unclassified, for the tag TagClassification (DD-78). The spine fills it, and only in a project
// with data classifications: without it nothing gets the tag.
const InputClassification = "classification"

// TagClassification is the tag with a resource's classification.
const TagClassification = "rdk:classification"

// classificationFile is the file of a module with that input, and with the tags to put on what it makes. It
// is the same in every module. A test over them all checks that everything that AWS can tag is tagged.
const classificationFile = "classification.tf"

// IsClassified reports whether a module, rooted at its own directory, takes InputClassification.
func IsClassified(module fs.FS) bool {
	_, err := fs.Stat(module, classificationFile)
	return err == nil
}

// The module inputs that an Alarmer has. The spine fills both.
const (
	// InputAlarmTopic is where the alarms send: the ARN of the environment's SNS topic, from the
	// deployment file, or empty. Without one they have no actions (DD-58).
	InputAlarmTopic = "alarm_topic"
	// InputAlarm is an object. Its send says whether the alarms send at all, and comes from
	// policy/alarms. The rest of it is the kind's own, from its alarm_policy.
	InputAlarm = "alarm"
	// AlarmSend is that member.
	AlarmSend = "send"
)

// Alarmer is an optional capability of a Resource: its module makes CloudWatch alarms (DD-47).
// Every alarm sends to InputAlarmTopic, when it goes off and when it is over, and only if
// AlarmSend says so. A test over the registry checks each module.
type Alarmer interface {
	Resource
	// MakesAlarms is false for a definition that has none, such as a queue with no function.
	MakesAlarms(attrs map[string]any) bool
}

// AlarmsOf reports whether a definition of kind k with these attributes has alarms.
func AlarmsOf(k Kind, attrs map[string]any) bool {
	a, ok := k.(Alarmer)
	return ok && a.MakesAlarms(attrs)
}

// InputHelperFunction is the module input of a HelperUser that receives the function's name. The spine fills it.
const InputHelperFunction = "helper_function"

// HelperUser is an optional capability of a Resource: its module needs a function of rdk's own, which
// the project has once, for all the definitions that need it (DD-65). The root calls the function's
// module beside theirs, so it comes with the first of them and goes with the last.
type HelperUser interface {
	Resource
	Helper() helper.Helper
}

// HelpersOf is the helpers that definitions of these kinds need, each once, sorted by name.
func HelpersOf(kinds []Kind) []helper.Helper {
	var out []helper.Helper
	for _, k := range kinds {
		if u, ok := k.(HelperUser); ok {
			out = append(out, u.Helper())
		}
	}
	slices.SortFunc(out, func(a, b helper.Helper) int { return strings.Compare(a.Name, b.Name) })
	return slices.CompactFunc(out, func(a, b helper.Helper) bool { return a.Name == b.Name })
}

// The module inputs that the spine fills for a ZoneKeeper, and the outputs that the module of a
// DomainUser has for it. The two inputs with records are apart as a name's address is known only
// once its certificate is proved: in one input they would be a cycle.
const (
	// InputZone is the zone in this environment: an object with its type, zone_id and names, from
	// the deployment.
	InputZone = "zone"
	// InputAsked is the names that are asked for, as a list. It is the same in every environment.
	InputAsked = "asked"
	// InputProofs and InputAddresses are, by the name asked for, the DomainUser's two outputs.
	// InputSiteAddresses has the addresses of sites (offer.DomainUse.Site) in place of the second. It is
	// apart because a login name waits for the records of the sites, and its own comes after that.
	// InputIPv6Names is the names in the second that get an address for IPv6 too (offer.DomainUse.IPv6), as a list.
	InputProofs        = "proofs"
	InputAddresses     = "addresses"
	InputSiteAddresses = "site_addresses"
	InputIPv6Names     = "ipv6_names"
	// OutputDomainProof is the record that proves the certificate, as an object with a name, a
	// type and a value, and OutputDomainAddress what the name leads to, with a target and its
	// zone_id. Both are null without a domain.
	OutputDomainProof   = "domain_proof"
	OutputDomainAddress = "domain_address"
)

// ZoneKeeper is an optional capability of an Offerer that is a Resource: its definitions are zones
// of domain names (DD-55). Its module makes every record, and gets a provider of its own, as the
// zone can be in another account.
type ZoneKeeper interface {
	Resource
	Offerer
	// AskedName is the name that a connection with these settings asks for.
	AskedName(settings map[string]any) string
}

// DomainUser is what a Consumer with the capability offer.DomainName has to be: its module makes
// the certificate, in the Region where it is needed, and has the two outputs for the records.
type DomainUser interface {
	Consumer
	Resource
	DomainUse() offer.DomainUse
}

// OutputDashboard is the output of a Shown's module. It is an object with alarms, a list of the ARNs of
// all its alarms, and lines, a map from the name of a graph to a list of the module's lines in it.
// Each line has the namespace, metric and dimensions of a metric, its region, and a part if the
// module has more than one line in the graph. Either can be left out. The graphs, with their titles,
// their order and what is worked out of the numbers, are in the module of the kind dashboard alone.
const OutputDashboard = "dashboard"

// Shown is an optional capability of a Resource: what its definitions make is on the project's
// dashboard (DD-62). A kind that makes alarms has it (Alarmer). A test over the registry checks
// that every alarm is in the output, and that every line is for a graph that there is.
type Shown interface {
	Resource
	ShownOnDashboard()
}

// InputShown is a Dashboard's module input that has the OutputDashboard of every definition that is
// Shown, by the definition's name. The spine fills it.
const InputShown = "shown"

// Dashboard is an optional capability of a Resource: its module shows the whole project.
type Dashboard interface {
	Resource
	ShowsProject()
}

// UntaggedCreator is an optional capability of a Resource: its module creates something
// that must have no tags. The provider puts the project's tags on everything, so the module
// also gets one that does not, as aws.untagged. AWS judges a change to an untagged thing by
// something else then, which the module's text has to say.
type UntaggedCreator interface {
	Resource
	CreatesUntagged()
}

// DocumentReader is an optional capability of a Module: a definition names a file of the
// user's, and the kind works with what is in it. rdk apply reads the file, and nothing else
// does, so the kind's other methods fail on attributes that have not been through it.
type DocumentReader interface {
	Module
	// DocumentPath is the file's path from the root of the repository, and the field that
	// names it.
	DocumentPath(attrs map[string]any) (path, field string)
	// WithDocument returns the attributes with the file's content, or everything that is
	// wrong with it. It does not modify attrs.
	WithDocument(attrs map[string]any, raw []byte) (map[string]any, []diag.Diagnostic)
}

// SchemaUser is a DocumentReader whose document can use the schemas that have files of their own (DD-89).
type SchemaUser interface {
	DocumentReader
	// WithDocumentAndSchemas is WithDocument for a project with schemas, by their paths from the root of the repository.
	// Nothing is wrong with any of them.
	WithDocumentAndSchemas(attrs map[string]any, raw []byte, schemas map[string][]byte) (map[string]any, []diag.Diagnostic)
	// SchemaFiles are the paths of those that the document uses, sorted. attrs have been through the method above.
	SchemaFiles(attrs map[string]any) []string
	// LintCopy is the document with those schemas in it, for the code check, and a line for each of its lines that says where
	// that is from: see openapi.Lint. Both are nil for a document that uses none.
	LintCopy(attrs map[string]any) (document, places []byte)
}

// Fetcher is an optional capability of a Module: its definitions need copies of files that are
// somewhere else, such as the OpenAPI document of another project's API (DD-48). rdk fetch gets
// them, and rdk apply only reads the copies. As for a DocumentReader, the kind's other methods
// fail on attributes that have not been through WithFetched.
type Fetcher interface {
	Module
	// Fetches lists the files, in an order that is always the same.
	Fetches(attrs map[string]any) []schema.FetchedFile
	// FormatFetched checks a file as it came, and writes it in one way: the same bytes for the
	// same content. What is in it is a stranger's. where is what to call it in a message, whose
	// Summary goes after that.
	FormatFetched(where string, raw []byte) ([]byte, *schema.FieldError)
	// WithFetched returns the attributes with what is in the copies, by their names, or what is
	// wrong with them. It does not modify attrs.
	WithFetched(attrs map[string]any, files map[string][]byte) (map[string]any, []schema.FieldError)
	// CompareFetched says what differs between a copy and the file as it is now. uses are the
	// settings of the connections to the definition. The error is for a file that is not of the
	// sort at all, such as a page that says that there is none.
	CompareFetched(saved, now []byte, uses []map[string]any) (schema.FetchedChange, error)
}

// FunctionCaller is an optional capability of a Module: what its definitions create calls
// functions of the project, which each names in a field, in a connection (FunctionConnector), or in a
// file (DocumentReader).
//
// This is the one place where a kind says so, and everything follows from it: the function's
// definition has no input and output, rdk apply checks its timeout and its limits, and its
// main uses the package that GenerateCalls makes (schema.FunctionUse.Package).
type FunctionCaller interface {
	Module
	// CallsFunctions lists the functions, and what each has to be like. It can be empty. attrs
	// have been through WithDocument, if the kind has that.
	CallsFunctions(attrs map[string]any) []schema.FunctionUse
	// GenerateCalls emits the code for one function, once: callers are the attributes of every
	// definition that calls it, sorted by name, which are all of this kind.
	GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error
	// CallGoRequires is the modules that this code imports directly. A project with no
	// function that the kind calls is not asked for them.
	CallGoRequires() []emit.GoRequire
}

// FunctionConnector is an optional capability of a FunctionCaller: each of its definitions names the function
// among its connections (DD-71). The settings of such a connection are the calling kind's own, in its
// schema's CallFields, and not something that a function offers: how often to try again is a matter of the
// queue. Package lambda has what such a kind needs for the other methods (WithFunction, CheckOneFunction). Its
// TargetKinds can have other kinds too, whose offers it takes as any consumer does.
type FunctionConnector interface {
	FunctionCaller
	Connector
	ConnectionReader
	LinksChecker
	// CallEdge is what a connection to the function means.
	CallEdge() offer.Edge
}

// TokenIssuer is an optional capability of a Module: people get login tokens from what its
// definitions create, which a TokenChecker can ask for.
type TokenIssuer interface {
	Module
	// TokenScopes is what a token can be for, sorted by name. The project's name can be in it.
	TokenScopes(attrs map[string]any, project string) []schema.TokenScope
}

// UsedReader is an optional capability of an AddressReader that is an Offerer: what a definition
// reads depends on what the connections to it ask for.
type UsedReader interface {
	AddressReader
	Offerer
	// WithUses returns the attributes with what the connections to the definition ask for: uses are
	// their settings, which nobody has checked yet. rdk apply does this before all else, and
	// Wanted then has the answer. It does not modify attrs.
	WithUses(attrs map[string]any, uses []map[string]any) map[string]any
}

// TestLoginIssuer is an optional capability of a TokenIssuer whose definitions can have logins
// for tests (DD-49). The pipeline replaces the first secret of each after a deployment.
type TestLoginIssuer interface {
	TokenIssuer
	HasTestLogins(attrs map[string]any) bool
	// ForProjects is the other projects whose tests may use each login too, by the login's name.
	// The kind publishes how to log in with those (AddressSource). The resolver checks both.
	ForProjects(attrs map[string]any) map[string][]string
}

// TokenChecker is an optional capability of a Module: what its definitions create lets in
// callers with a login token of the project's. rdk apply checks that each token can exist.
type TokenChecker interface {
	Module
	// TokensOf lists the tokens, each once. attrs have been through WithDocument, if the kind
	// has that.
	TokensOf(attrs map[string]any) []schema.TokenUse
}

// DataLinker is an optional capability of a kind: data goes between its definitions and others that they name in a
// field or in a document of theirs, and not in a connection, such as an API's functions (DD-78).
type DataLinker interface {
	Kind
	// DataLinks lists them, in the order of the document. attrs have been through WithDocument, if the kind has that.
	DataLinks(attrs map[string]any) []offer.DataLink
}

// DataTeller is a capability that every kind has whose definitions handle data (schema.HandlesData): it says where
// the data is, with which TLS someone gets at it, and how long its logs are kept (DD-78). rdk apply compares that with
// the definition's classification, in each environment. A test over the registry finds a kind that does not say.
type DataTeller interface {
	Kind
	// DataHandled is the answer for one environment. attrs are as for ModuleCall.
	DataHandled(attrs map[string]any, in schema.DataIn) schema.DataHandled
}

// InputRegions is the module input that RegionInputs fills.
const InputRegions = "regions"

// RegionHolder is an optional capability of a Resource: Terraform or AWS holds its definitions to the Regions of
// their classification too, beside what rdk apply finds. The spine asks for a definition whose classification lists
// Regions, and for no other.
type RegionHolder interface {
	Resource
	// RegionInputs is InputRegions, or nothing where there is nothing to hold.
	RegionInputs(attrs map[string]any, rule schema.RegionRule) map[string]any
}

// KeyUser is an optional capability of a Resource: each of its definitions can name an encryption key of the project's, with
// schema.EncryptionKeyField, and then encrypts what it stores with that (DD-84). Its module has the input
// encryptionkey.Input and the output encryptionkey.OutputARN. A test over the registry checks that everything in the module that stores data uses it.
type KeyUser interface {
	Resource
	Referrer
	DataTeller
	// KeyGrants is whom the key's own policy has to let in for this definition.
	KeyGrants(attrs map[string]any) schema.KeyGrants
}

// OutputSenders is the output of a KeyUser's module for schema.KeyGrants.Senders: an object with the lists rules and roles,
// of ARNs. It depends on nothing that the module makes, as what it makes needs the key.
const OutputSenders = "outside_senders"

// OutputStater is an optional capability of a kind: what its definitions answer can have a data classification of
// its own, under $output in their connections (DD-78).
type OutputStater interface {
	Kind
	StatesOutput()
}

// Recorder is an optional capability of a Resource: rdk records what some of its definitions do, in a log or in traces (DD-90).
// Those have a connection to each, and the module takes what policies say of them as schema.InputLogs and schema.InputTraces.
type Recorder interface {
	Resource
	// Records is which of the two a definition has. attrs have been through WithConnections.
	Records(attrs map[string]any) schema.Records
}

// RecordsOf is the answer for a definition of kind k with these attributes, and false for a kind that has neither.
func RecordsOf(k Kind, attrs map[string]any) (schema.Records, bool) {
	r, ok := k.(Recorder)
	if !ok {
		return schema.Records{}, false
	}
	return r.Records(attrs), true
}

// Offerer is an optional capability of a kind: other definitions may connect
// to it (DD-6). The kind publishes an Offer (the settings a connection may
// give) and computes the effects of one connection. It is the target that
// decides what a connection means, not a global catalogue, so a new target
// kind adds connections without touching any consumer.
//
// Effects takes the connection's target name, the target's own validated
// attrs, the connection's validated settings (defaults applied), the target's
// physical names, and the consumer's capabilities. The names are the target's
// primary name (its Named input "name") in each environment, sorted, with an
// empty string for an environment where naming failed (already reported), and
// an empty list when there are no environments. An empty string means the name
// is unknown, so the offer reports no maximum length and only the shape's
// minimum. Only the primary name: an offer
// describes the values it delivers, and what a kind delivers is that name and
// values derived from it (an ARN), so its lengths follow from this list; a
// secondary name (a role, a log group) is not something a connection hands
// over. Values the target only knows at apply time are
// offer.RefTo references, not strings.
//
// Contract: Effects returns only effects the consumer can receive. The
// resolver first checks Offer().Requires against the consumer (reporting
// connection-capability-missing), so Effects may assume those are present;
// optional capabilities it must test with offer.Has and otherwise emit
// nothing. A returned effect whose Needs() the consumer lacks is an rdk bug.
type Offerer interface {
	Target
	Offer() offer.Offer
}

// DefinitionOfferer is an Offerer whose offer is not the same for all its
// definitions: each says what it offers. ok is false for one that offers nothing.
type DefinitionOfferer interface {
	Target
	DefinitionOffer(attrs map[string]any) (o offer.Offer, ok bool)
}

// Target is what the two sorts of offerer share.
type Target interface {
	Kind
	// Edge is what a connection with these validated settings means, for the
	// graph: its type, a description and which way data goes.
	Edge(targetAttrs, settings map[string]any) offer.Edge
	Effects(target string, targetAttrs, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error)
}

// ConnectionChecker is an optional capability of a Target: it refuses settings that are
// right as the offer describes them, and wrong for this one target. The resolver calls it
// before Effects. The error's Field is within the entry, such as calls[1], and its Code must
// be registered, as for Validate.
type ConnectionChecker interface {
	Target
	// consumer is what the one that connects can receive, as for Effects.
	CheckConnection(target string, targetAttrs, settings map[string]any, consumer []offer.Capability) *schema.FieldError
}

// ManyOffers is an Offerer that offers different things to different consumers, such as to those that
// send events and to those that get them, or to a function that sends messages and to a schedule, which
// has no code of its own (DD-70). It goes by what the consumer can take and never by its kind, as Effects
// does, so that a target knows of no other kind. A consumer takes the first one of which it has every
// capability that is required, and Offer's if there is none.
type ManyOffers interface {
	Offerer
	Offers() []offer.Offer // Offer's is among them. One that requires more than another is before it.
}

// OffersOf is all that a kind offers, to any consumer.
func OffersOf(k Offerer) []offer.Offer {
	if m, ok := k.(ManyOffers); ok {
		return m.Offers()
	}
	return []offer.Offer{k.Offer()}
}

// LimitEntryChecker is an optional capability of a Target: it refuses settings that are right for a
// connection, and wrong in a limit (DD-37), as no value of the caller could narrow them. The
// resolver calls it before Effects. The error's Field is within the entry, and its Code must be
// registered, as for ConnectionChecker.
type LimitEntryChecker interface {
	Target
	CheckLimitEntry(settings map[string]any) *schema.FieldError
}

// CodeForConsumer is an optional capability of a Target: a function that connects to it gets code
// for that, which this kind writes and not the function's own (DD-61).
type CodeForConsumer interface {
	Target
	// GenerateForConsumer emits the code for one function, once: targets are all of this kind that
	// it connects to, in the graph's order.
	GenerateForConsumer(function string, targets []emit.Connected, ctx emit.Context, out emit.Emitter) error
	// ConsumerGoRequires is the modules that this code imports directly. A project with no
	// function that connects to the kind is not asked for them.
	ConsumerGoRequires() []emit.GoRequire
}

// SomeCodeForConsumer is for a CodeForConsumer that has code for some connections only. A project in which no
// connection has any is not asked for its modules.
type SomeCodeForConsumer interface {
	CodeForConsumer
	// HasCodeForConsumer says so for one connection, by its settings, which can be as the author wrote them.
	HasCodeForConsumer(settings map[string]any) bool
}

// CodeForAll is an optional capability of a Module: each definition has code of the user's that belongs to none of
// the functions that use it, such as the types of what they send.
type CodeForAll interface {
	Module
	// GenerateForAll emits it, once for the definition, in a project that has Go code.
	GenerateForAll(attrs map[string]any, out emit.Emitter) error
}

// OfferOf is what a definition of kind k with these attributes offers. ok is false
// if it offers nothing.
func OfferOf(k Kind, attrs map[string]any) (t Target, o offer.Offer, ok bool) {
	switch k := k.(type) {
	case Offerer:
		return k, k.Offer(), true
	case DefinitionOfferer:
		o, ok := k.DefinitionOffer(attrs)
		return k, o, ok
	}
	return nil, offer.Offer{}, false
}

// OfferTo is what a definition of the kind target, with these attributes, offers to one of the kind consumer. It
// is OfferOf, with two exceptions. For a function and what calls it, the caller's kind says what there is to set
// (DD-71). Of a target with several offers it is the first one for which the consumer has all that is required, or
// Offer's if none is for it.
func OfferTo(consumer, target Kind, attrs map[string]any) (t Target, o offer.Offer, ok bool) {
	if c, calls := consumer.(FunctionConnector); calls {
		if f, is := target.(lambda.Kind); is {
			called := lambda.Called{Kind: f, By: c.Schema(), Means: c.CallEdge()}
			return called, called.Offer(), true
		}
	}
	if m, several := target.(ManyOffers); several {
		var has []offer.Capability
		if c, ok := consumer.(Consumer); ok {
			has = c.Capabilities()
		}
		for _, o := range m.Offers() {
			if !slices.ContainsFunc(o.Requires, func(need offer.Capability) bool { return !offer.Has(has, need) }) {
				return m, o, true
			}
		}
	}
	return OfferOf(target, attrs)
}

// Consumer is an optional capability of a kind: it declares connections to
// other definitions. It states which capabilities it can receive, so connect
// can reject an effect the consumer cannot apply, and turns the effects it
// does receive into its own module inputs, which is where a Lambda's
// environment variables (an implementation detail of "key-value data") live.
type Consumer interface {
	Kind
	// Capabilities lists what this kind can receive.
	Capabilities() []offer.Capability
	// CheckReceived is called once for every consumer, even one with no
	// connections, with the definition's attributes and every rendered effect
	// its connections deliver (none, if it has none). The kind
	// checks the whole of what it will deliver (a Lambda's environment is
	// capped as a whole, so its own variables share the quota with connection
	// values) and returns what is wrong: errors, and warnings for what it cannot
	// check (a code for which diag.IsWarning holds). Nil means all is well.
	// Every code must be registered (diag.Known), as for Validate. envs is every
	// environment, sorted by name, since a value may differ between them
	// (schema.Field.ByType).
	CheckReceived(attrs map[string]any, effects []offer.Rendered, envs []naming.Environment) []schema.FieldError
	// DeliveredKey is the name this kind receives a value by. key is the
	// offer's, such as bucket_name, and says nothing of the target: a kind that
	// puts every connection's values in one place adds the target's name (a
	// Lambda's environment has PHOTOS_BUCKET_NAME). The resolver calls it on
	// every pair, so everything after it sees the delivered name.
	DeliveredKey(target, key string) string
	// CheckKey reports why the kind cannot receive a key-value pair under
	// key (its naming grammar, or reserved names), or nil. The resolver calls
	// it on every delivered key, since a target's name is user text.
	CheckKey(key string) error
	// ConnectionInputs maps rendered effects, in deterministic order, to extra
	// module inputs. It returns an error if an input clashes with one
	// ModuleCall already sets. Each effect's Source is its target.
	ConnectionInputs(effects []offer.Rendered) (map[string]any, error)
}

// Connector is an optional capability of a Consumer that can do only one thing with a
// connection, so it takes only some kinds of target. The resolver refuses any other.
type Connector interface {
	Consumer
	TargetKinds() []string // sorted
}

// OnlyConnector is an optional capability of a Connector that does nothing without a connection. The
// resolver refuses a definition with none.
type OnlyConnector interface {
	Connector
	NeedsConnection()
}

// CallNamer is an optional capability of a Connector that is tests: each call that they make with a test login is a
// connection of its own, so the login carries no data (DD-78). The login of any other is taken to show all that the
// APIs which take it answer, as on a page.
type CallNamer interface {
	Connector
	NamesItsCalls()
}

// ConnectionReader is an optional capability of a Consumer: what its definitions are, such as whether
// they have alarms, depends on their connections.
type ConnectionReader interface {
	Consumer
	// WithConnections returns the attributes with what the connections say. rdk apply does this before
	// all else, so the kind's other methods see it. to has each connection whose settings are right as the
	// offer describes them. It does not modify attrs.
	WithConnections(attrs map[string]any, to []emit.Connected) map[string]any
}

// EventSender is an optional capability of a ConnectionReader: its definitions send events to event
// buses (DD-64).
type EventSender interface {
	ConnectionReader
	// SentEvents is each event, with its bus, its name and its shape. attrs have been through
	// WithConnections.
	SentEvents(attrs map[string]any) []events.Sent
}

// EventSharer is an optional capability of a Resource: its definitions are event buses, whose events roles outside the
// project may subscribe to (DD-91). One that has permissions publishes its own ARN for other projects, at the address
// with its name.
type EventSharer interface {
	Resource
	Publisher
	// SubscribePermissions is each entry, in the definition's own order.
	SubscribePermissions(attrs map[string]any) []events.Permission
	// SharingFS is what the module has beside ModuleFS in a project where a bus has permissions. Its output
	// OutputShared is the bus's ARN, once the bus's policy is there.
	SharingFS() fs.FS
}

// What EventSharer.SharingFS adds to the module, and the value that the address has.
const (
	// InputSubscribePolicy is the policy of the bus, where the module fills in the placeholders of internal/sharedbus.
	InputSubscribePolicy = "subscribe_policy"
	OutputShared         = "shared_arn"
	ValueShared          = "arn"
)

// EventListener is an optional capability of a ConnectionReader that is a Resource: its definitions get
// events from event buses. The root module calls SubscriberModule once for each entry, one after another for
// one bus, as AWS makes and deletes one subscriber of a bus at a time.
type EventListener interface {
	ConnectionReader
	Resource
	// HeardEvents is each entry of the definition's connections to buses, sorted by the bus and then in the
	// definition's own order. attrs have been through WithConnections.
	HeardEvents(attrs map[string]any) []events.Heard
}

// The inputs and outputs with which the root module joins an EventListener, its subscribers and those
// that send to its buses.
const (
	// SubscriberModule is a directory in the EventListener's module. It has the inputs InputSubscription, which is
	// one entry of OutputSubscriptions, and InputAfter, the ARN of the bus's subscriber before it, or
	// null. Its output OutputSubscriber is its own ARN.
	SubscriberModule    = "subscriber"
	OutputSubscriptions = "subscriptions"
	InputSubscription   = "subscription"
	InputAfter          = "after"
	OutputSubscriber    = "arn"
	// InputSubscribers is an EventListener's: the ARN of each of its subscribers, by events.Heard.Key.
	InputSubscribers = "subscribers"
	// InputListeners is an EventSender's: the ARN of the last subscriber of each bus that it sends to. It
	// begins to send only once they are there.
	InputListeners = "listeners"
)

// SchemaNamer is a Kind whose definition can name schemas of the project elsewhere than in its connections.
type SchemaNamer interface {
	Kind
	// SchemasNamed is each place where it does. The definition's document has been read. One without a File is in
	// the definition itself.
	SchemasNamed(attrs map[string]any) []schema.SchemaUse
	// SchemasNotNamed is each place that names a Go type of the project's own instead. One of AWS's is no such place.
	SchemasNotNamed(attrs map[string]any) []schema.SchemaUse
}

// EntryUser is an optional capability of a Module: its definitions ask for entries of the policies about
// what they connect to. attrs have been through WithConnections.
type EntryUser interface {
	Module
	EntryUses(attrs map[string]any) []schema.EntryUse
}

// LinksChecker is an optional capability of a Consumer: what its connections come to
// together, which no single one shows. The resolver asks once every connection is right by
// itself. The error's Field is within the definition, such as connections.core[0].calls[1].
type LinksChecker interface {
	Consumer
	CheckLinks(links []emit.Connected) *schema.FieldError
}

// DeployTester is an optional capability of a Resource: the pipeline runs what its definitions
// make against each environment after it has deployed it (DD-45). The module's output
// OutputTests has what the run needs, in the form that package pipeline's deploy-tests.sh reads, and
// its input for the repository is in the deployment variable, which has that only for these.
type DeployTester interface {
	Resource
	TestsDeployments()
}

// CanaryTester is an optional capability of a Resource: the pipeline starts what some of its definitions make, during a
// rollout, to test new versions of functions (DD-86). The names of the function and of the role that starts it are
// in the environment's variables file, where package pipeline's canary.sh finds them. The deployment variable has the
// repository for it, as for a DeployTester.
type CanaryTester interface {
	Resource
	// TestsNewVersions reports whether a definition does. attrs have been through WithConnections.
	TestsNewVersions(attrs map[string]any) bool
}

// BrowserTester is an optional capability of a CodeGen kind whose code is tests in TypeScript, which
// the pipeline runs in a browser against each environment after it has deployed it (DD-63). The
// repository needs no go.mod for it. The module's output OutputTests has what the run needs, in the
// form that package pipeline's browser-tests.sh reads.
type BrowserTester interface {
	Resource
	CodeGen
	// SiteBucket is the bucket whose files the tested site serves, for a definition that connects
	// to these.
	SiteBucket(links []emit.Connected) string
}

// OutputTests is the output of a DeployTester's module, and of a BrowserTester's.
const OutputTests = "tests"

// Noter is an optional capability of a Module: something about each of its resources that no
// setting shows, for the end of what rdk explain says.
type Noter interface {
	Module
	ExplainNote() string
}

// Limiter is an optional capability of a Consumer that is also a GoRequirer: its definitions
// may have `limits:`, which narrow what one caller may do through its connections (DD-37).
// Generate gets them in its Context.
type Limiter interface {
	Consumer
	GoRequirer
	// CheckLimits checks a definition's limits, as far as they do not depend on the targets,
	// which the resolver has checked. Its results are as CheckReceived's.
	CheckLimits(attrs map[string]any, limits []offer.Limit) []schema.FieldError
	// LimitPolicies is what the role of a definition with limits has to be allowed, besides
	// what its connections give. No other role gets it. The permissions boundary has to
	// allow it too, which a test checks.
	LimitPolicies() []offer.IdentityPolicy
	// LimitGoRequires is the modules that the code of a definition with limits needs, besides
	// GoRequires. A project without limits is not asked for them. rows says whether one of the
	// limits has a value from the rows of a table, which needs more.
	LimitGoRequires(rows bool) []emit.GoRequire
}

// RowKeeper is an optional capability of an Offerer: a table whose rows can hold the ids that
// belong to a caller (DD-37). A function with limits queries it by itself, before the user's
// code runs.
type RowKeeper interface {
	Offerer
	// RowTable says how to query the rows with one partition key, which can have ${name} in it for
	// a value that is not known yet, and what that has to be allowed.
	RowTable(attrs map[string]any, partition string) offer.RowTable
}

// buildRegistry indexes kinds by name, rejecting a duplicate name as a
// build-time programming error. Returning an error (surfaced by Validate)
// rather than panicking lets the CLI exit with a controlled message and
// non-zero status instead of a stack trace (philosophy rule 11).
func buildRegistry(kinds ...Kind) (map[string]Kind, error) {
	reg := make(map[string]Kind, len(kinds))
	for _, k := range kinds {
		if _, dup := reg[k.Name()]; dup {
			return nil, fmt.Errorf("duplicate kind registration: %q", k.Name())
		}
		reg[k.Name()] = k
	}
	return reg, nil
}

// Validate reports any error from registering kinds (currently a duplicate
// kind name). The CLI calls this at startup so the failure surfaces as a clean
// error and non-zero exit rather than a panic.
func Validate() error { return regErr }

// Lookup returns the kind with the given name.
func Lookup(name string) (Kind, bool) {
	k, ok := registry[name]
	return k, ok
}

// All returns every registered kind, sorted by name for determinism (DD-1).
func All() []Kind {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Kind, 0, len(names))
	for _, n := range names {
		out = append(out, registry[n])
	}
	return out
}
