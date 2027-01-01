package lambda

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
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
		"RDK_ENVIRONMENT": "RDK_", "RDK_X": "RDK_",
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
	}, dev)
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
	// With rdk's, 2 + 4094 = 4096.
	if fes := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("v", 4094-rdkBytes)}), nil, dev); fes != nil {
		t.Errorf("at the limit: %+v", fes)
	}
	// Bytes, and not characters: ā has two.
	alone := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("ā", (4096-rdkBytes)/2)}), nil, dev)
	if got := codes(alone); !slices.Equal(got, []string{diag.CodeEnvironmentTooLarge}) {
		t.Fatalf("%+v", alone)
	}
	if alone[0].Field != "variables" || !strings.Contains(alone[0].Summary, "4097") || strings.Contains(alone[0].Hint, "connection") {
		t.Errorf("with no connections: %+v", alone[0])
	}

	both := New().CheckReceived(withVariables(map[string]any{"K0": strings.Repeat("v", 3000)}), []offer.Rendered{literal(t, "photos", "K1", 2000)}, dev)
	if got := codes(both); !slices.Equal(got, []string{diag.CodeEnvironmentTooLarge}) {
		t.Fatalf("%+v", both)
	}
	if both[0].Field != "connections" || !strings.Contains(both[0].Summary, "the definition's own variables: 3002 bytes, photos: 2002 bytes, rdk's own variables: 63 bytes") {
		t.Errorf("with a connection: %+v", both[0])
	}
}

func TestAReservedNameIsRefusedByTypeToo(t *testing.T) {
	fe := New().Schema().Validate(withVariables(map[string]any{"RDK_X": schema.ByType{"default": 1}}))
	if fe == nil || fe.Code != diag.CodeReservedName || fe.Field != "variables.RDK_X" {
		t.Errorf("%+v", fe)
	}
}

// Every value by type is a reference before the module is called.
func TestAValueByTypeIsNeverWrittenAsItIs(t *testing.T) {
	if got, err := New().ModuleCall(withVariables(map[string]any{"PAGE_SIZE": schema.ByType{"default": 50}})); err == nil {
		t.Errorf("accepted: %v", got)
	}
}

func TestAVariableByTypeThatAConnectionGivesIsOneError(t *testing.T) {
	fes := New().CheckReceived(withVariables(map[string]any{"PHOTOS_BUCKET_NAME": schema.ByType{"dev": "x"}}),
		[]offer.Rendered{literal(t, "photos", "PHOTOS_BUCKET_NAME", 3)}, append([]naming.Environment{{Name: "live", Type: "prod"}}, dev...))
	if got := codes(fes); !slices.Equal(got, []string{diag.CodeConnectionKeyCollision}) {
		t.Errorf("%+v", fes)
	}
}

// Each environment has a limit of its own, and rdk's own three variables count.
func TestTheLimitIsOfEachEnvironment(t *testing.T) {
	big := strings.Repeat("v", 4000)
	envs := append([]naming.Environment{}, dev...)
	envs = append(envs, naming.Environment{Name: "prod-eu", Type: "prod"}, naming.Environment{Name: "stage", Type: "stage"})
	for name, tt := range map[string]struct {
		variables map[string]any
		envs      []naming.Environment
		want      []string // in the message; none if it is accepted
		not       string
	}{
		"in one": {map[string]any{"BIG": schema.ByType{"default": "x", "prod": strings.Repeat("v", 4100)}}, envs,
			[]string{"will exceed", "in the environment prod-eu (it needs at least 4171 bytes);", "the definition's own variables: 4103 bytes, rdk's own variables: 68 bytes"}, "stage"},
		"in two, with the larger": {map[string]any{"BIG": schema.ByType{"dev": "x", "stage": big + big, "prod": big + big + "v"}}, envs,
			[]string{"in the environments prod-eu and stage (it needs at least 8072 bytes in the environment prod-eu);"}, "dev"},
		"together, and neither alone": {map[string]any{"AA": schema.ByType{"default": "x", "prod": big[:2100]}, "BB": schema.ByType{"default": big[:2100], "prod": "x"}, "CC": "x"}, envs, nil, ""},
		"the same in all":             {map[string]any{"BIG": big + big}, envs, []string{"will exceed", "together (it needs at least"}, "in the environment"},
		// 3 + 4026 + 57, and then the name and the type: 4096 in stage, and 4097 in prod-eu.
		"only where the name is longer":  {map[string]any{"BIG": big + strings.Repeat("v", 26)}, envs, []string{"in the environment prod-eu ("}, "stage"},
		"no environments, and one type":  {map[string]any{"BIG": schema.ByType{"prod": big + big}}, nil, []string{"will exceed", "in an environment of the type prod ("}, ""},
		"no environments, and two types": {map[string]any{"BIG": schema.ByType{"dev": "x", "default": big + big}}, nil, []string{"in an environment of the type stage or prod ("}, ""},
		"no environments, the same":      {map[string]any{"BIG": big + big}, nil, []string{"together (it"}, "in an environment"},
		// 3 + 4024 + 57 + 5 = 4089, and a name has 1 to 8.
		"no environments, and a long name": {map[string]any{"BIG": schema.ByType{"default": "x", "stage": big + strings.Repeat("v", 24)}}, nil,
			[]string{"could exceed", "type stage (between 4090–4097 bytes)"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			fes := New().CheckReceived(withVariables(tt.variables), nil, tt.envs)
			if len(tt.want) == 0 {
				if len(fes) != 0 {
					t.Errorf("%+v", fes)
				}
				return
			}
			if got := codes(fes); !slices.Equal(got, []string{diag.CodeEnvironmentTooLarge}) || fes[0].Field != "variables" {
				t.Fatalf("%+v", fes)
			}
			for _, want := range tt.want {
				if !strings.Contains(fes[0].Summary, want) {
					t.Errorf("%q lacks %q", fes[0].Summary, want)
				}
			}
			if tt.not != "" && strings.Contains(fes[0].Summary, tt.not) {
				t.Errorf("%q has %q", fes[0].Summary, tt.not)
			}
		})
	}
}

func TestASizeThatIsNotKnownNamesTheEnvironment(t *testing.T) {
	envs := append([]naming.Environment{{Name: "live", Type: "prod"}}, dev...)
	fes := New().CheckReceived(withVariables(map[string]any{"BIG": schema.ByType{"default": "x", "prod": strings.Repeat("v", 3900)}}),
		[]offer.Rendered{pair(t, "amy", "K0", offer.UnknownLength())}, envs)
	if got := codes(fes); !slices.Equal(got, []string{diag.CodeEnvironmentSizeUnchecked}) || !strings.Contains(fes[0].Summary, "bytes in the environment live and cannot") {
		t.Errorf("%+v", fes)
	}
}
