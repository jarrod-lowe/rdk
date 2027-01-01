package stepfunction

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// A step can use something that the definition connects to without a function (x-rdk-connection). The role then gets
// what a function's would from the same connection, and rdk fills in the arguments that say which table or bucket it
// is. What a step can do with each kind of thing is in directKinds.

// use is one thing that a step can do with a kind.
type use struct {
	// action is what the role needs for it.
	action string
	// profiles are those of the kind's that give it, for a message. A test compares them with the kind's own.
	profiles []string
}

// fill is an argument that rdk gives a step.
type fill struct {
	argument string
	// value is the name of what the connection gives, and host that only the host of that address is wanted. text is
	// for one that is the same for all.
	value string
	host  bool
	text  string
}

// directKind is what a step can do with one kind of thing.
type directKind struct {
	uses map[string]use // by asl.Direct's Action
	fill []fill
	// refused are arguments with which the role's policy lets nothing through, or which would leave it unchecked, and why.
	refused map[string]string
	// within is how a policy of the kind ends for what some arguments name, if nothing but a fixed text does: see
	// outside.
	within func(d asl.Direct) (argument, ending string)
}

const (
	customKind = "terraform"
	tableKind  = "dynamodb-table"
	bucketKind = "s3-bucket"
	vectorKind = "vector-bucket"
	modelKind  = "ai-model"
	apiKind    = "http-api"
	busKind    = eventbus.Name
	queueKind  = "queue"

	profileSetting = "profile"
	addOnly        = "add-only"
	// ifNoneMatch is the argument with which S3 never replaces a file. A bucket's profile add-only asks for it.
	ifNoneMatch = "IfNoneMatch"
	putObject   = "aws-sdk:s3:putObject"
)

// fixed is the text of an argument that no expression makes, or "".
func fixed(d asl.Direct, name string) string {
	a, _ := d.Argument(name)
	return a.Text
}

func named(argument, before string) func(asl.Direct) (string, string) {
	return func(d asl.Direct) (string, string) {
		if text := fixed(d, argument); text != "" {
			return argument, before + text
		}
		return "", ""
	}
}

// directKinds is by the kind's name. A custom Terraform module is not in it: a step can do with one whatever its
// profile lets it, and rdk fills in nothing.
//
// The Resources and their arguments: https://docs.aws.amazon.com/step-functions/latest/dg/integrate-optimized.html and
// https://docs.aws.amazon.com/step-functions/latest/dg/supported-services-awssdk.html
var directKinds = map[string]directKind{
	tableKind: {
		uses: map[string]use{
			"dynamodb:getItem":       {"dynamodb:GetItem", []string{"read-only", "read-write"}},
			"aws-sdk:dynamodb:query": {"dynamodb:Query", []string{"read-only", "read-write"}},
			"dynamodb:putItem":       {"dynamodb:PutItem", []string{"read-write"}},
			"dynamodb:updateItem":    {"dynamodb:UpdateItem", []string{"read-write"}},
			"dynamodb:deleteItem":    {"dynamodb:DeleteItem", []string{"read-write"}},
		},
		fill:    []fill{{argument: "TableName", value: "table_name"}},
		refused: map[string]string{"IndexName": "rdk's tables have no indexes"},
	},
	bucketKind: {
		uses: map[string]use{
			"aws-sdk:s3:getObject": {"s3:GetObject", []string{"read-only", "read-write"}},
			putObject:              {"s3:PutObject", []string{addOnly, "write-only", "read-write"}},
		},
		fill:   []fill{{argument: "Bucket", value: "bucket_name"}},
		within: named("Key", "/"),
	},
	queueKind: {
		uses: map[string]use{"sqs:sendMessage": {"sqs:SendMessage", []string{"send"}}},
		fill: []fill{{argument: "QueueUrl", value: "queue_url"}},
	},
	vectorKind: {
		uses: map[string]use{
			"aws-sdk:s3vectors:queryVectors":  {"s3vectors:QueryVectors", []string{"search"}},
			"aws-sdk:s3vectors:getVectors":    {"s3vectors:GetVectors", []string{"search"}},
			"aws-sdk:s3vectors:listVectors":   {"s3vectors:ListVectors", []string{"search"}},
			"aws-sdk:s3vectors:putVectors":    {"s3vectors:PutVectors", []string{"fill"}},
			"aws-sdk:s3vectors:deleteVectors": {"s3vectors:DeleteVectors", []string{"fill"}},
		},
		fill:    []fill{{argument: "VectorBucketName", value: "vector_bucket_name"}},
		refused: map[string]string{"IndexArn": "write IndexName, as rdk fills in the bucket's name beside it"},
		within:  named("IndexName", "/index/"),
	},
	modelKind: {
		uses: map[string]use{
			"bedrock:invokeModel": {"bedrock:InvokeModel", nil},
			// Not tried in AWS yet.
			"aws-sdk:bedrockruntime:converse": {"bedrock:InvokeModel", nil},
		},
		fill: []fill{{argument: "ModelId", value: "profile_arn"}},
		refused: map[string]string{
			"Input":  "AWS would read the prompt from a bucket, which the role may not: write the prompt in Body",
			"Output": "AWS would write the answer to a bucket, which the role may not: put the answer there with a step of its own",
		},
	},
	apiKind: {
		uses:    map[string]use{"apigateway:invoke": {"execute-api:Invoke", nil}},
		fill:    []fill{{argument: "ApiEndpoint", value: "url", host: true}, {argument: "AuthType", text: "IAM_ROLE"}},
		refused: map[string]string{"Stage": "rdk's APIs have one stage, which is not in their calls' addresses"},
		within: func(d asl.Direct) (string, string) {
			if method, path := fixed(d, "Method"), fixed(d, "Path"); method != "" && path != "" {
				return "Path", "/$default/" + method + "/" + strings.TrimPrefix(path, "/")
			}
			return "", ""
		},
	},
	// What rdk fills in is around what the author writes, and not beside it: see sending.
	busKind: {uses: map[string]use{asl.SendEvent: {eventbus.SendActions()[0], nil}}},
	Name: {
		uses: map[string]use{"states:startExecution": {startAction, []string{profileStart}}},
		fill: []fill{{argument: "StateMachineArn", value: arnKey}},
	},
}

// otherHints says more of an action that no kind has here, as it is easily taken for one that is.
var otherHints = map[string]string{
	"aws-sdk:sfn:startSyncExecution": "AWS would call this step a success even if the job failed. Use arn:aws:states:::states:startExecution.waitForTaskToken, and let the job's last step answer with the token",
}

func takes(k directKind) []string {
	var out []string
	for _, action := range slices.Sorted(maps.Keys(k.uses)) {
		out = append(out, "arn:aws:states:::"+action)
	}
	return out
}

// connectedAttr is where WithConnections puts the definition's other connections, by what they are to.
const connectedAttr = "things connected"

func thingsOf(attrs map[string]any) map[string][]emit.Connected {
	out, _ := attrs[connectedAttr].(map[string][]emit.Connected)
	return out
}

func directsOf(attrs map[string]any) []asl.Direct {
	m, _ := machineOf(attrs)
	return m.Directs
}

// fills are the arguments that rdk gives the step.
func fills(d asl.Direct, to []emit.Connected) []fill {
	out := slices.Clone(directKinds[to[0].Kind].fill)
	if adds, _ := addsFile(d, to); adds {
		out = append(out, fill{argument: ifNoneMatch, text: "*"})
	}
	return out
}

// addsFile says whether S3 takes the step's file only as a new one, so with the header ifNoneMatch. It is unsure if the
// connection has profiles for both, and an expression makes the file's name: then it is for the author to say.
func addsFile(d asl.Direct, to []emit.Connected) (adds, unsure bool) {
	if d.Action != putObject {
		return false, false
	}
	var only bool          // there is a profile that lets it only add files
	var replaces []string  // the ends of the ARNs of the files that it may also replace
	for _, c := range to { // the same statements as in the role
		statements, err := s3bucket.Statements(textOf(c.Settings, profileSetting), textOf(c.Settings, "folder"))
		if err != nil {
			continue // the resolver says so
		}
		for _, s := range statements {
			if !slices.Contains(s.Actions, "s3:PutObject") {
				continue
			}
			if len(s.Condition) > 0 {
				only = true
				continue
			}
			for _, r := range s.Resources {
				_, end, _ := r.Ref()
				replaces = append(replaces, end)
			}
		}
	}
	if !only {
		return false, false
	}
	if key := fixed(d, "Key"); key != "" {
		return !slices.ContainsFunc(replaces, func(end string) bool { return endsSo(end, "/"+key) }), false
	}
	return len(replaces) == 0, len(replaces) > 0 && !slices.Contains(replaces, "/*")
}

// checkDirect says what is wrong with the steps that use a connection, and with the connections that no step uses.
func checkDirect(attrs map[string]any, received []offer.Rendered) []schema.FieldError {
	var out []schema.FieldError
	file, things, functions := textOf(attrs, stepsField), thingsOf(attrs), usedOf(attrs)
	wrong := func(code string, at asl.Spot, summary, hint string) {
		out = append(out, schema.FieldError{Code: code, File: file, At: at.Line, Summary: at.Field + ": " + summary, Hint: hint})
	}
	used := map[string]bool{}
	for _, c := range callsOf(attrs) {
		used[c.Function] = true // CheckReceived says which word is right
	}
	for _, d := range directsOf(attrs) {
		if d.Connection == "" {
			continue
		}
		used[d.Connection] = true
		to := things[d.Connection]
		if _, is := functions[d.Connection]; is {
			wrong(diag.CodeStepsConnection, d.At, fmt.Sprintf("the step %q uses %q as a connection, and that is a function", d.Step, d.Connection),
				"write x-rdk-function: "+d.Connection+", with x-rdk-input and x-rdk-output, and no Resource")
			continue
		}
		if len(to) == 0 && slices.ContainsFunc((Kind{}).HeardEvents(attrs), func(h events.Heard) bool { return h.Bus == d.Connection }) {
			wrong(diag.CodeStepsConnection, d.At, fmt.Sprintf("the step %q uses %q, and the definition connects to that only for events that start a job", d.Step, d.Connection),
				"to send an event, add - { event: <its name> } to the connection")
			continue
		}
		if len(to) == 0 {
			out = append(out, schema.FieldError{Code: diag.CodeStepsConnection, File: file, At: d.At.Line, Connection: d.Connection,
				Summary: fmt.Sprintf("%s: the step %q uses %q, which the definition does not connect to", d.At.Field, d.Step, d.Connection),
				Hint:    fmt.Sprintf("add it to the connections of %q, with a profile that lets the step do this", textOf(attrs, "name"))})
			continue
		}
		checkUse(d, to, received, wrong)
	}
	if unused := checkOutside(attrs, wrong); unused != nil {
		out = append(out, *unused)
	}
	for _, name := range slices.Sorted(maps.Keys(things)) {
		if !used[name] && things[name][0].Kind != busKind { // see unsent
			out = append(out, schema.FieldError{Code: diag.CodeStepsConnection, Field: lambda.ConnectionField(name),
				Summary: fmt.Sprintf("no step in %s uses %q", file, name),
				Hint:    "remove the connection, or write x-rdk-connection: " + name + " in a step"})
		}
	}
	return append(out, unsent(attrs)...)
}

// checkUse checks one step against what its connection gives.
func checkUse(d asl.Direct, to []emit.Connected, received []offer.Rendered, wrong func(code string, at asl.Spot, summary, hint string)) {
	given := slices.DeleteFunc(slices.Clone(received), func(r offer.Rendered) bool { return r.Source() != d.Connection })
	if len(given) == 0 {
		return // the resolver says what is wrong with the connection
	}
	if to[0].Kind == customKind {
		checkCustom(d, given, wrong)
		return
	}
	k := directKinds[to[0].Kind]
	u, can := k.uses[d.Action]
	if !can {
		hint := "with one, a step can do " + strings.Join(takes(k), ", ")
		if more := otherHints[d.Action]; more != "" {
			hint = more
		}
		wrong(diag.CodeStepsAction, d.Resource, fmt.Sprintf("a step cannot do %s with %q, which is of the kind %s", d.Action, d.Connection, to[0].Kind), hint+". For anything else, call a function")
		return
	}
	if d.Waits && to[0].Kind != queueKind && to[0].Kind != Name {
		wrong(diag.CodeStepsAction, d.Resource, fmt.Sprintf("a step cannot wait for an answer from the kind %s", to[0].Kind), "remove .waitForTaskToken. A step can wait for one with a queue, a function or another step function")
		return
	}
	if region := textOf(to[0].Attrs, "region"); to[0].Kind == modelKind && region != "" {
		wrong(diag.CodeStepsNotYet, d.At, fmt.Sprintf("the model %q is in the Region %s, and a step can use only one in its own", d.Connection, region), "use a model whose definition has no region, or call a function")
		return
	}
	if !allowed(given, u.action, "") {
		hint := "connect with a profile that lets it"
		if len(u.profiles) > 0 {
			hint = "add { profile: " + strings.Join(u.profiles, " } or { profile: ") + " } to the connection to " + d.Connection
		}
		wrong(diag.CodeStepsAction, d.Resource, fmt.Sprintf("the connection to %q does not let the step %q do %s", d.Connection, d.Step, d.Action), hint)
		return
	}
	if to[0].Kind == busKind {
		checkSend(d, to, wrong)
		return
	}
	checkArguments(d, k, fills(d, to), wrong)
	if _, unsure := addsFile(d, to); unsure {
		if _, said := d.Argument(ifNoneMatch); !said {
			at := d.Resource
			if key, there := d.Argument("Key"); there {
				at = key.Spot
			}
			wrong(diag.CodeStepsUploadUnsure, at, fmt.Sprintf("the connection to %q lets the step %q replace files in some folders and only add them in others, and rdk does not know which folder this is", d.Connection, d.Step),
				"if it can be a folder with the profile "+addOnly+", write "+ifNoneMatch+`: "*" in the step's arguments: AWS refuses the file without it`)
		}
	}
	if k.within == nil {
		return
	}
	if argument, ending := k.within(d); argument != "" && !allowed(given, u.action, ending) {
		a, _ := d.Argument(argument)
		wrong(diag.CodeStepsArgument, a.Spot, fmt.Sprintf("the connection to %q does not let the step %q do this with %q", d.Connection, d.Step, a.Text),
			"correct the text, or what the definition's connection names: AWS would refuse this each time")
	}
}

// checkArguments refuses what rdk fills in, and what the role does not let through.
func checkArguments(d asl.Direct, k directKind, filled []fill, wrong func(code string, at asl.Spot, summary, hint string)) {
	var names []string
	for _, f := range filled {
		names = append(names, f.argument)
	}
	switch {
	case !d.Given:
		wrong(diag.CodeStepsArgument, d.Resource, fmt.Sprintf("the step %q does not say what to send", d.Step), "write Arguments, or Parameters in JSONPath. rdk adds "+strings.Join(names, " and "))
		return
	case d.Whole:
		wrong(diag.CodeStepsArgument, d.Resource, fmt.Sprintf("the arguments of the step %q are one expression, and rdk cannot add %s to that", d.Step, strings.Join(names, " and ")), "write each argument by its name, with an expression as its value")
		return
	}
	for _, name := range names {
		if a, there := d.Argument(name); there {
			wrong(diag.CodeStepsArgument, a.Spot, fmt.Sprintf("rdk fills in %s, from the connection to %q", name, d.Connection), "remove it")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(k.refused)) {
		if a, there := d.Argument(name); there {
			wrong(diag.CodeStepsArgument, a.Spot, fmt.Sprintf("a step with a connection cannot have %s", name), k.refused[name])
		}
	}
}

// services are the start of AWS's actions for the services whose name in a Resource is another one.
var services = map[string]string{"apigateway": "execute-api", "bedrockruntime": "bedrock", "sfn": "states", "eventbridge": "events", "cloudwatchlogs": "logs"}

// actionOf is the action that a Resource most likely needs: for a few of AWS's it is another one.
func actionOf(resource string) string {
	service, name, _ := strings.Cut(strings.TrimPrefix(resource, "aws-sdk:"), ":")
	if other, is := services[service]; is {
		service = other
	}
	if service == "bedrock" && strings.HasPrefix(name, "converse") {
		name = "invokeModel" // AWS has no action of that name
	}
	return service + ":" + strings.ToUpper(name[:1]) + name[1:]
}

// checkCustom checks a step that uses a custom Terraform module. rdk does not know what AWS asks for each action, so
// it says only when the profile has nothing at all for the service.
func checkCustom(d asl.Direct, given []offer.Rendered, wrong func(code string, at asl.Spot, summary, hint string)) {
	service, _, _ := strings.Cut(actionOf(d.Action), ":")
	if !slices.ContainsFunc(given, func(r offer.Rendered) bool {
		return hasService(actionsOf(r), service)
	}) && knownService[service] {
		wrong(diag.CodeStepsAction, d.Resource, fmt.Sprintf("the connection to %q lets the step %q do nothing with the service %s", d.Connection, d.Step, service),
			"add "+actionOf(d.Action)+" to a profile under access in the module's definition, or use another profile")
	}
	for _, name := range d.Outputs() {
		if !slices.ContainsFunc(given, func(r offer.Rendered) bool {
			p, is := r.Pair()
			return is && p.Key == (Kind{}).DeliveredKey(d.Connection, name.Text)
		}) {
			wrong(diag.CodeStepsArgument, name.Spot, fmt.Sprintf("the connection to %q gives no value %q", d.Connection, name.Text), "add it to values, in the profile under access in the module's definition")
		}
	}
}

// knownService are services whose actions start with the name that is in the Resource, or that services has.
var knownService = map[string]bool{"athena": true, "bedrock": true, "dynamodb": true, "events": true, "glue": true, "kinesis": true, "s3": true, "s3vectors": true, "sns": true, "sqs": true, "states": true, "execute-api": true}

// actionsOf is what a part of a connection lets the role do.
func actionsOf(r offer.Rendered) []string {
	if p, ok := r.Policy(); ok && p.Effect == "Allow" {
		return p.Actions
	}
	if p, ok := r.Document(); ok {
		return p.Actions
	}
	statements, _ := r.Access()
	var out []string
	for _, s := range statements {
		out = append(out, s.Actions...)
	}
	return out
}

// allowed says whether the policies let the role do the action with something whose ARN ends so, or with anything if
// ending is empty.
func allowed(given []offer.Rendered, action, ending string) bool {
	yes := false
	for _, r := range given {
		if ending == "" {
			yes = yes || slices.Contains(actionsOf(r), action)
			continue
		}
		p, ok := r.Policy()
		if !ok || !slices.Contains(p.Actions, action) || !slices.ContainsFunc(p.Resources, func(on string) bool { return covers(on, ending) }) {
			continue
		}
		if p.Effect == "Deny" {
			return false
		}
		yes = true
	}
	return yes
}

// covers says whether a policy's resource, which starts with a reference to what it is of, is for what ends so.
func covers(resource, ending string) bool {
	_, after, ref := strings.Cut(resource, "}")
	if !ref {
		return true
	}
	return endsSo(after, ending)
}

// endsSo says whether the end of a policy's resource, which can have a *, is for what ends so.
func endsSo(end, ending string) bool {
	pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(end), `\*`, "(?s:.*)") + "$"
	return regexp.MustCompile(pattern).MatchString(ending)
}

const (
	// markStart starts each mark for which the module puts something else. Where the author's own text has it, rdk
	// writes ownText, which is the value with no name: for that the module puts markStart.
	markStart = "@rdk-"
	ownText   = "@rdk-value@@"
)

// What the module puts in the place of these is in its main.tf.
func valueText(target, value string) string {
	return "@rdk-value@" + (Kind{}).DeliveredKey(target, value) + "@"
}

func hostText(target, value string) string {
	return "@rdk-host@" + (Kind{}).DeliveredKey(target, value) + "@"
}

// writer writes the steps as the root module has them.
type writer struct {
	things  map[string][]emit.Connected
	directs map[string]asl.Direct // by the step
	express bool
	// text is for the texts of the part that it writes.
	text func(string) string
}

func newWriter(attrs map[string]any) writer {
	w := writer{thingsOf(attrs), map[string]asl.Direct{}, isExpress(attrs), asText.Replace}
	for _, d := range directsOf(attrs) {
		w.directs[d.Step] = d
	}
	return w
}

// arguments is what a step sends that calls no function.
func (w writer) arguments(a asl.Arguments) any {
	d := w.directs[a.Step]
	to := w.things[d.Connection]
	if len(to) > 0 && to[0].Kind == customKind {
		w.text = func(s string) string {
			return replaceEach(outputPattern, s, func(name string) string { return valueText(d.Connection, name) })
		}
	}
	if d.Connection == "" {
		w.text = func(s string) string {
			return replaceEach(outsidePattern, s, func(name string) string { return outsideTexts[name] })
		}
	}
	given := w.part(a.Given)
	if len(to) > 0 && to[0].Kind == busKind {
		return sending(d, to, given)
	}
	out, _ := given.(map[string]any)
	if out == nil || len(to) == 0 {
		return given
	}
	for _, f := range fills(d, to) {
		switch {
		case f.host:
			out[f.argument] = hostText(d.Connection, f.value)
		case f.value != "":
			out[f.argument] = valueText(d.Connection, f.value)
		default:
			out[f.argument] = f.text
		}
	}
	return out
}

// output is what a step that sends an event passes on. In that of a module of the user's, rdk puts nothing: its bus is the
// user's to know.
func (w writer) output(o asl.Output) any {
	to := w.things[w.directs[o.Step].Connection]
	switch {
	case len(to) > 0 && to[0].Kind == busKind:
		return w.part(tested(o))
	case !o.Has:
		return "{% $states.result %}" // which is what a step without one passes on
	}
	return w.part(o.Given)
}

var outputPattern = regexp.MustCompile(`\$\{outputs\.([a-z][a-z0-9_]*)\}`)

// replaceEach puts something in the place of each match, by its first group, and keeps Terraform from reading the
// rest as an expression.
func replaceEach(pattern *regexp.Regexp, s string, with func(string) string) string {
	var b strings.Builder
	from := 0
	for _, at := range pattern.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(asText.Replace(s[from:at[0]]))
		b.WriteString(with(s[at[2]:at[3]]))
		from = at[1]
	}
	b.WriteString(asText.Replace(s[from:]))
	return b.String()
}
