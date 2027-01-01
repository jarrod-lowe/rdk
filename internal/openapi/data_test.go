package openapi

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const dataFields = "x-rdk-data-classification: internal, x-rdk-classification-lowered-from: protected, x-rdk-classification-reason: Only the names of apps"

func TestACallSaysWhichDataItCarries(t *testing.T) {
	doc := mustParse(t, document("3.1.0", secure, "  /a: {get: "+op("a", dataFields)+"}\n  /b: {get: "+op("b")+
		", put: "+op("c", "x-rdk-data-classification: public, x-rdk-classification-lowered-from: [protected, internal]")+"}\n"+
		"  /c/{rest+}: {x-amazon-apigateway-any-method: "+op("d", "x-rdk-data-classification: public")+"}", ""))
	var got []*DataStatement
	for _, c := range doc.Calls {
		if c.Data != nil {
			if c.Data.At.Line == 0 || !strings.HasSuffix(c.Data.At.Field, ".x-rdk-data-classification") {
				t.Errorf("%+v", c.Data.At)
			}
			c.Data.At = Place{}
		}
		got = append(got, c.Data)
	}
	want := []*DataStatement{
		{Class: "internal", Reason: "Only the names of apps", LoweredFrom: []string{"protected"}}, nil,
		{Class: "public", LoweredFrom: []string{"protected", "internal"}}, {Class: "public"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
	if strings.Contains(string(doc.Published), "classification") {
		t.Errorf("the published document says it: %s", doc.Published)
	}
}

func TestMistakesInACallsData(t *testing.T) {
	const at = `paths["/a"].get.`
	for name, c := range map[string]struct{ doc, field, want string }{
		"a reason by itself":    {call1("x-rdk-classification-reason: Only the names of apps"), at + reasonKey, "says nothing without"},
		"lowered by itself":     {call1("x-rdk-classification-lowered-from: protected"), at + loweredKey, "says nothing without"},
		"not a name":            {call1("x-rdk-data-classification: [public]"), at + dataKey, "not the name of a data classification"},
		"an empty list":         {call1("x-rdk-data-classification: public, x-rdk-classification-lowered-from: []"), at + loweredKey, "empty"},
		"twice":                 {call1("x-rdk-data-classification: public, x-rdk-classification-lowered-from: [a, a]"), at + loweredKey + "[1]", "twice"},
		"a short reason":        {call1("x-rdk-data-classification: public, x-rdk-classification-reason: because"), at + reasonKey, "10 to 200"},
		"a number for a reason": {call1("x-rdk-data-classification: public, x-rdk-classification-reason: 12345678901"), at + reasonKey, "has to be text"},
		"misspelt":              {call1("x-rdk-classification: public"), at + "x-rdk-classification", "rdk has no field"},
		"at the top":            {document("3.1.0", secure+"\nx-rdk-data-classification: public", "  /a: {get: "+op("a")+"}", ""), dataKey, "does nothing here"},
		"in a path":             {document("3.1.0", secure, "  /a: {x-rdk-data-classification: public, get: "+op("a")+"}", ""), `paths["/a"].` + dataKey, "does nothing here"},
	} {
		t.Run(name, func(t *testing.T) {
			got := problems(t, c.doc, "api.yaml")
			if len(got) != 1 || got[0].Rule != RuleExtension || got[0].Field != c.field || !strings.Contains(got[0].Summary, c.want) || got[0].Line == 0 || got[0].Hint == "" {
				t.Errorf("%+v", got)
			}
		})
	}
}

func call1(more string) string {
	return document("3.1.0", secure, "  /a: {get: "+op("a", more)+"}", "")
}
