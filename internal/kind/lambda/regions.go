package lambda

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// notHeldToRegions is the calls that a function may still make in any Region, if its classification lists some. The
// module's regions.tf has the same, which a test checks.
//
//   - A model has its own check, and AWS chooses the Region of a call to a cross-Region profile.
//   - A global service answers from one place, so AWS takes each call as one to us-east-1. These have
//     settings, prices and logins, and none is a place for a project's data. Every Region has an STS, but its global
//     address counts as us-east-1 as well.
//
// AWS: https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_condition-keys.html#condition-keys-requestedregion
var notHeldToRegions = []string{
	"bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream",
	"account:*", "budgets:*", "ce:*", "cloudfront:*", "iam:*", "organizations:*", "route53:*", "route53domains:*", "shield:*", "sts:*",
}

// RegionInputs is the Regions in which the function may call AWS. The module adds the function's own, where its log
// and its traces are.
func (Kind) RegionInputs(_ map[string]any, rule schema.RegionRule) map[string]any {
	return map[string]any{"regions": RegionsIn(rule)} // kind.InputRegions, whose package imports this one
}

// RegionsIn is the Regions that a rule lets a function call, beside its own.
func RegionsIn(rule schema.RegionRule) []string {
	out := append([]string{}, rule.Allowed...)
	out = append(out, rule.Accepted...)
	slices.Sort(out)
	return slices.Compact(out)
}

// RegionsPolicy is the policy that the module gives the role for a rule, in a Region of its own. It is here for its size, as
// all the policies of a role share one limit.
func RegionsPolicy(rule schema.RegionRule, own string) string {
	regions := append(RegionsIn(rule), own)
	slices.Sort(regions)
	b, err := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{
		"Sid": "OnlyTheseRegions", "Effect": "Deny", "NotAction": notHeldToRegions, "Resource": "*",
		"Condition": map[string]any{"StringNotEquals": map[string]any{"aws:RequestedRegion": slices.Compact(regions)}},
	}}})
	if err != nil {
		panic(err) // unreachable: it is only text
	}
	return string(b)
}

// RegionsPolicySize is the longest that the policy can be, whatever the Region of the environment.
func RegionsPolicySize(rule schema.RegionRule) int {
	return utf8.RuneCountInString(RegionsPolicy(rule, strings.Repeat("x", naming.MaxRegionLength)))
}
