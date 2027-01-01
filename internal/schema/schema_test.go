package schema

import "testing"

func TestKindField(t *testing.T) {
	k := Kind{
		Name:        "example",
		Description: "An example kind.",
		Fields: []Field{
			{Name: "name", Type: StringType, Required: true,
				Description: "The name.", Example: "demo"},
		},
	}
	f, ok := k.Field("name")
	if !ok {
		t.Fatal(`Field("name"): not found`)
	}
	if !f.Required || f.Type != StringType {
		t.Errorf("Field(name) = %+v, want required string", f)
	}
	if _, ok := k.Field("nope"); ok {
		t.Error("Field(nope): want not found")
	}
}

func TestWhichValuesAreLessSafe(t *testing.T) {
	off, given := LessSafeIf("off", false, "none"), LessSafeIfGiven("more")
	for _, tc := range []struct {
		says LessSafe
		v    any
		want bool
	}{
		{off, false, true}, {off, "none", true}, {off, true, false}, {off, nil, false}, {off, 7, false}, {off, []string{"none"}, false},
		{given, "x", true}, {given, []string{"x"}, true}, {given, nil, false},
		{NoneLessSafe, false, false}, {LessSafe{}, false, false},
	} {
		if got := tc.says.Has(tc.v); got != tc.want {
			t.Errorf("%+v of %v: %v", tc.says, tc.v, got)
		}
	}
	if !off.Said() || !given.Said() || !NoneLessSafe.Said() || (LessSafe{}).Said() {
		t.Error("only a field that was given no LessSafe says nothing")
	}
}
