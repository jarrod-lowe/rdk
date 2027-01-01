package stepfunction

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/asl"
)

// A step that calls no function has no retry_policy. Without a Retry of its own, it gets one of four parts: errors
// that cannot get better are not tried again, and nor is a wait for someone who did not answer. What AWS says is brief
// is tried again soon. Anything else has the waits of the default policy, which the module puts in.

// directSteps is the entry of retries that the module has for these steps. No function can have the name.
const directSteps = "direct_steps"

// retriesDirectly says whether a step that calls no function has the default policy's waits. rdk explain does not read
// the steps, so there it says whether one may have them.
func retriesDirectly(attrs map[string]any) bool {
	if _, read := machineOf(attrs); !read {
		return len(thingsOf(attrs)) > 0
	}
	for _, d := range directsOf(attrs) {
		if !d.OwnRetry {
			return true
		}
	}
	return false
}

// serviceErrors are the errors of one service that a Retry can name.
type serviceErrors struct {
	// prefix is what AWS writes before each: https://docs.aws.amazon.com/step-functions/latest/dg/supported-services-awssdk.html
	prefix string
	// hopeless are those that are the same at each try, and brief those that AWS has for a moment, beside the ones in
	// briefly.
	hopeless, brief []string
}

// errorsOf is by the start of an asl.Direct's Action. The names of the SDK's errors end in Exception here, whatever
// the service calls them. S3Exception is what AWS writes for all that S3 has no name for in the SDK: that a file with
// that name is there already (seen in the live test of 2027-01-01), which stays so, but also that S3 is busy. So it is
// tried again, but only soon, and not with the default policy's waits.
var errorsOf = map[string]serviceErrors{
	"dynamodb":               {"DynamoDB", []string{"ConditionalCheckFailedException", "ValidationException"}, []string{"ProvisionedThroughputExceededException", "RequestLimitExceededException"}},
	"aws-sdk:dynamodb":       {"DynamoDb", []string{"ConditionalCheckFailedException", "ValidationException"}, []string{"ProvisionedThroughputExceededException", "RequestLimitExceededException"}},
	"aws-sdk:s3":             {"S3", nil, []string{"S3Exception"}},
	"sqs":                    {"SQS", nil, nil},
	"aws-sdk:s3vectors":      {"S3Vectors", []string{"ValidationException"}, nil},
	"bedrock":                {"Bedrock", []string{"ValidationException"}, nil},
	"aws-sdk:bedrockruntime": {"BedrockRuntime", []string{"ValidationException"}, nil},
	// Of a refused event the answer says more than this, and the step then fails with an error that gets the policy's waits.
	"aws-sdk:eventbridgev2": {"EventBridgeV2", []string{"InvalidInputException"}, []string{"InternalException"}},
	"states":                {"StepFunctions", []string{"ExecutionAlreadyExistsException"}, nil},
	"apigateway":            {"ApiGateway", []string{"400", "401", "402", "403", "404", "405", "406", "407", "409"}, []string{"429", "502", "503", "504"}},
}

// briefly are the errors that any service can have for a moment.
var briefly = []string{"InternalServerErrorException", "InternalServerException", "SdkClientException", "ServiceUnavailableException", "ThrottlingException", "TooManyRequestsException"}

// directRetries is the Retry of a step that has none of its own. The first entry with an error is the one that counts.
func directRetries(r asl.DirectRetries, express bool) []any {
	var out []any
	never := func(errors []any) {
		if len(errors) > 0 {
			out = append(out, map[string]any{"ErrorEquals": errors, "MaxAttempts": 0})
		}
	}
	e := errorsOf[r.Action[:strings.LastIndex(r.Action, ":")]]
	with := func(names ...string) []any {
		var all []any
		for _, n := range names {
			all = append(all, e.prefix+"."+n)
		}
		return all
	}
	never(with(e.hopeless...))
	if r.Waits { // nobody answered in time: asking again would double the time that the author gave
		never([]any{"States.HeartbeatTimeout", "States.Timeout"})
	}
	if e.prefix != "" {
		first, tries := 2, 6
		if express {
			first, tries = 1, 3
		}
		out = append(out, map[string]any{"ErrorEquals": with(append(append([]string{}, e.brief...), briefly...)...),
			"IntervalSeconds": first, "MaxAttempts": tries, "BackoffRate": 2, "JitterStrategy": "FULL"})
	}
	return append(out, "@rdk-retry@"+directSteps+"@")
}
