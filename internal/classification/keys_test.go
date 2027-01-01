package classification

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func key(name string, allowed ...string) parse.Definition {
	d := resource("encryption-key", name, "")
	if len(allowed) > 0 {
		d.Attrs["allowed_data_classifications"] = allowed
	}
	return d
}

func withKey(d parse.Definition) parse.Definition { return with(d, m{"encryption_key": "ours"}) }

func TestWhatHasToHaveAKeyOfTheProjects(t *testing.T) {
	const finding, unused = "encryption_too_weak", "finding-level-unused error levels.yaml exceptions[0]"
	dev := environment("dev", "dev")
	defs := func(more ...parse.Definition) []parse.Definition {
		return append([]parse.Definition{ours(m{"encryption": "own-key"}), dev}, more...)
	}
	files := func() parse.Definition { return resource("s3-bucket", "files", "protected") }
	const weak = "encryption-too-weak error files.yaml encryption_key"
	cases := map[string]handlingCase{
		"AWS's key is enough": {defs: []parse.Definition{ours(m{"encryption": "aws-key"}), dev, files()}},
		"no rule":             {defs: []parse.Definition{ours(nil), dev, files()}},
		"another class":       {defs: defs(resource("s3-bucket", "files", "internal"))},
		"no key": {defs: defs(files()), want: []string{weak},
			says: []string{`"files" (kind "s3-bucket") is protected, which needs encryption: own-key (ours.yaml), and it has a key of AWS's`, "define one with kind: encryption-key", "add an exception for encryption_too_weak"}},
		"a key that it could have": {defs: defs(files(), key("b"), key("a", "protected"), key("c", "internal")), want: []string{weak}, says: []string{"with encryption_key: a, b. "}},
		"once for each store":      {defs: defs(files()), deps: []deployment.Deployment{deployed("d.yaml", sydney, "prod ap-southeast-4")}, want: []string{weak}},
		"with a key":               {defs: defs(withKey(files()), key("ours"))},
		"only an old key":          {defs: defs(with(files(), m{"old_encryption_keys": []string{"ours"}}), key("ours")), want: []string{weak}},
		"what stores nothing":      {defs: defs(resource("lambda", "api", "protected"), resource("http-api", "core", "protected"))},
		"rdk cannot look into it":  {defs: defs(resource("terraform", "mine", "protected"))},
		"a warning for the kind":   {defs: defs(files(), levels(finding, "", "s3-bucket", "warning")), want: []string{"encryption-too-weak warning files.yaml encryption_key"}},
		"nothing for the project":  {defs: defs(files(), levels(finding, "ignore", "", ""))},
		"an exception":             {defs: defs(files(), levels(finding, "", "", "", accepts("files", finding, "ignore", nil)))},
		"an exception for nothing": {defs: defs(withKey(files()), key("ours"), levels(finding, "", "", "", accepts("files", finding, "ignore", nil))), want: []string{unused}},
	}
	for _, kind := range []string{"secret", "stepfunction", "vector-bucket", "user-pool"} {
		cases["a "+kind] = handlingCase{defs: defs(resource(kind, "files", "protected"), key("ours")), want: []string{"encryption-too-weak error files.yaml data_classification"},
			says: []string{"rdk cannot give a " + kind + " a key of the project's own yet", "keep this data out of it for now"}}
	}
	for _, kind := range []string{"dynamodb-table", "queue", "event-bus"} {
		cases["a "+kind] = handlingCase{defs: defs(resource(kind, "files", "protected")), want: []string{weak}}
		cases["a "+kind+" with a key"] = handlingCase{defs: defs(withKey(resource(kind, "files", "protected")), key("ours"))}
	}
	checkHandling(t, cases)
}

func TestWhatAKeyMayBeUsedFor(t *testing.T) {
	const not = "encryption-key-not-allowed error files.yaml encryption_key"
	files := func(class string) parse.Definition { return withKey(resource("s3-bucket", "files", class)) }
	own := func(class string) parse.Definition {
		return with(resource("terraform", "files", class), m{"inputs": map[string]any{"key": map[string]any{"ref": "ours.arn"}}})
	}
	long := strings.Repeat("x", 128)
	for name, tc := range map[string]struct {
		classes []string
		defs    []parse.Definition
		want    []string
		says    []string
	}{
		"any":                 {nil, []parse.Definition{files("protected"), key("ours")}, nil, nil},
		"any, with no class":  {nil, []parse.Definition{files(""), key("ours")}, nil, nil},
		"one in the list":     {nil, []parse.Definition{files("protected"), key("ours", "internal", "protected")}, nil, nil},
		"one that is not":     {nil, []parse.Definition{files("internal"), key("ours", "protected")}, []string{not}, []string{`"files" (kind "s3-bucket") is internal, and the key "ours" may be used only for protected (ours.yaml)`, `add internal to allowed_data_classifications of "ours"`}},
		"no class at all":     {nil, []parse.Definition{files(""), key("ours", "protected")}, []string{not}, []string{"has no data_classification", "give \"files\" one of those"}},
		"an old key":          {nil, []parse.Definition{with(resource("s3-bucket", "files", "internal"), m{"old_encryption_keys": []string{"ours"}}), key("ours", "protected")}, []string{"encryption-key-not-allowed error files.yaml old_encryption_keys[0]"}, nil},
		"own Terraform":       {nil, []parse.Definition{own("internal"), key("ours", "protected")}, []string{"encryption-key-not-allowed error files.yaml inputs.key.ref"}, nil},
		"own Terraform, fine": {nil, []parse.Definition{own("protected"), key("ours", "protected")}, nil, nil},
		"no such class":       {nil, []parse.Definition{key("ours", "protected", "protect")}, []string{"policy-entry-unknown error ours.yaml allowed_data_classifications[1]"}, []string{"protected"}},
		"as long as it goes":  {[]string{long, long[1:]}, []parse.Definition{key("ours", long, long[1:])}, nil, nil},
		"too long for a tag":  {[]string{long, "y" + long[1:]}, []parse.Definition{key("ours", long, "y"+long[1:])}, []string{"encryption-key-classifications-too-long error ours.yaml allowed_data_classifications"}, []string{"257 characters", "AWS takes 256"}},
	} {
		t.Run(name, func(t *testing.T) {
			// What can become protected is still not protected.
			rules := classes(append(tc.classes, "protected")...)
			rules["classifications"].(m)["internal"] = m{"description": "d", "regions": "anywhere", "can_become": []string{"protected"}}
			defs := append(tc.defs, data("classes", rules), data("lax", m{"findings": m{"not_classified": "ignore"}}))
			table, ds := Resolve(defs)
			if wrong := Mistakes(ds); len(wrong) > 0 {
				t.Fatal(said(wrong))
			}
			ds = table.Keys(defs)
			if got := said(ds); !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q: %+v", got, tc.want, ds)
			}
			if len(Mistakes(ds)) != len(ds) {
				t.Error("it is taken for a finding, whose level a project could lower")
			}
			for _, says := range tc.says {
				if !strings.Contains(ds[0].Summary+"\n"+ds[0].Hint, says) {
					t.Errorf("%q does not say %q", ds[0].Summary+"\n"+ds[0].Hint, says)
				}
			}
		})
	}
}
