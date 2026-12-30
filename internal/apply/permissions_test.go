package apply

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func statement(action, resource, more string) string {
	return fmt.Sprintf("  - Effect: Allow\n    Action: %q\n    Resource: %q\n%s", action, resource, more)
}

func TestPermissionsAreCheckedAgainstTheProject(t *testing.T) {
	for name, tc := range map[string]struct{ statements, code, says string }{
		"one partition in another": {statement("sqs:*", "arn:aws-cn:sqs:*:*:${prefix}-*", ""), diag.CodePermissionPartition, "is in the partition aws"},
		"too much": {func() string {
			var b strings.Builder
			for i := range 40 {
				b.WriteString(statement(fmt.Sprintf("dynamodb:Get%d*", i), "arn:aws:dynamodb:*:*:table/${prefix}-*", ""))
			}
			return b.String()
		}(), diag.CodePermissionsTooLarge, "nightly ("},
		"too much to read": {func() string {
			var services []string
			for i := range 80 {
				services = append(services, fmt.Sprintf("service%d:*", i))
			}
			return "  - Effect: Allow\n    Action: [\"" + strings.Join(services, "\", \"") + "\"]\n    Resource: \"*\"\n"
		}(), diag.CodePermissionsTooLarge, "let both deploy roles read"},
		"another's parameters": {statement("ssm:*", "arn:aws:ssm:${region}:${account}:parameter/*", "    without_tags: A reason that is long enough\n"), diag.CodePermissionRefused, "ssm:GetParameter"},
	} {
		t.Run(name, func(t *testing.T) {
			m := rawRepo(t, "permissions:\n"+tc.statements, nil)
			_, err := Run(m, "v")
			wantCodes(t, err, tc.code)
			var d *diag.Error
			if errors.As(err, &d); d.File != "nightly.yaml" || !strings.Contains(d.Summary, tc.says) {
				t.Errorf("the message is %s: %s", d.File, d.Summary)
			}
			if len(moduleFiles(m)) != 0 {
				t.Error("something was written")
			}
		})
	}

	res, err := Run(rawRepo(t, "permissions:\n"+statement("sqs:*", "arn:aws:sqs:*:*:demo-dev-*", ""), nil), "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodePermissionNameWrittenOut); len(got) != 1 {
		t.Errorf("a name written out gives %v", res.Warnings)
	}
}

// A template that CloudFormation would refuse is found here and not by the
// administrator. It goes through a bucket, so one of over 51,200 bytes is right (DD-68).
func TestReasonsThatMakeTheTemplateTooLong(t *testing.T) {
	for modules, codes := range map[int][]string{200: nil, 4500: {diag.CodePermissionsTooLarge}} {
		t.Run(fmt.Sprint(modules), func(t *testing.T) {
			extra := map[string]string{}
			for i := range modules {
				extra[fmt.Sprintf("rdk/m%d.yaml", i)] = fmt.Sprintf("kind: terraform\nname: m%d\ndescription: d\npermissions:\n%s", i,
					statement("sns:Publish", "*", "    without_tags: "+strings.Repeat("r", 200)+"\n"))
			}
			m := rawRepo(t, "", extra)
			_, err := Run(m, "v")
			wantCodes(t, err, codes...)
			if written := len(moduleFiles(m)) != 0; written != (codes == nil) {
				t.Errorf("written is %v", written)
			}
		})
	}
}
