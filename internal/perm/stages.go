package perm

import "slices"

// API Gateway judges a stage that is created with tags by the stage's own tags
// and not by its API's (measured), so the project's tags do not stop the deploy
// role from adding a stage to another project's API. A statement that could do so
// brings a denial with it, unless a statement with a reason can make a stage too.

// apiFamily is one of API Gateway's two sorts of API.
type apiFamily struct {
	path   string // in an ARN
	denial string // the Sid of the denial of stages
	name   string // for a person
	open   string // whose APIs the deploy role can add a stage to when stages are open
}

// Both sorts were measured. A stage with this project's tags can be made on any HTTP
// API. On a REST API it can if that has no tags; one with another project's is refused.
var apiFamilies = []apiFamily{
	{"/apis", "NoTaggedStages", "HTTP API", "any HTTP API in this account, another project's included"},
	{"/restapis", "NoTaggedRestStages", "REST API", "any REST API in this account that has no tags, whoever's it is"},
}

const createStage = "apigateway:POST"

func (f apiFamily) stages() string { return f.path + "/*/stages" }

// pattern is the resource of a stage's creation, for canMatch.
func (f apiFamily) pattern() string { return "arn:*:apigateway:*:*:" + f.stages() }

// opens says whose APIs a statement opens the stages of, for the approver. It takes the
// denial away for every statement, so one with a condition does not: its limit would not
// be kept.
func (s Statement) opens() []apiFamily {
	return slices.DeleteFunc(slices.Clone(apiFamilies), func(f apiFamily) bool {
		return !s.Untagged || len(s.Condition) > 0 || !s.canDo(createStage, f.pattern())
	})
}
