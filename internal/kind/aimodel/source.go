package aimodel

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// An ID is AWS's grammar for both sorts: a provider and a model, with more parts after a dot
// or a colon. So it has nothing of an ARN, a wildcard or Terraform's ${.
const (
	modelPattern = `^[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+(:[a-z0-9-]{1,63}){0,2}$`
	modelHint    = "the ID of a model, such as cohere.rerank-v3-5:0, or of a cross-Region profile, such as au.anthropic.claude-haiku-4-5-20251001-v1:0, and not an ARN or a pattern"
)

// source is what a profile is made from. The two have different ARNs.
type source int

const (
	sourceUnknown source = iota
	foundationModel
	crossRegion
)

// geographies are how the IDs of AWS's cross-Region profiles start.
var geographies = []string{"apac", "au", "ca", "eu", "global", "in", "jp", "us", "us-gov"}

// providers are how the IDs of models start, as far as rdk knows. They are only used to
// notice an ID that is not what it seems: a model of any other provider works.
var providers = []string{"ai21", "amazon", "anthropic", "cohere", "deepseek", "google", "luma", "meta", "minimax", "mistral", "moonshot",
	"moonshotai", "nvidia", "openai", "qwen", "stability", "twelvelabs", "writer", "xai", "zai"}

// sourceOf tells the two sorts of ID apart. AWS has no rule for it that can be read from the
// ID, so this goes by the first part: a known geography is a profile, and anything else is a
// provider, and so a model. The number of parts says nothing: deepseek.v3.2 is a model.
//
// Its limit is a geography that AWS adds later, whose profiles would look like models. Those
// are refused, and not guessed at, where they show: when a known provider follows the first
// part, or that part is as short as a country's code, which no provider's is.
func sourceOf(model string) (source, *schema.FieldError) {
	first, rest, _ := strings.Cut(model, ".")
	second, _, more := strings.Cut(rest, ".")
	if slices.Contains(geographies, first) {
		if !more {
			return sourceUnknown, &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: modelField,
				Summary: fmt.Sprintf("%q is %q, which starts with the geography %s as a cross-Region profile does, and has no provider and model after it", modelField, model, first),
				Hint:    "write the whole ID, such as au.anthropic.claude-haiku-4-5-20251001-v1:0"}
		}
		return crossRegion, nil
	}
	if more && slices.Contains(providers, second) || len(first) <= 2 {
		return sourceUnknown, &schema.FieldError{Code: diag.CodeModelSourceUnclear, Field: modelField,
			Summary: fmt.Sprintf("%q is %q, and rdk cannot tell whether that is a model or a cross-Region profile: it does not know the geography %q", modelField, model, first),
			Hint: "the geographies are " + strings.Join(geographies, ", ") + ": check the ID. If AWS has a new one, this needs a newer rdk; " +
				"until then, use a model or a profile of another geography, or make the profile in a module of your own (kind: terraform)"}
	}
	return foundationModel, nil
}

// validate is the kind's schema.Kind.Validate hook.
func validate(attrs map[string]any) *schema.FieldError {
	model, _ := attrs[modelField].(string)
	_, problem := sourceOf(model)
	return problem
}
