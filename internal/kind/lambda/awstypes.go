package lambda

import "sort"

// AWSTypeInfo says how generated code refers to one of the AWS types a
// definition may name with `{ aws: <Name> }`.
type AWSTypeInfo struct {
	ImportPath string // Go import path, e.g. github.com/aws/aws-lambda-go/events, or see ManagedImport
	GoType     string // type expression as written in generated code, e.g. events.S3Event
}

const eventsImport = "github.com/aws/aws-lambda-go/events"

// awsTypes is the one list of AWS types lambdas can take or return. The
// definition-file name is the key; it is not always the Go name
// (EventBridgeEvent is events.CloudWatchEvent, the name aws-lambda-go kept).
// Keep it sorted by name: the schema's Choices are derived from it and appear
// in error hints, where a stable order matters (DD-1).
var awsTypes = []struct {
	name string
	info AWSTypeInfo
}{
	{"APIGatewayV2HTTPRequest", AWSTypeInfo{eventsImport, "events.APIGatewayV2HTTPRequest"}},
	{"APIGatewayV2HTTPResponse", AWSTypeInfo{eventsImport, "events.APIGatewayV2HTTPResponse"}},
	{"EventBridgeEvent", AWSTypeInfo{eventsImport, "events.CloudWatchEvent"}},
	{"S3Event", AWSTypeInfo{eventsImport, "events.S3Event"}},
	{"SNSEvent", AWSTypeInfo{eventsImport, "events.SNSEvent"}},
	{"SQSEvent", AWSTypeInfo{eventsImport, "events.SQSEvent"}},
}

// callerTypes are those that only a definition which calls a function can ask for
// (schema.FunctionUse), as an author has no use for them.
var callerTypes = map[string]AWSTypeInfo{
	"SQSEventResponse": {eventsImport, "events.SQSEventResponse"},
	ListenRequest:      {ManagedImport + "live", "live.Request"},
	ListenResponse:     {ManagedImport + "live", "live.Response"},
	ScheduleStart:      {ManagedImport + "schedule", "schedule.Start"},
	ScheduleDone:       {ManagedImport + "schedule", "schedule.Done"},
	StepCall:           {ManagedImport + "step", "step.Call"},
	StepResult:         {ManagedImport + "step", "step.Result"},
}

// ListenRequest and ListenResponse are what AWS AppSync sends to a function that decides who may
// listen to live updates, and what it gets back. aws-lambda-go has no types for them, so they are
// in the runtime that the kind live-updates ships.
const (
	ListenRequest  = "LiveUpdatesRequest"
	ListenResponse = "LiveUpdatesResponse"
)

// ScheduleStart and ScheduleDone are what a schedule gives a function that it starts, and what that answers, which is
// nothing (DD-70). They are in the runtime that the kind schedule ships.
const (
	ScheduleStart = "ScheduleStart"
	ScheduleDone  = "ScheduleDone"
)

// StepCall and StepResult are what a step of a step function gives a function that it calls, and what that answers
// (DD-80). They are in the runtime that the kind stepfunction ships.
const (
	StepCall   = "StepCall"
	StepResult = "StepResult"
)

// ManagedImport starts the ImportPath of a type in rdk's own code in the project, in place of the
// project's module path and the managed directory.
const ManagedImport = "rdk-managed/"

// AWSTypeNames returns the AWS types that a definition can name, sorted. The slice is fresh.
func AWSTypeNames() []string {
	names := make([]string, len(awsTypes))
	for i, t := range awsTypes {
		names[i] = t.name
	}
	return names
}

// AWSType looks up a known AWS type by its definition-file name.
func AWSType(name string) (AWSTypeInfo, bool) {
	i := sort.Search(len(awsTypes), func(i int) bool { return awsTypes[i].name >= name })
	if i < len(awsTypes) && awsTypes[i].name == name {
		return awsTypes[i].info, true
	}
	info, ok := callerTypes[name]
	return info, ok
}
