// Package parse loads and validates the rdk/ definitions directory.
package parse

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// identifierPattern is the rule for resource names (and anything else typed
// IdentifierType, such as connection targets): lowercase ASCII letters, digits
// and dashes, starting with a letter and not ending with a dash.
//
// It is deliberately much narrower than what Terraform accepts as a label
// (HCL takes Unicode letters, underscores and a trailing dash). A name is not
// only a Terraform label: it becomes an S3 bucket name, an IAM role name, a
// DNS-style label, part of environment-variable keys and a Go package, and
// many of those accept nothing wider. One strict rule at the front door means
// every later use can rely on it, and near-duplicates that would collide once
// case or separators are normalised (photo-store and photo_store, Photos and
// photos) cannot both exist. A kind may still be stricter (lambda caps the
// length). Decided 2026-12-21.
var identifierPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// reservedName is the name rdk keeps for its own deployment resources.
const reservedName = "rdk"

// Definition is one parsed, schema-validated definition file.
type Definition struct {
	Kind  string
	Name  string
	File  string         // path relative to the definitions dir, for error messages
	Attrs map[string]any // all fields except kind, validated against the schema

	// Connections are the entries of the reserved `connections` field, sorted
	// by target. Only the shape has been checked: the resolver looks up each
	// target and validates the settings against its offer.
	Connections []Connection

	// Output is which data the result of a function is, if that is not what the function is prepared for ($output
	// in `connections`, DD-78).
	Output *schema.DataStatement

	// Logs and Traces are what the definition says of its log and its traces ($logs and $traces in `connections`,
	// DD-90). Each is nil where it says nothing, and the definition has its connection all the same.
	Logs, Traces *Recording

	// Limits are the entries of the reserved `limits` field, sorted by name. As for
	// Connections, the resolver checks what needs other files.
	Limits []Limit

	// Warnings are about this definition alone. Dir returns them with its own.
	Warnings []diag.Diagnostic

	// Shared are the policies that this definition brings from another repository, if its kind is
	// external-policies (DD-79). Parse leaves them out: they are read from the copies
	// (internal/sharedpolicies). They are among no list of definitions, so their names clash with none.
	Shared []Definition
	// From is where a shared policy is from. It is empty for a definition of this repository's own.
	From Source
}

// Source is a definition of external-policies, by its name, and the version that it takes.
type Source struct{ Name, Version string }

// String is the source for a message.
func (s Source) String() string { return s.Name + " " + s.Version }

// Connection is one `connections:` entry: a target name and the raw settings
// the author wrote for it. Settings are not yet validated or defaulted.
type Connection struct {
	Target string
	// Entry is its place in the target's list, from 0.
	Entry int
	// Settings may be shared between connections through YAML aliases; do not
	// mutate it.
	Settings map[string]any
	Line     int // line of the target key in the file; 0 when unknown
	// Stated is which data the connection carries, if the author says so (DD-78). It is not in Settings.
	Stated *schema.DataStatement
}

// DeploymentsDir is the one directory of rdk/ that holds no definitions: the
// deployment files (rdk/deployments/<host>/<owner>/<repo>.yaml), which
// internal/deployment loads.
const DeploymentsDir = "deployments"

// Dir loads every *.yaml in dir (read through the store, sorted), validates each
// against its kind schema, and enforces cross-file rules (unique names, exactly
// one config). Entries rdk cannot process are errors, not clutter to step
// around; the few that are ignorable come back as warnings for the caller to
// report. Warnings inherit ReadDir's sorted order (DD-1).
func Dir(store repofs.Store, dir string) ([]Definition, []diag.Diagnostic, error) {
	return parseDir(store, dir, kind.Lookup)
}

// parseDir is Dir with the kind registry passed in, so tests can supply fake
// kinds without any package-level seam.
func parseDir(store repofs.Store, dir string, lookup func(string) (kind.Kind, bool)) ([]Definition, []diag.Diagnostic, error) {
	entries, err := store.ReadDir(dir)
	if err != nil {
		return nil, nil, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadDefsDir,
			File:    dir,
			Summary: "cannot read the definitions directory",
			Hint:    "run 'rdk init' if this repository has not been initialised",
		})
	}

	var defs []Definition
	var warnings []diag.Diagnostic
	seen := map[string]string{} // resource name -> file
	configs := 0
	var moved []error // field-moved errors, one per file, in file order
	for _, e := range entries {
		name := e.Name
		// The deployment files are not definitions: they say where the
		// definitions run, and deployment.Load reads them. Only this
		// directory, by this name, is set apart; any other is still an error.
		if e.IsDir && name == DeploymentsDir {
			continue
		}
		if e.IsDir {
			return nil, nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeDirInDefs,
				File:    name,
				Summary: "rdk/ holds definition files, not directories",
				Hint:    fmt.Sprintf("move the definitions in %s/ up into %s/", name, dir),
			})
		}
		if !strings.HasSuffix(name, ".yaml") || isEmacsLock(name) {
			w, err := classify(name)
			if err != nil {
				return nil, nil, err
			}
			warnings = append(warnings, w)
			continue
		}
		def, err := parseFile(store, dir, name, lookup)
		if err != nil {
			// A moved field is the one error every file can have at once while
			// migrating, and each is told where it went, so all of them are
			// collected and reported together; the file is left out of
			// everything below. Any other error stops at the first file.
			if onlyMoved(err) {
				moved = append(moved, err)
				continue
			}
			return nil, nil, err
		}
		// The "exactly one config" cardinality rule is config-specific and not
		// yet modeled by the kind registry, so it names the kind directly here.
		if def.Kind == "config" {
			configs++
			project, _ := def.Attrs["name"].(string)
			if project == naming.PublishedRoot {
				return nil, nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeReservedName,
					File:    name,
					Field:   "name",
					Summary: fmt.Sprintf("the project name %q is reserved: the addresses that projects publish for each other are under /%s/ in SSM Parameter Store, and the project's own path there would be the same", project, project),
					Hint:    "choose another name, such as my-project",
				})
			}
			if naming.KeptBySSM(project) {
				return nil, nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeReservedName,
					File:    name,
					Field:   "name",
					Summary: fmt.Sprintf("the project name %q begins with %q, which AWS keeps for itself in SSM Parameter Store, where the project's own path begins with its name", project, project[:3]),
					Hint:    "choose a name that begins with something else, such as my-project",
				})
			}
		} else {
			// rdk's own deployment roles and stacks are named as a
			// pseudo-resource "rdk" in the same namespace as resources and
			// environments, so a definition with that name would collide
			// with them. The project name (config) is not in that namespace.
			if def.Name == reservedName {
				return nil, nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeReservedName,
					File:    name,
					Field:   "name",
					Summary: fmt.Sprintf("the name %q is reserved: rdk uses it for the names of its own deployment roles and stacks", reservedName),
					Hint:    "rename this definition",
				})
			}
			// Terraform's default workspace stores its state at the bare key,
			// outside the state bucket's per-project path guard, and the
			// generated plan refuses it; an environment is a workspace, so it
			// cannot take that name.
			if def.Kind == "environment" && def.Name == "default" {
				return nil, nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeReservedName,
					File:    name,
					Field:   "name",
					Summary: `the environment name "default" is reserved: each environment is a Terraform workspace, and the default workspace keeps its state outside the state bucket's per-project paths`,
					Hint:    "name the environment for what it is, such as dev or prod",
				})
			}
			if prev, dup := seen[def.Name]; dup {
				return nil, nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeDuplicateName,
					File:    name,
					Field:   "name",
					Summary: fmt.Sprintf("duplicate name %q (also defined in %s)", def.Name, prev),
					Hint:    "names must be unique across resources and environments; rename one of them",
				})
			}
			seen[def.Name] = name
		}
		defs = append(defs, def)
		warnings = append(warnings, def.Warnings...)
	}
	if len(moved) == 1 {
		return nil, nil, moved[0]
	}
	if len(moved) > 1 {
		return nil, nil, errors.Join(moved...)
	}
	if configs != 1 {
		return nil, nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeConfigCardinality,
			File:    dir,
			Summary: fmt.Sprintf("expected exactly one 'kind: config' definition, found %d", configs),
			Hint:    "add the missing one, or remove the extras",
		})
	}
	return defs, warnings, nil
}

func parseFile(store repofs.Store, dir, name string, lookup func(string) (kind.Kind, bool)) (Definition, error) {
	raw, err := store.ReadFile(path.Join(dir, name))
	if err != nil {
		return Definition{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadFile,
			File:    name,
			Summary: "cannot read this definition file",
		})
	}
	return parseText(name, raw, lookup)
}

// Text reads one definition that is not in the definitions directory. file is what to call it.
func Text(file string, raw []byte) (Definition, error) { return parseText(file, raw, kind.Lookup) }

func parseText(name string, raw []byte, lookup func(string) (kind.Kind, bool)) (Definition, error) {
	// Decode document-by-document rather than with yaml.Unmarshal, which reads
	// only the first document and drops the rest without complaint. A file that
	// bundles definitions the Kubernetes way would otherwise apply partially and
	// silently, so a second document is an error rather than a lost resource.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return Definition{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeInvalidYAML,
			File:    name,
			Summary: "invalid YAML",
			Hint:    yamlHint(raw),
		})
	}
	var next map[string]any
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeMultiDocument,
			File:    name,
			Summary: "contains more than one YAML document (separated by '---')",
			Hint:    "rdk takes one definition per file — split them into separate files",
		})
	}

	if len(doc) == 0 {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeEmptyFile,
			File:    name,
			Summary: "file is empty",
			Hint:    "every definition starts with a 'kind' field (e.g. kind: s3-bucket)",
		})
	}
	rawKind, present := doc["kind"]
	if !present {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeMissingKind,
			File:    name,
			Field:   "kind",
			Summary: "missing 'kind' field",
			Hint:    "add one, e.g. kind: s3-bucket",
		})
	}
	kindVal, isStr := rawKind.(string)
	if !isStr {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeKindNotString,
			File:    name,
			Field:   "kind",
			Summary: fmt.Sprintf("'kind' must be a string, got %s", yamlType(rawKind)),
			Hint:    "e.g. kind: s3-bucket",
		})
	}
	if kindVal == "" {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeEmptyKind,
			File:    name,
			Field:   "kind",
			Summary: "'kind' must not be empty",
			Hint:    "e.g. kind: s3-bucket",
		})
	}
	ki, ok := lookup(kindVal)
	if !ok {
		known := knownKinds()
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeUnknownKind,
			File:    name,
			Field:   "kind",
			Summary: fmt.Sprintf("unknown kind %q%s", kindVal, suggestKind(kindVal, known)),
			Hint:    "known kinds: " + strings.Join(known, ", "),
		})
	}
	k := ki.Schema()

	// "connections" is reserved: it is not a kind field, so it never reaches
	// the kind's validation, its Validate hook or its ModuleCall attrs. Its
	// shape is checked below, once the definition's own name is known.
	rawConns, hasConns := doc[connectionsField]
	var reserved []string // that this kind takes
	if _, ok := ki.(kind.Consumer); ok {
		reserved = []string{connectionsField}
	}
	rawLimits, hasLimits := doc[limitsField]
	if _, ok := ki.(kind.Limiter); ok {
		reserved = append(reserved, limitsField)
	} else if hasLimits {
		return Definition{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeLimitsNotAccepted,
			File:    name,
			Field:   limitsField,
			Summary: fmt.Sprintf("kind %q does not accept limits", kindVal),
			Hint:    "remove 'limits', or use a kind that serves many callers, which is only lambda",
		})
	}
	if hasConns {
		// First, as most kinds have neither logs nor connections, and the log is what was asked for.
		if err := checkRecorder(name, ki, rawConns, raw); err != nil {
			return Definition{}, err
		}
		if len(reserved) == 0 {
			return Definition{}, diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionsNotAccepted,
				File:    name,
				Field:   connectionsField,
				Summary: fmt.Sprintf("kind %q does not accept connections", kindVal),
				Hint:    "remove 'connections', or use a kind that connects to other resources, such as lambda",
			})
		}
	}
	doc = maps.Clone(doc)
	delete(doc, connectionsField)
	delete(doc, limitsField)
	delete(doc, "kind")

	doc, warnings, statementErrs, err := withStatements(name, k, raw, doc)
	if err != nil {
		return Definition{}, err
	}
	attrs, err := validateFields(name, kindVal, k, doc, reserved...)
	if err != nil {
		return Definition{}, err
	}
	if len(statementErrs) > 0 {
		return Definition{}, errors.Join(statementErrs...)
	}

	defName, _ := attrs["name"].(string)
	def := Definition{Kind: kindVal, Name: defName, File: name, Attrs: attrs, Warnings: warnings}
	if hasConns {
		lines := keyLines(raw, connectionsField)
		def.Output, rawConns, err = parseOutput(name, ki, rawConns, lines)
		if err != nil {
			return Definition{}, err
		}
		def.Logs, rawConns, err = parseRecording(name, schema.LogsName, policy.LogField(), rawConns, lines, schema.LogKeyField())
		if err != nil {
			return Definition{}, err
		}
		def.Traces, rawConns, err = parseRecording(name, schema.TracesName, policy.TraceField(), rawConns, lines)
		if err != nil {
			return Definition{}, err
		}
		def.Connections, err = parseConnections(name, defName, rawConns, lines)
		if err != nil {
			return Definition{}, err
		}
	}
	if hasLimits {
		def.Limits, err = parseLimits(name, rawLimits, raw)
		if err != nil {
			return Definition{}, err
		}
	}
	return def, nil
}

// onlyMoved reports whether err is made up of field-moved diagnostics alone
// (one, or several joined).
func onlyMoved(err error) bool {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range j.Unwrap() {
			if !onlyMoved(e) {
				return false
			}
		}
		return len(j.Unwrap()) > 0
	}
	var d *diag.Error
	return errors.As(err, &d) && d.Code == diag.CodeFieldMoved
}
