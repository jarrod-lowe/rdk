// Package queue is the queue resource kind: an SQS queue that gives its messages to a
// function one at a time, tries again after waits that a policy chooses, and sets aside a
// message that keeps failing (DD-44). It connects to that function (DD-71), and without one it only
// holds messages. It can connect to event buses too, and gets their events (DD-64).
package queue

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	messageField    = "message"
	retryField      = "retry_policy"
	concurrentField = "max_concurrent"
	perCallField    = "messages_per_call"
	sendersField    = "senders"
	protectionField = "deletion_protection"
	delayField      = "delay_policy"
	waitsSetting    = "waits_seconds"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultMaxConcurrent   = 5
	defaultMessagesPerCall = 1
	defaultProtection      = true
	defaultSetAside        = 1
	defaultOldestMinutes   = 15
	defaultDelay           = 0

	// maxDelaySeconds is SQS's limit:
	// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-delay-queues.html
	maxDelaySeconds = 900

	// maxWaitSeconds is 11 hours. SQS hides a message for 12 hours at most, counted from when
	// the function got it, and the function may have run for a while by then.
	maxWaitSeconds = 11 * 60 * 60
	// maxWaits keeps all the waits together under the 14 days that SQS keeps a message for, with
	// 15 minutes for each try and some time to spare: SQS would else delete one that still has
	// tries, and never set it aside.
	maxWaits = 28
)

// defaultWaits are the waits of the default policy: 1, 5, 15 and 60 minutes.
func defaultWaits() []int { return []int{60, 300, 900, 3600} }

// Name is the kind's name.
const Name = "queue"

// Kind is the queue resource kind.
type Kind struct {
	module fs.FS
}

// New returns the queue kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: listening.Module(sub)}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that a queue accepts.
func (Kind) Policies() []string { return []string{"policy/queue"} }

func intp(n int) *int { return &n }

// Schema returns the queue kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "An SQS queue. It connects to a function and gives it the messages one at a time, tries a failed one again after longer and longer waits, " +
			"and sets aside a message that keeps failing, alone. Without a function it only holds messages. It can also connect to an event-bus, with a function or without, to get events that tables send.",
		Validate: validate,
		Moved:    moved,
		CallFields: []schema.Field{
			{Name: messageField, Type: schema.TypeRefType,
				Description: "The Go type of a message, which is yours to write: { type: <Name> }. A message is JSON. rdk makes the type's file once. A connection has either this or schemas.",
				Example:     "{ type: IndexJob }"},
			schema.NamesSchemas("The schemas of the project that the messages can be of, in place of message. With one, the function has one method, as with message. With several, it has one for each, named for the queue and the schema, and each of the schemas needs the same required field, such as type, with a different const in it: "+
				"rdk picks the method by that. A message is not checked against its schema.", "[index-job]", 0),
			{Name: retryField, Type: schema.IdentifierType, EntriesIn: "retries",
				Description: "How often a failed message is tried again, and after how long, by a name that a policy of yours defines. The default is a policy's. " +
					"The default policy waits for 1, 5, 15 and 60 minutes, which makes five tries.",
				Example: "patient",
				Entry: []schema.Field{
					{Name: waitsSetting, Type: schema.ListType, LessSafe: schema.NoneLessSafe, MaxItems: maxWaits, RdkDefault: defaultWaits(),
						Item: &schema.Field{Type: schema.IntType, Min: intp(1), Max: intp(maxWaitSeconds),
							Description: "How long to wait after one failed try, in seconds. At most 11 hours.", Example: "60"},
						Description: fmt.Sprintf("The wait after each failed try, in seconds, at most %d of them. The first try and one after each wait are all the tries that a message gets. "+
							"With no waits, [], it gets one.", maxWaits),
						Example: "[60, 300, 900, 3600]"},
				}},
			{Name: concurrentField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(2), Max: intp(1000), RdkDefault: defaultMaxConcurrent,
				Description: fmt.Sprintf("The most copies of the function that this queue runs at once. The default is a policy's, or %d.", defaultMaxConcurrent),
				Example:     "5"},
			{Name: perCallField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(10), RdkDefault: defaultMessagesPerCall,
				Description: fmt.Sprintf("How many messages AWS may give the function in one call. The function's timeout is for all of them together, and if it crashes, all of them are tried again. The default is a policy's, or %d.", defaultMessagesPerCall),
				Example:     "1"},
			alarm.PolicyField("the queue", fmt.Sprintf("%d set-aside message, and for one that has waited %d minutes", defaultSetAside, defaultOldestMinutes),
				alarm.Count("set_aside", defaultSetAside, "set-aside messages"),
				alarm.Minutes("oldest_minutes", defaultOldestMinutes, "a message that is not handled")),
		},
		Data: schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the queue's name in AWS from it. The function's method for a message has it too: IndexMail for index-mail.",
				Example:     "index"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this queue is for. It is also the queue's Purpose tag, where a character that SQS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Emails that wait to be indexed"},
			schema.DataClassificationField(),
			{Name: delayField, Type: schema.IdentifierType, EntriesIn: "delays",
				Description: "How long each new message waits before its first try, whoever sent it, by a name that a policy of yours defines. The default is a policy's. " +
					"The default policy has no delay.",
				Example: "settle",
				Entry: []schema.Field{
					{Name: "delay_seconds", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(0), Max: intp(maxDelaySeconds), RdkDefault: defaultDelay,
						Description: "How long a new message waits, in seconds. At most 900, which is 15 minutes.", Example: "120"},
				}},
			{Name: sendersField, Type: schema.ListType, NotEmpty: true, MaxItems: 20,
				Description: "What outside this project may send to the queue: rules of EventBridge, and IAM roles, in the same account and Region. A function of this project needs a connection instead.",
				Example:     "[{ rule: mail-arrived }]",
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One sender: a rule, with its bus if that is not the default one, or a role. Each is one name, or a name for each type of environment.",
					Example:     "{ rule: { default: mail-arrived-test, prod: mail-arrived } }",
					Fields: []schema.Field{
						{Name: "rule", Type: schema.StringType, LessSafe: schema.NoneLessSafe, ByType: true, Pattern: `^[A-Za-z0-9._-]{1,64}$`, PatternHint: "the name of an EventBridge rule: up to 64 letters, digits, dots, dashes and underscores",
							Description: "The name of an EventBridge rule.", Example: "mail-arrived"},
						{Name: "bus", Type: schema.StringType, LessSafe: schema.NoneLessSafe, ByType: true, Pattern: `^[A-Za-z0-9._-][A-Za-z0-9/._-]{0,255}$`, PatternHint: "the name of an event bus: up to 256 letters, digits, slashes, dots, dashes and underscores",
							Description: "The event bus of the rule. Leave it out for the account's default bus.", Example: "mail"},
						{Name: "role", Type: schema.StringType, LessSafe: schema.NoneLessSafe, ByType: true, Pattern: `^([A-Za-z0-9+=,.@_-]+/)*[A-Za-z0-9+=,.@_-]{1,64}$`, PatternHint: "the name of an IAM role, after its path if it has one, such as services/mailer",
							Description: "The name of an IAM role, after its path if it has one. The role must exist before the queue is deployed.", Example: "mailer"},
					}}},
			schema.EncryptionKeyField("the queue's messages, those that it sets aside, and its records of events that did not reach it", "New messages use the key. Those that are there already keep what they have."),
			schema.OldEncryptionKeysField("Once every message from before is gone, which takes 14 days at most, remove it from here."),
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the queue is refused. Default true. To delete a queue, set this to false and deploy, and then remove the definition and deploy again. All messages go with it.",
				Example:     "false"},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	if wrong := encryptionkey.CheckOld(attrs); wrong != nil {
		return wrong
	}
	senders, _ := attrs[sendersField].([]map[string]any)
	for i, s := range senders {
		at := fmt.Sprintf("%s[%d]", sendersField, i)
		_, rule := s["rule"]
		_, bus := s["bus"]
		_, role := s["role"]
		wrong := func(summary, hint string) *schema.FieldError {
			return &schema.FieldError{Code: diag.CodeQueueSender, Field: at, Summary: fmt.Sprintf("%q %s", at, summary), Hint: hint}
		}
		switch {
		case rule && role:
			return wrong("has a rule and a role, and is one sender", "make two senders of it: - rule: ..., and - role: ...")
		case bus && !rule:
			return wrong("has a bus and no rule: a bus does not send, its rules do", "add the rule's name")
		case !rule && !role:
			return wrong("names nothing", "name a rule or a role, for example { rule: mail-arrived }")
		}
	}
	return nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from
// internal/settings, and the module has rdk's own values for what nobody says. The function's
// three values are inputs of their own, and not one object, as the queue itself needs only
// the timeout, which does not depend on the function: a function can so send to its own queue.
func (k Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := map[string]any{"description": attrs["description"]}
	for _, name := range []string{concurrentField, perCallField, protectionField} {
		if v, ok := attrs[name]; ok {
			inputs[name] = v
		}
	}
	if f := lambda.FunctionOf(attrs); f != "" {
		inputs["function_arn"] = "${module." + f + ".function_arn}"
		inputs["function_role_name"] = "${module." + f + ".role_name}"
		inputs["function_timeout_seconds"] = "${module." + f + ".timeout_seconds}"
	}
	if heard := k.HeardEvents(attrs); len(heard) > 0 {
		inputs["events"] = listening.Input(heard)
	}
	switch senders := attrs[sendersField].(type) {
	case nil:
	case map[string]any: // see schema.Field.ByType
		inputs[sendersField] = senders
	default:
		return nil, fmt.Errorf("queue: internal error: the senders still have a value for each type of environment")
	}
	maps.Copy(inputs, encryptionkey.Inputs(attrs))
	return inputs, nil
}

// References is the key that encrypts the messages.
func (Kind) References(attrs map[string]any) []offer.Reference {
	return encryptionkey.References(attrs)
}

// KeyGrants is what outside the project may send: to send to a queue with a key takes the use of that key.
func (Kind) KeyGrants(attrs map[string]any) schema.KeyGrants {
	return schema.KeyGrants{Senders: attrs[sendersField] != nil}
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string {
	return []string{"name", "set_aside_alarm_name", "set_aside_name", "stopped_alarm_name", "waiting_alarm_name"}
}

// MakesAlarms reports whether there is a function, or there are events to get: what another queue holds may
// wait.
func (k Kind) MakesAlarms(attrs map[string]any) bool {
	return lambda.FunctionOf(attrs) != "" || k.listens(attrs)
}

// ShownOnDashboard marks the module as one that says what the dashboard shows of a queue.
func (Kind) ShownOnDashboard() {}

// maxQueueName is SQS's limit:
// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/quotas-queues.html
const maxQueueName = 80

// NameNeeds is the queue's name, that of the queue for the messages that are set aside, and those
// of the alarms. All but the first are asked for without a function too, so that one can be added
// without a surprise. A queue that gets events has more (package listening).
func (k Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("sqs-queue", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	shape := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxQueueName}
	later := ""
	if lambda.FunctionOf(attrs) == "" {
		later = " (only made once there is a function)"
	}
	asideAlarm, err := alarm.Need(env, "set_aside_alarm_name", "alarm for set-aside messages"+later, "set-aside")
	if err != nil {
		return nil, err
	}
	waitingAlarm, err := alarm.Need(env, "waiting_alarm_name", "alarm for messages that wait"+later, "waiting")
	if err != nil {
		return nil, err
	}
	stoppedAlarm, err := alarm.Need(env, "stopped_alarm_name", "alarm for a stopped queue"+later, "stopped")
	if err != nil {
		return nil, err
	}
	forEvents, err := listening.Needs(k.HeardEvents(attrs), env)
	if err != nil {
		return nil, err
	}
	return append([]naming.Need{
		{Input: "name", Label: "queue", Namespace: ns, Shape: shape},
		{Input: "set_aside_name", Label: "set-aside queue" + later, Namespace: ns, Shape: shape, Qualifier: "set-aside"},
		asideAlarm, waitingAlarm, stoppedAlarm,
	}, forEvents...), nil
}

const (
	outputARN  = "arn"
	outputName = "name"
	outputURL  = "url"
	// outputURLByName is the same address, from variables only.
	outputURLByName = "url_by_name"
	// outputForFunction is what the function's code has to know of the queue.
	outputForFunction = "for_function"
)

// Outputs lists what other definitions may refer to. None gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN, outputName, outputURL} }

// Publishable is where the queue is, for code that sends to it, and its ARN, which a rule of
// EventBridge needs. Another project still needs to be one of the senders (DD-43).
func (Kind) Publishable(map[string]any) offer.Publishable {
	return offer.Publishable{Values: []offer.PublishableValue{{Name: "arn", Output: outputARN}, {Name: "url", Output: outputURL}}}
}

// urlKey is the value that a consumer that sends gets besides.
const urlKey = "queue_url"

const profileSend = "send"

// Offer is the leave to send.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Leave to send messages to the queue, and its address.",
		Requires:    []offer.Capability{offer.Principal},
		Settings: []schema.Field{
			profileSetting(),
			schema.NamesSchemas("The schemas of the messages that the consumer sends. rdk apply checks that the queue's function takes them, and a function gets a method to send each of them. Nothing checks the messages themselves.", "[index-job]", 0),
		},
	}
}

// Offers is that, but for a consumer that sends one message which its definition says, such as a schedule: that
// message is then all there is to say (DD-70).
func (k Kind) Offers() []offer.Offer {
	return []offer.Offer{{
		Description: "Being sent one message.",
		Requires:    []offer.Capability{offer.Principal, offer.SendsMessage},
		Settings: []schema.Field{
			{Name: offer.MessageSetting, Type: schema.FreeType, LessSafe: schema.NoneLessSafe, Required: true,
				Description: "The message, which is sent as JSON, in the form that the queue's Go type expects. Without schemas, rdk cannot check that it fits the type: one that does not is set aside, with an alarm. " +
					"In a text, ${due_at} becomes the time that the run was due, in UTC.",
				Example: `{ task: daily-sweep, due: "${due_at}" }`},
			schema.NamesSchemas("The schema of the message, as a list of one. rdk apply checks the message against it, and fills in the fixed values that it requires.", "[daily-sweep]", 1),
		},
	}, {
		Description: "Leave to send messages to the queue, for the steps of a step function.",
		Requires:    []offer.Capability{offer.Principal, offer.CallsFunctions},
		Settings:    []schema.Field{profileSetting()},
	}, k.Offer()}
}

func profileSetting() schema.Field {
	return schema.Field{Name: "profile", Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{profileSend}, Default: profileSend,
		Description: "What the consumer may do: send messages. It can neither read nor delete them. Default send.",
		Example:     profileSend}
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: profileSend, Description: "sends messages to", Data: offer.DataToTarget, Carries: offer.CarriesData}
}

// Effects is what a connection gives: sending, to this queue only, and the queue's address.
// To send to a queue with a key of the project's own, the sender needs both uses of the key:
// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-key-management.html
func (Kind) Effects(_ string, attrs, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	if profile, _ := settings["profile"].(string); profile != profileSend && !offer.Has(consumer, offer.SendsMessage) {
		return nil, fmt.Errorf("queue: unknown profile %q (parse should have rejected it)", profile)
	}
	effects := []offer.Effect{offer.Policy("Allow", []string{"sqs:SendMessage"}, []offer.Value{offer.RefTo(outputARN, "")})}
	for _, s := range encryptionkey.Use(attrs, "sqs", encryptionkey.Decrypt, encryptionkey.GenerateDataKey) {
		effects = append(effects, offer.PolicyWith(s))
	}
	if offer.Has(consumer, offer.KeyValue) {
		url := outputURL
		if offer.Has(consumer, offer.CallsFunctions) { // a step function, whose steps AWS checks in the plan only if all in them is known
			url = outputURLByName
		}
		effects = append(effects, offer.Pair(urlKey, offer.RefTo(url, ""), urlLength(names)))
	}
	return effects, nil
}

// urlLength is the length of the queue's address, in bytes. An empty name, or none, is an
// environment where the name is not known.
func urlLength(names []string) offer.Length {
	const (
		shortest = len("https://sqs.us-east-1.amazonaws.com/123456789012/")
		longest  = len("https://sqs..amazonaws.com.cn/123456789012/") + naming.MaxRegionLength
	)
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(shortest + 1)
	}
	least, most := len(names[0]), len(names[0])
	for _, n := range names {
		least, most = min(least, len(n)), max(most, len(n))
	}
	return offer.Between(shortest+least, longest+most)
}

// CallsFunctions is the function that handles the messages, if there is one.
func (Kind) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	f := lambda.FunctionOf(attrs)
	if f == "" {
		return nil
	}
	name, _ := attrs["name"].(string)
	var out []schema.FunctionUse
	// The function is told of the queue once, however many methods it has for it.
	tells := len(`{"":{"name":"","waits_seconds":[]}}`) + 2*len(name)
	for i, m := range methodsOf(attrs) {
		if i > 0 {
			tells = 0
		}
		out = append(out, schema.FunctionUse{
			Function: f, Field: lambda.ConnectionField(f), MessageField: lambda.SettingField(f, messageField), Shared: true,
			Unknown: diag.CodeConnectionTargetUnknown, Stated: diag.CodeQueueFunctionTypes,
			Input: "SQSEvent", Output: "SQSEventResponse", Package: packageOf(f),
			Message: m.message, Method: m.name,
			Tells: outputForFunction, TellsBytes: tells,
		})
	}
	return out
}

// method is one that the function has for the queue.
type method struct {
	name    string
	message schema.TypeRef
	// file is the start of the name of its file.
	file string
}

// methodsOf is the method for the queue's messages, or one for each of several schemas.
func methodsOf(attrs map[string]any) []method {
	name, _ := attrs["name"].(string)
	message, _ := attrs[messageField].(schema.TypeRef)
	named, _ := attrs[schema.SchemasField].([]string)
	if len(named) == 1 {
		message = schema.TypeRef{Schema: named[0]}
	}
	if len(named) < 2 {
		return []method{{schema.GoName(name), message, strings.ReplaceAll(name, "-", "_")}}
	}
	var out []method
	for _, s := range named {
		out = append(out, method{schema.GoName(name) + schema.SchemaGoName(s), schema.TypeRef{Schema: s}, strings.NewReplacer("-", "_", "/", "_").Replace(name + "-" + s)})
	}
	return out
}

// Catalogue is the README's list of queues.
func (Kind) Catalogue() (title, item, text string) {
	return "Queues", "Queue", catalogueText
}

// CatalogueItem is what the README says of one queue.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	facts := functionFacts(attrs)
	if heard := k.HeardEvents(attrs); len(heard) > 0 {
		facts = append(facts, schema.Fact{Name: "Events", Value: listening.Text(heard)})
	}
	return facts
}

func functionFacts(attrs map[string]any) []schema.Fact {
	f := lambda.FunctionOf(attrs)
	if f == "" {
		return []schema.Fact{{Name: "Function", Value: "none, so it only holds messages"}}
	}
	facts := []schema.Fact{{Name: "Function", Value: f, Code: true}}
	for _, m := range methodsOf(attrs) {
		of := ", for a " + m.message.Type
		if m.message.Schema != "" {
			of = ", for the schema " + m.message.Schema
		}
		facts = append(facts, schema.Fact{Name: "Method", Value: m.name + of, Code: true})
	}
	return facts
}

// DataHandled says that the messages are in the environment's Region, those that were set aside too.
func (Kind) DataHandled(attrs map[string]any, _ schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.KeyOf(attrs)}
}
