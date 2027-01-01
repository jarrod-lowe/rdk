package stepfunction

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What outside the project may start jobs. rdk makes a role for each, which can start jobs of this step function and
// nothing else, and which only that one rule or role can use.

const (
	startersField = "starters"
	// StarterRule and StarterRole are the two sorts of a starter.
	StarterRule = "rule"
	StarterRole = "role"

	// maxStarters keeps the list, and what a deployment makes of it, of a size that someone can read.
	maxStarters = 20

	filled = `\$\{(?:account|region|partition)\}`
	inRule = `(?:[A-Za-z0-9._-]|` + filled + `)+`
	inRole = `(?:[A-Za-z0-9+=,.@_-]|` + filled + `)+`
)

// filledIn is what rdk fills in, as in extra_permissions. The module does that, as the value can be in the variables file of an
// environment.
var filledIn = []string{"account", "region", "partition"}

// startersInput is the module's input. What differs between environments is a reference by now, and in the others Terraform
// must not read what the module fills in.
func startersInput(starters map[string]any) map[string]any {
	out := map[string]any{}
	for key, s := range starters {
		one := map[string]any{}
		for sort, value := range s.(map[string]any) {
			text := value.(string)
			for _, name := range filledIn {
				text = strings.ReplaceAll(text, "${"+name+"}", "$${"+name+"}")
			}
			one[sort] = text
		}
		out[key] = one
	}
	return out
}

func startersSchema() schema.Field {
	return schema.Field{Name: startersField, Type: schema.ListType, NotEmpty: true, MaxItems: maxStarters,
		Description: "What outside this project may start jobs: rules of EventBridge in the same account and Region, and IAM roles, in any account. rdk makes a role for each, which can start jobs of this step function and nothing else. " +
			"No administrator has to approve one: whoever reviews the change to this file does. A function or a schedule of this project needs a connection instead.",
		Example: "[{ rule: account-closed }]",
		Item: &schema.Field{Type: schema.ObjectType,
			Description: "One starter: a rule or a role. Each is one value, or a value for each type of environment.",
			Example:     "{ rule: { default: account-closed-test, prod: account-closed } }",
			Fields: []schema.Field{
				{Name: StarterRule, Type: schema.StringType, LessSafe: schema.NoneLessSafe, ByType: true, MaxLen: 320, Placeholders: filledIn, Pattern: `^(?:` + inRule + `/)*` + inRule + `$`,
					PatternHint: "the name of one EventBridge rule, with no *, after its bus if that is not the default one, such as mail/account-closed",
					Description: "The name of an EventBridge rule, after its bus and a slash if that is not the account's default bus. ${account}, ${region} and ${partition} stand for those of the environment. Its owner sets rdk's role on its target.", Example: "account-closed"},
				{Name: StarterRole, Type: schema.StringType, LessSafe: schema.NoneLessSafe, ByType: true, MaxLen: 700, Placeholders: filledIn, Pattern: `^arn:(?:aws[a-z-]*|\$\{partition\}):iam::(?:[0-9]{12}|\$\{account\}):role/(?:` + inRole + `/)*` + inRole + `$`,
					PatternHint: "the whole ARN of one IAM role, such as arn:aws:iam::${account}:role/billing. It cannot be a user, the root of an account, or several roles with a *",
					Description: "The ARN of an IAM role, which can be in another account. ${account}, ${region} and ${partition} stand for those of the environment. It has to be there before the deployment, and switches to rdk's role to start a job.", Example: "arn:aws:iam::${account}:role/billing"},
			}}}
}

// StartersOf is the definition's starters, each with its sort and what the definition has for it.
func StartersOf(attrs map[string]any) []Starter {
	list, _ := attrs[startersField].([]map[string]any)
	var out []Starter
	for i, s := range list {
		for _, sort := range []string{StarterRule, StarterRole} {
			if value, ok := s[sort]; ok {
				out = append(out, Starter{Index: i, Sort: sort, value: value})
			}
		}
	}
	return out
}

// Starter is one of them.
type Starter struct {
	Index int
	Sort  string
	value any // a text, or a schema.ByType
}

// For is the rule or the role in environments of one type. It is empty if there is none, which internal/settings refuses.
func (s Starter) For(typ string) string {
	value := s.value
	if byType, ok := value.(schema.ByType); ok {
		value, _ = byType.In(typ)
	}
	text, _ := value.(string)
	if s.Sort == StarterRule {
		return strings.TrimPrefix(text, "default/") // as AWS leaves it out too
	}
	return text
}

// entry is its place in the module's input of names.
func (s Starter) entry() string { return "starter/" + strconv.Itoa(s.Index) }

// NameInput is where its role's name is in a naming.Table.
func (s Starter) NameInput() string { return naming.EntryInput(listening.NamesInput, s.entry()) }

// checkStarters refuses a starter that is none or two, and one that is there twice in some environment.
func checkStarters(attrs map[string]any) *schema.FieldError {
	list, _ := attrs[startersField].([]map[string]any)
	types := map[string]bool{schema.DefaultType: true}
	for i, s := range list {
		at := fmt.Sprintf("%s[%d]", startersField, i)
		wrong := func(summary, hint string) *schema.FieldError {
			return &schema.FieldError{Code: diag.CodeStepsStarter, Field: at, Summary: fmt.Sprintf("%q %s", at, summary), Hint: hint}
		}
		_, rule := s[StarterRule]
		_, role := s[StarterRole]
		switch {
		case rule && role:
			return wrong("has a rule and a role, and is one starter", "make two starters of it: - rule: ..., and - role: ...")
		case !rule && !role:
			return wrong("names nothing", "name a rule or a role, for example { rule: account-closed }")
		}
		for _, value := range s {
			if byType, ok := value.(schema.ByType); ok {
				for typ := range byType {
					types[typ] = true
				}
			}
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(types)) {
		first := map[string]int{}
		for _, s := range StartersOf(attrs) {
			value := s.For(typ)
			if value == "" {
				continue
			}
			before, twice := first[s.Sort+value]
			if first[s.Sort+value] = s.Index; !twice {
				continue
			}
			in := ""
			if typ != schema.DefaultType {
				in = " in environments of the type " + typ
			}
			at := fmt.Sprintf("%s[%d].%s", startersField, s.Index, s.Sort)
			return &schema.FieldError{Code: diag.CodeStepsStarter, Field: at,
				Summary: fmt.Sprintf("%q is %q%s, and so is %s[%d]", at, value, in, startersField, before),
				Hint:    "remove one of them: one role is enough for it"}
		}
	}
	return nil
}

// starterNames is the entries for the starters in the module's input of names.
func starterNames(attrs map[string]any) []string {
	var out []string
	for _, s := range StartersOf(attrs) {
		out = append(out, s.entry())
	}
	return out
}

// starterNeeds is the name of each one's role. It has a mark that comes from the rule or the role itself, so that it stays
// the same when the list is in another order.
func starterNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	var out []naming.Need
	for _, s := range StartersOf(attrs) {
		ns, err := naming.AWS("iam-role", env.Account)
		if err != nil {
			return nil, err
		}
		value := s.For(env.Type)
		sum := sha256.Sum256([]byte(s.Sort + ":" + value))
		out = append(out, naming.Need{Input: s.NameInput(), Label: fmt.Sprintf("role with which the %s %s starts jobs", s.Sort, value), Namespace: ns,
			Qualifier: "starter-" + hex.EncodeToString(sum[:4]), Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}})
	}
	return out, nil
}
