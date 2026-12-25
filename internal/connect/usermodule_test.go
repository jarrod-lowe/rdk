package connect

import (
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func rawDef(name string, inputs map[string]any, outputs []string, conns ...parse.Connection) parse.Definition {
	outs := map[string]any{}
	for _, o := range outputs {
		outs[o] = map[string]any{"description": o}
	}
	return parse.Definition{Kind: "terraform", Name: name, File: name + ".yaml",
		Attrs: map[string]any{"name": name, "description": "d", "inputs": inputs, "outputs": outs}, Connections: conns}
}

func plainDef(k, name string) parse.Definition {
	return parse.Definition{Kind: k, Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "description": "d"}}
}

func invokeOf(target string, extra map[string]any) parse.Connection {
	s := map[string]any{"profile": "invoke", "service": "events.amazonaws.com", "source": "rule_arn"}
	for k, v := range extra {
		s[k] = v
	}
	return parse.Connection{Target: target, Settings: s}
}

func pairsIn(n Node) map[string]string {
	out := map[string]string{}
	for _, r := range n.Rendered() {
		if p, ok := r.Pair(); ok {
			out[p.Key] = p.Value
		}
	}
	return out
}

func TestInvokeReachesTheModuleThroughThePermission(t *testing.T) {
	for name, tc := range map[string]struct {
		extra map[string]any
		arn   string
	}{
		"by default":       {nil, "${module.rdk_invoke_cron_report.function_arn}"},
		"not waiting":      {map[string]any{"permission_first": false}, "${module.report.function_arn}"},
		"waiting, as said": {map[string]any{"permission_first": true}, "${module.rdk_invoke_cron_report.function_arn}"},
	} {
		t.Run(name, func(t *testing.T) {
			g, ds := resolve([]parse.Definition{rawDef("cron", nil, []string{"rule_arn"}, invokeOf("report", tc.extra)), plainDef("lambda", "report")}, kind.Lookup)
			if len(ds) != 0 {
				t.Fatal(ds)
			}
			cron, _ := g.Node("cron")
			want := map[string]string{"var.report.function_arn": tc.arn, "var.report.function_name": "${module.report.function_name}"}
			if got := pairsIn(cron); !reflect.DeepEqual(got, want) {
				t.Errorf("pairs = %v, want %v", got, want)
			}
			// The permission is on the function itself, whoever waits.
			wantGrants := []Grant{{Holder: "events.amazonaws.com", Service: true, For: "${module.cron.rule_arn}", Actions: []string{"lambda:InvokeFunction"},
				Resources: []string{"${module.report.function_arn}"}, Effect: "Allow", ByRdk: true}}
			if got := cron.Out[0].Grants; !reflect.DeepEqual(got, wantGrants) {
				t.Errorf("grants = %+v", got)
			}
			if e := cron.Out[0].Edge; e.Type != "invoke" || e.Data != offer.DataToTarget {
				t.Errorf("edge = %+v", e)
			}
		})
	}
}

// Who makes the permission is part of the graph: rdk for a lambda, and the
// module, perhaps, for a module of the user's.
func TestGrantsSayWhoMakesThem(t *testing.T) {
	read := parse.Connection{Target: "photos", Settings: map[string]any{"profile": "read-only"}}
	fn := plainDef("lambda", "fn")
	fn.Connections = []parse.Connection{read}
	g, ds := resolve([]parse.Definition{fn, rawDef("export", nil, nil, read), plainDef("s3-bucket", "photos")}, kind.Lookup)
	if errs, _ := Split(ds); len(errs) != 0 {
		t.Fatal(errs)
	}
	for name, byRdk := range map[string]bool{"fn": true, "export": false} {
		n, _ := g.Node(name)
		if len(n.Out[0].Grants) != 2 {
			t.Errorf("%s: grants = %+v", name, n.Out[0].Grants)
		}
		for _, gr := range n.Out[0].Grants {
			if gr.ByRdk != byRdk || gr.Holder != name || gr.Service {
				t.Errorf("%s: grant = %+v", name, gr)
			}
		}
		if e := n.Out[0].Edge; e.Type != "read-only" || e.Data != offer.DataToConsumer {
			t.Errorf("%s: edge = %+v", name, e)
		}
	}
}

func TestReferencesAreInTheGraphFromBothEnds(t *testing.T) {
	ref := func(s string) map[string]any { return map[string]any{"ref": s} }
	g, ds := resolve([]parse.Definition{
		rawDef("cron", map[string]any{"b": ref("photos.name"), "f": ref("report.function_name"), "o": ref("other.x")}, []string{"rule_arn"}, invokeOf("report", nil)),
		rawDef("other", map[string]any{"c": ref("cron.rule_arn")}, []string{"x"}), // each uses the other
		plainDef("lambda", "report"), plainDef("s3-bucket", "photos"),
	}, kind.Lookup)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	cron, _ := g.Node("cron")
	got := map[string]bool{}
	for _, u := range cron.Uses {
		got[u.Input+" = "+u.Rendered] = u.Connected
	}
	if want := map[string]bool{"b = ${module.photos.name}": false, "f = ${module.report.function_name}": true, "o = ${module.other.x}": false}; !reflect.DeepEqual(got, want) {
		t.Errorf("uses = %v, want %v", got, want)
	}
	report, _ := g.Node("report")
	if want := []UsedBy{{User: "cron", UserKind: "terraform", Output: "function_name", Connected: true}}; !reflect.DeepEqual(report.UsedBy, want) {
		t.Errorf("used by = %+v", report.UsedBy)
	}
	if photos, _ := g.Node("photos"); len(photos.UsedBy) != 1 || photos.UsedBy[0].Connected {
		t.Errorf("photos used by = %+v", photos.UsedBy)
	}
}

// The hint offers only targets the consumer can connect to.
func TestUnknownTargetHintLeavesOutWhatTheConsumerCannotUse(t *testing.T) {
	fn := plainDef("lambda", "fn")
	fn.Connections = []parse.Connection{{Target: "zzzzzzzz", Settings: map[string]any{}}}
	_, ds := resolve([]parse.Definition{fn, plainDef("lambda", "other"), plainDef("s3-bucket", "photos")}, kind.Lookup)
	if len(ds) != 1 || ds[0].Code != diag.CodeConnectionTargetUnknown || ds[0].Hint != "connect to a resource defined in rdk/; resources that offer connections: photos" {
		t.Errorf("diagnostics = %+v", ds)
	}
}

// A source whose ARN names no account is held to the deployment's own, and the
// graph says so.
func TestAGrantSaysWhenTheSourcesAccountIsChecked(t *testing.T) {
	for service, want := range map[string]bool{"s3.amazonaws.com": true, "s3.us-east-1.amazonaws.com": true, "events.amazonaws.com": false} {
		g, ds := resolve([]parse.Definition{rawDef("cron", nil, []string{"rule_arn"}, invokeOf("report", map[string]any{"service": service})), plainDef("lambda", "report")}, kind.Lookup)
		if len(ds) != 0 {
			t.Fatal(ds)
		}
		n, _ := g.Node("cron")
		if gr := n.Out[0].Grants; len(gr) != 1 || gr[0].ForAccount != want {
			t.Errorf("%s: grants = %+v, want ForAccount %v", service, gr, want)
		}
	}
}
