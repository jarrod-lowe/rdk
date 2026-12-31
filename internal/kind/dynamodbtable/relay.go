package dynamodbtable

import (
	"bytes"
	"embed"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// The relay (relay/) is a Go module of its own in the project, the same in every one, so that a project
// with no Go code needs no go.mod for it, and one with some has nothing new in its own. Each table's
// settings are beside it, as data. The build program makes a zip of the two for each table.

//go:embed relay/main.go relay/rows/*.go relay/sending/*.go
var relayFS embed.FS

const (
	// RelayDir is where the relay is in rdk-managed/.
	RelayDir = "table-relay"
	// relayTables is where the settings are in it. The build program knows both names.
	relayTables = "tables"
	// relayModule is the path of its module. Nothing can download it.
	relayModule = "rdk.invalid/table-relay"
	relayHere   = "github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/"
)

// relayDirect is what its code imports, and relayIndirect what that needs. go mod tidy makes the same of
// them, which a test checks.
var (
	relayDirect = []string{
		"github.com/aws/aws-lambda-go",
		"github.com/aws/aws-sdk-go-v2",
		"github.com/aws/aws-sdk-go-v2/service/eventbridgev2",
		"github.com/aws/aws-sdk-go-v2/service/sqs",
		"github.com/aws/smithy-go",
	}
	relayIndirect = []string{
		"github.com/aws/aws-sdk-go-v2/internal/configsources",
		"github.com/aws/aws-sdk-go-v2/internal/endpoints/v2",
	}
)

// relayTestSums are the lines of its go.sum for what the tests of aws-lambda-go need. Nothing of rdk's
// uses them at these versions, so rdk's own go.sum doesn't have them all. go mod tidy wants them, and the
// pipeline of a project with Go code of its own asks go mod tidy about every module. If the test of the
// relay's module fails after an upgrade, it shows the new lines.
const relayTestSums = `github.com/davecgh/go-spew v1.1.1 h1:vj9j/u1bqnvCEfJOwUhtlOARqs3+rkHYY13jYWTU97c=
github.com/davecgh/go-spew v1.1.1/go.mod h1:J7Y8YcW2NihsgmVo/mv3lAwl/skON4iLHjSsI+c5H38=
github.com/pmezard/go-difflib v1.0.0 h1:4DBwDE0NGyQoBHbLQYPwSUPoCMWR5BEzIk/f1lZbAQM=
github.com/pmezard/go-difflib v1.0.0/go.mod h1:iKH77koFhYxTK1pcRnkKkqfTogsbg7gZNVY4sRDYZ/4=
github.com/stretchr/testify v1.7.2 h1:4jaiDzPyXQvSd7D0EjG45355tLlV3VOECpq10pLC+8s=
github.com/stretchr/testify v1.7.2/go.mod h1:R6va5+xMeoiuVRoj+gSkQ7d3FALtqAAGI1FQKckRals=
gopkg.in/yaml.v3 v3.0.1 h1:fxVm/GzAzEWqLHuvctI91KS9hhNmmWOoWu0XTYJS7CA=
gopkg.in/yaml.v3 v3.0.1/go.mod h1:K4uyk7z7BCEPqu6E+C64Yfv1cQ7kz7rIZviUmN+EgEM=
`

// OwnGoModule marks the code that the kind makes as a module of its own.
func (Kind) OwnGoModule() {}

// Generate emits the relay, the table's settings for it, and the program that builds it, if the table
// sends events. It implements kind.CodeGen.
func (k Kind) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	sent := k.SentEvents(attrs)
	if len(sent) == 0 {
		return nil
	}
	if err := shareRelay(out); err != nil {
		return err
	}
	if err := lambda.ShareBuild(ctx, out); err != nil {
		return err
	}
	name, _ := attrs["name"].(string)
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(relaySettings(attrs, sent)); err != nil {
		return err
	}
	return out.Managed(path.Join(RelayDir, relayTables, name+".json"), b.Bytes())
}

func shareRelay(out emit.Emitter) error {
	for _, dir := range []string{"relay", "relay/rows", "relay/sending"} {
		entries, err := relayFS.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasSuffix(e.Name(), "_test.go") { // rdk's own to run
				continue
			}
			file := path.Join(dir, e.Name())
			source, err := relayFS.ReadFile(file)
			if err != nil {
				return err
			}
			source = bytes.ReplaceAll(source, []byte(relayHere), []byte(relayModule+"/"))
			if err := out.Shared(path.Join(RelayDir, strings.TrimPrefix(file, "relay/")), source); err != nil {
				return err
			}
		}
	}
	goMod, goSum := ownmod.Module(relayModule, relayDirect, relayIndirect)
	if err := out.Shared(path.Join(RelayDir, "go.mod"), goMod); err != nil {
		return err
	}
	sums := slices.Sorted(strings.Lines(string(goSum) + relayTestSums))
	return out.Shared(path.Join(RelayDir, "go.sum"), []byte(strings.Join(sums, "")))
}
