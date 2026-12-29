package lambda

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func withVariables(v map[string]any) map[string]any {
	return attrsWith(map[string]any{"variables": v})
}

func TestVariablesReachTheModuleAsStrings(t *testing.T) {
	got, err := New().ModuleCall(withVariables(map[string]any{"PAGE_SIZE": 50, "LOG_BODIES": false, "GREETING": "Kia ora", "EMPTY": ""}))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"PAGE_SIZE": "50", "LOG_BODIES": "false", "GREETING": "Kia ora", "EMPTY": ""}
	if !reflect.DeepEqual(got["variables"], want) {
		t.Errorf("variables = %#v, want %#v", got["variables"], want)
	}
}

// A function without any is generated as it was before there was the field.
func TestNoVariablesIsNoInput(t *testing.T) {
	for _, attrs := range []map[string]any{attrsWith(nil), withVariables(map[string]any{})} {
		got, err := New().ModuleCall(attrs)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := got["variables"]; ok {
			t.Errorf("variables = %#v, want no input", v)
		}
	}
}

func TestReservedVariableNamesAreRefused(t *testing.T) {
	v := New().Schema().Validate
	// Lambda and Linux tell upper case from lower case, so only the exact name is taken.
	for _, ok := range []string{"PAGE_SIZE", "TZ", "aws_region", "rdk_x", "RDKX", "AWS_PROFILE"} {
		if fe := v(withVariables(map[string]any{ok: "x"})); fe != nil {
			t.Errorf("%q refused: %+v", ok, fe)
		}
	}
	for bad, says := range map[string]string{
		"AWS_REGION": "Lambda", "AWS_LAMBDA_EXEC_WRAPPER": "AWS_LAMBDA_*", "AWS_XRAY_X": "AWS_XRAY_*",
		"RDK_CONNECTIONS": "RDK_", "RDK_X": "RDK_",
	} {
		fe := v(withVariables(map[string]any{"GOOD": "x", bad: "x"}))
		if fe == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if fe.Code != diag.CodeReservedName || fe.Field != "variables."+bad || !strings.Contains(fe.Summary, says) || fe.Hint == "" {
			t.Errorf("%q: %+v", bad, fe)
		}
	}
}

func TestAVariableThatAConnectionGivesIsAnError(t *testing.T) {
	attrs := withVariables(map[string]any{"PHOTOS_BUCKET_NAME": "x", "GREETING": "x", "photos_bucket_arn": "x"})
	fes := New().CheckReceived(attrs, []offer.Rendered{
		literal(t, "photos", "PHOTOS_BUCKET_ARN", 3), literal(t, "photos", "PHOTOS_BUCKET_NAME", 3),
	})
	if len(fes) != 1 {
		t.Fatalf("%+v", fes)
	}
	fe := fes[0]
	if fe.Code != diag.CodeConnectionKeyCollision || fe.Field != "variables.PHOTOS_BUCKET_NAME" ||
		!strings.Contains(fe.Summary, `"PHOTOS_BUCKET_NAME"`) || !strings.Contains(fe.Summary, `"photos"`) {
		t.Errorf("%+v", fe)
	}
}

func TestOwnVariablesCountTowardsTheLimit(t *testing.T) {
	// 2 + 4094 = 4096.
	if fes := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("v", 4094)}), nil); fes != nil {
		t.Errorf("at the limit: %+v", fes)
	}
	// Bytes, and not characters: ā has two.
	alone := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("ā", 2048)}), nil)
	if got := codes(alone); !slices.Equal(got, []string{diag.CodeEnvironmentTooLarge}) {
		t.Fatalf("%+v", alone)
	}
	if alone[0].Field != "variables" || !strings.Contains(alone[0].Summary, "4098") || strings.Contains(alone[0].Hint, "connection") {
		t.Errorf("with no connections: %+v", alone[0])
	}

	both := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("v", 3000)}), []offer.Rendered{literal(t, "photos", "K1", 2000)})
	if got := codes(both); !slices.Equal(got, []string{diag.CodeEnvironmentTooLarge}) {
		t.Fatalf("%+v", both)
	}
	if both[0].Field != "connections" || !strings.Contains(both[0].Summary, "the definition's own variables: 3002 bytes, photos: 2002 bytes") {
		t.Errorf("with a connection: %+v", both[0])
	}
}
