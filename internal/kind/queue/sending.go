package queue

import (
	"embed"
	"fmt"
	"go/token"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a function gets that sends to queues, and whose connections name the schemas of the messages (DD-89): a client for
// each queue, with a method for each schema. It implements kind.SomeCodeForConsumer.

// sendFS holds the source of the runtime for that, which is shipped as runtimeFS is, and only to projects that need it.
//
//go:embed sendruntime/*.go
var sendFS embed.FS

const (
	sendSource = "sendruntime"
	// senderDir is where that runtime goes, below rdk-managed/, and sendPackage has a function's clients, below its main, as
	// its limits are.
	senderDir   = "sender"
	sendPackage = "send"
)

// HasCodeForConsumer says whether a connection with these settings gives the function a client: if it names schemas.
func (Kind) HasCodeForConsumer(settings map[string]any) bool {
	switch named := settings[schema.SchemasField].(type) {
	case []any: // as the author wrote it
		return len(named) > 0
	case []string:
		return len(named) > 0
	}
	return false
}

// ConsumerGoRequires lists the modules that the code imports, at the versions of rdk's own go.mod.
func (Kind) ConsumerGoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range []string{"github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/service/sqs"} {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// sentData is one schema of the messages for the template.
type sentData struct {
	Schema, Method string
	Type           schema.TypeRef
}

// clientData is one queue that a function sends to, for the template.
type clientData struct {
	Function, Queue, Description, Package, Prefix string
	// The import paths of the runtime, and of the runtime of limits, which is empty for a function without them.
	Runtime, Limits string
	managed         string
	Messages        []sentData
}

// Schemas is the imports of the messages' types.
func (c clientData) Schemas() []string {
	var types []schema.TypeRef
	for _, m := range c.Messages {
		types = append(types, m.Type)
	}
	return schema.SchemaImports(c.managed, types...)
}

// GenerateForConsumer makes a client for each queue that the function sends messages of the project's schemas to.
func (k Kind) GenerateForConsumer(function string, targets []emit.Connected, ctx emit.Context, out emit.Emitter) error {
	var clients []*clientData
	for _, t := range targets {
		if !k.HasCodeForConsumer(t.Settings) {
			continue
		}
		if ctx.ModulePath == "" {
			return fmt.Errorf("queue: no Go module path to generate imports from")
		}
		i := slices.IndexFunc(clients, func(c *clientData) bool { return c.Queue == t.Target })
		if i < 0 {
			managed := path.Join(ctx.ModulePath, "rdk-managed")
			description, _ := t.Attrs["description"].(string)
			c := &clientData{Function: function, Queue: t.Target, Description: strings.Join(strings.Fields(description), " "),
				Prefix:  strings.TrimSuffix(lambda.New().DeliveredKey(t.Target, urlKey), "_QUEUE_URL"),
				Runtime: path.Join(managed, senderDir), managed: managed}
			if ctx.Limited[function] {
				c.Limits = path.Join(managed, "lambdalimits")
			}
			i, clients = len(clients), append(clients, c)
		}
		named, _ := t.Settings[schema.SchemasField].([]string)
		for _, s := range named {
			if !slices.ContainsFunc(clients[i].Messages, func(m sentData) bool { return m.Schema == s }) {
				clients[i].Messages = append(clients[i].Messages, sentData{s, schema.SchemaGoName(s), schema.TypeRef{Schema: s}})
			}
		}
	}
	if len(clients) == 0 {
		return nil
	}
	b, err := sendFS.ReadFile(path.Join(sendSource, "sender.go"))
	if err != nil {
		return err
	}
	if err := out.Shared(path.Join(senderDir, "sender.go"), b); err != nil {
		return err
	}
	for _, c := range clients {
		var dir string
		dir, c.Package = clientPackage(c.Queue)
		b, err := render("client.go.tmpl", c)
		if err != nil {
			return err
		}
		if err := out.Managed(path.Join("lambda", function, sendPackage, dir, "client.go"), b); err != nil {
			return err
		}
	}
	return nil
}

// clientPackage is the directory and the name of the package for a queue. Both are the queue's name, but for one that Go
// takes for something else: such a queue may have messages already, which a new name would leave behind. No queue has a _
// in its name, so the directory is not that of another one.
func clientPackage(queue string) (dir, name string) {
	dir, name = queue, strings.ReplaceAll(queue, "-", "")
	if token.IsKeyword(name) || slices.Contains([]string{"main", "init", "internal", "vendor"}, name) {
		return dir + "_queue", name + "queue"
	}
	return dir, name
}
