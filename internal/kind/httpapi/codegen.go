package httpapi

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// runtimeDir is where apigen's runtime goes, below rdk-managed/.
const runtimeDir = "httpapi"

// publishedDir is where the document that each API publishes goes, below rdk-managed/, for
// another project to read there.
const publishedDir = "openapi"

// limitsFrom is where a function's limits can take a value from, by how its callers are
// checked: a role has no token, and a login has no role. A path is what the caller asks for, and
// not who they are, so it is only for roles, which may make the call for any value (DD-51). An open
// call has nobody, so its function has no limits.
var limitsFrom = map[openapi.AuthCheck][]string{openapi.AuthIAM: {"caller", "path"}, openapi.AuthToken: {"token"}}

// packageOf is where the code for one function's calls goes, below rdk-managed/.
func packageOf(function string) string { return path.Join(apigen.PackageName, function) }

// checkTypes finds what stops apigen, for all the document's functions. Where the code goes,
// and what a token has for a scope, make no difference to that.
func checkTypes(doc *openapi.Document) (openapi.Problems, error) {
	var all openapi.Problems
	for _, function := range doc.Functions() {
		_, err := apigen.Package(doc, function, apigen.Options{Runtime: "m/httpapi", API: "m/api", Schemas: "m/schemas", Handler: "handler",
			Scope: func(_, scope string) string { return scope }})
		var problems openapi.Problems
		if errors.As(err, &problems) {
			all = append(all, problems...) // two functions can use one wrong schema
		} else if err != nil {
			return nil, err
		}
	}
	return all.Sorted(), nil
}

// CallGoRequires lists the modules that the code needs, at the versions of rdk's own go.mod.
func (Kind) CallGoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range apigen.GoRequires {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// GenerateCalls makes the Go code for one function that a document names: its types, checks
// and dispatcher, and once, a file for each call in the user's own package. For one function of
// each API it also writes the document that the API publishes, where another project can read it.
// The type Handler and the function's main are the lambda kind's.
func (Kind) GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error {
	if len(callers) != 1 {
		return fmt.Errorf("http-api: %d APIs call the function %q, and it can belong to one", len(callers), function)
	}
	doc, err := documentOf(callers[0])
	if err != nil {
		return err
	}
	if ctx.ModulePath == "" {
		return errors.New("http-api: no Go module path to generate imports from")
	}
	runtime, err := apigen.Runtime()
	if err != nil {
		return err
	}
	for _, f := range runtime {
		if err := out.Shared(path.Join(runtimeDir, f.Name), f.Content); err != nil {
			return err
		}
	}
	managed := func(dir string) string { return path.Join(ctx.ModulePath, "rdk-managed", dir) }
	o := apigen.Options{Runtime: managed(runtimeDir), API: managed(packageOf(function)), Schemas: managed(apigen.SharedPackage), Handler: strings.ReplaceAll(function, "-", ""),
		Scope: func(pool, scope string) string { return ctx.TokenScopes[pool][scope] }}
	if ctx.Limited[function] {
		o.Limits, o.LimitsRuntime = managed("lambda/"+function+"/limits"), managed("lambdalimits")
	}
	files, err := apigen.Package(doc, function, o)
	if err != nil {
		return fmt.Errorf("http-api: %w", err)
	}
	for _, f := range files {
		if err := out.Managed(path.Join(packageOf(function), f.Name), f.Content); err != nil {
			return err
		}
	}
	if function == doc.PublishedBy {
		name, _ := callers[0]["name"].(string)
		if name == "" {
			return errors.New("http-api: the API has no name to publish its document by")
		}
		if err := out.Managed(path.Join(publishedDir, name+".json"), doc.Published); err != nil {
			return err
		}
	}
	if files, err = apigen.Seeds(doc, function, o); err != nil {
		return fmt.Errorf("http-api: %w", err)
	}
	for _, f := range files {
		if err := out.Seed(path.Join("handlers", function, f.Name), f.Content); err != nil {
			return err
		}
	}
	return nil
}
