package perm

import "slices"

// changesMappings are the actions that choose the function of an event source mapping.
var changesMappings = []string{"lambda:CreateEventSourceMapping", "lambda:UpdateEventSourceMapping"}

// mappingDenial is what a policy gets when it allows the actions: IAM checks the tags
// of an event source mapping, and not those of the function that it calls. So a module
// could feed another project's function, whose role may read any queue. An ArnNotLike
// also holds for a call that does not name the function to IAM, so that is refused too.
//
// For an update, AWS holds both functions to the key, the one that the mapping has and the
// one that it is to get (measured, for SQS). So one that calls another project's function
// can be deleted, and not repaired.
func mappingDenial(actions []string) []Out {
	var denied []string
	for _, action := range changesMappings {
		if slices.ContainsFunc(actions, func(a string) bool { return canMatch(a, action) }) {
			denied = append(denied, action)
		}
	}
	if denied == nil {
		return nil
	}
	return []Out{{Sid: "OwnFunctionsOnly", Deny: true, Actions: denied, Resources: []string{"*"},
		Condition: []Operator{{"ArnNotLike", []Key{{"lambda:FunctionArn", []string{"arn:" + phPartition + ":lambda:" + phRegion + ":" + phAccount + ":function:" + phPrefix + "-*"}}}}},
		Why:       "An event source mapping may call only a function with this environment's names: its tags do not say whose function it calls."}}
}
