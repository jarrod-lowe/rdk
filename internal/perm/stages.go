package perm

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// API Gateway judges a stage that is created with tags by the stage's own tags
// and not by its API's (measured), so the project's tags do not stop the deploy
// role from adding a stage to another project's API. A statement that could do so
// brings a denial with it, unless a definition opens stages with a reason.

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

var (
	// opening is the only resource that opens stages.
	opening = regexp.MustCompile(`^arn:(?:[a-z-]+|\$\{partition\}):apigateway:(?:\*|\$\{region\}):\*?:(/apis|/restapis)/\*/stages$`)
	// stagePath is a resource that spells out where stages are created.
	stagePath = regexp.MustCompile(`(?i):apigateway:.*/stages/?$`)
)

// opens says which sort of API's stages a statement opens, if that is what it is.
func (s Statement) opens() (apiFamily, bool) {
	if !s.Untagged || len(s.Actions) != 1 || !strings.EqualFold(s.Actions[0], createStage) || len(s.Resources) != 1 {
		return apiFamily{}, false
	}
	m := opening.FindStringSubmatch(s.Resources[0])
	if m == nil {
		return apiFamily{}, false
	}
	i := slices.IndexFunc(apiFamilies, func(f apiFamily) bool { return f.path == m[1] })
	return apiFamilies[i], true
}

// stages checks a definition's statements that name the path of stages.
func (c *checker) stages(all []Statement) {
	for _, s := range all {
		if !slices.ContainsFunc(s.Resources, stagePath.MatchString) {
			continue
		}
		bad := func(why string) {
			c.add(diag.CodePermissionStages, s.field, fmt.Sprintf("%s names the path of an API's stages: %s", s.field, why),
				`to let modules make stages, add a statement with just Action: "apigateway:POST", Resource: "arn:aws:apigateway:*::/apis/*/stages" and without_tags; otherwise give /apis/* and let AWS make the stage with the API`)
		}
		f, ok := s.opens()
		switch {
		case !ok:
			bad("such a statement must have exactly that action, that resource and a reason")
		case len(s.Condition) > 0:
			bad("it lifts a denial and grants nothing itself, so a Condition would not be kept to")
		case !slices.ContainsFunc(all, func(o Statement) bool { return !o.Untagged && o.canDo(createStage, f.pattern()) }):
			bad(fmt.Sprintf("it lifts a denial and grants nothing itself, and this definition has no statement without a reason that allows changes to %s/*", f.path))
		}
	}
}
