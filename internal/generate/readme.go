package generate

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// connectionsSection is the README's "Connections" section for the graph, or
// the empty string when there are no connections. It reads the graph only, so
// it answers "what shapes this resource's IAM?" from the same data that drives
// the generated Terraform. Items are sub-bullets rather than long lines so the
// output stays readable and passes markdownlint.
func connectionsSection(g connect.Graph) string {
	nodes := g.Nodes()
	if len(nodes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Connections\n")
	for _, n := range nodes {
		b.WriteString(fmt.Sprintf("\n### %s (%s)\n", n.Name, n.Kind))
		if len(n.Out)+len(n.Records) > 0 {
			b.WriteString("\nConnects to:\n\n")
			for _, l := range n.Out {
				b.WriteString(fmt.Sprintf("- %s (%s)\n", l.Target, l.TargetKind))
				writeSettings(&b, l.Settings)
				var keys []string
				for _, r := range l.Rendered {
					if p, ok := r.Pair(); ok {
						keys = append(keys, codeSpan(p.Key))
					}
				}
				sort.Strings(keys)
				if len(keys) > 0 {
					b.WriteString(fmt.Sprintf("  - Receives: %s\n", strings.Join(keys, ", ")))
				}
				if l.Edge.Data == offer.DataNotSaid { // a module's profile, in its author's words
					b.WriteString("  - For: " + escapeNewlines(escapeMarkdown(l.Edge.Description)) + "\n")
				}
				writeGrants(&b, l)
			}
			writeRecords(&b, n)
		}
		writeLimits(&b, n)
		if len(n.In) > 0 {
			b.WriteString("\nConnected from:\n\n")
			for _, in := range n.In {
				b.WriteString(fmt.Sprintf("- %s (%s)\n", in.Consumer, in.ConsumerKind))
				writeSettings(&b, in.Settings)
			}
		}
		writeReferences(&b, n)
		writePublished(&b, n)
	}
	return b.String()
}

// writeRecords says which policy holds for the log and the traces of a definition, which it connects to without a word.
// What the policy comes to is in the list of settings.
func writeRecords(b *strings.Builder, n connect.Node) {
	for _, r := range n.Records {
		which := "the default policy"
		if r.Policy != "" {
			which = "the policy " + codeSpan(r.Policy)
		}
		b.WriteString(fmt.Sprintf("- %s: %s\n", codeSpan(r.To), which))
		if r.Key != "" {
			b.WriteString(fmt.Sprintf("  - Encrypted with: %s\n", codeSpan(r.Key)))
		}
		if r.Class != "" {
			b.WriteString(fmt.Sprintf("  - Data: %s\n", codeSpan(r.Class)))
		}
	}
}

// writeLimits says what one caller may do through the connections above.
func writeLimits(b *strings.Builder, n connect.Node) {
	if len(n.Limits) == 0 {
		return
	}
	b.WriteString("\nLimits. The function's code gets AWS credentials only by these, for the caller of each\n")
	b.WriteString("invocation, and never those of its role, which can do all of the above:\n\n")
	for _, l := range n.Limits {
		b.WriteString(fmt.Sprintf("- %s: %s\n", l.Name, escapeNewlines(escapeMarkdown(l.Description))))
		for _, e := range l.Allow {
			b.WriteString(fmt.Sprintf("  - Allows, on %s: %s\n", e.Target, strings.Join(settingItems(e.Settings), ", ")))
		}
		if len(l.Through) > 0 {
			b.WriteString(fmt.Sprintf("  - Allows, as every limit here does, the use of: %s\n", strings.Join(l.Through, ", ")))
		}
		for _, v := range l.Values {
			b.WriteString(fmt.Sprintf("  - %s is %s\n", codeSpan("${"+v.Name+"}"), limitSource(v)))
		}
	}
}

// limitSource says where a value of the caller comes from.
func limitSource(v offer.LimitValue) string {
	switch v.Source {
	case offer.FromToken:
		return "the claim " + codeSpan(v.Detail) + " of the login token, which the API has checked"
	case offer.FromCaller:
		return "the name of the AWS role that signed the request"
	case offer.FromRows:
		return fmt.Sprintf("an id from the caller's own rows of %s, which are read for each call: what follows %s in the sort key, where the partition key is %s",
			v.Rows.In, codeSpan(v.Rows.Sort), codeSpan(v.Rows.Partition))
	}
	return "the field " + codeSpan(v.Detail) + " of the function's input, as its caller sends it"
}

// writeGrants says which permissions a connection makes that the consumer's kind
// does not already imply: one for an AWS service, and those that are only handed
// to a module of the user's.
func writeGrants(b *strings.Builder, l connect.Link) {
	for _, g := range l.Grants {
		actions := make([]string, len(g.Actions))
		for i, a := range g.Actions {
			actions[i] = codeSpan(a)
		}
		switch {
		case g.Service:
			// The expression without its braces reads as what it refers to.
			source := strings.NewReplacer("${", "", "}", "").Replace(g.For)
			account := ""
			if g.ForAccount {
				account = ", if this deployment's account owns it"
			}
			b.WriteString(fmt.Sprintf("  - Permission, created by rdk: %s may %s, for %s%s\n", codeSpan(g.Holder), strings.Join(actions, ", "), codeSpan(source), account))
		case g.Approved != "":
			who := "Allows"
			if !g.ByRdk {
				who = "Policy statement, for the module to use"
			}
			b.WriteString(fmt.Sprintf("  - %s: %s on %s%s\n", who, strings.Join(actions, ", "), resourceList(g.Resources), withCondition(len(g.Condition) > 0)))
		case !g.ByRdk:
			b.WriteString(fmt.Sprintf("  - Policy statement, for the module to use: %s%s\n", strings.Join(actions, ", "), withCondition(len(g.Condition) > 0)))
		}
	}
}

// resourceList is resources as code. A reference to an output reads as what it refers
// to, without its braces.
func resourceList(resources []string) string {
	var out []string
	for _, r := range resources {
		out = append(out, codeSpan(moduleOutput.ReplaceAllString(r, "$1")))
	}
	return strings.Join(out, " and ")
}

var moduleOutput = regexp.MustCompile(`^\$\{(module\.[^{}]*)\}`)

func withCondition(has bool) string {
	if has {
		return ", with a condition"
	}
	return ""
}

// writeReferences lists the values a resource takes by reference and those taken
// from it. A value says nothing of what it is for, so one that no connection
// explains is marked: a list of what uses what must not look complete when it is
// not.
func writeReferences(b *strings.Builder, n connect.Node) {
	purpose := func(says string, connected bool) string {
		if says != "" {
			return ", " + says
		}
		if connected {
			return ""
		}
		return "; purpose not declared"
	}
	if len(n.Uses) > 0 {
		b.WriteString("\nUses values of:\n\n")
		for _, u := range n.Uses {
			as := ""
			if u.Input != "" {
				as = ", as " + codeSpan("var."+u.Input)
			}
			b.WriteString(fmt.Sprintf("- %s (%s): %s%s%s\n", u.Resource, u.TargetKind, codeSpan(u.Output), as, purpose(u.Purpose, u.Connected)))
		}
	}
	if len(n.UsedBy) > 0 {
		b.WriteString("\nValues used by:\n\n")
		for _, u := range n.UsedBy {
			b.WriteString(fmt.Sprintf("- %s (%s): %s%s\n", u.User, u.UserKind, codeSpan(u.Output), purpose(u.Purpose, u.Connected)))
		}
	}
}

// writePublished lists what a resource publishes for other projects (DD-43), and what others
// publish of it. That is not a use that ends here: another project may depend on the value.
func writePublished(b *strings.Builder, n connect.Node) {
	if len(n.Publishes) > 0 {
		b.WriteString("\nPublishes for other projects:\n\n")
		for _, v := range n.Publishes {
			b.WriteString(fmt.Sprintf("- %s, from %s (%s)\n", codeSpan(offer.AddressInput(v.Address, v.Value)), v.Target, v.TargetKind))
		}
	}
	if len(n.PublishedAs) > 0 {
		b.WriteString("\nPublished for other projects:\n\n")
		for _, v := range n.PublishedAs {
			b.WriteString(fmt.Sprintf("- %s, by %s\n", codeSpan(offer.AddressInput(v.Address, v.Value)), v.Publisher))
		}
	}
}

// userModulesSection lists the modules that are the user's own, with what their
// definitions say of them, and what rdk does and does not do with them. Empty
// when there are none.
func userModulesSection(defs []parse.Definition, asked []perm.Declared, profiles []perm.Profile, graph connect.Graph) string {
	var b strings.Builder
	sorted := slices.Clone(defs)
	slices.SortFunc(sorted, func(x, y parse.Definition) int { return strings.Compare(x.Name, y.Name) })
	for _, d := range sorted {
		u, ok := userModule(d)
		if !ok {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("\n## Your Terraform modules\n\n")
			b.WriteString("These modules are yours. rdk wrote each one's first files, when its directory did\n")
			b.WriteString("not exist, and never changes, adds or deletes a file in it again. The generated\n")
			b.WriteString("Terraform calls each with its inputs, one input for each connection, and `rdk`:\n")
			b.WriteString("the names to use, the environment, and the path and permissions boundary of any\n")
			b.WriteString("IAM role. rdk cannot see what a module creates.\n\n")
			b.WriteString("The deployment role limits what a module can create: only what is named for this\n")
			b.WriteString("project and environment, and tagged for them. Without `permissions` that is only these:\n\n")
			b.WriteString("- Lambda functions, with their permissions and URLs\n")
			b.WriteString("- CloudWatch log groups\n")
			b.WriteString("- S3 buckets, with their settings, such as notifications\n")
			b.WriteString("- S3 vector buckets, but not the indexes in them\n")
			b.WriteString("- DynamoDB tables, with their expiry and point-in-time backups, but no way to copy or restore one\n")
			b.WriteString("- SQS queues, and the event source mappings that give their messages to this environment's\n  functions. A queue can be deleted only while it has the tag `rdk:deletable`, with the value `true`\n")
			b.WriteString("- CloudFront distributions, by their tags alone, with their functions, firewalls (AWS WAF) and origin\n  access controls. A distribution can be deleted only while it has the tag `rdk:deletable`, with the value `true`\n")
			b.WriteString("- Bedrock application inference profiles, by their tags alone\n")
			b.WriteString("- secrets in Secrets Manager. Use `kind: secret`, and never let a module set a value: it would be in\n  Terraform's state. One can be deleted only while it has the tag `rdk:deletable`, with the value `true`,\n  and with AWS's 30 days to restore it\n")
			b.WriteString("- API Gateway HTTP APIs, by their tags alone, with the stage that AWS makes for one that has a\n  `target`. Without a check of the caller, a call is open to everybody\n")
			b.WriteString("- AppSync Events APIs, by their tags alone, with their namespaces and data sources. A data source's\n  name has `_` where the others have `-`\n")
			b.WriteString("- EventBridge's event buses (Custom Event Buses, and not the older kind), with their subscribers. A bus can\n  be deleted only while it has the tag `rdk:deletable`, with the value `true`\n")
			b.WriteString("- EventBridge Scheduler's groups of schedules, with the schedules in them\n")
			b.WriteString("- Step Functions' step functions. One can be deleted only while it has the tag `rdk:deletable`, with the\n  value `true`\n")
			b.WriteString("- IAM roles that Lambda, AppSync, EventBridge, its Scheduler or Step Functions uses, with `rdk`'s path and permissions boundary\n\n")
			b.WriteString("For another service, such as SNS, the module's definition asks, in\n")
			b.WriteString("`permissions`, with statements as in an IAM policy. Merging that allows nothing: an\n")
			b.WriteString("administrator reads what is asked and deploys the roles with `bootstrap.sh`, and until\n")
			b.WriteString("then the apply stops before it changes anything. Do not add and remove permissions in the\n")
			b.WriteString("same pull request: add first, then remove, as the bootstrap README says. What the project's\n")
			b.WriteString("tags cannot hold needs `without_tags` and a reason. IAM policies that are not part of a role,\n")
			b.WriteString("other roles and CloudFormation cannot be asked for. Once anything is approved, a module can give\n")
			b.WriteString("such a role to any service. A deployment that needs what was not asked for fails part way, and\n")
			b.WriteString("says what was refused; a plan does not.\n\n")
			b.WriteString("What a function, or a role that a module makes, may do when it runs has its own limit: logs,\n")
			b.WriteString("traces, the project's buckets, vector buckets, tables, queues, secrets, functions, live updates and event buses, HTTP APIs, and models through the project's own Bedrock application\n")
			b.WriteString("inference profiles. For more, a module's definition declares profiles in\n")
			b.WriteString("`access`, an administrator approves them in the same way, and a function connects to a\n")
			b.WriteString("profile to have it. A role that a module makes needs no connection, only the profile: the\n")
			b.WriteString("module writes that role's policy. To give a policy to a function for something that is itself\n")
			b.WriteString("made from the function's ARN, as a Cognito user pool is, do not connect the two, which would\n")
			b.WriteString("be a cycle: take the function's `role_name` by `ref`, and attach the policy in the module.\n\n")
			b.WriteString("For a queue, use `kind: queue`. To feed a function from a stream, the module makes an event\n")
			b.WriteString("source mapping, and the function connects to a profile that may read. A mapping can call only this\n")
			b.WriteString("environment's functions. `input: { aws: DynamoDBEvent }` is not a type that rdk knows, so for\n")
			b.WriteString("a table's stream give the function a type of its own, such as `input: { type: TableChanges }`,\n")
			b.WriteString("and in the file that rdk makes for it, write `type TableChanges = events.DynamoDBEvent`.\n\n")
			b.WriteString("A connection's `source` is the ARN of what calls the function, and the module\n")
			b.WriteString("must make that in every environment. Without an ARN there, a service could call\n")
			b.WriteString("the function for any account, so the deployment stops. To have the function\n")
			b.WriteString("called only in production, turn the source off elsewhere, by its state. For a\n")
			b.WriteString("bucket, leave out only the notification: the bucket is there anyway.\n")
		}
		description, _ := d.Attrs["description"].(string)
		b.WriteString(fmt.Sprintf("\n### %s module\n\n- Directory: %s\n- Description: %s\n", d.Name, codeSpan(u.ModuleDir(d.Name)+"/"), escapeNewlines(escapeMarkdown(description))))
		if values, err := u.ModuleCall(d.Attrs); err == nil { // tfDoc reports an error
			for _, in := range slices.Sorted(maps.Keys(values)) {
				b.WriteString(fmt.Sprintf("- Input %s: %s\n", codeSpan(in), codeSpan(settingText(values[in]))))
			}
		}
		descriptions := u.OutputDescriptions(d.Attrs)
		for _, out := range u.Outputs(d.Attrs) {
			b.WriteString(fmt.Sprintf("- Output %s: %s\n", codeSpan(out), escapeNewlines(escapeMarkdown(descriptions[out]))))
		}
		for _, a := range asked {
			if a.Definition != d.Name {
				continue
			}
			for _, s := range a.Statements {
				line := "- Permission: " + codeSpan(strings.Join(s.Actions, ", ")) + " on " + codeSpan(strings.Join(s.Resources, ", "))
				if len(s.Condition) > 0 {
					line += ", with a condition"
				}
				if s.Untagged {
					line += ", whoever's it is: " + escapeMarkdown(s.Reason)
				}
				b.WriteString(line + "\n")
			}
		}
		for _, p := range profiles {
			if p.Definition == d.Name {
				writeProfile(&b, p, graph)
			}
		}
	}
	return b.String()
}

// catalogueSections has a section for each kind that asks for one (kind.Catalogued) and has
// definitions, by its title.
func catalogueSections(defs []parse.Definition, graph connect.Graph) string {
	var kinds []kind.Catalogued
	of := map[string][]parse.Definition{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if c, ok := k.(kind.Catalogued); ok {
			if of[d.Kind] == nil {
				kinds = append(kinds, c)
			}
			of[d.Kind] = append(of[d.Kind], d)
		}
	}
	slices.SortFunc(kinds, func(a, b kind.Catalogued) int { return strings.Compare(a.Name(), b.Name()) })
	var b strings.Builder
	for _, k := range kinds {
		title, item, text := k.Catalogue()
		b.WriteString("\n## " + title + "\n\n" + text + "\n")
		list := of[k.Name()]
		slices.SortFunc(list, func(x, y parse.Definition) int { return strings.Compare(x.Name, y.Name) })
		for _, d := range list {
			description, _ := d.Attrs["description"].(string)
			b.WriteString(fmt.Sprintf("\n### %s %s\n\n- Description: %s\n", d.Name, item, escapeNewlines(escapeMarkdown(description))))
			for _, f := range k.CatalogueItem(d.Attrs) {
				value := escapeNewlines(escapeMarkdown(f.Value))
				if f.Code {
					value = codeSpan(f.Value)
				}
				b.WriteString("- " + f.Name + ": " + value + "\n")
			}
			if _, target := k.(kind.Target); !target {
				continue // nothing can connect to it
			}
			node, _ := graph.Node(d.Name)
			var users []string
			for _, in := range node.In {
				users = append(users, codeSpan(in.Consumer))
			}
			if len(users) == 0 {
				users = []string{"nothing"}
			}
			b.WriteString("- Connected from: " + strings.Join(slices.Compact(users), ", ") + "\n")
		}
	}
	return b.String()
}

// writeProfile lists one profile of a module's `access`, and whether anything uses it.
func writeProfile(b *strings.Builder, p perm.Profile, graph connect.Graph) {
	line := "- Access " + codeSpan(p.Name) + ": " + escapeNewlines(escapeMarkdown(p.Description))
	node, _ := graph.Node(p.Definition)
	if !slices.ContainsFunc(node.In, func(in connect.Incoming) bool { return in.Settings["profile"] == p.Name }) {
		line += ". Nothing connects to it"
	}
	b.WriteString(line + "\n")
	for _, s := range p.Statements {
		line := "  - " + codeSpan(strings.Join(s.Actions, ", ")) + " on " + resourceList(s.Resources) + withCondition(len(s.Condition) > 0)
		if s.Untagged {
			line += ", whoever's it is: " + escapeMarkdown(s.Reason)
		}
		b.WriteString(line + "\n")
	}
}

// writeSettings writes the settings as `key: value` code spans, sorted by key.
func writeSettings(b *strings.Builder, settings map[string]any) {
	if items := settingItems(settings); len(items) > 0 {
		b.WriteString(fmt.Sprintf("  - Settings: %s\n", strings.Join(items, ", ")))
	}
}

func settingItems(settings map[string]any) []string {
	var items []string
	for _, k := range slices.Sorted(maps.Keys(settings)) {
		items = append(items, codeSpan(k+": "+settingText(settings[k])))
	}
	return items
}

// settingText renders a setting value deterministically.
func settingText(v any) string {
	switch v := v.(type) {
	case string:
		return escapeNewlines(v)
	case bool, int, int64, float64:
		return fmt.Sprint(v)
	case schema.TypeRef:
		if v.AWS != "" {
			return "{ aws: " + v.AWS + " }"
		}
		if v.Schema != "" {
			return "{ schema: " + v.Schema + " }"
		}
		return "{ type: " + v.Type + " }"
	}
	j, err := json.Marshal(v) // sorted map keys, so deterministic
	if err != nil {
		return fmt.Sprintf("%T", v)
	}
	return string(j)
}

// escapeNewlines makes line breaks visible, so a setting can never break the
// list item (or the code span) it is written in.
func escapeNewlines(s string) string {
	return strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(s)
}

// escapeMarkdown backslash-escapes what would start emphasis, code, a link or
// HTML in prose the author wrote, so it reads as plain text in the README.
func escapeMarkdown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_[]<>", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// codeSpan renders s as an inline Markdown code span. The fence is one
// backtick longer than the longest run inside s, and s is padded with a space
// when it starts or ends with a backtick, so any text is shown literally.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

// environmentsSection is the README's "Environments" section: each declared
// environment, sorted by name, with its type and the name of its account. The
// account's number and the region are each deployment's own, in its deployment
// file and its JSON, so they are not here. With none, one line says so and shows
// how to add one.
func environmentsSection(defs []parse.Definition, envs []naming.Environment) string {
	var b strings.Builder
	b.WriteString("\n## Environments\n")
	if len(envs) == 0 {
		b.WriteString("\nNo environment is defined. Add one as `rdk/<name>.yaml`, for example:\n\n")
		b.WriteString("```yaml\nkind: environment\nname: dev\ndescription: Development\ntype: dev\naccount: workloads-dev\n```\n")
		b.WriteString("\nThen say which AWS account `workloads-dev` is, and the environment's region, in a deployment file,\n")
		b.WriteString("`rdk/deployments/<host>/<owner>/<repo>.yaml`:\n\n")
		b.WriteString("```yaml\ngithub:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\naws:\n  accounts:\n    workloads-dev: \"123456789012\"\nenvironments:\n  dev: {region: ap-southeast-2}\n```\n")
		return b.String()
	}
	b.WriteString("\nEach deployment of these definitions says which AWS account every account name is,\n")
	b.WriteString("and each environment's region and reviewers, in its own file under\n")
	b.WriteString("`rdk/deployments/`; they are not listed here.\n")
	description := map[string]string{}
	for _, d := range defs {
		if d.Kind == "environment" {
			description[d.Name], _ = d.Attrs["description"].(string)
		}
	}
	for _, e := range envs {
		b.WriteString(fmt.Sprintf("\n### %s\n\n- Type: %s\n- Account name: %s\n- Description: %s\n",
			e.Name, e.Type, codeSpan(e.Account), escapeNewlines(escapeMarkdown(description[e.Name]))))
	}
	return b.String()
}

// deploymentsSection explains the deployment files: what they hold, how to run
// your own copy, what the ids do and do not prove, why account numbers are not
// hidden, and who should review changes to them. It is there with or without
// environments, since a deployment file is how the first one is given a region
// and an account.
func deploymentsSection() string {
	var b strings.Builder
	b.WriteString("\n## Deployments\n\n")
	b.WriteString("The definitions in `rdk/` say what exists. Where one copy of them runs is a\n")
	b.WriteString("deployment's own data, kept in its own file,\n")
	b.WriteString("`rdk/deployments/<host>/<owner>/<repo>.yaml`, for example\n")
	b.WriteString("`rdk/deployments/github.com/acme/app.yaml`. The path is the repository's identity\n")
	b.WriteString("(only `github.com` so far), in GitHub's exact capitalisation, and the file does\n")
	b.WriteString("not repeat it. It holds GitHub's two ids for the repository, the AWS account\n")
	b.WriteString("number of each account name, each environment's region and reviewers, and\n")
	b.WriteString("optionally the state bucket's prefix. `rdk apply` checks every file against the\n")
	b.WriteString("definitions (each must be complete and exact) and against one another (an account\n")
	b.WriteString("number belongs to one deployment), and writes one JSON file for each,\n")
	b.WriteString("`rdk-managed/deployments/<host>/<owner>/<repo>.json`. That JSON is the only\n")
	b.WriteString("generated file that holds the data; everything else is the same for any\n")
	b.WriteString("deployment, so a copy's generated tree differs from upstream's only by its own\n")
	b.WriteString("JSON. The pipeline and the scripts read only the JSON of the repository they run\n")
	b.WriteString("in, and fail, naming the path they expected, when there is none.\n\n")
	b.WriteString("`rdk init` seeds the file for `origin`, with the ids from `gh` when it can find\n")
	b.WriteString("them, empty accounts and environments, and examples to edit. It never changes a\n")
	b.WriteString("file that exists, so running it again is safe. Without the ids the `github` block\n")
	b.WriteString("is commented out, with the commands to find them; `rdk apply` accepts that only\n")
	b.WriteString("while the file lists no account and no environment.\n")
	b.WriteString("\n### Running your own copy\n\n")
	b.WriteString("Someone who runs a copy of this repository from their own GitHub account, in\n")
	b.WriteString("their own AWS accounts, changes no definition:\n\n")
	b.WriteString("1. Add a deployment file for your repository (`rdk init` writes the start of it)\n")
	b.WriteString("   with your ids, your account numbers, and your regions and reviewers. Upstream's\n")
	b.WriteString("   file stays as it is, so merging from upstream does not conflict, and the drift\n")
	b.WriteString("   check passes, since upstream's definitions and your file generate exactly your\n")
	b.WriteString("   committed tree. An account number cannot be in two deployment files:\n")
	b.WriteString("   `rdk apply` refuses it (`deployment-account-shared`), which also catches a file\n")
	b.WriteString("   copied with the numbers unchanged.\n")
	b.WriteString("2. Run `rdk apply` and commit the result.\n")
	b.WriteString("3. Have someone with administrator access run each account's `bootstrap.sh` (see\n")
	b.WriteString("   Bootstrap). With several deployment files naming the same account name, give it\n")
	b.WriteString("   yours: `./bootstrap.sh github.com/<owner>/<repo>`.\n")
	b.WriteString("4. An administrator of your repository runs `rdk-managed/bootstrap/github.sh` (see\n")
	b.WriteString("   GitHub environments). It selects your deployment by asking `gh` which\n")
	b.WriteString("   repository it is in.\n\n")
	b.WriteString("A pull request that changes this repository's own deployment file gets a notice\n")
	b.WriteString("in the check job asking for care. One that adds or changes another repository's\n")
	b.WriteString("deployment file gets a notice too, and is otherwise inert: nothing reads a file that is\n")
	b.WriteString("not the running repository's. Pull requests from forks get no AWS credentials, so\n")
	b.WriteString("their plans are skipped; a maintainer who wants one reviews the change and pushes\n")
	b.WriteString("the branch into the repository.\n")
	b.WriteString("\n### What the ids prove\n\n")
	b.WriteString("The deployment roles trust GitHub's immutable OIDC subjects, which name the\n")
	b.WriteString("repository and its owner by numeric id as well as by name. The ids are public:\n")
	b.WriteString("anyone can look them up. So comparing them with GitHub's, which the pipeline's\n")
	b.WriteString("setup job and `github.sh` do, stops a copy of another repository's file\n")
	b.WriteString("from being used (its ids are not this repository's), and reuse of a name after a\n")
	b.WriteString("rename, transfer or deletion (the new repository has new ids). `bootstrap.sh`\n")
	b.WriteString("never asks GitHub: it checks only that the ids are well formed and equal the\n")
	b.WriteString("ones in the account stacks' parameters. The comparison does not\n")
	b.WriteString("prove who wrote a file: someone who can change `rdk/deployments/` in this\n")
	b.WriteString("repository can write this repository's own ids, with account numbers of their\n")
	b.WriteString("choosing, and so point its pipeline at other accounts (the roles there still\n")
	b.WriteString("trust only the repository their stacks were deployed for). Treat these files\n")
	b.WriteString("as security-relevant.\n")
	b.WriteString("\n### Protecting the deployment files\n\n")
	b.WriteString("Require review of changes to both directories, which together decide which\n")
	b.WriteString("accounts this repository deploys to. For example, a `CODEOWNERS` entry for each:\n\n")
	b.WriteString("```text\n/rdk/deployments/ @<owner>/<reviewers>\n/rdk-managed/deployments/ @<owner>/<reviewers>\n```\n\n")
	b.WriteString("with branch protection that requires code owners' review.\n")
	b.WriteString("\n### Account numbers are visible\n\n")
	b.WriteString("Account numbers are not hidden: they are committed, in the deployment files and\n")
	b.WriteString("their JSON. In a public repository, anyone can read them, and they appear in\n")
	b.WriteString("plan logs and ARNs in any case. AWS's position is that account IDs are not\n")
	b.WriteString("secret, sensitive or confidential, so hiding them in the repository would be\n")
	b.WriteString("effort without a benefit. What keeps an account safe is elsewhere: the roles'\n")
	b.WriteString("trust conditions (the immutable OIDC subject, pull request and environment\n")
	b.WriteString("scoping), the skipped plans for forks and Dependabot, and the state bucket's\n")
	b.WriteString("policy.\n")
	return b.String()
}

// namesSection lists each resource's physical names per environment, with the
// label the kind gave each name. The names are literals known at generate
// time, so they may appear here. Empty when no resource has a name.
func namesSection(envs []naming.Environment, names naming.Table, helpers []helper.Helper) string {
	resources := map[string]bool{}
	for _, e := range envs {
		for _, r := range names.Resources(e.Name) {
			resources[r] = true
		}
	}
	if len(resources) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Physical names\n")
	if placeholderIn(resources, envs, names, naming.AccountPlaceholder) {
		b.WriteString("\n`" + naming.AccountPlaceholder + "` stands for the deployment's account number, and `" + naming.RegionPlaceholder + "` for its region. Terraform fills them in when it runs, so these names hold neither.\n")
	}
	if placeholderIn(resources, envs, names, naming.RegionPlaceholder) {
		b.WriteString("\nA bucket name ending `-" + naming.AccountPlaceholder + "-" + naming.RegionPlaceholder + "-an` is reserved by S3 for that account and region: no other account can ever take it. It is the default; `account_local: false` in the bucket's definition gives a name in S3's global namespace instead, and changing that on a deployed bucket replaces the bucket.\n")
	}
	b.WriteString("\nThe project's name is in all of them, and AWS cannot rename anything. So `rdk apply` refuses\n")
	b.WriteString("to change it, or an environment's account, region or state prefix, after the first apply. If\n")
	b.WriteString("nothing is deployed yet, run `rdk apply --allow-renames`.\n")
	for _, r := range slices.Sorted(maps.Keys(resources)) {
		b.WriteString(fmt.Sprintf("\n### %s\n\n", r))
		if slices.ContainsFunc(envs, func(e naming.Environment) bool {
			return slices.ContainsFunc(names.Names(e.Name, r), func(it naming.Item) bool { return it.Theirs })
		}) {
			b.WriteString("Another project makes these, under the names that this project's naming policy gives them.\n\n")
		}
		for _, h := range helpers {
			if h.Call() == r {
				b.WriteString("rdk adds this function by itself. It " + h.Does + ".\n\n")
			}
		}
		for _, e := range envs {
			items := names.Names(e.Name, r)
			if len(items) == 0 {
				continue
			}
			b.WriteString(fmt.Sprintf("- %s\n", e.Name))
			for _, it := range items {
				b.WriteString(fmt.Sprintf("  - %s: %s\n", it.Label, codeSpan(it.Name)))
			}
		}
	}
	return b.String()
}

// sharedPoliciesSection lists the repositories that this one takes policies from, and each of their
// defaults that a policy of this one's own replaces (DD-79). Without any there is no section.
func sharedPoliciesSection(defs []parse.Definition, given settings.Table) string {
	defs = slices.DeleteFunc(slices.Clone(defs), func(d parse.Definition) bool { return d.Kind != externalpolicies.Name })
	if len(defs) == 0 {
		return ""
	}
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	b.WriteString("\n## Shared policies\n\n")
	b.WriteString("These policies are from other repositories. `rdk fetch` copies the version that a definition\n")
	b.WriteString("names to `" + schema.FetchedDir + "/`, and `rdk apply` works with the copies. Do not edit them: what a policy in\n")
	b.WriteString("`rdk/` gives as a default comes before a shared default.\n\n")
	for _, d := range defs {
		source := externalpolicies.FromAttrs(d.Attrs)
		description, _ := d.Attrs["description"].(string)
		b.WriteString(fmt.Sprintf("- %s: %s\n  - Version %s of %s\n", codeSpan(d.Name), escapeNewlines(escapeMarkdown(description)), codeSpan(source.Version), codeSpan(source.URL)))
		for _, p := range d.Shared {
			b.WriteString(fmt.Sprintf("  - Policy %s (%s)\n", codeSpan(d.Name+"/"+p.Name), codeSpan(p.File)))
		}
	}
	replaced := given.Replaced()
	if len(replaced) == 0 {
		b.WriteString("\nNo policy in `rdk/` gives another value for a default of theirs.\n")
		return b.String()
	}
	b.WriteString("\nThese shared defaults do not hold here, as a policy in `rdk/` gives another value:\n\n")
	for _, r := range replaced {
		b.WriteString(fmt.Sprintf("- %s of %s, where the type is %s: %s from %s, in place of %s from %s\n", codeSpan(r.Setting), codeSpan(r.Policy), codeSpan(r.Type),
			codeSpan(schema.ValueText(r.Own.Value)), codeSpan(r.Own.Source.Path("rdk")), codeSpan(schema.ValueText(r.Shared.Value)), codeSpan(r.Shared.Source.Path("rdk"))))
	}
	return b.String()
}

// sharedSchemasSection lists the repositories that this one takes schemas from (DD-89). Without any there is no section.
func sharedSchemasSection(defs []parse.Definition) string {
	defs = slices.DeleteFunc(slices.Clone(defs), func(d parse.Definition) bool { return d.Kind != externalschemas.Name })
	if len(defs) == 0 {
		return ""
	}
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	b.WriteString("\n## Schemas of other repositories\n\n")
	b.WriteString("`rdk fetch` copies the version that a definition names to `" + schema.FetchedDir + "/`, and `rdk apply` makes the Go types\n")
	b.WriteString("from the copies. Do not edit them. A definition names one of these schemas with the source first, as in\n")
	b.WriteString("`" + defs[0].Name + "/<schema>`.\n\n")
	for _, d := range defs {
		source := gitsource.FromAttrs(d.Attrs)
		description, _ := d.Attrs["description"].(string)
		b.WriteString(fmt.Sprintf("- %s: %s\n  - Version %s of %s\n  - The types are in %s, in the package %s\n", codeSpan(d.Name), escapeNewlines(escapeMarkdown(description)),
			codeSpan(source.Version), codeSpan(source.URL), codeSpan("rdk-managed/"+schema.SchemasDir+"/"+d.Name), codeSpan(schema.SchemaPackage(d.Name))))
	}
	return b.String()
}

// helperInReadme is in the place of the kind of a function of rdk's own.
const helperInReadme = "rdk's own"

// settingsSection says what each setting that a policy gives comes to in each
// environment, and who says so. It lists every definition that has such a setting, so
// that a value from elsewhere is seen too. It is empty for a project whose policies give
// nothing. The settings of alarms are in a section of their own (alarmsSection).
func settingsSection(defs []parse.Definition, envs []naming.Environment, given settings.Table) string {
	type about struct{ kind, setting string }
	listed := map[about]bool{}
	for _, d := range defs {
		for _, s := range given.Of(d.Name) {
			if s.Path[0] == kind.InputAlarm {
				continue
			}
			listed[about{d.Kind, s.Name}] = true
		}
	}
	for _, h := range helpersOf(defs) { // the function has no definition, and its log follows the defaults
		defs = append(slices.Clone(defs), parse.Definition{Name: h.Call(), Kind: helperInReadme})
		for _, s := range given.Of(h.Call()) {
			listed[about{helperInReadme, s.Name}] = true
		}
	}
	if len(envs) == 0 || len(listed) == 0 {
		return ""
	}
	defs = slices.Clone(defs)
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	b.WriteString("\n## Settings from policies\n\n")
	b.WriteString("A policy in `rdk/` says what a size, or another name that a definition asks for,\n")
	b.WriteString("means in each type of environment, and what holds where a definition says nothing. A\n")
	b.WriteString("value in a definition comes before a default.\n\n")
	for _, d := range defs {
		for _, s := range given.All(d.Name) {
			used := slices.ContainsFunc(envs, func(e naming.Environment) bool { return s.In[e.Name].Source.Unused == "" })
			if used && listed[about{d.Kind, s.Name}] {
				b.WriteString(fmt.Sprintf("- %s: %s is %s\n", codeSpan(d.Name), codeSpan(schema.RecordSettingName(s.Path...)), policyText(s, envs)))
			}
		}
	}
	return b.String()
}

// variablesSection is the README's list of the variables of functions, of the senders of
// queues, of the limits of alarms and of the web pages that may use a bucket or an API, that differ between environments. The rest are in main.tf.json as they are. With none, or no environments,
// there is no section.
func variablesSection(defs []parse.Definition, envs []naming.Environment, given settings.Table) string {
	if len(envs) == 0 || !given.VariablesVary() {
		return ""
	}
	defs = slices.Clone(defs)
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	b.WriteString("\n## Variables that differ between environments\n\n")
	b.WriteString("A definition gives each of these a value for each type of environment. Any other variable\n")
	b.WriteString("in a definition is the same everywhere.\n\n")
	for _, d := range defs {
		for _, v := range given.Variables(d.Name) {
			if v.Same != nil || !v.InReadmeList() {
				continue
			}
			var values []string
			for _, e := range envs {
				text := "empty"
				value, isList := v.In[e.Name].Value.([]string)
				given := strings.Join(value, ", ")
				if !isList {
					given = settingText(v.In[e.Name].Value)
				}
				if given != "" {
					text = codeSpan(given)
				}
				values = append(values, text+" in "+codeSpan(e.Name))
			}
			name := v.Name
			if len(v.Path) == 2 {
				name = v.Path[1] // a function's variable, by the name that its code has
			}
			b.WriteString(fmt.Sprintf("- %s: %s is %s (from %s)\n", codeSpan(d.Name), codeSpan(name), strings.Join(values, ", "), codeSpan("rdk/"+d.File)))
		}
	}
	return b.String()
}

// entryText is where a value in an entry of a policy came from.
func entryText(s settings.Source) string {
	out := s.Field + " " + codeSpan(s.Entry) + ", from " + codeSpan(s.Path("rdk"))
	if s.Chosen != "" {
		out += ", by a default"
	}
	if s.Chosen != "" && s.Chosen != s.File {
		out += " in " + codeSpan(s.ChosenPath("rdk"))
	}
	return out
}

// sourceText is who gives a value.
func sourceText(s settings.Source) string {
	file := codeSpan(s.Path("rdk"))
	switch {
	case s.Entry != "":
		return entryText(s)
	case s.Key != "":
		return "a default, from " + file
	case s.File != "":
		return "from " + file
	}
	return "rdk's default"
}

// policyText is one setting in each environment, with its source once if all have the
// same one.
func policyText(s settings.Setting, envs []naming.Environment) string {
	var values, sources []string
	for _, e := range envs {
		v := s.In[e.Name]
		if v.Source.Unused != "" {
			values, sources = append(values, "not used in "+codeSpan(e.Name)), append(sources, v.Source.Unused)
			continue
		}
		values = append(values, fmt.Sprintf("%s in %s", schema.ValueText(v.Value), codeSpan(e.Name)))
		sources = append(sources, sourceText(v.Source))
	}
	if slices.ContainsFunc(sources, func(source string) bool { return source != sources[0] }) {
		for i := range values {
			values[i] += " (" + sources[i] + ")"
		}
		return strings.Join(values, ", ")
	}
	if s.Same != nil {
		values = []string{schema.ValueText(s.Same) + " in every environment"}
	}
	return strings.Join(values, ", ") + " (" + sources[0] + ")"
}

// placeholderIn reports whether any listed name holds the placeholder.
func placeholderIn(resources map[string]bool, envs []naming.Environment, names naming.Table, placeholder string) bool {
	for r := range resources {
		for _, e := range envs {
			for _, it := range names.Names(e.Name, r) {
				if strings.Contains(it.Name, placeholder) {
					return true
				}
			}
		}
	}
	return false
}

// bootstrapSection tells the reader that each account needs preparing before
// anything deploys to it, and where the script is. Empty when there are no
// environments, since no bootstrap is written then.
func bootstrapSection(envs []naming.Environment, permissions bool) string {
	if len(envs) == 0 {
		return ""
	}
	// The directories are named by account name.
	accounts := map[string]bool{}
	for _, e := range envs {
		accounts[e.Account] = true
	}
	var b strings.Builder
	b.WriteString("\n## Bootstrap\n\n")
	b.WriteString("Each account needs the shared Terraform state bucket and the deployment roles\n")
	b.WriteString("before anything can deploy to it. They are CloudFormation stacks, generated\n")
	b.WriteString("here and deployed by someone with administrator access to the account, once,\n")
	b.WriteString("from a reviewed branch. The pipeline never creates or updates them: it only\n")
	b.WriteString("reads them, and says when they are out of date. Deploy them before the first pull\n")
	b.WriteString("request, as its plan needs them already. Each account name's README gives\n")
	b.WriteString("the templates, the order, and four ways to deploy them: its\n")
	b.WriteString("`bootstrap.sh`, the CloudFormation console, the AWS CLI, or your own stacks and\n")
	b.WriteString("pipelines:\n\n")
	for _, a := range slices.Sorted(maps.Keys(accounts)) {
		b.WriteString(fmt.Sprintf("- `rdk-managed/bootstrap/%s/README.md`\n", a))
	}
	b.WriteString("\nThe directories are named by account name and hold no deployment data. What the\n")
	b.WriteString("stacks are deployed with (the account's number, its regions, the repository and\n")
	b.WriteString("every stack parameter) is in the deployment's JSON,\n")
	b.WriteString("`rdk-managed/deployments/<host>/<owner>/<repo>.json`, which `bootstrap.sh`\n")
	b.WriteString("uses: the only deployment that has the account name, or the one named as its\n")
	b.WriteString("argument when several do. It refuses a deployment file whose ids or names do\n")
	b.WriteString("not check out, credentials for another account, a roles stack deployed for\n")
	b.WriteString("another repository, and an account number that another deployment also\n")
	b.WriteString("uses; it says when another account name in the deployment has the same\n")
	b.WriteString("number, and writes the stacks' parameters to a private temporary directory\n")
	b.WriteString("that it removes when it exits.\n")
	b.WriteString("\nThe roles trust GitHub's immutable OIDC subject claims only, which name the\n")
	b.WriteString("repository and its owner by numeric id (`github.repository_id` and\n")
	b.WriteString("`github.owner_id` in the deployment file,\n")
	b.WriteString("`rdk/deployments/<host>/<owner>/<repo>.yaml`). GitHub gives them to repositories\n")
	b.WriteString("created after 15 July 2026; an older repository must opt in, in its own or its\n")
	b.WriteString("organisation's OIDC settings, or nothing can assume the roles. After a rename\n")
	b.WriteString("or transfer, rename the deployment file, update the ids, and deploy the stacks\n")
	b.WriteString("again.\n")
	b.WriteString("\nEverything rdk deploys carries the tags `rdk:project` and `rdk:environment`.\n")
	b.WriteString("The apply role can create only what carries them, and change or delete only what\n")
	b.WriteString("already does. Every role it creates is in one IAM path and carries a permissions\n")
	b.WriteString("boundary, both chosen by the naming policy (see Physical names), so it cannot\n")
	b.WriteString("create a role that may do more than this environment needs. That is not a\n")
	b.WriteString("complete wall around this repository: each account's README says what the limits\n")
	b.WriteString("do not cover, such as both roles reading every bucket in the account, including\n")
	b.WriteString("other projects' state.\n")
	if permissions {
		b.WriteString("\nHere it can also do what the `permissions` of your definitions allow, once an\n")
		b.WriteString("administrator has approved them. Some of those may not need the tags: each account's\n")
		b.WriteString("README lists them.\n")
	}
	return b.String()
}

// deploySection says how to deploy each environment by hand. The build step
// is described once, in the static text above. Empty when there are no
// environments, since there is nothing to deploy to.
func deploySection(envs []naming.Environment, testLoginPools, functions []string, zones bool, published []schema.PublishedApp, hasDashboard bool) string {
	if len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Deploying by hand\n\n")
	b.WriteString("The pipeline above is the way to deploy. To deploy an environment yourself\n")
	b.WriteString("instead, work from `rdk-managed/terraform`, after building any Lambdas as above,\n")
	b.WriteString("with the Go version in `go.mod` (its `toolchain` line, if it has one; `go version`\n")
	b.WriteString("shows yours). The pipeline builds with that one, and another makes a different\n")
	b.WriteString("zip, so Terraform would update every function though its code is the same, and\n")
	b.WriteString("the next pipeline run would do it again. Use\n")
	b.WriteString("credentials for that environment's account: the provider refuses any other.\n\n")
	b.WriteString("Terraform keeps its state in the account's shared S3 bucket, which bootstrap\n")
	b.WriteString("creates: deploy each account's stacks first (see Bootstrap above; its files are\n")
	b.WriteString("in `rdk-managed/bootstrap/<account name>/`). `backend.s3.tfbackend` holds what is the\n")
	b.WriteString("same for every deployment, and state is stored at\n")
	b.WriteString("`<project>/<environment>/terraform.tfstate`, locked by a `.tflock` object beside\n")
	b.WriteString("it. The bucket, region and account are your deployment's own, so they are not in\n")
	b.WriteString("this directory: they are in the deployment's JSON,\n")
	b.WriteString("`rdk-managed/deployments/<host>/<owner>/<repo>.json`, and the commands below\n")
	b.WriteString("read them from it. The provider refuses any account but the deployment's, and a\n")
	b.WriteString("plan without the `deployment` variable fails. Each environment is a workspace\n")
	b.WriteString("named for it, and the plan fails in any other, including `default`.\n\n")
	b.WriteString("Run `terraform init` again after every `rdk apply`: it replaces\n")
	b.WriteString("`rdk-managed/`, including Terraform's `.terraform` directory and the\n")
	b.WriteString("workspace it had selected. Initialise with `-reconfigure` so switching\n")
	b.WriteString("environment does not try to migrate state.\n\n")
	b.WriteString("`.terraform.lock.hcl` holds the hashes of the AWS provider release rdk was\n")
	b.WriteString("tested with, and `-lockfile=readonly` makes `terraform init` check the download\n")
	b.WriteString("against them, as the pipeline does. If init reports that the provider does not\n")
	b.WriteString("match, stop: do not delete the lock file, run init with `-upgrade`, or drop\n")
	b.WriteString("`-lockfile=readonly`, even if Terraform suggests it. `rdk apply` puts the file\n")
	b.WriteString("back if it changes, and a new rdk release is what raises the provider. The file\n")
	b.WriteString("must be committed with the rest of `rdk-managed/`: without it, init fails in the\n")
	b.WriteString("pipeline. `rdk-managed/.gitignore` sees to that, and leaves out what Terraform\n")
	b.WriteString("downloads and any state.\n\n")
	b.WriteString("These commands are for Terraform. OpenTofu takes the provider from its own\n")
	b.WriteString("registry, which this lock file does not cover, so it refuses to initialise with\n")
	b.WriteString("`-lockfile=readonly`.\n\n")
	names := make([]string, len(envs))
	for i, e := range envs {
		names[i] = "`" + e.Name + "`"
	}
	zoneIDs, zonesArg, zonesField := "", "", ""
	if zones {
		b.WriteString("This project has domains. Terraform needs the ID of each zone whose `zone_id` is empty in the\n")
		b.WriteString("deployment's JSON. For a zone of the type `route53` or `managed` it is in the parameter `DnsZoneIds` of the roles\n")
		b.WriteString("stack, and for `by-role` in the outputs of the stack that made its two roles. Put them in `zone_ids`,\n")
		b.WriteString("such as `main=Z0123456789`, with commas between them, or leave it empty. For `by-role`, your credentials\n")
		b.WriteString("have to be able to assume the `write_role`.\n\n")
		b.WriteString("If you changed or removed a name since the last deployment, put the old full name in `leaving`, such as\n")
		b.WriteString("`main=login.example.com`, so that Terraform may delete its records. Otherwise leave it empty.\n\n")
		zoneIDs, zonesArg, zonesField = "zone_ids=<ids>\nleaving=<old names>\n", " --arg ids \"$zone_ids\" --arg leaving \"$leaving\"", zonesOfTheJSON
	}
	b.WriteString("Set `deployment` to the path of your deployment's JSON and `env` to one of:\n" + strings.Join(names, ", ") + ".\n\n")
	b.WriteString("```sh\n")
	b.WriteString("deployment=\"$(git rev-parse --show-toplevel)/rdk-managed/deployments/<host>/<owner>/<repo>.json\"\n")
	b.WriteString("env=<environment>\n" + zoneIDs + "\n")
	b.WriteString("cd \"$(git rev-parse --show-toplevel)/rdk-managed/terraform\"\n")
	b.WriteString("vars=$(mktemp -d)/deployment.tfvars.json\n")
	b.WriteString("jq -e --arg e \"$env\"" + zonesArg + " '(.repository | split(\"/\")) as $r | {deployment: {account: .environments[$e].account, region: .environments[$e].region, alarm_topic: .environments[$e].alarm_topic, " + zonesField +
		"repository: {owner: $r[0], owner_id: .owner_id, name: $r[1], id: .repository_id}}}' \"$deployment\" >\"$vars\"\n")
	b.WriteString("terraform init -lockfile=readonly -reconfigure -backend-config=backend.s3.tfbackend \\\n")
	b.WriteString("  \"-backend-config=bucket=$(jq -er --arg e \"$env\" '.environments[$e].state_bucket' \"$deployment\")\" \\\n")
	b.WriteString("  \"-backend-config=region=$(jq -er --arg e \"$env\" '.environments[$e].region' \"$deployment\")\"\n")
	b.WriteString("terraform workspace select -or-create \"$env\"\n")
	settings := appsWithSettings(published)
	files, first := "\"-var-file=environments/$env.tfvars.json\" \"-var-file=$vars\"", ""
	if len(settings) > 0 {
		b.WriteString("settings=$(mktemp -d)\n")
		files += " \\\n  \"-var-file=$settings/app_settings.tfvars.json\""
		first = "../pipeline/app-settings.sh \"$env\" \"$settings\" && "
	}
	if len(functions) > 0 {
		first += "../pipeline/canary.sh \"$env\" --prepare && ../pipeline/versions.sh \"$env\" --publish && "
	}
	if hasDashboard {
		b.WriteString("plans=$(mktemp -d)\n")
		b.WriteString(first + "terraform plan \"-out=$plans/plan\" " + files + " &&\n")
		b.WriteString("  terraform show -json \"$plans/plan\" >\"$plans/plan.json\" &&\n")
		first = "  ../pipeline/check-dashboards.sh \"$env\" \"$plans/plan.json\" && "
	}
	b.WriteString(first + "terraform apply " + files + "\n")
	if hasDashboard {
		b.WriteString("rm -r -- \"$plans\"\n")
	}
	b.WriteString("```\n\n")
	if len(settings) > 0 {
		b.WriteString("`app-settings.sh` gets the settings of the web apps, and checks them, before anything is changed.\n")
		b.WriteString("Without the last file, Terraform forgets the settings that it keeps, and nothing else happens:\n")
		b.WriteString("the next deployment then shows all of them as new.\n\n")
	}
	if hasDashboard {
		b.WriteString("`check-dashboards.sh` stops if AWS already has a dashboard of the name that Terraform would make, as\n")
		b.WriteString("Terraform would replace it. The plan is made for that check, and can hold sensitive values, so it is\n")
		b.WriteString("deleted at the end. Terraform then makes another, and asks before it applies that one.\n\n")
	}
	if len(functions) > 0 {
		b.WriteString("`canary.sh` and `versions.sh` repair what an earlier deployment left, if it stopped halfway: calls that are\n")
		b.WriteString("split between two versions of a function, and a version that was not made. They are before the plan, as\n")
		b.WriteString("Terraform has to see that. Otherwise they change nothing.\n\n")
	}
	b.WriteString("When it is done, go back to where you were:\n\n```sh\ncd -\n```\n")
	if len(testLoginPools) > 0 {
		b.WriteString("\nThen replace the first secret of each new test login, which is in Terraform's state until you\n")
		b.WriteString("do. The pipeline does this after every deployment. It changes nothing if there is none to\n")
		b.WriteString("replace, so run it after an apply that failed too:\n\n")
		b.WriteString("```sh\n\"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/replace-secrets.sh\" \"$env\"\n```\n")
	}
	if len(functions) > 0 {
		b.WriteString("\nThen give callers the new versions of your functions (see New code of functions). **Without this they stay on\n")
		b.WriteString("the old code.** It takes as long as the waits of the rollout, so leave it running:\n\n")
		b.WriteString("```sh\n\"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/canary.sh\" \"$env\"\n```\n")
		b.WriteString("\nIf that went well, delete the old versions of your functions, as the pipeline does, or leave that to its next\n")
		b.WriteString("deployment:\n\n")
		b.WriteString("```sh\n\"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/versions.sh\" \"$env\"\n```\n")
	}
	if len(published) > 0 {
		b.WriteString("\nThen build the web apps and publish them, as the pipeline does. Leave this out if the apply\n")
		b.WriteString("failed, as a new version may need what is not there yet:\n\n")
		b.WriteString("```sh\n\"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/typescript.sh\" build\n")
		b.WriteString("\"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/publish.sh\" \"$env\"")
		if len(settings) > 0 {
			b.WriteString(" --settings \"$settings\"")
		}
		b.WriteString("\n```\n")
	}
	return b.String()
}

// githubSection says who runs github.sh, when, and what it changes. Empty when
// there are no environments, since no script is written then.
func githubSection(envs []naming.Environment) string {
	if len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## GitHub environments\n\n")
	b.WriteString("`rdk-managed/bootstrap/github.sh` sets up the repository's GitHub\n")
	b.WriteString("environments: one for each environment here, each with a branch policy for\n")
	b.WriteString("`main`, and for a production environment its required reviewers, users and\n")
	b.WriteString("`org/team`s, resolved to GitHub's ids. It sets\n")
	b.WriteString("\"prevent self-review\" off, so a repository with a single owner can list that\n")
	b.WriteString("owner as its reviewer. It only ever sets reviewers: an environment with none in\n")
	b.WriteString("its deployment file is sent none, because on a plan without required\n")
	b.WriteString("reviewers GitHub refuses any request that mentions them, so a reviewer removed\n")
	b.WriteString("from a deployment file must be removed in GitHub by hand. It never deletes an\n")
	b.WriteString("environment or a branch policy: any other policies it finds are listed as a\n")
	b.WriteString("note when it runs and left\n")
	b.WriteString("alone, and they also allow deployments, so \"only from `main`\" holds only\n")
	b.WriteString("while there are none.\n")
	b.WriteString("It does not set a wait timer, and one set by hand is kept\n")
	b.WriteString("(it changes nothing else). It is safe to run again, and does all this without a question,\n")
	b.WriteString("with or without `--yes`.\n\n")
	b.WriteString("An administrator of the repository runs it, with the GitHub CLI (`gh`)\n")
	b.WriteString("signed in as themselves, from a clone of the repository: before the first pull request\n")
	b.WriteString("is merged to `main`, and again after adding an environment or changing reviewers.\n")
	b.WriteString("It uses the deployment file of the repository `gh` says it is in (the\n")
	b.WriteString("reviewers come from its JSON), refuses a repository that has none or whose ids GitHub\n")
	b.WriteString("contradicts, and names any reviewer GitHub does not know.\n\n")
	b.WriteString("Without it, GitHub creates an unprotected environment the first time a job\n")
	b.WriteString("names one, and the pipeline's production check refuses to apply when the\n")
	b.WriteString("deployment file lists reviewers and GitHub's environment has none. The plan of a pull\n")
	b.WriteString("request says so before the merge, and also if GitHub's reviewers are other people than\n")
	b.WriteString("the deployment file lists. A `policy/pull-request` can have it fail for that.\n\n")
	b.WriteString("On a private repository GitHub offers required reviewers only on its\n")
	b.WriteString("Enterprise plan (Free, Pro and Team: public repositories only). The script\n")
	b.WriteString("says what it probably is, if GitHub refuses: make the repository\n")
	b.WriteString("public, upgrade, or remove `reviewers` from the production environment in\n")
	b.WriteString("your deployment file and accept rdk's warning that production then needs no\n")
	b.WriteString("one's approval.\n\n")
	b.WriteString("### Protecting `main`\n\n")
	b.WriteString("Then `github.sh` runs `protect.sh`, which protects `main` with a ruleset called\n")
	b.WriteString("`rdk: main`: it changes only by a pull request, the check `rdk-checks` has to\n")
	b.WriteString("pass, and nobody can force-push or delete it, administrators included. No approval\n")
	b.WriteString("is asked for, as GitHub lets nobody approve their own pull request. It shows what it\n")
	b.WriteString("will change, and asks. With `github.sh --yes`, or `--allow-protection` for this alone, it\n")
	b.WriteString("shows that and does not ask. To run it again is safe. It keeps how many approvals the ruleset\n")
	b.WriteString("asks for, its other settings for pull requests, and who can bypass it. Put rules of\n")
	b.WriteString("your own in a ruleset of your own: it leaves those alone.\n\n")
	b.WriteString("`rdk-checks` is the last job of a pull request's run. It passes when the setup, check\n")
	b.WriteString("and build jobs and the code checks passed, and the plans of all environments did, so\n")
	b.WriteString("adding or removing an environment changes no rule. A pull request from a fork\n")
	b.WriteString("has no plan, and can be merged without one. One of Dependabot's cannot (see Pipeline).\n")
	b.WriteString("\n")
	b.WriteString("GitHub shows \"Waiting for status to be reported\" on a pull request whose run\n")
	b.WriteString("never started, and it cannot be merged. If:\n\n")
	b.WriteString("- **its branch is older than the pipeline, or than `rdk-checks`**, update it from\n")
	b.WriteString("  `main`;\n")
	b.WriteString("- **it has a merge conflict**, resolve that;\n")
	b.WriteString("- **its last commit says `[skip ci]`**, push another commit;\n")
	b.WriteString("- **it was first opened to another branch than `main`**, close and open it again;\n")
	b.WriteString("- **its run waits for approval**, as for some pull requests from forks, and for those that\n")
	b.WriteString("  a workflow made with `GITHUB_TOKEN`, read the change, and choose **Approve workflows\n")
	b.WriteString("  to run** on the pull request;\n")
	b.WriteString("- **the workflow is switched off**, in the repository's **Actions** tab or its settings,\n")
	b.WriteString("  switch it on.\n\n")
	b.WriteString("Any environment whose plan fails stops every merge, so bootstrap them all first.\n")
	b.WriteString("Before you remove the last environment, or stop using rdk, switch the rules off: the\n")
	b.WriteString("workflow goes, and the check never reports again.\n\n")
	b.WriteString("To get out if the rules are wrong, an administrator opens the repository's\n")
	b.WriteString("**Settings**, **Rules**, **Rulesets**, `rdk: main`, and sets **Enforcement status**\n")
	b.WriteString("to **Disabled**. The next run of `github.sh` offers to switch it on again. Do not\n")
	b.WriteString("turn on a merge queue: the pipeline does not run for one.\n\n")
	b.WriteString("GitHub has no rulesets for a private repository on its Free plan: the script says so,\n")
	b.WriteString("and `main` is then not protected. It also asks GitHub whether the rules are in force,\n")
	b.WriteString("and says if they are not.\n\n")
	b.WriteString("### Security features\n")
	b.WriteString("\n")
	b.WriteString("Last, `github.sh` runs `security.sh`, which switches on GitHub's own security features:\n")
	b.WriteString("\n")
	b.WriteString("- **Dependabot alerts and security updates**: GitHub tells you when a dependency has a\n")
	b.WriteString("  known vulnerability, and opens a pull request that corrects it;\n")
	b.WriteString("- **secret scanning and push protection**: it looks for keys and tokens in the\n")
	b.WriteString("  repository, and refuses a push that has one;\n")
	b.WriteString("- **CodeQL**: it scans the code each week, and on each pull request. If you have a CodeQL\n")
	b.WriteString("  workflow of your own, that is left alone;\n")
	b.WriteString("- **private vulnerability reporting**: people can tell you of a vulnerability in private.\n")
	b.WriteString("\n")
	b.WriteString("It shows what it will change, and asks. With `github.sh --yes`, or `--allow-security` for this\n")
	b.WriteString("alone, it shows that and does not ask. It never switches one off. A private repository has only the\n")
	b.WriteString("first, unless you pay GitHub for more: the script names those that are not available, and\n")
	b.WriteString("does not count them as a failure. In a new repository CodeQL may start only when there is\n")
	b.WriteString("code on `main`. Run it again if you make the repository public.\n")
	b.WriteString("\n")
	b.WriteString("`rdk apply` also creates `.github/dependabot.yml`, once, if a definition brings Go code, and\n")
	b.WriteString("then it is yours. With it, Dependabot raises the versions in your `go.mod` each month, in one\n")
	b.WriteString("pull request. It opens one at once for a known vulnerability, whatever the file says.\n")
	b.WriteString("\n")
	b.WriteString("The versions in rdk's files change only when you upgrade rdk: those of the actions,\n")
	b.WriteString("Terraform, the AWS provider and the tools. There is no setting for them. If Dependabot opens\n")
	b.WriteString("a pull request that changes `rdk-managed/`, or one of rdk's files in `.github/workflows/`\n")
	b.WriteString("(`rdk.yml` and `rdk-security.yml`), close it. `rdk-security.yml` opens an issue when there is\n")
	b.WriteString("a new release of rdk (see \"The weekly run\").\n")
	b.WriteString("\n")
	b.WriteString("If the plan does not allow one thing, `github.sh` does the others. It ends with a\n")
	b.WriteString("summary, and its exit code is 0 only if every environment is set up, `main` is\n")
	b.WriteString("protected, and every security feature that the repository can have is on.\n")
	return b.String()
}

// hooksSection documents the six seeded hooks (DD-10). Empty when there are
// no environments, since nothing is seeded then.
//
// permissions says that a definition has some, which a hook can use too.
func hooksSection(envs []naming.Environment, permissions bool) string {
	if len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Hooks\n\n")
	b.WriteString("The pipeline calls six scripts in `hooks/` when they exist. `rdk apply`\n")
	b.WriteString("creates each one, doing nothing, the first time and then leaves it alone, its\n")
	b.WriteString("mode included: they are yours to edit. A file that already exists at\n")
	b.WriteString("`hooks/<name>` (from another tool, say) is used as that hook; rdk seeds only\n")
	b.WriteString("the missing ones. Like any seeded file, one that is missing is created again\n")
	b.WriteString("by the next `rdk apply`, so to turn a hook off, make it just `exit 0`, or\n")
	b.WriteString("empty (an empty hook is skipped), rather than delete it. A hook that is not\n")
	b.WriteString("executable fails the job: `chmod +x` it and commit it, with\n")
	b.WriteString("`git update-index --chmod=+x hooks/<name>`. Each runs from the repository\n")
	b.WriteString("root, and a non-zero exit fails the job.\n\n")
	b.WriteString("- `hooks/check`: a check of your own, beside the standard ones (see Code checks).\n")
	b.WriteString("- `hooks/pre-build`: in the build job, before the Lambdas are built.\n")
	b.WriteString("- `hooks/post-build`: in the build job, after they are built.\n")
	b.WriteString("- `hooks/pre-plan`: in each environment's plan job, before terraform plans.\n")
	b.WriteString("- `hooks/pre-apply`: in each environment's apply job, before terraform applies.\n")
	b.WriteString("- `hooks/post-apply`: in each environment's apply job, after a successful apply. For tests\n")
	b.WriteString("  of what was deployed, use the kind `deploy-tests`: this hook has the deploy role, which\n")
	b.WriteString("  cannot call your APIs or functions.\n\n")
	b.WriteString("The check and build hooks run once for all environments, so they have no environment\n")
	b.WriteString("variables and no AWS credentials. The plan and apply hooks see\n")
	b.WriteString("`RDK_ENVIRONMENT` (the name), `RDK_ENVIRONMENT_TYPE`, `RDK_ACCOUNT` (the\n")
	b.WriteString("number), `RDK_ACCOUNT_NAME` and `RDK_REGION`, and the job's AWS credentials\n")
	b.WriteString("are active: the plan role's, which is read-only, in `pre-plan`; the apply\n")
	b.WriteString("role's in `pre-apply` and `post-apply`. That one can also change this project's\n")
	b.WriteString("and environment's own Lambda functions, log groups, buckets, vector buckets, tables, queues, HTTP APIs, live updates, event buses, schedules, step functions and roles,\nmake and delete its secrets, but not read or replace their values, and\n")
	if permissions {
		b.WriteString("do what the `permissions` of your definitions allow. For anything else, a hook gets\n`AccessDenied`. So\n")
	} else {
		b.WriteString("nothing else: a hook that writes, say, an SSM parameter gets `AccessDenied`. So\n")
	}
	b.WriteString("does one that creates a role without the environment's IAM path, permissions\n")
	b.WriteString("boundary and tags.\n\n")
	b.WriteString("Hooks are trusted code that runs with the deploy role's credentials: anyone who\n")
	b.WriteString("can change a hook can do whatever that role can do. Review changes to\n")
	b.WriteString("`hooks/` like changes to the pipeline.\n")
	return b.String()
}

// deployTestsSection says what the pipeline does with the tests of a deployment, and what to do
// with their files, and with a login for them if a user pool has some. Empty when there are
// none, or no environment to run them in.
func deployTestsSection(envs []naming.Environment, defs []parse.Definition, graph connect.Graph) string {
	tests, testLoginPools := namesOf[kind.DeployTester](defs), testLoginPools(defs)
	if len(envs) == 0 || len(tests) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Tests of a deployment\n\n")
	b.WriteString("After the pipeline has deployed an environment, it runs these tests against it, with\n")
	b.WriteString("`go test`. If they fail in development or stage, production is not deployed. In production\n")
	b.WriteString("they undo nothing, and the run is marked as failed:\n\n")
	for _, name := range tests {
		b.WriteString("- `deploy-tests/" + name + "/`, of the definition `" + name + "`\n")
	}
	b.WriteString("\n")
	b.WriteString("Their files are yours. `rdk apply` writes one for each call that the definition names,\n")
	b.WriteString("`<api>_<call>_call_test.go`, and never changes it again:\n\n")
	b.WriteString("- **Another call** gets a file of its own, unless you have tests with the same names already.\n")
	b.WriteString("- **A call that you no longer name** leaves its file, which then does not compile. `rdk apply`\n")
	b.WriteString("  says which one to delete.\n")
	b.WriteString("- **For no tests of a call**, leave only the `package` line in its file. A file that is gone\n")
	b.WriteString("  is written again.\n\n")
	if fetched := namesOf[kind.Fetcher](defs); slices.ContainsFunc(tests, func(name string) bool {
		node, _ := graph.Node(name)
		return slices.ContainsFunc(node.Out, func(l connect.Link) bool { return slices.Contains(fetched, l.Target) })
	}) {
		b.WriteString("For an API of another project there is one more, `<api>_document_test.go`. It compares the\n")
		b.WriteString("API's OpenAPI document, in that environment, with the copy in `" + schema.FetchedDir + "/`. It fails if a\n")
		b.WriteString("call that the definition names has changed or gone, and writes any other change in the log.\n\n")
	}
	b.WriteString("The test of a call that can change something is skipped until you say what it sends. To keep\n")
	b.WriteString("a test out of production, ask `deploytest.EnvironmentType(t)`. The rest of the time, such as in\n")
	b.WriteString("the code checks, they are all skipped, as there is nothing to test.\n\n")
	b.WriteString("The tests' role can make the calls that the definition names, and no others. Only a job of\n")
	b.WriteString("this repository, on `main`, in the GitHub environment `rdk-tests-<environment>`, can use it.\n")
	b.WriteString("GitHub makes that environment by itself. It needs no reviewers: with some, the tests wait for\n")
	b.WriteString("them. The job fails if an address is missing, or if a definition has no tests, or, outside\n")
	b.WriteString("production, if all of them were skipped. **Re-run failed jobs** on GitHub runs the tests\n")
	b.WriteString("again without another deployment, and then goes on to production.\n\n")
	if len(testLoginPools) > 0 {
		b.WriteString("Tests of a call that needs a login get a token of a test login. For that they add a secret to\n")
		b.WriteString("it, and delete the secret at once. Nothing prints the secret or the token. A token works for up\n")
		b.WriteString("to 15 minutes and cannot be cancelled. In an environment where the user pool has no test logins,\n")
		b.WriteString("which is production unless a policy says otherwise, the tests that log in are skipped. The ones\n")
		b.WriteString("that expect a refusal without a login still run.\n\n")
		b.WriteString("A run that starts within about two minutes of another waits until Cognito knows its new secret, so\n")
		b.WriteString("it can take two minutes longer.\n\n")
	}
	b.WriteString("To run them yourself, against what is deployed now:\n\n")
	b.WriteString("```sh\nrdk-managed/pipeline/deploy-tests.sh <environment>\n```\n\n")
	b.WriteString("This needs Go, `jq` and the AWS CLI, and uses your own AWS login, which must be for the\n")
	b.WriteString("environment's account, be able to read Terraform's state, and be allowed the calls.\n")
	if len(testLoginPools) > 0 {
		b.WriteString("For tests that log in, it must also be allowed to add, list and delete the secrets of the apps in\n")
		b.WriteString("the user pool.\n")
	}
	return b.String()
}

// browserTestsSection says the same of the tests in a browser.
func browserTestsSection(envs []naming.Environment, tests []schema.BrowserTests, published []schema.PublishedApp) string {
	if len(envs) == 0 || len(tests) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Tests in a browser\n\n")
	b.WriteString("After the pipeline has deployed an environment, it opens the site in a real browser and runs\n")
	b.WriteString("these tests, with Playwright and Chromium. If they fail in development or stage, production is not\n")
	b.WriteString("deployed. In production they undo nothing, and the run is marked as failed:\n\n")
	for _, t := range tests {
		reach := "They reach only the site"
		if slices.Contains(appsWithSettings(published), t.App) {
			reach += ", and `settings_allowed_addresses` of `" + t.App + "`"
		}
		b.WriteString("- `browser-tests/" + t.Name + "/`, of the definition `" + t.Name + "`. " + reach + "\n")
	}
	b.WriteString("\n")
	b.WriteString("Their files are yours, and those whose names end in `.spec.ts` have the tests. `rdk apply` writes\n")
	b.WriteString("`opens.spec.ts` for each definition, and never changes it again. If it is gone it is written again,\n")
	b.WriteString("unless another file in the directory has its test. It checks that the page answers, shows some text\n")
	b.WriteString("and throws nothing, and that its scripts and styles load.\n\n")
	b.WriteString("- **Import from `../../rdk-managed/browser-tests/rdk.ts`**, which has all that `@playwright/test` has.\n")
	b.WriteString("  A test can also ask it for `environment`, with the `name` and the `type`, and for `problems`, which\n")
	b.WriteString("  says what went wrong in the page. Other packages cannot be used.\n")
	b.WriteString("- **A test that fails is tried once more.** If it then passes, the log has a warning, and the\n")
	b.WriteString("  deployment goes on.\n")
	b.WriteString("- **No tests, or only skipped ones, are a failure**, except in production.\n")
	b.WriteString("- **An address that they may not reach** is in the log, in a line that begins with `refused:`. Only\n")
	b.WriteString("  its host and port count, as the rest is encrypted.\n")
	b.WriteString("- **Nothing but text comes out**, as anyone can read the log of a public repository: no pictures, and\n")
	b.WriteString("  no traces. What your tests print is there too, so print nothing that is private.\n\n")
	b.WriteString("The tests and the browser run in a container with no network, and no credentials of AWS or GitHub. A\n")
	b.WriteString("small relay in another passes its connections. **Re-run failed jobs** on GitHub runs the tests again\n")
	b.WriteString("without another deployment, and then goes on to production.\n\n")
	b.WriteString("To run them yourself, against what is deployed now, and to correct their format:\n\n")
	b.WriteString("```sh\nrdk-managed/pipeline/browser-tests.sh <environment>\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh format browser-tests/" + tests[0].Name + "\n```\n\n")
	b.WriteString("The first needs Docker Desktop, Colima or Podman, running, and `jq`, `curl` and the AWS CLI. It uses\n")
	b.WriteString("your own AWS login, to read the site's address in Terraform's state. The first time, it downloads\n")
	b.WriteString("the browser, which is about 1 GB. `--screenshots` keeps a picture of each failure in\n")
	b.WriteString("`.rdk/browser-tests/<name>/`, which git ignores.\n")
	if slices.ContainsFunc(tests, func(t schema.BrowserTests) bool { return t.Login }) {
		b.WriteString(browserLoginText)
	}
	return b.String()
}

const browserLoginText = `
### Tests that log in

A definition with a connection to a user pool, with ` + "`test_login`" + `, can log in as that. ` + "`rdk apply`" + ` writes
` + "`logs-in.spec.ts`" + ` for it, once. It is skipped until you have said in it what to press, and what the page
then shows.

- **A test that logs in asks for ` + "`login`" + `** in its first argument. It is skipped where test logins are off, as
  they are in production unless a policy says otherwise. ` + "`login.address`" + ` is where the login pages are.
- **Nobody sees Cognito's login pages.** The browser gets an answer of rdk's in their place, as if someone had
  logged in, and your app's own code goes on from there. The access token is a real one, and the API
  takes it. It has the scopes of the test login, whatever the app asks for.
- **The ID token is made up by rdk.** It looks like Cognito's, so the usual login libraries take it, but its
  signature proves nothing. It has no name or email address, as a test login is no person. An app that
  checks the signature refuses it, and cannot be tested so.
- **What this does not test** is all that Cognito does itself: its pages, passkeys, and whether the app's
  ` + "`return_to`" + ` and ` + "`log_out_to`" + ` are right. The log says what rdk refused in the place of the login pages.
- **The token is taken out of the log**, and is good for 15 minutes. Print it nowhere all the same.
- **Give these tests a test login of their own.** Those that share one wait for each other, for minutes.
- **On your own computer** they also need Go, and your AWS login has to be allowed to add, list and delete the
  secrets of the user pool's apps. A screenshot can show the token, if the page does.
`

// appsWithSettings is the names of the apps that have settings.
func appsWithSettings(published []schema.PublishedApp) []string {
	var out []string
	for _, p := range published {
		if p.Settings != nil {
			out = append(out, p.Name)
		}
	}
	return out
}

// settingsText says how the settings of apps work, for whoever has one.
func settingsText(apps []string) string {
	return "### The settings of an app\n\n" +
		"These have settings, which differ between environments: `" + strings.Join(apps, "`, `") + "`. The build is the same for\n" +
		"all. Each deployment downloads the file at `settings_source`, checks it, and publishes it as\n" +
		"`settings.<hash>.json`. It does so before Terraform, and in a pull request too. If the file cannot be\n" +
		"had, or is not right, nothing is changed.\n\n" +
		"- **`settings.sample.json` in the app's directory is yours**: a JSON object with every field that the app\n" +
		"  needs, with invented values. The settings need all its fields, with values of the same type. They\n" +
		"  may have others. `typescript.sh dev` shows the app with the sample.\n" +
		"- **Every address in the settings** has to be https or wss, and under one of\n" +
		"  `settings_allowed_addresses`: the same scheme, host and port, and the same path or one below it.\n" +
		"- **Marks in `index.html`** are filled in as it is published. `{{settings_file}}` is the address of the\n" +
		"  settings, such as in `<meta name=\"settings\" content=\"{{settings_file}}\" />`. `{{settings.login.url}}` is the\n" +
		"  value of that field: text or a list of texts. An address becomes its origin, without the path, as in the rules\n" +
		"  of a Content-Security-Policy.\n" +
		"- **Everyone can read the settings.** Never put a secret there. What changed is in the summary\n" +
		"  of the plan in a pull request, and in the deployment's log.\n\n"
}

// typeScriptSection says how to work on the apps in typescript/, and what is kept away from the
// code of packages. Empty when there are none, or no environment, since the scripts are part of
// the pipeline.
func typeScriptSection(envs []naming.Environment, apps []codecheck.TypeScriptApp, published []schema.PublishedApp) string {
	if len(envs) == 0 || len(apps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## TypeScript apps\n\n")
	b.WriteString("The pipeline checks these, and builds each once, for all environments:\n\n")
	for _, app := range apps {
		to := ", which is not published, as its definition names no `bucket`"
		for _, p := range published {
			if p.Name == app.Name {
				to = ", published to the bucket `" + p.Bucket + "`. `keep_old_files_days` is " + strconv.Itoa(p.KeepOldFilesDays)
			}
		}
		b.WriteString("- `typescript/" + app.Name + "/`, of the definition `" + app.Name + "`" + to + "\n")
	}
	b.WriteString("\n")
	b.WriteString("Their files are yours: `src/`, `public/`, `index.html`, `package.json` and `pnpm-lock.yaml`.\n")
	b.WriteString("Nothing else in the directory is part of the app. If there is a `src/service-worker.ts`, it\n")
	b.WriteString("becomes `/service-worker.js`, one file whose name stays. All other scripts and styles have a\n")
	b.WriteString("hash in their names. `tsconfig.json` is for your editor, and the checks do not read it. The\n")
	b.WriteString("tools and their settings are rdk's, in `rdk-managed/typescript/`: Vite, Vitest and happy-dom\n")
	b.WriteString("come from there, and are not in your `package.json`.\n\n")
	b.WriteString("Use this for everything, and not npm or pnpm themselves, which run the code of packages:\n\n")
	b.WriteString("```sh\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh add " + apps[0].Name + " react react-dom\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh add " + apps[0].Name + " --dev @types/react @types/react-dom\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh remove " + apps[0].Name + " react-dom\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh update " + apps[0].Name + "   # to the newest versions\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh install      # the packages, for your editor to read\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh format\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh test\n")
	b.WriteString("rdk-managed/pipeline/typescript.sh build        # into .rdk/typescript/\n")
	b.WriteString("```\n\n")
	b.WriteString("It needs `git`, `jq` and `curl`. `test` and `build` also need Docker Desktop, Colima or Podman,\n")
	b.WriteString("running. What they download is in `~/.cache/rdk`, which you can delete at any time.\n\n")
	if len(published) > 0 {
		b.WriteString("### How an app is published\n\n")
		b.WriteString("Each deployment runs `rdk-managed/pipeline/publish.sh` straight after Terraform. It uploads\n")
		b.WriteString("`index.html` last, which makes the new version live. If something fails before that, visitors keep\n")
		b.WriteString("the version that they had.\n\n")
		b.WriteString("- **The bucket is the app's alone.** Whatever else is there is deleted in time. The first deployment\n")
		b.WriteString("  stops if there are files already. Somebody may have put them there on purpose: find out what they are.\n")
		b.WriteString("- **Files of older versions stay for a while**, for pages that are still open. A later deployment\n")
		b.WriteString("  deletes them. rdk's own marks for this are empty files in `.rdk/` in the bucket.\n")
		b.WriteString("- **To go back to an earlier version**, revert its commit in a pull request, and merge that.\n\n")
	}
	if with := appsWithSettings(published); len(with) > 0 {
		b.WriteString(settingsText(with))
	}
	b.WriteString("### What packages can do\n\n")
	b.WriteString("- **Only packages of the npm registry are used**, each at one version, with the hash that is in\n")
	b.WriteString("  `pnpm-lock.yaml`. One from git, an address or a directory is refused, and so is a lock file\n")
	b.WriteString("  that somebody changed by hand. Settings for npm or pnpm of your own are refused too.\n")
	b.WriteString("- **A version has to be 7 days old**, as most bad ones are found within days. If you need one\n")
	b.WriteString("  sooner, name it in `new_packages` of the definition, with the reason.\n")
	b.WriteString("- **Their code runs only in a container**, on your computer as in the pipeline: with no network,\n")
	b.WriteString("  no variables and no files but a copy of the app's, which it cannot change. The scripts that\n")
	b.WriteString("  packages have for when they are installed never run. Only plain files are copied out.\n\n")
	b.WriteString("This does not protect the app itself: a bad package that gets past the checks is in what you\n")
	b.WriteString("publish. Nor does it protect your editor: `install` runs nothing, but an extension of the\n")
	b.WriteString("editor may run code that it finds in `node_modules`. Leave those off for Vite, Vitest and the\n")
	b.WriteString("like, and use the ones for TypeScript and oxc. No tool here reports `innerHTML =`.\n")
	return b.String()
}

// pipelineSection points at the generated pipeline. Empty when there are no
// environments, since no workflow is written then.
func pipelineSection(envs []naming.Environment) string {
	if len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Pipeline\n\n")
	b.WriteString("`.github/workflows/rdk.yml` plans every environment on a pull request to\n")
	b.WriteString("`main`, and applies them when it merges: development and stage first, then\n")
	b.WriteString("production, after its required reviewers approve. It is the same file in every\n")
	b.WriteString("repository, and rdk owns it (editing it makes `rdk apply` fail). What it runs is\n")
	b.WriteString("in `rdk-managed/pipeline/`: `environments.json` lists the environments, and\n")
	b.WriteString("the composite actions and scripts do the work, so adding an environment\n")
	b.WriteString("changes only `rdk-managed/`.\n\n")
	b.WriteString("Every plan and apply job begins with a read-only bootstrap check, with the job's\n")
	b.WriteString("own credentials: it fails when the account's state bucket or the\n")
	b.WriteString("environment's roles stack is missing, broken, or for another repository. An\n")
	b.WriteString("apply also fails, before Terraform runs, when the roles are older than this\n")
	b.WriteString("repository needs; a plan warns that it will. Anything else out of\n")
	b.WriteString("date (an older state profile, or a roles stack deployed from another template or\n")
	b.WriteString("other parameters than this repository holds) only warns, as an annotation on the\n")
	b.WriteString("run. The exceptions are the IAM path and the permissions boundary of the roles\n")
	b.WriteString("that Terraform creates: when the stack has others than this repository, an apply\n")
	b.WriteString("fails too. The pipeline never upgrades the stacks; someone with administrator\n")
	b.WriteString("access updates them, by any of the ways in the account's README, before the change that needs\n")
	b.WriteString("them is merged.\n\n")
	b.WriteString("A pull request's run uses the actions on the pull request's own branch, so a\n")
	b.WriteString("pull request can change what its own plan job runs. The plan role is\n")
	b.WriteString("read-only and trusts only pull requests, which bounds that; it is no different\n")
	b.WriteString("from any repository's workflows.\n\n")
	b.WriteString("Plans are advisory: they run with `-lock=false`, so a plan never waits for, or\n")
	b.WriteString("blocks, an apply, and an apply waits up to ten minutes for the lock.\n\n")
	b.WriteString("Pull requests from forks, and runs that Dependabot starts, get no AWS credentials, so\n")
	b.WriteString("their plans are skipped with a notice. A run of Dependabot's then fails, whatever it\n")
	b.WriteString("changes: new versions in `go.mod` alone deploy the Lambdas again, and nobody has seen a\n")
	b.WriteString("plan. Push a commit to its branch, which can be empty, and the run is yours: the error of the\n")
	b.WriteString("`check` job has the commands. Read the plan, then merge.\n")
	b.WriteString("\n")
	b.WriteString("A production environment's reviewers are set in GitHub, not in the workflow, so\n")
	b.WriteString("the apply fails before taking any credentials if GitHub's environment lacks the\n")
	b.WriteString("required reviewers its deployment file lists. A repository with one owner lists\n")
	b.WriteString("that owner, who may approve their own deployment (rdk leaves GitHub's\n")
	b.WriteString("\"prevent self-review\" off). On private repositories GitHub offers required\n")
	b.WriteString("reviewers only on its Enterprise plan: otherwise make the repository public,\n")
	b.WriteString("or remove `reviewers` from the production environment in your deployment\n")
	b.WriteString("file.\n")
	b.WriteString("\n")
	b.WriteString("GitHub's Free plan has no environment protection for a private repository, so\n")
	b.WriteString("nothing there keeps the apply role to `main`: do not deploy from one.\n")
	b.WriteString("\n")
	b.WriteString("### Approving production\n\n")
	b.WriteString("Read the plan for production in the pipeline's comment on the pull request, before\n")
	b.WriteString("you merge. After the merge, and the development and stage environments, the run on\n")
	b.WriteString("`main` waits. A reviewer opens it in the repository's **Actions** tab, and chooses\n")
	b.WriteString("**Review deployments**, the environment, and **Approve and deploy**. GitHub knows only\n")
	b.WriteString("the account: any person or program that acts with a reviewer's account, an AI agent\n")
	b.WriteString("included, can approve.\n\n")
	b.WriteString("### If a deployment fails\n\n")
	b.WriteString("The run says what went wrong, and in which definition. What was already made stays, and\n")
	b.WriteString("production is not started if an earlier environment failed. Correct it in a new pull\n")
	b.WriteString("request, and merge that: the deployment carries on from there.\n")
	return b.String()
}
