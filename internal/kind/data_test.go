package kind

import (
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/zclconf/go-cty/cty"
)

// tellProblems is what is wrong with what a kind says of its definitions' data (DD-78). module is nil if it has none
// of rdk's.
func tellProblems(t *testing.T, name string, does schema.DataHandled, module fs.FS, holder bool) []string {
	t.Helper()
	var out []string
	if len(does.Places) == 0 {
		out = append(out, name+" does not say where its data is: set Places in DataHandled")
	}
	if does.OldestTLS == "" {
		out = append(out, name+" does not say with which TLS someone gets at its data: set OldestTLS in DataHandled")
	}
	if (does.MorePlaces || does.CallsAWS) && !holder {
		out = append(out, name+" leaves Regions to its module, and gives it none: it needs RegionInputs")
	}
	if module == nil {
		return out
	}
	var made []string
	takes := false
	for _, b := range blocksOf(t, module) {
		switch {
		case b.Type == "variable" && b.Labels[0] == InputRegions:
			takes = true
			if b.Body.Attributes["default"] == nil {
				out = append(out, name+"'s module has to do without "+InputRegions+", in a project with no classifications")
			}
		case b.Type == "resource" && b.Labels[0] == "aws_cloudwatch_log_group":
			days, field := "", ""
			if a := b.Body.Attributes["retention_in_days"]; a != nil {
				if v, ds := a.Expr.Value(nil); !ds.HasErrors() && v.Type() == cty.Number {
					days = v.AsBigFloat().String()
				}
				if e, ok := a.Expr.(*hclsyntax.ScopeTraversalExpr); ok && refersTo(e, "var", "log_retention_days") {
					field = "log_retention_days"
				}
			}
			made = append(made, days+field)
		}
	}
	if takes != holder {
		out = append(out, fmt.Sprintf("%s has RegionInputs: %v, and its module takes %s: %v", name, holder, InputRegions, takes))
	}
	var said []string
	for _, l := range does.Logs {
		if l.Field != "" {
			said = append(said, l.Field)
		} else {
			said = append(said, fmt.Sprint(l.Days))
		}
		if l.Name == "" || l.Days < 1 {
			out = append(out, fmt.Sprintf("%s has a log with no name, or for no time: %+v", name, l))
		}
	}
	if slices.Sort(said); !slices.Equal(said, slices.Sorted(slices.Values(made))) {
		out = append(out, fmt.Sprintf("%s says that it has logs for %v, and its module makes some for %v: say so in DataHandled", name, said, made))
	}
	return out
}

// Every kind that handles data says where, over which TLS and with which logs. A kind that forgets would otherwise
// keep data in a place that nobody hears of.
func TestEveryKindSaysWhereItsDataIs(t *testing.T) {
	in := schema.DataIn{Settings: schema.Settings{Values: map[string]any{"log_retention_days": 77}}}
	for _, k := range All() {
		teller, tells := k.(DataTeller)
		if handles := k.Schema().Data == schema.HandlesData; handles != tells {
			t.Errorf("%s handles data: %v, and has DataHandled: %v", k.Name(), handles, tells)
		}
		if !tells {
			continue
		}
		var module fs.FS
		if r, ok := k.(Resource); ok {
			module = r.ModuleFS()
		}
		_, holder := k.(RegionHolder)
		// With events that it sends, if it is a table, a model whose Regions AWS chooses, and the sort of job that has a log.
		attrs := map[string]any{"events sent": []events.Sent{{}}, "model": "au.anthropic.claude-haiku-4-5-20251001-v1:0", "type": "express"}
		for _, problem := range tellProblems(t, k.Name(), teller.DataHandled(attrs, in), module, holder) {
			t.Error(problem)
		}
		teller.DataHandled(map[string]any{}, schema.DataIn{}) // it may not need more: the README asks with no environment
	}
}

// What the test above is for.
func TestAKindThatSaysTooLittleIsFound(t *testing.T) {
	const log, regions = "resource \"aws_cloudwatch_log_group\" \"x\" {\n  retention_in_days = %s\n}\n", "variable \"regions\" {\n  default = null\n}\n"
	fine := schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12}
	with := func(logs ...schema.DataLog) schema.DataHandled { d := fine; d.Logs = logs; return d }
	more := func() schema.DataHandled { d := fine; d.MorePlaces = true; return d }
	for name, tc := range map[string]struct {
		does   schema.DataHandled
		tf     string
		holder bool
		want   string
	}{
		"fine":                         {fine, "", false, ""},
		"no place":                     {schema.DataHandled{OldestTLS: schema.TLS12}, "", false, "where its data is"},
		"no TLS":                       {schema.DataHandled{Places: fine.Places}, "", false, "which TLS"},
		"a log that it does not say":   {fine, fmt.Sprintf(log, "30"), false, "makes some for [30]"},
		"another time":                 {with(schema.DataLog{Name: "a", Days: 7}), fmt.Sprintf(log, "30"), false, "logs for [7]"},
		"a log for ever":               {with(schema.DataLog{Name: "a", Days: 30}), "resource \"aws_cloudwatch_log_group\" \"x\" {}\n", false, "makes some for []"},
		"the same time":                {with(schema.DataLog{Name: "a", Days: 30}), fmt.Sprintf(log, "30"), false, ""},
		"a setting":                    {with(schema.DataLog{Name: "a", Days: 77, Field: "log_retention_days"}), fmt.Sprintf(log, "var.log_retention_days"), false, ""},
		"Regions that only AWS knows":  {more(), "", false, "needs RegionInputs"},
		"Regions, and the module":      {more(), regions, true, ""},
		"Regions, and not the module":  {more(), "", true, "takes regions: false"},
		"Regions that it cannot leave": {more(), "variable \"regions\" {}\n", true, "has to do without"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(tellProblems(t, "x", tc.does, fstest.MapFS{"main.tf": {Data: []byte(tc.tf)}}, tc.holder), "\n")
			if !strings.Contains(got, tc.want) || (got == "") != (tc.want == "") {
				t.Errorf("found %q, want %q", got, tc.want)
			}
		})
	}
}

// A Region is written in one way, wherever it is.
func TestTheRegionsOfAPolicyAreAsInADeploymentFile(t *testing.T) {
	pattern := regexp.MustCompile("(?m)regionPattern += (`.*`)$")
	first := ""
	for _, p := range []string{"../deployment/schema.go", "policy/classification.go", "aimodel/aimodel.go"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		found := pattern.FindStringSubmatch(string(b))
		if found == nil {
			t.Fatalf("%s has no regionPattern", p)
		}
		if first == "" {
			first = found[1]
		}
		if found[1] != first {
			t.Errorf("%s has %s, and another has %s", p, found[1], first)
		}
	}
}
