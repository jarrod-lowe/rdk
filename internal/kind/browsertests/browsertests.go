// Package browsertests is the browser-tests resource kind: tests in TypeScript that the pipeline
// runs in a real browser against each environment after it has deployed it (DD-63). It brings
// Playwright and what the tests import, and once, a file with a working test. The pipeline's part is
// in package pipeline.
package browsertests

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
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

const (
	// Name is the kind's name.
	Name = "browser-tests"
	// Dir is where the user's tests are, a directory for each definition, and where rdk's part of
	// them is in rdk-managed/.
	Dir = "browser-tests"
	// OpensFile is the file that rdk writes once for a definition, and OpensTest the test in it.
	OpensFile = "opens.spec.ts"
	OpensTest = "the page opens"
)

// Kind is the browser-tests resource kind.
type Kind struct {
	module fs.FS
}

// New returns the browser-tests kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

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
			"`connections:` to one cdn names the site that they open. " +
			"They run in a container that reaches only the site, and the addresses in settings_allowed_addresses of its app. rdk writes a test that opens the page to browser-tests/<name>/, once, and it is yours from then on.",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: 32,
				Description: "Resource name, at most 32 characters; it is the directory browser-tests/<name>/ and the Terraform module label always.",
				Example:     "pages"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What these tests check, at most 256 characters; feeds generated documentation.",
				Example:     "Checks that the app opens after each deploy"},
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
			bucket, _ := l.Attrs[cdn.BucketField].(string)
			return bucket
		}
	}
	return ""
}

const siteKind = "cdn"

// TargetKinds is what the tests can connect to: the site.
func (Kind) TargetKinds() []string { return []string{siteKind} }

// Capabilities lists what the tests can receive: the address of a site. They have no role.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.KeyValue, offer.OpensSite}
}

// CheckReceived finds nothing wrong: there is no limit on what tests can get.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// DeliveredKey names a value as the environment variable that the tests get it in. The name of the
// site is not in it, so that rdk's own files can read RDK_SITE_URL, and so that the resolver refuses
// a second site: "/" in a test is a page of the one.
func (Kind) DeliveredKey(_, key string) string { return "RDK_" + strings.ToUpper(key) }

// CheckKey takes every key, as each has its prefix.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs maps received effects to the module's values.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	values := map[string]string{}
	for _, r := range effects {
		kv, ok := r.Pair()
		if !ok {
			return nil, fmt.Errorf("browser-tests: %q gives something that tests cannot have", r.Source())
		}
		values[kv.Key] = kv.Value
	}
	return map[string]any{"values": values}, nil
}

// Generate gives the project what runs the tests, with the settings of the tools that check them,
// and seeds the first test.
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
	site := ""
	for _, l := range ctx.Connected {
		site = l.Target
	}
	name, _ := attrs["name"].(string)
	return out.Seed(path.Join(Dir, name, OpensFile), bytes.ReplaceAll(opens, []byte("@SITE@"), []byte(site)))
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
