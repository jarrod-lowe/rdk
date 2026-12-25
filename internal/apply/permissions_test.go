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

const queueStatement = "  - Effect: Allow\n    Action: \"sqs:*\"\n    Resource: \"arn:aws:sqs:*:*:${prefix}-*\"\n"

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

// The deploy role gets one policy, so another definition can allow the creation.
func TestAlarmsThatCannotBeCreated(t *testing.T) {
	const alarms = "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*"
	raw := "permissions:\n" + statement("cloudwatch:*", alarms, "")
	res, err := Run(rawRepo(t, raw, nil), "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodePermissionCannotCreate); len(got) != 1 || got[0] != "nightly.yaml" {
		t.Errorf("no way to create one gives %v", res.Warnings)
	}
	other := "kind: terraform\nname: alarms\ndescription: Makes alarms\npermissions:\n" +
		statement("cloudwatch:PutMetricAlarm", alarms, "    without_tags: AWS does not count the tags of a new alarm\n")
	res, err = Run(rawRepo(t, raw, map[string]string{"rdk/alarms.yaml": other}), "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodePermissionCannotCreate); len(got) != 0 {
		t.Errorf("another definition allows it, and still %v", res.Warnings)
	}
}

// A template that CloudFormation would refuse is found here and not by the
// administrator.
func TestReasonsThatMakeTheTemplateTooLong(t *testing.T) {
	extra := map[string]string{}
	for i := range 200 {
		extra[fmt.Sprintf("rdk/m%d.yaml", i)] = fmt.Sprintf("kind: terraform\nname: m%d\ndescription: d\npermissions:\n%s", i,
			statement("sns:Publish", "*", "    without_tags: "+strings.Repeat("r", 200)+"\n"))
	}
	_, err := Run(rawRepo(t, "", extra), "v")
	wantCodes(t, err, diag.CodePermissionsTooLarge)
}
