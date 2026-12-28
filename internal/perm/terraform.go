package perm

import (
	"errors"
	"fmt"
	"strings"
)

// Terraform is a policy as a Terraform expression, to go between ${ and } in the
// root. module is the name there of the module whose outputs the statements name.
// Terraform makes the JSON, so nothing that an output holds can end a text of it.
func Terraform(statements []Out, module, project string) (string, error) {
	var list []string
	for _, s := range statements {
		if project == "" && strings.Contains(fmt.Sprint(s.Resources, s.Condition), "${pr") {
			return "", errors.New("a policy names the project, which is not known")
		}
		text, err := writeHCL(s.statement(same), module, project)
		if err != nil {
			return "", err
		}
		list = append(list, text)
	}
	return `jsonencode({"Version"="2012-10-17","Statement"=[` + strings.Join(list, ",") + "]})", nil
}

func writeHCL(v any, module, project string) (string, error) {
	switch v := v.(type) {
	case string:
		return hclText(v, module, project), nil
	case []string:
		var out []string
		for _, s := range v {
			out = append(out, hclText(s, module, project))
		}
		return "[" + strings.Join(out, ",") + "]", nil
	case object:
		var out []string
		for _, e := range v {
			value, err := writeHCL(e.value, module, project)
			if err != nil {
				return "", err
			}
			out = append(out, hclText(e.key, module, project)+"="+value)
		}
		return "{" + strings.Join(out, ",") + "}", nil
	}
	return "", fmt.Errorf("a policy has a %T, which Terraform's form of it cannot", v)
}

var hclEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%{", "%%{")

// hclText is a text as a quoted string of Terraform's, with the placeholders and
// outputs as references. IAM's own variables have the same form, and are escaped.
// Parse has checked that every ${ is closed, and that no $ stands before one.
func hclText(s, module, project string) string {
	var b strings.Builder
	b.WriteByte('"')
	from := 0
	for _, at := range bracesPattern.FindAllStringIndex(s, -1) {
		b.WriteString(hclEscapes.Replace(s[from:at[0]]))
		token := s[at[0]:at[1]]
		from = at[1]
		switch name, isOutput := output(token); {
		case isOutput:
			b.WriteString("${module." + module + "." + name + "}")
		case token == phPrefix:
			b.WriteString(project + "-${var.environment.name}")
		case token == phProject:
			b.WriteString(project)
		case token == phEnvironment:
			b.WriteString("${var.environment.name}")
		case token == phAccount:
			b.WriteString("${var.deployment.account}")
		case token == phRegion:
			b.WriteString("${var.deployment.region}")
		case token == phPartition:
			b.WriteString("${data.aws_partition.current.partition}")
		case token == phParameterPath:
			b.WriteString("${var.roles.parameter_path}")
		default:
			b.WriteString("$" + hclEscapes.Replace(token))
		}
	}
	b.WriteString(hclEscapes.Replace(s[from:]))
	b.WriteByte('"')
	return b.String()
}
