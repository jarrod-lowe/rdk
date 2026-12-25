package lambda

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	profileInvoke = "invoke"

	outputARN  = "function_arn"
	outputName = "function_name"

	profilePoll = "poll"

	// s3Services is how every principal of S3 starts: s3.amazonaws.com, a
	// region's and China's. It needs the account beside the source, because a
	// bucket's ARN does not hold one, and anyone may take the name of a bucket that
	// is deleted. The permission's module refuses any other source with no account.
	s3Services = "s3."
)

// Outputs lists what other definitions may refer to.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN, outputName} }

// Offer is what a module that starts the function may ask for (DD-23): that an
// AWS service may call it, for one thing the module creates. The connection is
// declared there and not here, because a trigger belongs to its source (DD-6).
// profile has one choice and is required, so that another can be added without
// changing what an existing definition means.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Being called by an AWS service, for a schedule, an API or a notification that a Terraform module creates; and the function's ARN and name.",
		Requires:    []offer.Capability{offer.Service},
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType, Required: true, Choices: []string{profileInvoke}, PlannedChoices: []string{profilePoll},
				Description: "invoke: an AWS service calls the function. rdk creates the permission for it.",
				Example:     "invoke"},
			{Name: "service", Type: schema.StringType, Required: true,
				Pattern:     `^[a-z0-9-]+(\.[a-z0-9-]+)*\.amazonaws\.com(\.cn)?$`,
				PatternHint: "an AWS service's principal",
				Description: "The AWS service that calls the function.",
				Example:     "events.amazonaws.com"},
			{Name: "source", Type: schema.StringType, Required: true,
				Pattern:     `^[a-z][a-z0-9_]*([/:][A-Za-z0-9_.*$:/-]*)?$`,
				PatternHint: "one of the module's outputs, with an optional fixed ending that starts with / or :",
				Description: "The module's output that holds the ARN of what calls the function. A fixed ending is added as it is, where * matches anything.",
				Example:     "rule_arn"},
			{Name: "permission_first", Type: schema.BoolType, Default: true,
				Description: "Whether the module gets the function's ARN only once the permission exists, so that nothing is refused at first. " +
					"Set it to false if the source is made from the function's ARN or name, as an alarm or a Cognito user pool is: waiting is then a cycle, which Terraform refuses.",
				Example: "false"},
			{Name: "access", Type: schema.StringType, Planned: true,
				Description: "What the function may do with the module's own resources, as one of the module's `access` profiles.",
				Example:     "consume"},
		},
	}
}

// Edge says what a connection to the function means.
func (Kind) Edge(settings map[string]any) offer.Edge {
	service, _ := settings["service"].(string)
	return offer.Edge{Type: profileInvoke, Description: "calls, through " + service + ",", Data: offer.DataToTarget}
}

// Effects is the permission for the service, and the function's ARN and name.
func (Kind) Effects(_ string, _, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	if profile, _ := settings["profile"].(string); profile != profileInvoke {
		return nil, fmt.Errorf("lambda: unknown profile %q (parse should have rejected it)", profile)
	}
	service, _ := settings["service"].(string)
	source, _ := settings["source"].(string)
	first, ok := settings["permission_first"].(bool)
	if !ok {
		return nil, fmt.Errorf("lambda: permission_first is %T, not a bool (parse should have set it)", settings["permission_first"])
	}
	output, suffix := source, ""
	if i := strings.IndexAny(source, "/:"); i >= 0 {
		output, suffix = source[:i], source[i:]
	}
	effects := []offer.Effect{offer.Permission(offer.ServicePermission{
		Output: outputARN, Action: "lambda:InvokeFunction", Service: service, Source: offer.RefTo(output, suffix), SourceAccount: strings.HasPrefix(service, s3Services), First: first,
	})}
	if offer.Has(consumer, offer.KeyValue) {
		effects = append(effects,
			offer.Pair(outputARN, offer.RefTo(outputARN, ""), offer.UnknownLength()),
			offer.Pair(outputName, offer.RefTo(outputName, ""), offer.UnknownLength()),
		)
	}
	return effects, nil
}
