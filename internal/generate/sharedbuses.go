package generate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/publishedaddresses"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/sharedbus"
)

// sharedBuses is the buses whose events roles outside the project may subscribe to (DD-91), sorted by name.
func sharedBuses(defs []parse.Definition) []parse.Definition {
	out := slices.DeleteFunc(slices.Clone(defs), func(d parse.Definition) bool { return len(sharedbus.Of(d)) == 0 })
	slices.SortFunc(out, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// subscribePolicies is the policy of each shared bus in one environment, for the settings in its variables file.
func subscribePolicies(defs []parse.Definition, env naming.Environment) (map[string]map[string]any, error) {
	out := map[string]map[string]any{}
	for _, d := range sharedBuses(defs) {
		policy, ok := sharedbus.Policy(projectOf(defs), env.Name, env.Type, sharedbus.Of(d))
		if !ok {
			return nil, fmt.Errorf("%s: internal error: the policy of %q is too long", d.File, d.Name)
		}
		out[d.Name] = map[string]any{kind.InputSubscribePolicy: policy}
	}
	return out, nil
}

// sharingInputs is the input of a shared bus's module with its policy.
func sharingInputs(d parse.Definition) map[string]any {
	if len(sharedbus.Of(d)) == 0 {
		return nil
	}
	return map[string]any{kind.InputSubscribePolicy: fmt.Sprintf("${var.settings[%q][%q]}", d.Name, kind.InputSubscribePolicy)}
}

// vendorSharing adds the parts of modules that only a project with a shared bus has: of the buses, of the keys if such a bus
// has one, and the module that publishes addresses, which the project may have no definition for.
func vendorSharing(defs []parse.Definition, set *repofs.FileSet) error {
	buses := sharedBuses(defs)
	if len(buses) == 0 {
		return nil
	}
	k, _ := kind.Lookup(buses[0].Kind)
	if err := vendorModule(k.Name(), k.(kind.EventSharer).SharingFS(), set); err != nil {
		return err
	}
	if slices.ContainsFunc(buses, func(d parse.Definition) bool { return encryptionkey.Of(d.Attrs) != "" }) {
		if err := vendorModule(encryptionkey.Name, encryptionkey.New().SharingFS(), set); err != nil {
			return err
		}
	}
	addresses := publishedaddresses.New()
	if slices.ContainsFunc(defs, func(d parse.Definition) bool { return d.Kind == addresses.Name() }) {
		return nil // it is there
	}
	return vendorModule(addresses.Name(), addresses.ModuleFS(), set)
}

// eventsFileVersion goes up when what reads the file would take it wrongly. A new field does not raise it.
const eventsFileVersion = 1

// eventsFile is what a bus shares, for the repositories of other projects: not who may have it, nor where it is.
type eventsFile struct {
	Version int                    `json:"version"`
	Project string                 `json:"project"`
	Bus     string                 `json:"bus"`
	Events  map[string]sharedEvent `json:"events"`
	// Defs is the schemas of the events and all that they refer to, by their names. They are JSON Schema 2020-12.
	Defs map[string]json.RawMessage `json:"$defs,omitempty"`
}

type sharedEvent struct {
	DataClassification string `json:"data_classification,omitempty"`
	eventPart
	Schema *schemaRef `json:"schema,omitempty"`
}

// schemaRef leads to the event's schema in Defs. It is never written out here, so that its name is always in the file: a listener
// names its type in Go after it.
type schemaRef struct {
	Ref string `json:"$ref"`
}

// eventPart is the names of the fields of an event, or of a part of one. One with neither is a value, or something that rdk
// does not know the inside of.
type eventPart struct {
	Fields map[string]eventPart `json:"fields,omitempty"`
	// Items is what is in a list, each time it is something else.
	Items []eventPart `json:"items,omitempty"`
}

func partOf(s rows.Shape) eventPart {
	var out eventPart
	for name, inner := range s.Fields {
		if out.Fields == nil {
			out.Fields = map[string]eventPart{}
		}
		out.Fields[name] = partOf(inner)
	}
	for _, item := range s.Items {
		p := partOf(item)
		if !slices.ContainsFunc(out.Items, func(o eventPart) bool { return fmt.Sprint(o) == fmt.Sprint(p) }) {
			out.Items = append(out.Items, p)
		}
	}
	return out
}

// addEventsFiles adds events/<bus>.json for each shared bus.
func addEventsFiles(defs []parse.Definition, ctx Context, set *repofs.FileSet) error {
	on := connect.EventsOn(defs, kind.Lookup)
	for _, d := range sharedBuses(defs) {
		file := eventsFile{Version: eventsFileVersion, Project: projectOf(defs), Bus: d.Name, Events: map[string]sharedEvent{}}
		var schemas []string
		for _, p := range sharedbus.Of(d) {
			for _, name := range p.Events {
				i := slices.IndexFunc(on[d.Name], func(e connect.SentEvent) bool { return e.Name == name })
				if i < 0 {
					return fmt.Errorf("%s: internal error: %q shares the event %q, which nothing sends", d.File, d.Name, name)
				}
				e := sharedEvent{DataClassification: sharedbus.Class(d, name), eventPart: partOf(on[d.Name][i].Shape)}
				if s := on[d.Name][i].Schema; s != "" {
					e.Schema = &schemaRef{"#/$defs/" + s}
					schemas = append(schemas, s)
				}
				file.Events[name] = e
			}
		}
		if len(schemas) > 0 {
			var err error
			if file.Defs, err = ctx.Bundled(schemas); err != nil {
				return err
			}
		}
		if err := set.JSON(repofs.Managed("events/"+d.Name+".json"), file); err != nil {
			return err
		}
	}
	return nil
}

const sharedBusesText = `
## Events for other projects

Roles outside this project may subscribe to these events, in the same AWS account and Region. That is leave to subscribe:
nothing is sent to anyone until their own project makes a subscriber. This project isn't told who has one.

`

const sharedBusesRules = `
AWS enforces it with a policy on the bus, when someone makes a subscriber or changes its filter. It refuses a role from outside
unless the role fits all of one of the descriptions, and the filter names events, and only events that the role may have. AWS
doesn't look again at a subscriber that is there, so to take leave away from someone, have their subscriber deleted too.

- A ` + "`*`" + ` in a path or a name stands for any characters, also for a ` + "`/`" + `. A path is also for the paths under it.
- The files ` + "`events/<bus>.json`" + ` beside this one have the name, the fields and the data classification of each of these events, for the
  people who write the other project. An event that has a schema has it there too, as JSON Schema 2020-12: its ` + "`schema`" + `
  leads to ` + "`$defs`" + ` at the top of the same file, and so does every other ` + "`$ref`" + `.
- A project that renames an event or a field breaks those who listen, and no alarm here tells. Look at the changes of that
  file in each pull request.

### Listen from a project without rdk

It makes its own subscriber, with any tool. It needs the ARN of the bus, a role that fits, permissions of its own for that
role, and a filter that names the events. If the bus has an encryption key of its own, the role needs ` + "`kms:Decrypt`" + ` with that key
too. This is in Terraform, for queues and a role for the delivery that are there already:

`

const sharedBusesAdministrators = `
What happens to events that are not delivered is that project's to set up. AWS lets one subscriber of a bus be made or deleted
at a time, so if it says that the bus is being modified, try again.

### Administrators

To send events again that were not delivered, an administrator makes a subscriber whose filter names no event, which the
policy refuses to others. It lets through the roles that IAM Identity Center makes for a permission set whose name ends in
` + "`AdministratorAccess`" + `. AWS can't tell any other administrator apart. With another role, take the policy off the bus first, and
put it back at once. Until then, everyone in the account who may make subscribers can have any event:

` + "```sh" + `
aws eventsv2 get-resource-policy --resource-arn "$bus" --query PolicyDocument --output text >policy.json
aws eventsv2 delete-resource-policy --resource-arn "$bus"
# Make the subscriber, as described above.
aws eventsv2 put-resource-policy --resource-arn "$bus" --policy-document file://policy.json
` + "```" + `
`

func listenerExample(event, address string) string {
	return "```hcl\n" + fmt.Sprintf(`data "aws_ssm_parameter" "bus" {
  name = %q
}

locals {
  bus     = nonsensitive(data.aws_ssm_parameter.bus.value)
  account = join(":", slice(split(":", local.bus), 0, 5)) # arn:aws:events:<region>:<account>
}

# For the role that runs this Terraform, which has to fit one of the descriptions above.
resource "aws_iam_role_policy" "subscribes" {
  role = "<that role>"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = ["events:CreateSubscriber", "events:UpdateSubscriber"]
        Resource = [local.bus, "${local.account}:subscriber/my-queue/*"]
      },
      {
        Effect   = "Allow"
        Action   = ["events:DeleteSubscriber", "events:DescribeSubscriber", "events:ListTagsForResource", "events:TagResource", "events:UntagResource"]
        Resource = "${local.account}:subscriber/my-queue/*"
      },
      { Effect = "Allow", Action = "iam:PassRole", Resource = aws_iam_role.delivers.arn },
      # The Cloud Control API makes the subscriber, with this role's own permissions.
      { Effect = "Allow", Action = ["cloudformation:*Resource", "cloudformation:GetResourceRequestStatus"], Resource = "*" },
    ]
  })
}

resource "aws_cloudcontrolapi_resource" "subscriber" {
  type_name = "AWS::EventsV2::Subscriber"
  desired_state = jsonencode({
    Name             = "my-queue"
    EventBusArn      = local.bus
    Type             = "UNORDERED"
    StartingPosition = "LATEST"
    # The policy of the bus refuses a filter that names no event.
    FilterConfiguration = { Filters = [{ Scope = "METADATA", Pattern = jsonencode({ %s = [%q] }) }] }
    InvokeConfiguration = {
      TargetArn = aws_sqs_queue.mine.arn
      RoleArn   = aws_iam_role.delivers.arn # events.amazonaws.com may assume it, and it may sqs:SendMessage
    }
    OnFailureConfiguration = { Arn = aws_sqs_queue.undelivered.arn }
  })
  depends_on = [aws_iam_role_policy.subscribes]
}
`, address, events.NameAttribute, event) + "```\n"
}

// sharedBusesSection says what the project shares, and how others can have it.
func sharedBusesSection(defs []parse.Definition, envs []naming.Environment, names naming.Table) string {
	buses := sharedBuses(defs)
	if len(buses) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(sharedBusesText)
	for _, d := range buses {
		for _, p := range sharedbus.Of(d) {
			b.WriteString(fmt.Sprintf("- %s on %s, for roles with %s\n", codeSpans(p.Events), codeSpan(d.Name), rolesText(p)))
		}
	}
	b.WriteString(sharedBusesRules)
	first := buses[0]
	address := "<the address of the bus>"
	if len(envs) > 0 {
		if name, ok := names.Get(envs[0].Name, first.Name, offer.AddressInput(first.Name, kind.ValueShared)); ok {
			address = name
		}
	}
	b.WriteString(listenerExample(sharedbus.Of(first)[0].Events[0], address))
	b.WriteString(sharedBusesAdministrators)
	return b.String()
}

func rolesText(p events.Permission) string {
	var out []string
	for _, g := range p.Roles {
		lists := g.Lists()
		var parts []string
		for _, field := range slices.Sorted(maps.Keys(lists)) {
			what := strings.TrimPrefix(field, g.Field+".")
			if tag, ok := strings.CutPrefix(what, "tags."); ok {
				what = "the tag " + codeSpan(tag)
			} else {
				what = "the " + what
			}
			parts = append(parts, what+" "+valuesText(lists[field]))
		}
		out = append(out, strings.Join(parts, " and "))
	}
	return strings.Join(out, "; or ")
}

func valuesText(values schema.ByType) string {
	types := slices.SortedFunc(maps.Keys(values), func(a, b string) int {
		return cmp.Or(cmp.Compare(boolInt(a == schema.DefaultType), boolInt(b == schema.DefaultType)), strings.Compare(a, b))
	})
	var out []string
	for _, typ := range types {
		list, _ := values[typ].([]string)
		var each []string
		for _, v := range list {
			each = append(each, codeSpan(v))
		}
		text := strings.Join(each, " or ")
		switch {
		case typ != schema.DefaultType:
			text += " in " + typ
		case len(types) > 1:
			text += " elsewhere"
		}
		out = append(out, text)
	}
	return strings.Join(out, ", ")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
