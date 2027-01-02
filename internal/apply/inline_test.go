package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// manyActions is a module whose profile has this many actions on one output.
func manyActions(name string, n int) string {
	var actions []string
	for i := range n {
		actions = append(actions, fmt.Sprintf("dynamodb:GetNumber%02d", i))
	}
	return "kind: terraform\nname: " + name + "\ndescription: d\noutputs:\n  arn: { description: d }\naccess:\n  x:\n    description: d\n    statements:\n" +
		"      - { Effect: Allow, Action: [\"" + strings.Join(actions, "\", \"") + "\"], Resource: \"${outputs.arn}\" }\n"
}

// IAM takes 10,240 characters for all of a role's inline policies together, and the
// boundary, which has such actions in one statement, says nothing of it.
func TestTooMuchForOneRole(t *testing.T) {
	const both = "connections:\n  one: [{ profile: x }]\n  two: [{ profile: x }]\n"
	for name, c := range map[string]struct {
		fn, nightly string
		one, two    int
		file        string
	}{
		"few":                         {both, both, 15, 15, ""},
		"one policy":                  {"connections:\n  one: [{ profile: x }]\n", "", 60, 1, "fn.yaml"},
		"two policies of a function":  {both, "", 30, 30, "fn.yaml"},
		"one policy for a module":     {"", "connections:\n  one: [{ profile: x }]\n", 60, 1, "nightly.yaml"},
		"two for a module, two roles": {"", both, 30, 30, ""},
		"nobody connects":             {"", "", 31, 31, ""}, // as many as the boundary has room for
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(rawRepo(t, "", map[string]string{"go.mod": goModText, "rdk/one.yaml": manyActions("one", c.one), "rdk/two.yaml": manyActions("two", c.two),
				"rdk/fn.yaml": lambdaYAMLNamed("fn") + c.fn, "rdk/nightly.yaml": rawText + c.nightly}), "v")
			if c.file == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var d *diag.Error
			if !errors.As(err, &d) || d.Code != diag.CodePermissionsTooLarge || d.File != c.file || d.Field != "connections" || !strings.Contains(d.Summary, "10240") || !strings.Contains(d.Summary, "one (") || !strings.Contains(d.Hint, "wildcard") {
				t.Errorf("%+v", err)
			} else if strings.Contains(d.Summary, "about its traces") != (c.fn != "") { // which every function's role has
				t.Errorf("the traces: %s", d.Summary)
			}
		})
	}
}

// An output that is null would be "Resource": null in a policy, which AWS refuses
// without saying which output it was.
func TestAnOutputThatAPolicyNamesMayNotBeNull(t *testing.T) {
	m := rawRepo(t, "", accessRepo("connections:\n  news: [{ profile: read }]\n", ""))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	raw, err := m.ReadFile("rdk-managed/terraform/main.tf.json")
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Output map[string]struct {
			Precondition []struct {
				Condition    string
				ErrorMessage string `json:"error_message"`
			}
		}
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	// Only what a policy that something gets names: nobody connects to publish.
	if p := root.Output["news_topic_arn"].Precondition; len(p) != 0 {
		t.Errorf("topic_arn: %+v", p)
	}
	p := root.Output["news_table_arn"].Precondition
	if len(p) != 1 || p[0].Condition != `${module.news.table_arn != null && module.news.table_arn != ""}` || !strings.Contains(p[0].ErrorMessage, "table_arn") || !strings.Contains(p[0].ErrorMessage, "news") {
		t.Errorf("table_arn: %+v", p)
	}
}

// rdk's own policy for a bucket is in the same role, so it counts too.
// (Some buckets are there from the start, as the boundary would be full before the role is.)
func TestABucketCountsInTheRole(t *testing.T) {
	apply := func(actions int, bucket string) error {
		files := map[string]string{"go.mod": goModText, "rdk/one.yaml": manyActions("one", actions), "rdk/photos.yaml": photosYAML}
		connections := "connections:\n  one: [{ profile: x }]\n"
		for _, name := range []string{"films", "books", "songs", "plays", "poems", "tales", "notes", "essays"} {
			files["rdk/"+name+".yaml"] = strings.ReplaceAll(photosYAML, "photos", name)
			connections += "  " + name + ": [{ profile: read-write }]\n"
		}
		files["rdk/fn.yaml"] = lambdaYAMLNamed("fn") + connections + bucket
		_, err := Run(rawRepo(t, "", files), "v")
		return err
	}
	most := 0
	for n := 30; n < 80 && apply(n, "") == nil; n++ {
		most = n
	}
	if most == 0 || most == 79 {
		t.Fatalf("the most actions that fit is %d", most)
	}
	var d *diag.Error
	err := apply(most, "  photos: [{ profile: read-write }]\n")
	if !errors.As(err, &d) || d.Code != diag.CodePermissionsTooLarge || d.File != "fn.yaml" || !strings.Contains(d.Summary, "rdk's own for the other connections (") {
		t.Errorf("%d actions and a bucket: %+v", most, err)
	}
	if err := apply(20, "  photos: [{ profile: read-write }]\n"); err != nil {
		t.Error(err)
	}
}
