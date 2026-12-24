package naming

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func shape(style Style, lo, hi int, forbidden ...Affix) NameShape {
	return NameShape{Style: style, MinLength: lo, MaxLength: hi, Forbidden: forbidden}
}

func TestShapeValid(t *testing.T) {
	tests := []struct {
		name  string
		shape NameShape
		want  string // substring of the error; "" for valid
	}{
		{"flat", shape(Flat, 1, 64), ""},
		{"path", shape(Path, 1, 512), ""},
		{"min equals max", shape(Flat, 5, 5), ""},
		{"zero style", shape(0, 1, 5), "style"},
		{"unknown style", shape(99, 1, 5), "style"},
		{"min below one", shape(Flat, 0, 5), "minimum length 0"},
		{"min above max", shape(Flat, 6, 5), "above maximum"},
		{"empty affix", shape(Flat, 1, 5, Affix{Prefix: true}), "affix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.shape.Valid()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name  string
		shape NameShape
		in    string
		want  string // substring of the error; "" for ok
	}{
		{"flat ok", shape(Flat, 1, 64), "acme-prod-x1", ""},
		{"flat uppercase", shape(Flat, 1, 64), "Acme", "lowercase"},
		{"flat underscore", shape(Flat, 1, 64), "a_b", "lowercase"},
		{"flat leading dash", shape(Flat, 1, 64), "-a", "dash"},
		{"flat trailing dash", shape(Flat, 1, 64), "a-", "dash"},
		{"flat doubled dash", shape(Flat, 1, 64), "a--b", "dash"},
		{"flat slash", shape(Flat, 1, 64), "a/b", "lowercase"},
		{"flat empty", shape(Flat, 1, 64), "", "0 bytes"},
		{"path ok", shape(Path, 1, 512), "/acme/prod/x", ""},
		{"path no leading slash", shape(Path, 1, 512), "acme/prod", "start with"},
		{"path trailing slash", shape(Path, 1, 512), "/acme/", "segment"},
		{"path empty segment", shape(Path, 1, 512), "/acme//x", "segment"},
		{"path bad segment", shape(Path, 1, 512), "/acme/Prod", "segment"},
		{"path doubled dash", shape(Path, 1, 512), "/a--b", "segment"},
		{"min", shape(Flat, 3, 63), "ab", "2 bytes"},
		{"min at bound", shape(Flat, 3, 63), "abc", ""},
		{"max", shape(Flat, 1, 5), "abcdef", "limit of 5"},
		{"max at bound", shape(Flat, 1, 5), "abcde", ""},
		{"forbidden prefix", shape(Flat, 1, 63, Affix{Prefix: true, Text: "sthree-"}), "sthree-abc", "prefix"},
		{"forbidden suffix", shape(Flat, 1, 63, Affix{Text: "-an"}), "abc-an", "suffix"},
		{"prefix text as suffix is fine", shape(Flat, 1, 63, Affix{Prefix: true, Text: "sthree-"}), "abc-sthree-x", ""},
		{"suffix text as prefix is fine", shape(Flat, 1, 63, Affix{Text: "-an"}), "-an-abc", "dash"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.shape, tt.in)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestCheckLengthErrorIsTyped(t *testing.T) {
	err := Check(shape(Flat, 3, 5), "abcdefg")
	var le *LengthError
	if !errors.As(err, &le) {
		t.Fatalf("error %v is not a *LengthError", err)
	}
	if le.Name != "abcdefg" || le.Min != 3 || le.Max != 5 {
		t.Fatalf("LengthError = %+v", le)
	}
	for _, want := range []string{`"abcdefg"`, "7 bytes", "limit of 5"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestCheckRejectsInvalidShape(t *testing.T) {
	if err := Check(shape(Flat, 5, 1), "abc"); err == nil {
		t.Fatal("want an error for an invalid shape")
	}
}

func env(name, account string) Environment {
	return Environment{Name: name, Type: "production", Account: account, Region: "ap-southeast-2"}
}

func data(project, e, resource, qualifier string) NameData {
	return NameData{Project: project, Environment: env(e, "123456789012"), Resource: resource, Qualifier: qualifier}
}

func TestDefaultPolicy(t *testing.T) {
	flat := shape(Flat, 1, 64)
	path := shape(Path, 1, 512)
	global := shape(Flat, 3, 63)
	global.Global = true
	globalPath := shape(Path, 1, 512)
	globalPath.Global = true

	tests := []struct {
		name  string
		shape NameShape
		qual  string
		want  string
	}{
		{"flat", flat, "", "acme-prod-thumbnailer"},
		{"flat qualified", flat, "reader", "acme-prod-thumbnailer-reader"},
		{"flat global", global, "", "acme-prod-thumbnailer-{account}"},
		{"flat global qualified", global, "reader", "acme-prod-thumbnailer-{account}-reader"},
		{"path", path, "", "/acme/prod/thumbnailer"},
		{"path qualified", path, "reader", "/acme/prod/thumbnailer/reader"},
		{"path global", globalPath, "", "/acme/prod/thumbnailer/{account}"},
		{"path global qualified", globalPath, "reader", "/acme/prod/thumbnailer/{account}/reader"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := Default{}.NewNamer()
			got, err := n.Name(NameRequest{Data: data("acme", "prod", "thumbnailer", tt.qual), Shape: tt.shape, Namespace: "ns"})
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("name = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDefaultPolicyTooLongNamesNameLengthAndLimit(t *testing.T) {
	n := Default{}.NewNamer()
	req := NameRequest{Data: data("acme", "prod", strings.Repeat("x", 40), ""), Shape: shape(Flat, 1, 20), Namespace: "ns"}
	name, err := n.Name(req)
	if err == nil {
		t.Fatalf("want an error, got name %q", name)
	}
	if name != "" {
		t.Errorf("name = %q on error, want empty (no truncation)", name)
	}
	want := "acme-prod-" + strings.Repeat("x", 40)
	var le *LengthError
	if !errors.As(err, &le) || le.Name != want {
		t.Fatalf("error %v: want a *LengthError naming %q", err, want)
	}
	for _, s := range []string{want, "50 bytes", "limit of 20"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
}

func TestDefaultPolicyErrors(t *testing.T) {
	tests := []struct {
		name string
		req  NameRequest
		want string
	}{
		{"invalid shape", NameRequest{Data: data("a", "p", "r", ""), Shape: shape(Flat, 9, 1)}, "above maximum"},
		{"uppercase project", NameRequest{Data: data("Acme", "p", "r", ""), Shape: shape(Flat, 1, 64)}, "lowercase"},
		{"forbidden affix", NameRequest{Data: data("xn", "p", "r", ""), Shape: shape(Flat, 1, 64, Affix{Prefix: true, Text: "xn-"})}, "prefix"},
		{"global without account", NameRequest{
			Data:  NameData{Project: "a", Environment: Environment{Name: "p"}, Resource: "r"},
			Shape: NameShape{Style: Flat, Global: true, MinLength: 1, MaxLength: 64},
		}, "account"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Default{}.NewNamer().Name(tt.req)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestDefaultPolicyIsStable(t *testing.T) {
	req := NameRequest{Data: data("acme", "prod", "photos", ""), Shape: shape(Flat, 1, 64), Namespace: "ns"}
	fresh, err := Default{}.NewNamer().Name(req)
	if err != nil {
		t.Fatal(err)
	}
	busy := Default{}.NewNamer()
	for _, r := range []string{"photos", "photos", "other", "photos"} {
		other := req
		other.Data.Resource = r
		if _, err := busy.Name(other); err != nil {
			t.Fatal(err)
		}
	}
	after, err := busy.Name(req)
	if err != nil {
		t.Fatal(err)
	}
	if after != fresh {
		t.Fatalf("name after earlier requests = %q, fresh = %q", after, fresh)
	}
}

func TestDefaultNamerReportsClashes(t *testing.T) {
	n := Default{}.NewNamer()
	req := NameRequest{Data: data("acme", "prod", "photos", ""), Shape: shape(Flat, 1, 64), Namespace: "aws/x"}
	for range 2 {
		if _, err := n.Name(req); err != nil {
			t.Fatal(err)
		}
	}
	if got := n.Clashes(); len(got) != 1 || got[0].Name != "acme-prod-photos" || got[0].Namespace != "aws/x" {
		t.Fatalf("clashes = %+v", got)
	}
	other := req
	other.Namespace = "aws/y"
	n2 := Default{}.NewNamer()
	_, _ = n2.Name(req)
	_, _ = n2.Name(other)
	if got := n2.Clashes(); len(got) != 0 {
		t.Fatalf("equal names in different namespaces clashed: %+v", got)
	}
}

func TestFailedRequestIsNotTracked(t *testing.T) {
	n := Default{}.NewNamer()
	bad := NameRequest{Data: data("acme", "prod", "photos", ""), Shape: shape(Flat, 1, 3), Namespace: "ns"}
	good := bad
	good.Shape = shape(Flat, 1, 64)
	if _, err := n.Name(bad); err == nil {
		t.Fatal("want an error")
	}
	if _, err := n.Name(good); err != nil {
		t.Fatal(err)
	}
	if got := n.Clashes(); len(got) != 0 {
		t.Fatalf("clashes = %+v", got)
	}
}

func TestTrackerClashes(t *testing.T) {
	var tr Tracker
	a := NameRequest{Data: data("acme", "prod", "a", ""), Namespace: "ns"}
	b := NameRequest{Data: data("acme", "prod", "b", ""), Namespace: "ns"}
	tr.Add(a, "same")
	tr.Add(b, "same")
	tr.Add(NameRequest{Data: data("acme", "prod", "c", ""), Namespace: "ns"}, "different")
	tr.Add(NameRequest{Data: data("acme", "prod", "d", ""), Namespace: "elsewhere"}, "same")
	got := tr.Clashes()
	want := []Clash{{Namespace: "ns", Name: "same", A: Side{Data: a.Data}, B: Side{Data: b.Data}}}
	if !slices.Equal(got, want) {
		t.Fatalf("clashes = %+v, want %+v", got, want)
	}
}

func TestTrackerThreeWayClash(t *testing.T) {
	var tr Tracker
	reqs := make([]NameRequest, 3)
	for i, r := range []string{"c", "a", "b"} {
		reqs[i] = NameRequest{Data: data("acme", "prod", r, ""), Namespace: "ns"}
		tr.Add(reqs[i], "same")
	}
	// Each later-sorted request is paired with the first: a-b and a-c.
	want := []Clash{
		{Namespace: "ns", Name: "same", A: Side{Data: reqs[1].Data}, B: Side{Data: reqs[2].Data}},
		{Namespace: "ns", Name: "same", A: Side{Data: reqs[1].Data}, B: Side{Data: reqs[0].Data}},
	}
	if got := tr.Clashes(); !slices.Equal(got, want) {
		t.Fatalf("clashes = %+v, want %+v", got, want)
	}
}

func TestTrackerOrderDoesNotMatter(t *testing.T) {
	type add struct {
		req  NameRequest
		name string
	}
	var adds []add
	for _, ns := range []string{"n1", "n2"} {
		for _, name := range []string{"x", "y"} {
			for _, e := range []string{"dev", "prod"} {
				for _, r := range []string{"a", "b", "c"} {
					adds = append(adds, add{NameRequest{Data: data("acme", e, r, ""), Namespace: ns}, name})
				}
			}
		}
	}
	run := func(order []add) []Clash {
		var tr Tracker
		for _, a := range order {
			tr.Add(a.req, a.name)
		}
		return tr.Clashes()
	}
	want := run(adds)
	if len(want) == 0 {
		t.Fatal("test input has no clashes")
	}
	for seed := uint64(1); seed <= 8; seed++ {
		shuffled := slices.Clone(adds)
		rng := rand.New(rand.NewPCG(seed, seed*7919))
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := run(shuffled); !slices.Equal(got, want) {
			t.Fatalf("seed %d: clashes differ\n got %+v\nwant %+v", seed, got, want)
		}
	}
}

func TestDashesCanMakeDifferentDefinitionsClash(t *testing.T) {
	// Parts are joined with "-" and may contain "-", so these collide. The
	// default policy allows it and reports it.
	fl := shape(Flat, 1, 64)
	tests := []struct {
		name string
		a, b NameData
	}{
		{"env and resource", data("acme", "prod", "eu-api", ""), data("acme", "prod-eu", "api", "")},
		{"resource and qualifier", data("acme", "prod", "photos-reader", ""), data("acme", "prod", "photos", "reader")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := Default{}.NewNamer()
			for _, d := range []NameData{tt.a, tt.b} {
				if _, err := n.Name(NameRequest{Data: d, Shape: fl, Namespace: "ns"}); err != nil {
					t.Fatal(err)
				}
			}
			got := n.Clashes()
			if len(got) != 1 {
				t.Fatalf("clashes = %+v, want exactly one", got)
			}
			if got[0].Name != "acme-prod-"+map[bool]string{true: "eu-api", false: "photos-reader"}[tt.name == "env and resource"] {
				t.Errorf("clash name = %q", got[0].Name)
			}
		})
	}
}

func TestClashCarriesTags(t *testing.T) {
	var tr Tracker
	// Tags differ only on the side that sorts second, and sorting ignores
	// nothing: equal data with different tags is ordered by tag.
	a := NameRequest{Data: data("acme", "prod", "a", ""), Namespace: "ns", Tag: "function"}
	b := NameRequest{Data: data("acme", "prod", "a", ""), Namespace: "ns", Tag: "role"}
	tr.Add(b, "same")
	tr.Add(a, "same")
	want := []Clash{{Namespace: "ns", Name: "same", A: Side{a.Data, "function"}, B: Side{b.Data, "role"}}}
	if got := tr.Clashes(); !slices.Equal(got, want) {
		t.Fatalf("clashes = %+v, want %+v", got, want)
	}
}

func TestDefaultPolicyChecksItsData(t *testing.T) {
	fl := shape(Flat, 1, 64)
	set := func(f func(*NameData)) NameRequest {
		d := data("acme", "prod", "photos", "")
		f(&d)
		return NameRequest{Data: d, Shape: fl}
	}
	tests := []struct {
		name string
		req  NameRequest
		want string
	}{
		{"empty project", set(func(d *NameData) { d.Project = "" }), "project is empty"},
		{"empty environment", set(func(d *NameData) { d.Environment.Name = "" }), "environment name is empty"},
		{"empty resource", set(func(d *NameData) { d.Resource = "" }), "resource is empty"},
		{"slash in project", set(func(d *NameData) { d.Project = "a/b" }), `project "a/b"`},
		{"slash in environment", set(func(d *NameData) { d.Environment.Name = "p/q" }), `environment name "p/q"`},
		{"slash in resource", set(func(d *NameData) { d.Resource = "x/y" }), `resource "x/y"`},
		{"uppercase qualifier", set(func(d *NameData) { d.Qualifier = "Rd" }), `qualifier "Rd"`},
		{"bad account", set(func(d *NameData) { d.Environment.Account = "1/2" }), `account "1/2"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.Shape.Global = tt.name == "bad account"
			_, err := Default{}.NewNamer().Name(tt.req)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestAWS(t *testing.T) {
	tests := []struct {
		service string
		parts   []string
		want    string
		err     string
	}{
		{"s3-bucket", nil, "aws/s3-bucket", ""},
		{"iam-role", []string{"123456789012"}, "aws/iam-role/123456789012", ""},
		{"lambda-function", []string{"123456789012", "ap-southeast-2"}, "aws/lambda-function/123456789012/ap-southeast-2", ""},
		{"", nil, "", "service"},
		{"a", []string{"b/c"}, "", "part 1"},
		{"a/b", []string{"c"}, "", "service"},
		{"iam-role", []string{""}, "", "part 1"},
		{"log-group", []string{"123456789012", ""}, "", "part 2"},
	}
	for _, tt := range tests {
		got, err := AWS(tt.service, tt.parts...)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("AWS(%q, %q) error = %v, want %q", tt.service, tt.parts, err, tt.err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("AWS(%q, %q) = %q, %v; want %q", tt.service, tt.parts, got, err, tt.want)
		}
	}
}

func TestAWSDoesNotRetainParts(t *testing.T) {
	parts := []string{"a"}
	got, _ := AWS("svc", parts...)
	parts[0] = "changed"
	if got != "aws/svc/a" {
		t.Fatalf("got %q", got)
	}
}

func TestTable(t *testing.T) {
	var tb Table
	if len(tb.Environments()) != 0 || len(tb.Resources("x")) != 0 || len(tb.Names("x", "y")) != 0 {
		t.Fatal("zero Table is not empty")
	}
	tb.Set("stage", "photos", Item{Input: "name", Label: "bucket", Name: "demo-stage-photos"})
	tb.Set("dev", "thumb", Item{Input: "role_name", Label: "execution role", Name: "demo-dev-thumb"})
	tb.Set("dev", "thumb", Item{Input: "name", Label: "function", Name: "demo-dev-thumb"})
	tb.Set("dev", "photos", Item{Input: "name", Label: "bucket", Name: "demo-dev-photos"})
	if got := tb.Environments(); !slices.Equal(got, []string{"dev", "stage"}) {
		t.Errorf("Environments = %v", got)
	}
	if got := tb.Resources("dev"); !slices.Equal(got, []string{"photos", "thumb"}) {
		t.Errorf("Resources = %v", got)
	}
	want := []Item{{Input: "name", Label: "function", Name: "demo-dev-thumb"}, {Input: "role_name", Label: "execution role", Name: "demo-dev-thumb"}}
	if got := tb.Names("dev", "thumb"); !slices.Equal(got, want) {
		t.Errorf("Names = %v", got)
	}
	if n, ok := tb.Get("stage", "photos", "name"); !ok || n != "demo-stage-photos" {
		t.Errorf("Get = %q, %v", n, ok)
	}
	if _, ok := tb.Get("stage", "photos", "nope"); ok {
		t.Error("Get found a missing input")
	}
}

// Items come back in the order the kind declared them (Order), which is how a
// reader expects to see them; items with equal Order, or none, fall back to
// the input's name so the result is always deterministic.
func TestTableNamesFollowTheKindsOrder(t *testing.T) {
	var tb Table
	tb.Set("dev", "fn", Item{Input: "role_name", Label: "role", Name: "r", Order: 1})
	tb.Set("dev", "fn", Item{Input: "log_group_name", Label: "logs", Name: "l", Order: 2})
	tb.Set("dev", "fn", Item{Input: "name", Label: "function", Name: "f", Order: 0})
	var got []string
	for _, it := range tb.Names("dev", "fn") {
		got = append(got, it.Input)
	}
	if want := []string{"name", "role_name", "log_group_name"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func globalShape(style Style, lo, hi int) NameShape {
	s := shape(style, lo, hi)
	s.Global = true
	return s
}

func TestCheckMeasuresThePlaceholderAsTwelveDigits(t *testing.T) {
	// "acme-prod-photos-{account}" is 26 bytes as written and 29 with an
	// account number in it. A limit of 27 to 28 must refuse it.
	name := "acme-prod-photos-" + AccountPlaceholder
	for _, hi := range []int{26, 27, 28} {
		err := Check(shape(Flat, 1, hi), name)
		var le *LengthError
		if !errors.As(err, &le) {
			t.Fatalf("limit %d: error = %v, want a *LengthError", hi, err)
		}
		if le.Length != 29 {
			t.Errorf("limit %d: length = %d, want 29 (the placeholder counted as 12 digits)", hi, le.Length)
		}
		if !strings.Contains(err.Error(), "29 bytes") {
			t.Errorf("limit %d: error %q lacks 29 bytes", hi, err)
		}
		if strings.Contains(err.Error(), "000000000000") {
			t.Errorf("limit %d: error %q shows the stand-in digits", hi, err)
		}
	}
	if err := Check(shape(Flat, 1, 29), name); err != nil {
		t.Fatalf("a name of exactly the limit with the placeholder expanded: %v", err)
	}
	if err := Check(shape(Flat, 30, 63), name); err == nil {
		t.Fatal("a name below the minimum once the placeholder is expanded must fail")
	}
	// The placeholder is allowed in a path segment too.
	if err := Check(shape(Path, 1, 64), "/acme/prod/photos/"+AccountPlaceholder); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultPolicyRefusesAGlobalNameThatIsOnlyShortWithThePlaceholder(t *testing.T) {
	n := Default{}.NewNamer()
	req := NameRequest{Data: data("acme", "prod", "photos", ""), Shape: globalShape(Flat, 1, 28), Namespace: "aws/s3-bucket"}
	name, err := n.Name(req)
	if err == nil {
		t.Fatalf("name %q passed a limit of 28 although it is 29 bytes with an account in it", name)
	}
	var le *LengthError
	if !errors.As(err, &le) || le.Length != 29 {
		t.Fatalf("error = %v, want a *LengthError of 29 bytes", err)
	}
	req.Shape = globalShape(Flat, 1, 29)
	name, err = Default{}.NewNamer().Name(req)
	if err != nil || name != "acme-prod-photos-{account}" {
		t.Fatalf("name = %q, %v", name, err)
	}
}

func TestExpandAndStandIns(t *testing.T) {
	if got := Expand("a-{account}-{region}-b", "123456789012", "us-east-1"); got != "a-123456789012-us-east-1-b" {
		t.Errorf("Expand = %q", got)
	}
	if got := Expand("no-placeholder", "x", "y"); got != "no-placeholder" {
		t.Errorf("Expand = %q", got)
	}
	// The account is always 12 digits; the region is 9 to 14 characters.
	if n := len(WithStandIns("{account}{region}")); n != 12+MaxRegionLength {
		t.Errorf("WithStandIns has %d characters", n)
	}
	if n := len(WithShortStandIns("{account}{region}")); n != 12+len("us-east-1") {
		t.Errorf("WithShortStandIns has %d characters", n)
	}
	if a, b := WithStandIns("a-{account}"), WithShortStandIns("a-{account}"); a != b || a != "a-000000000000" {
		t.Errorf("without a region: %q and %q", a, b)
	}
	for _, r := range []string{WithStandIns("{region}"), WithShortStandIns("{region}")} {
		if why := flatProblem(r); why != "" {
			t.Errorf("the stand-in region %q is not flat: %s", r, why)
		}
	}
}

// A need's suffix is the provider's rule: the policy is asked for a name that
// leaves room for it at its longest, and is not given the reserved suffixes,
// which concern the end of the whole name.
func TestPolicyShapeLeavesRoomForTheSuffix(t *testing.T) {
	n := Need{Suffix: "-{account}-{region}-an", Shape: NameShape{Style: Flat, MinLength: 3, MaxLength: 63,
		Forbidden: []Affix{{Prefix: true, Text: "xn--"}, {Text: "-s3alias"}}}}
	got := n.PolicyShape()
	if want := (NameShape{Style: Flat, MinLength: 1, MaxLength: 32, Forbidden: []Affix{{Prefix: true, Text: "xn--"}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("shape = %+v, want %+v", got, want)
	}
	if len(n.Shape.Forbidden) != 2 {
		t.Error("PolicyShape changed the need")
	}
	n.Suffix = ""
	if got := n.PolicyShape(); !reflect.DeepEqual(got, n.Shape) {
		t.Errorf("without a suffix: %+v, want the shape itself", got)
	}
}

// Names that differ only in the region they are for are different names.
func TestNamesInDifferentRegionsDoNotClash(t *testing.T) {
	var tr Tracker
	for _, region := range []string{"us-east-1", "eu-west-1"} {
		d := data("acme", "prod", "photos", "")
		d.Environment.Region = region
		tr.Add(NameRequest{Data: d, Namespace: "n"}, "x-{region}")
	}
	if got := tr.Clashes(); len(got) != 0 {
		t.Fatalf("clashes = %+v", got)
	}
}

// Two global names that are equal with the placeholder in them are the same
// name only when they are in the same account: the namespace of a global name
// has no account, so the tracker tells them apart by the account in the
// request.
func TestGlobalNamesInDifferentAccountsDoNotClash(t *testing.T) {
	req := func(account string) NameRequest {
		d := data("acme", "prod", "photos", "")
		d.Environment.Account = account
		return NameRequest{Data: d, Shape: globalShape(Flat, 1, 63), Namespace: "aws/s3-bucket"}
	}
	n := Default{}.NewNamer()
	for _, a := range []string{"111111111111", "222222222222"} {
		if _, err := n.Name(req(a)); err != nil {
			t.Fatal(err)
		}
	}
	if got := n.Clashes(); len(got) != 0 {
		t.Fatalf("names in different accounts clashed: %+v", got)
	}
	n = Default{}.NewNamer()
	for range 2 {
		if _, err := n.Name(req("111111111111")); err != nil {
			t.Fatal(err)
		}
	}
	got := n.Clashes()
	if len(got) != 1 || got[0].Name != "acme-prod-photos-{account}" {
		t.Fatalf("clashes = %+v, want one with the placeholder in its name", got)
	}
}
