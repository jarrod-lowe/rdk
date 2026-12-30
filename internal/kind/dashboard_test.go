package kind

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// moduleBlocks is every block of a kind's module, but for its tests.
func moduleBlocks(t *testing.T, r Resource) hclsyntax.Blocks {
	t.Helper()
	return blocksOf(t, r.ModuleFS())
}

func blocksOf(t *testing.T, module fs.FS) hclsyntax.Blocks {
	t.Helper()
	files, err := fs.Glob(module, "*.tf")
	if err != nil {
		t.Fatal(err)
	}
	var out hclsyntax.Blocks
	for _, name := range files {
		b, err := fs.ReadFile(module, name)
		if err != nil {
			t.Fatal(err)
		}
		f, ds := hclsyntax.ParseConfig(b, name, hcl.InitialPos)
		if ds.HasErrors() {
			t.Fatal(ds)
		}
		out = append(out, f.Body.(*hclsyntax.Body).Blocks...)
	}
	return out
}

// member is what an object that is written out has under a name, or nil.
func member(e hclsyntax.Expression, name string) hclsyntax.Expression {
	object, ok := e.(*hclsyntax.ObjectConsExpr)
	if !ok {
		return nil
	}
	for _, item := range object.Items {
		if hcl.ExprAsKeyword(item.KeyExpr) == name {
			return item.ValueExpr
		}
	}
	return nil
}

// graphsOf is the name of each graph that the dashboard's module has, in the order of the page.
func graphsOf(t *testing.T) []string {
	t.Helper()
	k, _ := Lookup("dashboard")
	var out []string
	for _, b := range moduleBlocks(t, k.(Resource)) {
		rows := b.Body.Attributes["rows"]
		if b.Type != "locals" || rows == nil {
			continue
		}
		value, ds := rows.Expr.Value(nil)
		if ds.HasErrors() {
			t.Fatal(ds)
		}
		for _, row := range value.AsValueSlice() {
			for _, graph := range row.AsValueSlice() {
				out = append(out, graph.GetAttr("graph").AsString())
			}
		}
	}
	return out
}

// An alarm that is missing on the page looks like one that is not on. And a line for a graph that
// there is not would stop a deployment.
func TestTheDashboardGetsEveryAlarmAndNoUnknownGraph(t *testing.T) {
	graphs := graphsOf(t)
	used := map[string]bool{}
	for _, k := range All() {
		_, shown := k.(Shown)
		if _, alarms := k.(Alarmer); alarms && !shown {
			t.Errorf("%s makes alarms, and the dashboard does not show them: it needs the output %s and kind.Shown", k.Name(), OutputDashboard)
		}
		r, ok := k.(Resource)
		if !ok {
			continue
		}
		var made, listed []string
		var output hclsyntax.Expression
		for _, b := range moduleBlocks(t, r) {
			switch {
			case b.Type == "resource" && b.Labels[0] == "aws_cloudwatch_metric_alarm":
				made = append(made, b.Labels[1])
			case b.Type == "output" && b.Labels[0] == OutputDashboard:
				output = b.Body.Attributes["value"].Expr
			}
		}
		if shown != (output != nil) {
			t.Errorf("%s: Shown is %v, and its module has the output %s: %v", k.Name(), shown, OutputDashboard, output != nil)
		}
		if !shown || output == nil {
			continue
		}
		if alarms := member(output, "alarms"); alarms != nil {
			for _, v := range alarms.Variables() {
				if v.RootName() == "aws_cloudwatch_metric_alarm" {
					listed = append(listed, v[1].(hcl.TraverseAttr).Name)
				}
			}
		}
		slices.Sort(made)
		slices.Sort(listed)
		if !slices.Equal(made, listed) {
			t.Errorf("%s makes the alarms %v, and the dashboard gets %v", k.Name(), made, listed)
		}
		lines := member(output, "lines")
		if lines == nil {
			if len(made) == 0 {
				t.Errorf("%s has nothing for the dashboard", k.Name())
			}
			continue
		}
		for _, item := range lines.(*hclsyntax.ObjectConsExpr).Items {
			graph := hcl.ExprAsKeyword(item.KeyExpr)
			if used[graph] = true; !slices.Contains(graphs, graph) {
				t.Errorf("%s has a line for the graph %q, which the dashboard does not have. It has %s", k.Name(), graph, strings.Join(graphs, ", "))
			}
		}
	}
	for _, graph := range graphs {
		if !used[graph] {
			t.Errorf("no kind has a line for the graph %s", graph)
		}
	}
	if len(graphs) == 0 {
		t.Error("the dashboard has no graphs, so this tested nothing")
	}
}
