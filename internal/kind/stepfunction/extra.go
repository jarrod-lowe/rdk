package stepfunction

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// A step without a connection uses something that rdk does not manage. What the role may do with it is the author's to
// write, and an administrator's to approve: it is a profile as those in the access of a custom Terraform module are.

const (
	extraField = "extra_permissions"
	inputExtra = "extra_permissions"
	// projectText and partitionText are where the module puts the project's name and the partition.
	projectText   = "@rdk-project@"
	partitionText = "@rdk-partition@"
)

func extraOf(attrs map[string]any) []perm.Statement {
	out, _ := attrs[extraField].([]perm.Statement)
	return out
}

// Access is the extra permissions, as one profile. It implements kind.Accessor.
func (Kind) Access(attrs map[string]any) []perm.Profile {
	statements := extraOf(attrs)
	if len(statements) == 0 {
		return nil
	}
	return []perm.Profile{{Name: extraField, Description: textOf(attrs, "description"), Statements: statements}}
}

// UsesProject marks the module as one that puts the project's name in the steps and in their extra permissions.
func (Kind) UsesProject() {}

// checkExtra checks the statements by themselves.
func checkExtra(attrs map[string]any) *schema.FieldError {
	statements := extraOf(attrs)
	if len(statements) == 0 {
		return nil
	}
	for _, p := range perm.CheckDescription("description", textOf(attrs, "description")) {
		return &schema.FieldError{Code: p.Code, Field: p.Field, Summary: p.Summary, Hint: p.Hint}
	}
	for _, use := range perm.Outputs(statements) {
		return &schema.FieldError{Code: diag.CodePermissionBadPlaceholder, Field: use.Field,
			Summary: fmt.Sprintf("%q names the output %q, and a step function has none to name there", use.Field, use.Name),
			Hint:    "write the ARN. For something of this project's, connect to it in place of this"}
	}
	for _, s := range statements {
		for _, a := range s.Actions {
			if service, _, _ := strings.Cut(strings.ToLower(a), ":"); service == "secretsmanager" {
				return &schema.FieldError{Code: diag.CodeStepsSecret, Field: fmt.Sprintf("%s[%d].Action", extraField, s.Index),
					Summary: fmt.Sprintf("%s is for secrets, and a step never reads one: AWS keeps what each step got", a),
					Hint:    "call a function that connects to the secret: only a function's code can read one"}
			}
		}
	}
	return nil
}

// extraPolicy is those statements as the one policy that the module puts in the role.
func extraPolicy(attrs map[string]any) (string, error) {
	policy, err := perm.ConsumerPolicy(extraOf(attrs))
	if err != nil {
		return "", err
	}
	// No YAML file can have noText, so what the author wrote is known from the mark.
	const noText = "\x00"
	text, err := perm.Terraform(policy, "", noText)
	if err != nil {
		return "", err
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, markStart, ownText), noText, projectText)
	// The root module has the partition only where there is a module of the user's.
	return "${" + strings.ReplaceAll(text, "${data.aws_partition.current.partition}", partitionText) + "}", nil
}

// outsidePattern is what rdk fills in, in the arguments of a step without a connection: the same names as in the
// statements.
var outsidePattern = regexp.MustCompile(`\$\{(account|region|partition|environment|project|prefix)\}`)

var outsideTexts = map[string]string{
	"account": "${var.deployment.account}", "region": "${var.deployment.region}", "environment": "${var.environment.name}",
	"partition": partitionText, "project": projectText, "prefix": projectText + "-${var.environment.name}",
}

// checkOutside says what is wrong with the steps that have no connection.
func checkOutside(attrs map[string]any, wrong func(code string, at asl.Spot, summary, hint string)) *schema.FieldError {
	statements, outside := extraOf(attrs), false
	for _, d := range directsOf(attrs) {
		if d.Connection != "" {
			continue
		}
		outside = true
		if len(statements) == 0 {
			wrong(diag.CodeStepsPermission, d.Resource, fmt.Sprintf("the step %q uses something without a connection, and nothing lets it", d.Step),
				"write x-rdk-connection, with something that the definition connects to. For a thing that rdk does not manage, write "+extraField+" in the definition, with what AWS asks for this step, such as "+actionOf(d.Action))
			continue
		}
		service, _, _ := strings.Cut(actionOf(d.Action), ":")
		if knownService[service] && !slices.ContainsFunc(statements, func(s perm.Statement) bool { return hasService(s.Actions, service) }) {
			wrong(diag.CodeStepsPermission, d.Resource, fmt.Sprintf("%s has nothing for the service %s, which the step %q uses", extraField, service, d.Step), "add a statement with what AWS asks for this step, such as "+actionOf(d.Action))
		}
	}
	if len(statements) > 0 && !outside {
		return &schema.FieldError{Code: diag.CodeStepsPermissionUnused, Field: extraField,
			Summary: fmt.Sprintf("no step in %s needs it: each has a connection or calls a function", textOf(attrs, stepsField)),
			Hint:    "remove it, or the x-rdk-connection of a step that uses something which rdk does not manage"}
	}
	return nil
}

// hasService says whether one of the actions is of the service.
func hasService(actions []string, service string) bool {
	return slices.ContainsFunc(actions, func(a string) bool { return strings.HasPrefix(strings.ToLower(a), service+":") || a == "*" })
}
