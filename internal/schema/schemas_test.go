package schema

import (
	"slices"
	"testing"
)

func TestNamesOfSchemas(t *testing.T) {
	for name, want := range map[string]bool{"index-job": true, "mailer/index-job": true, "a/b/c": false, "/a": false, "a/": false, "": false, "A/b": false, "a/../b": false, "a-/b": false, "1/a": false} {
		if got := IsSchemaName(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
	for name, want := range map[string][3]string{
		"index-job":          {"schemas.IndexJob", "schemas.NewIndexJob", "IndexJob"},
		"our-mail/index-job": {"ourmailschemas.IndexJob", "ourmailschemas.NewIndexJob", "OurMailIndexJob"},
	} {
		ref := TypeRef{Schema: name}
		if got := [3]string{ref.Go(""), ref.New(), SchemaGoName(name)}; got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	got := SchemaImports("x/rdk-managed", TypeRef{Schema: "b/c"}, TypeRef{Type: "In"}, TypeRef{Schema: "a"}, TypeRef{Schema: "b/d"})
	if want := []string{`"x/rdk-managed/schemas"`, `bschemas "x/rdk-managed/schemas/b"`}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
