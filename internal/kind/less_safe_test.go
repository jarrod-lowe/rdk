package kind

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// A new field could be a way around rdk's defaults that no audit report has (DD-88).
func TestEveryFieldSaysWhichValuesAreLessSafe(t *testing.T) {
	for _, k := range All() {
		s := k.Schema()
		fields := slices.Concat(s.PolicyFields(), s.ForAll)
		if o, ok := k.(Offerer); ok { // the settings of a connection to one
			for _, offers := range OffersOf(o) {
				fields = append(fields, offers.Settings...)
			}
		}
		for _, p := range lessSafeProblems(fields) {
			t.Error(k.Name() + ": " + p)
		}
	}
	for _, p := range lessSafeProblems(slices.Concat(schema.DataStatementFields(), policy.AuditFields(), []schema.Field{policy.SendField(), policy.PlaceField(), policy.AuditPlaceField(), policy.RolloutField()})) {
		t.Error(p)
	}
}

// lessSafeProblems goes through all that a field has inside. These need not say anything:
//   - a name, as of another definition, of an entry of a policy or of a type in Go: what it names speaks for
//     itself, and has its own fields;
//   - a description, which is for people;
//   - what has fields of its own, as each of those says it.
func lessSafeProblems(fields []schema.Field) []string {
	var out []string
	var look func(at string, f schema.Field)
	look = func(at string, f schema.Field) {
		says := f.LessSafe
		if says.Said() {
			if says.None && says.Bypass != "" {
				out = append(out, at+" says both that values are less safe, and that none are")
			}
			for _, v := range says.Values {
				if !canBe(f, v) {
					out = append(out, fmt.Sprintf("%s says that %v is less safe, and it can never be that", at, v))
				}
			}
			return // for all that is inside, too
		}
		inside := slices.Concat(f.Fields, f.Entry)
		switch {
		case len(inside) > 0:
			for _, i := range inside {
				look(at+"."+i.Name, i)
			}
		case f.Item != nil:
			look(at+"[]", *f.Item)
		case f.Type == schema.IdentifierType, f.Type == schema.TypeRefType, f.Name == "description":
		default:
			out = append(out, at+" does not say which of its values are less safe than rdk's own default, which the audit report lists: "+
				`set LessSafe to schema.NoneLessSafe, schema.LessSafeIf("<name of the bypass>", <values>) or schema.LessSafeIfGiven("<name of the bypass>") (DD-88)`)
		}
	}
	for _, f := range fields {
		look(f.Name, f)
	}
	return out
}

// canBe reports whether a field takes a value.
func canBe(f schema.Field, v any) bool {
	switch v := v.(type) {
	case bool:
		return f.Type == schema.BoolType
	case string:
		return slices.Contains(f.Choices, v) || slices.Contains(f.Words, v)
	}
	return false
}

func TestAFieldThatDoesNotSayWhatIsLessSafeIsFound(t *testing.T) {
	text := schema.Field{Name: "text", Type: schema.StringType}
	said := schema.Field{Name: "text", Type: schema.StringType, LessSafe: schema.NoneLessSafe}
	given := schema.LessSafeIfGiven("more")
	for name, tc := range map[string]struct {
		field schema.Field
		want  int
	}{
		"not said":             {text, 1},
		"a number":             {schema.Field{Name: "n", Type: schema.IntType}, 1},
		"in an object":         {schema.Field{Name: "o", Type: schema.ObjectType, Fields: []schema.Field{text, said}}, 1},
		"in an entry":          {schema.Field{Name: "o_policy", Type: schema.IdentifierType, Entry: []schema.Field{text}}, 1},
		"in a list of objects": {schema.Field{Name: "l", Type: schema.ListType, Item: &schema.Field{Type: schema.ObjectType, Fields: []schema.Field{text}}}, 1},
		"a list of texts":      {schema.Field{Name: "l", Type: schema.ListType, Item: &schema.Field{Type: schema.StringType}}, 1},
		"said":                 {said, 0},
		"said for all inside":  {schema.Field{Name: "l", Type: schema.ListType, LessSafe: given, Item: &schema.Field{Type: schema.ObjectType, Fields: []schema.Field{text}}}, 0},
		"a name":               {schema.Field{Name: "other", Type: schema.IdentifierType}, 0},
		"a description":        {schema.Field{Name: "description", Type: schema.StringType}, 0},
		"a value of a choice":  {schema.Field{Name: "c", Type: schema.StringType, Choices: []string{"a"}, LessSafe: schema.LessSafeIf("x", "a")}, 0},
		"not one of its own":   {schema.Field{Name: "c", Type: schema.StringType, Choices: []string{"a"}, LessSafe: schema.LessSafeIf("x", "b", false)}, 2},
		"both":                 {schema.Field{Name: "b", Type: schema.BoolType, LessSafe: schema.LessSafe{Bypass: "x", None: true}}, 1},
	} {
		if got := lessSafeProblems([]schema.Field{tc.field}); len(got) != tc.want {
			t.Errorf("%s: %q, want %d", name, got, tc.want)
		}
	}
}
