package perm

import "slices"

const (
	createMapping = "lambda:CreateEventSourceMapping"
	updateMapping = "lambda:UpdateEventSourceMapping"
)

// mappingDenials is what a policy gets when it allows the actions: IAM checks the tags
// of an event source mapping, and not those of the function that it calls. So a module
// could feed another project's function, whose role may read any queue. An ArnNotLike
// also holds for a call that does not name the function to IAM, so that is refused too.
func mappingDenials(actions []string) []Out {
	can := func(action string) bool {
		return slices.ContainsFunc(actions, func(a string) bool { return canMatch(a, action) })
	}
	var out []Out
	if can(createMapping) {
		out = append(out, Out{Sid: "OwnFunctionsOnly", Deny: true, Actions: []string{createMapping}, Resources: []string{"*"},
			Condition: []Operator{{"ArnNotLike", []Key{{"lambda:FunctionArn", []string{"arn:" + phPartition + ":lambda:" + phRegion + ":" + phAccount + ":function:" + phPrefix + "-*"}}}}},
			Why:       "An event source mapping may be made only to a function with this environment's names: its tags do not say whose function it calls."})
	}
	// MEASUREMENT 4 (the raw Terraform design, "To measure in AWS") decides this one. An
	// update can move a mapping to another function, and AWS does not document whether
	// lambda:FunctionArn is then the old function or the new. If an update that moves one
	// to another project's function is refused by the condition above, add updateMapping
	// to that statement when it can be done, and delete this one. If not, this stays.
	if can(updateMapping) {
		out = append(out, Out{Sid: "NoMappingChanges", Deny: true, Actions: []string{updateMapping}, Resources: []string{"*"},
			Why: "No event source mapping may be changed, only made and deleted: a change could move it to another project's function."})
	}
	return out
}
