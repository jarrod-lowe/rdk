// Package browsertests is the browser-tests resource kind: tests in TypeScript that the pipeline
// runs in a real browser against each environment after it has deployed it (DD-63). It brings
// Playwright and what the tests import, and once, a file with a working test. The pipeline's part is
// in package pipeline.
package browsertests

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/externaluserpool"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// runtimeFS is what runs the tests, which projects get as it is.
//
//go:embed runtime
var runtimeFS embed.FS

//go:embed starter/opens.spec.ts
var opens []byte

//go:embed starter/logs-in.spec.ts
var logsIn []byte

const (
	// Name is the kind's name.
	Name = "browser-tests"
	// Dir is where the user's tests are, a directory for each definition, and where rdk's part of
	// them is in rdk-managed/.
	Dir = "browser-tests"
)

// Seed is a file that rdk writes once for a definition, and the name of the test in it.
type Seed struct{ File, Test string }

// Seeds is every such file. A definition without a login does not get the second.
var Seeds = []Seed{opensSeed, logsInSeed}

var (
	opensSeed  = Seed{"opens.spec.ts", "the page opens"}
	logsInSeed = Seed{"logs-in.spec.ts", "someone logs in"}
)

// Kind is the browser-tests resource kind.
type Kind struct {
	module fs.FS
}

// New returns the browser-tests kind with its module subtree rooted for vendoring. In it, role/ is
// the module of deploy-tests as it is, so the role of tests that log in trusts just what theirs does.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: withDir{FS: sub, name: "role", dir: deploytests.New().ModuleFS()}}
}

// withDir is a file system with another as one more directory in its root.
type withDir struct {
	fs.FS
	name string
	dir  fs.FS
}

// Open opens a file or directory of either.
func (w withDir) Open(name string) (fs.File, error) {
	if name == w.name {
		return w.dir.Open(".")
	}
	if inside, ok := strings.CutPrefix(name, w.name+"/"); ok {
		return w.dir.Open(inside)
	}
	return w.FS.Open(name)
}

// ReadDir lists the directory with the others of the root.
func (w withDir) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == w.name {
		return fs.ReadDir(w.dir, ".")
	}
	if inside, ok := strings.CutPrefix(name, w.name+"/"); ok {
		return fs.ReadDir(w.dir, inside)
	}
	entries, err := fs.ReadDir(w.FS, name)
	if err != nil || name != "." {
		return entries, err
	}
	info, err := fs.Stat(w.dir, ".")
	if err != nil {
		return nil, err
	}
	entries = append(entries, fs.FileInfoToDirEntry(named{info, w.name}))
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

// named is a directory with another name, as a root has none.
type named struct {
	fs.FileInfo
	name string
}

func (n named) Name() string { return n.name }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// CodeChecks lists the checks for the tests, and for the packages that they use.
func (Kind) CodeChecks() []codecheck.Name {
	return []codecheck.Name{codecheck.TSLint, codecheck.TSVuln}
}

// Schema returns the browser-tests kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Tests in TypeScript that the pipeline runs in a real browser, with Playwright, against each environment after it has deployed it. If they fail in a development or stage environment, production is not deployed. " +
			"`connections:` to one cdn names the site that they open. Another to a user-pool, or to an external-user-pool, names one of its test_logins: rdk then answers in the place of the login pages, with a token of that login. " +
			"They run in a container that reaches only the site, and the addresses in settings_allowed_addresses of its app. rdk writes a test that opens the page to browser-tests/<name>/, and one that logs in if there is a login. Each is written once, and yours from then on.",
		Data: schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: 32,
				Description: "Resource name, at most 32 characters; it is the directory browser-tests/<name>/ and the Terraform module label always.",
				Example:     "pages"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What these tests check, at most 256 characters; feeds generated documentation.",
				Example:     "Checks that the app opens after each deploy"},
			schema.DataClassificationField(),
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall is empty: all that the module gets comes from connections.
func (Kind) ModuleCall(map[string]any) (map[string]any, error) { return map[string]any{}, nil }

// SiteBucket is the bucket whose files the site of a definition with these connections serves.
func (Kind) SiteBucket(links []emit.Connected) string {
	for _, l := range links {
		if l.Kind == siteKind {
			return cdn.BucketOf(l.Attrs)
		}
	}
	return ""
}

const (
	siteKind = "cdn"
	poolKind = "user-pool"
)

// isPool reports whether a kind has logins for tests: this project's pools, and those of others.
func isPool(kind string) bool { return kind == poolKind || kind == externaluserpool.Name }

// TargetKinds is what the tests can connect to: the site, and a login to use on it.
func (Kind) TargetKinds() []string { return []string{siteKind, externaluserpool.Name, poolKind} }

// NeedsConnection marks a definition without one as a mistake.
func (Kind) NeedsConnection() {}

// Capabilities lists what the tests can receive: the address of a site, and a login with the
// permissions that getting a token of it takes.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.KeyValue, offer.VisitsSite, offer.Principal, offer.TestLogin}
}

// CreatesRoles marks the module as one that creates an IAM role: the one that gets the token.
func (Kind) CreatesRoles() {}

// RoleForKinds is what a definition has to connect to for that role. Without a login there is
// nothing to do in AWS, and so no role.
func (Kind) RoleForKinds() []string { return []string{externaluserpool.Name, poolKind} }

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return deploytests.Kind{}.NameInputs() }

// NameNeeds is the role.
func (Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	return deploytests.Kind{}.NameNeeds(attrs, env)
}

// CheckLinks refuses a login with no site to use it on, and more than one login: the stand-in for the
// login pages gives everyone the same token.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	logins := 0
	for _, l := range links {
		if isPool(l.Kind) {
			logins++
		}
	}
	switch {
	case logins == len(links):
		return &schema.FieldError{Code: diag.CodeConnectionMissing, Field: "connections",
			Summary: "the connections name a login and no site to use it on, so there is nothing to open",
			Hint:    "connect to a " + siteKind + " too, as in site: [{}]"}
	case logins > 1:
		return &schema.FieldError{Code: diag.CodeConnectionMultiple, Field: "connections." + links[slices.IndexFunc(links, func(l emit.Connected) bool { return isPool(l.Kind) })].Target,
			Summary: "the connections name more than one login, and these tests can use one",
			Hint:    "keep one, and write another " + Name + " for each of the others"}
	}
	return nil
}

// CheckReceived finds nothing wrong: there is no limit on what tests can get.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// loginKey is where browser-tests.sh finds how to log in.
const loginKey = "RDK_LOGIN"

// DeliveredKey names a value as the environment variable that the tests get it in. The name of the
// site is not in it, so that rdk's own files can read RDK_SITE_URL, and so that the resolver refuses
// a second site: "/" in a test is a page of the one. It is the same for a login, and only
// browser-tests.sh gets that one.
func (Kind) DeliveredKey(_, key string) string {
	if strings.HasPrefix(key, userpool.LoginValue("")) {
		return loginKey
	}
	return "RDK_" + strings.ToUpper(key)
}

// CheckKey takes every key, as each has its prefix.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs maps received effects to the module's values, and with a login, to what its role
// needs. Which repository that trusts is the deployment's data, as for deploy-tests.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	in, err := deploytests.Kind{}.ConnectionInputs(effects)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", Name, err)
	}
	if statements, _ := in["policy_statements"].([]map[string]any); len(statements) == 0 {
		return map[string]any{"values": in["values"]}, nil
	}
	call, err := deploytests.Kind{}.ModuleCall(nil)
	maps.Copy(in, call)
	return in, err
}

// Generate gives the project what runs the tests, with the settings of the tools that check them,
// and seeds the first test. With a login it also gives what gets a token, and seeds a test for that.
func (Kind) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	files, err := fs.ReadDir(runtimeFS, "runtime")
	if err != nil {
		return err
	}
	for _, f := range files {
		content, err := runtimeFS.ReadFile("runtime/" + f.Name())
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(Dir, f.Name()), content); err != nil {
			return err
		}
	}
	if err := typescript.ShareCheckSettings(out); err != nil {
		return err
	}
	site, login, scopes := "", "", ""
	for _, l := range ctx.Connected {
		switch l.Kind {
		case poolKind:
			login = userpool.TestLogin(l.Settings) + " of " + l.Target
			scopes = "Whatever the app asks for, the token has these scopes: " + strings.Join(userpool.TestLoginScopes(l.Attrs, l.Settings), ", ") + "."
		case externaluserpool.Name:
			login = userpool.TestLogin(l.Settings) + " of " + l.Target
			project, _ := l.Attrs["project"].(string)
			scopes = "Whatever the app asks for, the token has the scopes that the project " + project + " gives the login."
		default:
			site = l.Target
		}
	}
	name, _ := attrs["name"].(string)
	fill := strings.NewReplacer("@SITE@", site, "@LOGIN@", login, "@SCOPES@", scopes)
	if err := out.Seed(path.Join(Dir, name, opensSeed.File), []byte(fill.Replace(string(opens)))); err != nil || login == "" {
		return err
	}
	if err := shareLogin(out); err != nil {
		return err
	}
	return out.Seed(path.Join(Dir, name, logsInSeed.File), []byte(fill.Replace(string(logsIn))))
}

// Playwright is the version of it that projects get, which the browser's image has to be for.
func Playwright() (string, error) {
	raw, err := runtimeFS.ReadFile("runtime/package.json")
	if err != nil {
		return "", err
	}
	var doc struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	err = json.Unmarshal(raw, &doc)
	return doc.Dependencies["@playwright/test"], err
}

// DataHandled says that what the tests see is on GitHub's machines. They only call others, which say their own TLS.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{Worldwide: deploytests.OnGitHub}}, OldestTLS: schema.TLSNoWayIn, AtRest: schema.AtRestNothing}
}
