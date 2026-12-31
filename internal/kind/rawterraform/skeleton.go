package rawterraform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/offer"
)

// text is a file being written.
type text struct{ strings.Builder }

func (t *text) addf(format string, args ...any) { t.WriteString(fmt.Sprintf(format, args...)) }

// Skeleton is the module's first content, by file name: enough for `terraform
// validate` to accept the call, apart from the outputs, which only the author
// can write. It is written once, when the module's directory does not exist, so
// what it says about the definition is true only on that day. file is the
// definition's path. Every text from the definition is written as a quoted
// string (see quote), never bare, so none of it can become Terraform.
func (k Kind) Skeleton(file string, attrs map[string]any, effects []offer.Rendered) map[string][]byte {
	file = printable(file)
	return map[string][]byte{
		"main.tf":      k.mainFile(file, attrs, effects),
		"variables.tf": k.variablesFile(attrs, effects),
		"outputs.tf":   k.outputsFile(file, attrs, effects),
	}
}

func (k Kind) mainFile(file string, attrs map[string]any, effects []offer.Rendered) []byte {
	var b text
	name, _ := attrs["name"].(string)
	b.addf(`# This module is yours. rdk wrote these files once, because %[1]s
# did not exist, and never changes them again. rdk-managed/terraform calls the
# module, with what %[2]s says: when you add an input or a
# connection there, add its variable here.
#
# The deploy role may create only what has this environment's names and tags:
#
# - Name everything var.rdk.name, or that with a suffix: "${var.rdk.name}-failed".
#   A log group is the same with var.rdk.log_group_name, which is a path.
# - The provider adds the tags. Do not set a tag that starts with rdk:, and do not
#   add a provider block, which would lose them.
# - Give every IAM role path = var.rdk.role_path and
#   permissions_boundary = var.rdk.permissions_boundary_arn.
# - Name every SSM parameter var.rdk.parameter_path and what follows, as in
#   "${var.rdk.parameter_path}settings/limit". Terraform can read back only plain
#   ones, in a path that a statement with ssm:GetParameter names. Never make a
#   SecureString: every later plan stops, until someone deletes it by hand.
# - It may create functions, log groups, buckets, vector buckets, tables, HTTP APIs and roles for functions.
#   Ask for other services under permissions in %[2]s.
# - Give every route of an API an authorization_type: "AWS_IAM", or "JWT" with an authorizer and
#   authorization_scopes. Without one it is NONE, which is open to everybody, and nothing in AWS or
#   rdk stops that. For "CUSTOM", ask for apigateway:POST, PATCH and DELETE on the routes, under
#   permissions too.
# - A role made here may itself use only logs, traces, buckets, vector buckets, tables and HTTP APIs. Ask for
#   more, for it and for functions that use this module, under access in the same file.
#
# Only the AWS provider can be used, at the version rdk pins. The bootstrap README
# in rdk-managed/ says what the deploy role may do.
terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}
`, k.ModuleDir(name)+"/", file)
	for _, t := range targets(effects) {
		in := ConnectionInput(t)
		if allows(t, effects) {
			b.addf(`
# What the connection to %[2]s allows, for a role in this module. Remove these
# lines if the module has no role.
#
# resource "aws_iam_role_policy" "%[1]s" {
#   name   = "%[2]s"
#   role   = aws_iam_role.this.name
#   policy = var.%[1]s.policy_json
# }
`, in, t)
		}
		if !grants(t, effects) {
			continue
		}
		b.addf(`
# What the connection to %[2]s allows, for a role in this module. Remove these
# lines if the module has no role.
#
# data "aws_iam_policy_document" "%[1]s" {
#   dynamic "statement" {
#     for_each = var.%[1]s.policy_statements
#     content {
#       effect    = statement.value.effect
#       actions   = statement.value.actions
#       resources = statement.value.resources
#     }
#   }
# }
#
# resource "aws_iam_role_policy" "%[1]s" {
#   name   = "%[2]s"
#   role   = aws_iam_role.this.name
#   policy = data.aws_iam_policy_document.%[1]s.json
# }
`, in, t)
	}
	return []byte(b.String())
}

// grants reports whether the connection to target gives policy statements.
func grants(target string, effects []offer.Rendered) bool {
	return !conditional(target, effects) && slices.ContainsFunc(effects, func(e offer.Rendered) bool {
		_, policy := e.Policy()
		return policy && e.Source() == target
	})
}

// allows reports whether the connection to target gives a finished policy.
func allows(target string, effects []offer.Rendered) bool {
	return conditional(target, effects) || slices.ContainsFunc(effects, func(e offer.Rendered) bool {
		_, access := e.Access()
		return access && e.Source() == target
	})
}

// attributes lists what the input for target holds, sorted.
func attributes(target string, effects []offer.Rendered) []string {
	var out []string
	for _, e := range effects {
		if kv, ok := e.Pair(); ok && e.Source() == target {
			out = append(out, strings.TrimPrefix(kv.Key, (Kind{}).DeliveredKey(target, "")))
		}
	}
	if allows(target, effects) {
		out = append(out, policyAttr)
	}
	slices.Sort(out)
	out = slices.Compact(out) // two entries for the target may give one value
	if grants(target, effects) {
		out = append(out, statementsAttr)
	}
	return out
}

func (Kind) variablesFile(attrs map[string]any, effects []offer.Rendered) []byte {
	var b text
	b.WriteString(`# What rdk passes to every module. A later version may pass more: what is not
# listed here is ignored, so add a line to use it.
variable "rdk" {
  type = object({
    name                     = string
    log_group_name           = string
    environment              = string
    environment_type         = string
    role_path                = string
    permissions_boundary_arn = string
    parameter_path           = string
  })
  description = "This environment, and the names, paths and permissions boundary to use in it."
}
`)
	for _, in := range entries(attrs, "inputs") {
		typ, note, description := "string", "", "From "+quoteless(in.fields["ref"])
		if v, ok := in.fields["value"]; ok {
			description = "The value of this input in the definition."
			switch v := v.(type) {
			case int:
				typ = "number"
			case bool:
				typ = "bool"
			case string:
				if fraction.MatchString(v) {
					note = "# To have a number, change the type to number: Terraform converts the text.\n"
				}
			}
		}
		b.addf("\n%svariable \"%s\" {\n  type        = %s\n  description = %s\n}\n", note, in.name, typ, quote(description))
	}
	for _, t := range targets(effects) {
		attrs := attributes(t, effects)
		width := 0
		for _, a := range attrs {
			if a != statementsAttr {
				width = max(width, len(a))
			}
		}
		b.addf("\nvariable \"%s\" {\n  type = object({\n", ConnectionInput(t))
		for _, a := range attrs {
			if a == statementsAttr {
				b.WriteString("    policy_statements = list(object({\n      effect    = string\n      actions   = list(string)\n      resources = list(string)\n    }))\n")
				continue
			}
			b.addf("    %-*s = string\n", width, a)
		}
		b.addf("  })\n  description = %s\n}\n", quote("The connection to "+t+"."))
	}
	return []byte(b.String())
}

// fraction is text that may be meant as a number. It stays text, because it may
// also be a version, which 1.10 as a number would change.
var fraction = regexp.MustCompile(`^-?[0-9]+\.[0-9]+$`)

// quoteless is a ref's text; the schema's pattern allows nothing that needs
// quoting in it.
func quoteless(ref any) string { s, _ := ref.(string); return s + "." }

func (Kind) outputsFile(file string, attrs map[string]any, effects []offer.Rendered) []byte {
	var b text
	outs := entries(attrs, "outputs")
	if len(outs) == 0 {
		b.addf("# An output that others may use is declared here and under `outputs` in\n# %s.\n", file)
		return []byte(b.String())
	}
	b.addf("# The outputs that %s declares. rdk apply and Terraform refuse the\n# module until each exists: say what it is, and remove the comment marks.\n", file)
	for _, e := range effects {
		p, ok := e.Permission()
		if !ok {
			continue
		}
		b.addf(`#
# The connection to %[1]s names one of them as its source:
# %[2]s may call the function for that alone. It must hold an
# ARN in every environment, so always make what it is the ARN of. To have the
# function called only in some, turn that off in the others by its state, such as
#   state = var.rdk.environment_type == "prod" ? "ENABLED" : "DISABLED"
# or, for a bucket, leave out only the notification.
#
# If what calls the function is itself made from the function's ARN or name, set
# permission_first: false on the connection, or Terraform reports a cycle.
`, e.Source(), p.Service)
	}
	for _, o := range outs {
		d, _ := o.fields["description"].(string)
		b.addf("\n# output \"%s\" {\n#   value       = ...\n#   description = %s\n# }\n", o.name, quote(d))
	}
	return []byte(b.String())
}

// printable is s for a comment: what is not printable, line breaks above all,
// becomes a question mark, so a file's name cannot end the comment it is in.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

// quote writes s as an HCL quoted string on one line. HCL takes JSON's escapes
// for quotes, backslashes and control characters, and a doubled $ or % before a
// brace for text that would otherwise be a template.
func quote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""` // unreachable: a string always encodes
	}
	out := strings.TrimSuffix(b.String(), "\n")
	return strings.NewReplacer("${", "$${", "%{", "%%{").Replace(out)
}
