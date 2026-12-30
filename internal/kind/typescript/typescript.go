// Package typescript is the typescript kind: a static web app that is compiled once, from
// exactly the packages in its lock file (DD-52). It makes nothing in AWS, and can name a bucket
// that the pipeline publishes the app to (DD-59). It gives the project rdk's settings for the
// tools, and once, a small app that works. The scripts that check, test, build and publish the
// apps are in package pipeline.
package typescript

import (
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// toolsFS is what is the same for every project: the packages that rdk tests and builds with,
// at exact versions, and the settings of all the tools.
//
//go:embed tools
var toolsFS embed.FS

// starterFS is the first content of an app's directory. It has names that go:embed takes, and
// @NAME@ for the definition's.
//
//go:embed starter
var starterFS embed.FS

const (
	// Name is the kind's name.
	Name = "typescript"
	// Dir is where the user's apps are, a directory for each definition, and where rdk's
	// settings are in rdk-managed/.
	Dir = "typescript"

	// BucketField names the bucket that the app is published to. internal/apply checks that the
	// bucket is for the app alone.
	BucketField = "bucket"
	keepField   = "keep_old_files_days"
	defaultKeep = 30
)

var oneDay, oneYear = 1, 365

// packagePattern is a package of the npm registry at one exact version.
const packagePattern = `^(@[a-z0-9~._-]+/)?[a-z0-9~_-][a-z0-9~._-]*@[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`

// Kind is the typescript kind.
type Kind struct{}

// New returns the typescript kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// CodeChecks lists the checks for the app.
func (Kind) CodeChecks() []codecheck.Name {
	return []codecheck.Name{codecheck.TSLint, codecheck.TSTest, codecheck.TSVuln}
}

// Schema returns the typescript kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "A static web app in TypeScript, in typescript/<name>/, which the pipeline checks, tests and builds once for all environments, from exactly the packages in its lock file. " +
			"The code of packages runs only in a container, with no network and nothing of the computer. " +
			"rdk brings the tools and their settings, and writes a small app that works, once: it is yours from then on.",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: 32,
				Description: "The app's name, at most 32 characters; it is the directory typescript/<name>/, and that of the built files, .rdk/typescript/<name>/.",
				Example:     "web"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What this app is, at most 256 characters; feeds generated documentation.",
				Example:     "The web app"},
			{Name: BucketField, Type: schema.IdentifierType,
				Description: "The s3-bucket that the pipeline publishes the app to, after each deployment of an environment. It has to be for this app alone: everything else in it is deleted in time. Without it the app is only checked and built.",
				Example:     "site-files"},
			{Name: keepField, Type: schema.IntType, Min: &oneDay, Max: &oneYear, Needs: BucketField, OwnDefault: defaultKeep,
				Description: "How many days a file of an older version stays in the bucket, from the deployment that replaced it, 1 to 365. A page that somebody still has open may load it. Default 30.",
				Example:     "7"},
			{Name: "new_packages", Type: schema.ListType,
				Description: "Versions of packages that may be used before they are 7 days old, which is rarely needed. All others are refused until then, as most bad versions are found within days. When a version is old enough, the check ts-vuln says that its entry can go.",
				Example:     "[{package: react@19.2.9, reason: Fixes a security hole}]",
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One version of one package, and why it cannot wait.",
					Example:     "{package: react@19.2.9, reason: Fixes a security hole}",
					Fields: []schema.Field{
						{Name: "package", Type: schema.StringType, Required: true, MaxLen: 256,
							Pattern: packagePattern, PatternHint: "a package of the npm registry and one exact version, such as react@19.2.9",
							Description: "The package and its exact version.",
							Example:     "react@19.2.9"},
						{Name: "reason", Type: schema.StringType, Required: true, MaxLen: 256,
							Description: "Why it cannot wait, at most 256 characters.",
							Example:     "Fixes a security hole"},
					}}},
		},
	}
}

// TypeScriptApp is what the pipeline needs to know of a definition.
func (Kind) TypeScriptApp(attrs map[string]any) codecheck.TypeScriptApp {
	name, _ := attrs["name"].(string)
	app := codecheck.TypeScriptApp{Name: name}
	list, _ := attrs["new_packages"].([]map[string]any)
	for _, p := range list {
		version, _ := p["package"].(string)
		app.NewPackages = append(app.NewPackages, version)
	}
	return app
}

// References is the bucket. Its real name differs between environments, so the pipeline looks it
// up when it publishes, as the Terraform does.
func (Kind) References(attrs map[string]any) []offer.Reference {
	bucket, ok := attrs[BucketField].(string)
	if !ok {
		return nil
	}
	return []offer.Reference{{Field: BucketField, Resource: bucket, Output: "name", Kind: "s3-bucket", Purpose: "for the pipeline to publish the app there"}}
}

// PublishedApp is what the pipeline needs to publish the app of a definition with a bucket.
func (Kind) PublishedApp(attrs map[string]any) (schema.PublishedApp, bool) {
	name, _ := attrs["name"].(string)
	bucket, ok := attrs[BucketField].(string)
	keep, given := attrs[keepField].(int)
	if !given {
		keep = defaultKeep
	}
	return schema.PublishedApp{Name: name, Bucket: bucket, KeepOldFilesDays: keep}, ok
}

// Generate gives the project rdk's settings, and seeds the app: the whole directory or nothing,
// as somebody who has no app.ts any more does not want it back.
func (Kind) Generate(attrs map[string]any, _ emit.Context, out emit.Emitter) error {
	if err := each(toolsFS, "tools", func(name string, content []byte) error {
		return out.Shared(path.Join(Dir, name), content)
	}); err != nil {
		return err
	}
	app, _ := attrs["name"].(string)
	files := map[string][]byte{}
	if err := each(starterFS, "starter", func(name string, content []byte) error {
		if name == "gitignore" {
			name = ".gitignore" // git would read it here too
		}
		files[name] = bytes.ReplaceAll(content, []byte("@NAME@"), []byte(app))
		return nil
	}); err != nil {
		return err
	}
	return out.SeedDir(path.Join(Dir, app), files)
}

func each(files embed.FS, root string, do func(name string, content []byte) error) error {
	return fs.WalkDir(files, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		return do(strings.TrimPrefix(p, root+"/"), content)
	})
}

// Tools is the names of the packages that rdk brings, which no app lists itself, with their
// versions.
func Tools() (map[string]string, error) {
	raw, err := toolsFS.ReadFile("tools/package.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	err = json.Unmarshal(raw, &doc)
	return doc.Dependencies, err
}
