package connect

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeLimiter is a consumer that takes limits. Its variables are named as a Lambda's.
type fakeLimiter struct {
	fakeConsumer
	limits func([]offer.Limit) []schema.FieldError
}

func (fakeLimiter) Generate(map[string]any, emit.Context, emit.Emitter) error { return nil }
func (fakeLimiter) GoRequires() []emit.GoRequire                              { return nil }
func (fakeLimiter) LimitPolicies() []offer.IdentityPolicy {
	return []offer.IdentityPolicy{{Effect: "Allow", Actions: []string{"x:Narrow"}, Resources: []offer.Value{offer.Literal("*")}}}
}
func (fakeLimiter) LimitGoRequires(bool) []emit.GoRequire { return nil }
func (fakeLimiter) DeliveredKey(target, key string) string {
	return strings.ToUpper(strings.ReplaceAll(target, "-", "_") + "_" + key)
}
func (f fakeLimiter) CheckLimits(_ map[string]any, limits []offer.Limit) []schema.FieldError {
	if f.limits == nil {
		return nil
	}
	return f.limits(limits)
}

var _ kind.Limiter = fakeLimiter{}

// folders is a target like a bucket whose connections can be for one folder.
type folders struct {
	fakeTarget
	several bool
	// change, if set, has the last word on the effects.
	change func(settings map[string]any, out []offer.Effect) []offer.Effect
}

func (f folders) Offer() offer.Offer {
	return offer.Offer{Description: "d", Several: f.several, Requires: []offer.Capability{offer.Principal}, Settings: []schema.Field{
		{Name: "profile", Type: schema.StringType, Choices: []string{"read", "write"}, Default: "read", Description: "d", Example: "read"},
		{Name: "folder", Type: schema.StringType, InLimit: true, Default: "", Description: "d", Example: "a/"},
	}}
}

func (f folders) Effects(_ string, _, settings map[string]any, _ []string, _ []offer.Capability) ([]offer.Effect, error) {
	folder := settings["folder"].(string)
	action := map[string]string{"read": "s3:GetObject", "write": "s3:PutObject"}[settings["profile"].(string)]
	list := offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")})
	if folder != "" {
		list = when("s3:ListBucket", offer.RefTo("arn", ""), test("StringLike", "s3:prefix", folder+"*"))
	}
	out := []offer.Effect{
		offer.Policy("Allow", []string{action}, []offer.Value{offer.RefTo("arn", "/"+folder+"*")}), list,
		offer.Pair("bucket_arn", offer.RefTo("arn", ""), offer.Between(20, 70)),
		offer.Pair("bucket_name", offer.RefTo("name", ""), offer.AtMost(63)),
	}
	if f.change != nil {
		out = f.change(settings, out)
	}
	return out, nil
}

func test(operator, key string, values ...string) perm.Operator {
	return perm.Operator{Name: operator, Keys: []perm.Key{{Name: key, Values: values}}}
}

func when(action string, resource offer.Value, conditions ...perm.Operator) offer.Effect {
	return offer.PolicyWith(offer.IdentityPolicy{Effect: "Allow", Actions: []string{action}, Resources: []offer.Value{resource}, Condition: conditions})
}

func limitKinds() kinds {
	k := stdKinds()
	k["limiter"] = fakeLimiter{fakeConsumer: fakeConsumer{name: "limiter", caps: both}}
	k["folders"] = folders{fakeTarget: fakeTarget{name: "folders"}}
	return k
}

// limited is a definition with connections to photos and plain, and the one limit own.
func limited(values []offer.LimitValue, allow ...parse.Connection) []parse.Definition {
	d := def("limiter", "fn", "fn.yaml", conn("photos", nil), conn("plain", nil))
	d.Limits = []parse.Limit{{Name: "own", Description: "the caller's", Values: values, Allow: allow}}
	return []parse.Definition{d, def("folders", "photos", "p.yaml"), def("target", "plain", "t.yaml")}
}

func user(names ...string) []offer.LimitValue {
	var out []offer.LimitValue
	for _, n := range names {
		out = append(out, offer.LimitValue{Name: n, Source: offer.FromToken, Detail: "sub"})
	}
	return out
}

func folder(f string) parse.Connection { return conn("photos", map[string]any{"folder": f}) }

// A limit without values is the same for every caller, and no wider than the connection.
func TestALimitWithoutValues(t *testing.T) {
	g, ds := resolve(limited(nil, folder("shared/")), limitKinds().lookup)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	n, _ := g.Node("fn")
	if l := n.Limits[0]; len(l.Values) > 0 || !strings.Contains(l.Policy, "/shared/*") {
		t.Errorf("%+v", l)
	}
	_, ds = resolve(limited(nil, folder("users/${user}/")), limitKinds().lookup)
	if len(ds) != 1 || ds[0].Code != diag.CodeLimitValueUndefined || !strings.Contains(ds[0].Hint, "no values") {
		t.Errorf("%+v", ds)
	}
	_, ds = resolve(limited(nil, conn("photos", map[string]any{"profile": "write"})), limitKinds().lookup)
	if len(ds) != 1 || ds[0].Code != diag.CodeLimitExceedsConnection {
		t.Errorf("%+v", ds)
	}
}

func TestALimitIsMadeOfTheTargetsEffects(t *testing.T) {
	second := folder("shared/")
	second.Entry = 1
	third := conn("photos", map[string]any{"folder": "more/${user}/"})
	third.Entry = 2
	g, ds := resolve(limited(user("user"), folder("users/${user}/"), second, third), limitKinds().lookup)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	n, _ := g.Node("fn")
	if len(n.Limits) != 1 {
		t.Fatalf("limits = %+v", n.Limits)
	}
	l := n.Limits[0]
	var got, want any
	if err := json.Unmarshal([]byte(l.Policy), &got); err != nil {
		t.Fatalf("%v: %s", err, l.Policy)
	}
	object := func(folder string) string {
		return `{"Effect": "Allow", "Action": "s3:GetObject", "Resource": "${env:PHOTOS_BUCKET_ARN}/` + folder + `*"},
			{"Effect": "Allow", "Action": "s3:ListBucket", "Resource": "${env:PHOTOS_BUCKET_ARN}", "Condition": {"StringLike": {"s3:prefix": "` + folder + `*"}}}`
	}
	if err := json.Unmarshal([]byte(`{"Version": "2012-10-17", "Statement": [`+object("users/${user}/")+","+object("shared/")+","+object("more/${user}/")+`]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("policy = %s", l.Policy)
	}
	if !reflect.DeepEqual(l.Variables, map[string]offer.Length{"PHOTOS_BUCKET_ARN": offer.Between(20, 70)}) {
		t.Errorf("variables = %+v", l.Variables)
	}
	entries := []offer.LimitEntry{}
	for _, f := range []string{"users/${user}/", "shared/", "more/${user}/"} {
		entries = append(entries, offer.LimitEntry{Target: "photos", Settings: map[string]any{"profile": "read", "folder": f}})
	}
	all := n.Rendered()
	if p, ok := all[len(all)-1].Policy(); !ok || !slices.Equal(p.Actions, []string{"x:Narrow"}) || len(n.ForLimits) != 1 {
		t.Errorf("the role does not get what limits need: %+v", all)
	}
	if l.Name != "own" || l.Description != "the caller's" || !reflect.DeepEqual(l.Values, user("user")) || !reflect.DeepEqual(l.Allow, entries) {
		t.Errorf("limit = %+v", l)
	}
}

func TestLimitsThatTheConnectionsDoNotAllow(t *testing.T) {
	photos := func(settings map[string]any) parse.Connection { return conn("photos", settings) }
	for name, c := range map[string]struct {
		values []offer.LimitValue
		allow  parse.Connection
		code   string
		field  string
		says   string
	}{
		"not connected":        {user("user"), conn("other", nil), diag.CodeLimitNotConnected, "limits.own.allow.other", "other"},
		"nearly connected":     {user("user"), conn("photo", nil), diag.CodeLimitNotConnected, "limits.own.allow.photo", `"photos"`},
		"a target that cannot": {user("user"), conn("plain", nil), diag.CodeLimitTargetCannotNarrow, "limits.own.allow.plain", "target"},
		"an unknown setting":   {user("user"), photos(map[string]any{"foldr": "${user}/"}), diag.CodeUnknownField, "limits.own.allow.photos[0].foldr", `"folder"`},
		"a value elsewhere":    {user("user"), photos(map[string]any{"profile": "${user}"}), diag.CodeFieldNotInChoices, "limits.own.allow.photos[0].profile", ""},
		"undefined":            {user("user"), folder("${usr}/${user}/"), diag.CodeLimitValueUndefined, "limits.own.allow.photos[0].folder", `"user"`},
		"a variable":           {user("user"), folder("${env:PHOTOS_BUCKET_ARN}/${user}/"), diag.CodeLimitValueUndefined, "limits.own.allow.photos[0].folder", "env:PHOTOS_BUCKET_ARN"},
		"unused":               {user("other", "user"), folder("${user}/"), diag.CodeLimitValueUnused, "limits.own.values.other", "other"},
		"another action":       {user("user"), photos(map[string]any{"profile": "write", "folder": "${user}/"}), diag.CodeLimitExceedsConnection, "limits.own.allow.photos[0]", "does not allow s3:PutObject"},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := resolve(limited(c.values, c.allow), limitKinds().lookup)
			if c.allow.Settings == nil {
				ds = slicesWithout(ds, diag.CodeLimitValueUnused) // which is true, too
			}
			d := only(t, ds, c.code)
			if d.Field != c.field || d.File != "fn.yaml" || !strings.Contains(d.Summary+d.Hint, c.says) {
				t.Errorf("%+v", d)
			}
		})
	}
}

func slicesWithout(ds []diag.Diagnostic, code string) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, d := range ds {
		if d.Code != code {
			out = append(out, d)
		}
	}
	return out
}

func TestMoreThanTheConnection(t *testing.T) {
	for name, c := range map[string]struct {
		connected []string // folders of the connection's entries
		limit     string
		ok        bool
	}{
		"all":                          {[]string{""}, "users/${user}/", true},
		"inside":                       {[]string{"users/"}, "users/${user}/", true},
		"the same":                     {[]string{"users/"}, "users/", true},
		"above":                        {[]string{"users/a/"}, "users/", false},
		"beside":                       {[]string{"users/"}, "other/${user}/", false},
		"a value for the folder":       {[]string{"users/"}, "${user}/", false},
		"one of two":                   {[]string{"a/", "users/"}, "users/${user}/", true},
		"a wildcard and one character": {[]string{"users/?/"}, "users/*/", false},
		"a value and one character":    {[]string{"users/?/"}, "users/${user}/", false},
	} {
		t.Run(name, func(t *testing.T) {
			defs := limited(user("user"), folder(c.limit))
			defs[0].Connections = nil
			for i, f := range c.connected {
				cn := folder(f)
				cn.Entry = i
				defs[0].Connections = append(defs[0].Connections, cn)
			}
			k := limitKinds()
			k["folders"] = folders{fakeTarget: fakeTarget{name: "folders"}, several: true,
				change: func(_ map[string]any, out []offer.Effect) []offer.Effect { return append(out[:1:1], out[2:]...) }} // no conditions
			_, ds := resolve(defs, k.lookup)
			ds = slicesWithout(ds, diag.CodeLimitValueUnused)
			if c.ok != (len(ds) == 0) {
				t.Fatalf("%+v", ds)
			}
			if !c.ok {
				only(t, ds, diag.CodeLimitExceedsConnection)
			}
		})
	}
}

// What a target makes of a limit may not be what its author thought, or can be a mistake
// in the target. Each is an error, as a limit that is wider than it looks is worse than none.
func TestWhatATargetMakesOfALimit(t *testing.T) {
	arn := []offer.Value{offer.RefTo("arn", "")}
	isLimit := func(s map[string]any) bool { return s["folder"] != "" }
	tail := offer.RefTo("arn", "/${user}/*")
	for name, c := range map[string]struct {
		limit []offer.Effect
		wide  []offer.Effect // the connection's, or nil for the usual
		code  string         // "" if it is fine
	}{
		"nothing":                   {nil, nil, diag.CodeInternal},
		"only a value":              {[]offer.Effect{offer.Pair("x", offer.RefTo("arn", ""), offer.AtMost(9))}, nil, diag.CodeInternal},
		"assuming a role":           {[]offer.Effect{when("sts:AssumeRole", tail)}, []offer.Effect{offer.Policy("Allow", []string{"sts:*"}, []offer.Value{offer.RefTo("arn", "/*")})}, diag.CodeInternal},
		"every action":              {[]offer.Effect{when("*", tail)}, []offer.Effect{offer.Policy("Allow", []string{"*"}, []offer.Value{offer.RefTo("arn", "/*")})}, diag.CodeInternal},
		"an output of no variable":  {[]offer.Effect{when("s3:GetObject", offer.RefTo("id", "/${user}/*"))}, []offer.Effect{offer.Policy("Allow", []string{"s3:GetObject"}, []offer.Value{offer.RefTo("id", "/*")})}, diag.CodeInternal},
		"one condition twice":       {[]offer.Effect{when("s3:ListBucket", arn[0], test("StringLike", "s3:prefix", "${user}/"), test("StringLike", "S3:Prefix", "b"))}, nil, diag.CodeInternal},
		"an invalid effect":         {[]offer.Effect{offer.Policy("Allow", nil, arn)}, nil, diag.CodeInternal},
		"a denial":                  {[]offer.Effect{when("s3:GetObject", tail), offer.Policy("Deny", []string{"s3:PutObject"}, arn)}, nil, ""},
		"a wildcard action":         {[]offer.Effect{when("S3:getobject", tail)}, []offer.Effect{offer.Policy("Allow", []string{"s3:Get*"}, []offer.Value{offer.RefTo("arn", "/*")})}, ""},
		"what is only denied":       {[]offer.Effect{when("s3:PutObject", tail)}, []offer.Effect{offer.Policy("Deny", []string{"s3:PutObject"}, []offer.Value{offer.RefTo("arn", "/*")})}, diag.CodeLimitExceedsConnection},
		"another output":            {[]offer.Effect{when("s3:GetObject", offer.RefTo("name", "/${user}/*"))}, nil, diag.CodeLimitExceedsConnection},
		"a literal for an output":   {[]offer.Effect{when("s3:GetObject", offer.Literal("/${user}/*"))}, nil, diag.CodeLimitExceedsConnection},
		"any resource":              {[]offer.Effect{when("s3:GetObject", tail)}, []offer.Effect{offer.Policy("Allow", []string{"s3:GetObject"}, []offer.Value{offer.Literal("*")})}, ""},
		"a lost condition":          {[]offer.Effect{when("s3:GetObject", tail)}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v"))}, diag.CodeLimitExceedsConnection},
		"another condition":         {[]offer.Effect{when("s3:GetObject", tail, test("StringEquals", "k", "w"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v"))}, diag.CodeLimitExceedsConnection},
		"another operator":          {[]offer.Effect{when("s3:GetObject", tail, test("StringNotEquals", "k", "v"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v"))}, diag.CodeLimitExceedsConnection},
		"another key":               {[]offer.Effect{when("s3:GetObject", tail, test("StringEquals", "j", "v"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v"))}, diag.CodeLimitExceedsConnection},
		"no wildcard in Equals":     {[]offer.Effect{when("s3:GetObject", tail, test("StringEquals", "k", "vw"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v*"))}, diag.CodeLimitExceedsConnection},
		"the same condition":        {[]offer.Effect{when("s3:GetObject", tail, test("StringEquals", "K", "v"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringEquals", "k", "v", "w"))}, ""},
		"a narrower condition":      {[]offer.Effect{when("s3:GetObject", tail, test("StringLike", "k", "a/b*"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringLike", "k", "a/*"))}, ""},
		"fewer things are excluded": {[]offer.Effect{when("s3:GetObject", tail, test("StringNotLike", "k", "a"))}, []offer.Effect{when("s3:GetObject", offer.RefTo("arn", "/*"), test("StringNotLike", "k", "a", "b"))}, diag.CodeLimitExceedsConnection},
	} {
		t.Run(name, func(t *testing.T) {
			k := limitKinds()
			k["folders"] = folders{fakeTarget: fakeTarget{name: "folders"}, change: func(settings map[string]any, usual []offer.Effect) []offer.Effect {
				if isLimit(settings) {
					return c.limit
				}
				if c.wide != nil {
					return append(slices.Clone(c.wide), usual[2:]...)
				}
				return usual
			}}
			_, ds := resolve(limited(user("user"), folder("${user}/")), k.lookup)
			if c.code != "" {
				only(t, ds, c.code)
			} else if len(ds) > 0 {
				t.Errorf("%+v", ds)
			}
		})
	}
}

func TestALimitWithTwoEqualEntries(t *testing.T) {
	second := conn("photos", map[string]any{"folder": "${user}/", "profile": "read"}) // the default
	second.Entry = 1
	_, ds := resolve(limited(user("user"), folder("${user}/"), second), limitKinds().lookup)
	if d := only(t, ds, diag.CodeConnectionMultiple); d.Field != "limits.own.allow.photos[1]" {
		t.Errorf("%+v", d)
	}
}

// A connection that is wrong is reported once, and not again as one that is not there.
func TestALimitOnAWrongConnection(t *testing.T) {
	defs := limited(user("user"), folder("${user}/"))
	defs[0].Connections[0].Settings = map[string]any{"profile": "x"}
	_, ds := resolve(defs, limitKinds().lookup)
	only(t, ds, diag.CodeFieldNotInChoices)
}

func TestTheKindChecksTheLimits(t *testing.T) {
	k := limitKinds()
	var got []offer.Limit
	answer := []schema.FieldError{{Code: diag.CodeLimitNameClash, Field: "limits.own", Summary: "s", Hint: "h"}}
	k["limiter"] = fakeLimiter{k["limiter"].(fakeLimiter).fakeConsumer, func(l []offer.Limit) []schema.FieldError { got = l; return answer }}
	_, ds := resolve(limited(user("user"), folder("${user}/")), k.lookup)
	if d := only(t, ds, diag.CodeLimitNameClash); d.File != "fn.yaml" || d.Field != "limits.own" || d.Summary != "s" || d.Hint != "h" {
		t.Errorf("%+v", d)
	}
	if len(got) != 1 || got[0].Policy == "" {
		t.Errorf("the kind got %+v", got)
	}
	// Also with what is wrong so far, to report all at once. Such a limit has no policy.
	_, ds = resolve(limited(user("user"), folder("${usr}/${user}/")), k.lookup)
	if len(ds) != 2 || got[0].Policy != "" {
		t.Errorf("%+v, and the kind got %+v", ds, got)
	}
	if _, ds = resolve(limited(user("other", "user"), folder("${user}/")), k.lookup); len(ds) != 2 || got[0].Policy != "" {
		t.Errorf("%+v, and with an unused value the kind got %+v", ds, got)
	}
	answer[0].Code = "made-up"
	_, ds = resolve(limited(user("user"), folder("${user}/")), k.lookup)
	only(t, ds, diag.CodeInternal)

	// The targets have no names here, which is an error of its own.
	answer[0].Code = diag.CodeLimitPolicyUnchecked
	if _, ds = ResolveWith(limited(user("user"), folder("${user}/")), k.lookup, Names{Environments: []string{"dev"}}); len(ds) != 0 {
		t.Errorf("a length that no name gives is reported again: %+v", ds)
	}
	if _, ds = resolve(limited(user("user"), folder("${user}/")), k.lookup); len(ds) != 1 {
		t.Errorf("%+v", ds)
	}
}

func TestCovers(t *testing.T) {
	for _, c := range []struct {
		pattern, text string
		want          bool
	}{
		{"", "", true}, {"a", "a", true}, {"a", "ab", false}, {"ab", "a", false}, {"*", "", true}, {"*b", "ab", true}, {"*b", "abc", false},
		{"a*c*", "abcd", true}, {"a?c", "abc", true}, {"a?c", "ac", false}, {"?", "*", false}, {"?", "?", true}, {"*", "*", true}, {"a", "*", false},
		{"/???????/", "/${user}/", false}, {"/*/", "/${user}/", true}, {"/x/*", "/${user}/*", false},
	} {
		if got := covers(c.pattern, c.text); got != c.want {
			t.Errorf("covers(%q, %q) = %v", c.pattern, c.text, got)
		}
	}
}

// Another connection can have an output of the same name, and a policy has to be short.
func TestTheTextOfAPolicy(t *testing.T) {
	defs := limited(user("user"), folder("a&b/${user}/"), folder("c/${user}/"))
	defs[0].Limits[0].Allow[1].Entry = 1
	defs[0].Connections = append([]parse.Connection{conn("archive", nil)}, defs[0].Connections...)
	defs = append(defs, def("folders", "archive", "a.yaml"))
	k := limitKinds()
	k["folders"] = folders{fakeTarget: fakeTarget{name: "folders"}, change: func(_ map[string]any, out []offer.Effect) []offer.Effect {
		return append([]offer.Effect{out[0], offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")})}, out[2:]...)
	}}
	g, ds := resolve(defs, k.lookup)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	n, _ := g.Node("fn")
	const want = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"${env:PHOTOS_BUCKET_ARN}/a&b/${user}/*"},` +
		`{"Effect":"Allow","Action":"s3:ListBucket","Resource":"${env:PHOTOS_BUCKET_ARN}"},` +
		`{"Effect":"Allow","Action":"s3:GetObject","Resource":"${env:PHOTOS_BUCKET_ARN}/c/${user}/*"}]}`
	if got := n.Limits[0].Policy; got != want {
		t.Errorf("policy = %s\nwant     %s", got, want)
	}
}

// Each connection delivers the ARN of its own target, so its length is that of its own name.
func TestTheLengthOfAVariableIsFromItsOwnConnection(t *testing.T) {
	for _, other := range []string{"a", "z"} { // before and after photos
		defs := limited(user("user"), folder("${user}/"))
		defs[0].Connections = append(defs[0].Connections, conn(other, nil))
		defs = append(defs, def("longer", other, "o.yaml"))
		k := limitKinds()
		k["longer"] = folders{fakeTarget: fakeTarget{name: "longer"}, change: func(_ map[string]any, out []offer.Effect) []offer.Effect {
			return append(out[:2:2], offer.Pair("bucket_arn", offer.RefTo("arn", ""), offer.Between(500, 900)))
		}}
		g, ds := resolve(defs, k.lookup)
		if len(ds) > 0 {
			t.Fatalf("%+v", ds)
		}
		n, _ := g.Node("fn")
		if want := map[string]offer.Length{"PHOTOS_BUCKET_ARN": offer.Between(20, 70)}; !reflect.DeepEqual(n.Limits[0].Variables, want) {
			t.Errorf("beside %q: %+v", other, n.Limits[0].Variables)
		}
	}
}

// withModels adds connections to two targets that every limit lets through, and to one, last,
// that gives what last says.
func withModels(k kinds, last ...offer.Effect) kinds {
	pass := func(actions ...string) offer.Effect {
		return offer.Document(offer.PolicyDocument{Output: "policy", Actions: actions, Size: 100, InLimits: true})
	}
	target := func(name string, out ...offer.Effect) fakeTarget {
		return fakeTarget{name: name, effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) { return out, nil }}
	}
	k["model"] = target("model", pass("m:Use", "m:Ask"))
	k["other-model"] = target("other-model", pass("m:Use"))
	k["last"] = target("last", last...)
	return k
}

func limitedWithModels(allow ...parse.Connection) []parse.Definition {
	defs := limited(user("user"), allow...)
	defs[0].Connections = append(defs[0].Connections, conn("small", nil), conn("big", nil), conn("last", nil))
	second := defs[0].Limits[0]
	second.Name = "second"
	defs[0].Limits = append(defs[0].Limits, second)
	return append(defs, def("model", "small", "s.yaml"), def("other-model", "big", "b.yaml"), def("last", "last", "l.yaml"))
}

// What is the same for all callers is in each limit without its name, once and at the end, and
// everything else is only what the limit says.
func TestEveryLimitLetsThroughWhatIsNobodys(t *testing.T) {
	other := offer.Policy("Allow", []string{"m:Tune"}, []offer.Value{offer.Literal("*")})
	g, ds := resolve(limitedWithModels(folder("${user}/")), withModels(limitKinds(), other).lookup)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	plain, ds := resolve(limited(user("user"), folder("${user}/")), limitKinds().lookup)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	n, _ := g.Node("fn")
	p, _ := plain.Node("fn")
	if len(p.Limits[0].Through) != 0 {
		t.Errorf("with no such connection: %+v", p.Limits[0])
	}
	want := strings.TrimSuffix(p.Limits[0].Policy, "]}") + `,{"Effect":"Allow","Action":["m:Ask","m:Use"],"Resource":"*"}]}`
	if len(n.Limits) != 2 {
		t.Fatalf("%+v", n.Limits)
	}
	for _, l := range n.Limits {
		if l.Policy != want || !slices.Equal(l.Through, []string{"big", "small"}) || len(l.Allow) != 1 || len(l.Variables) != 1 {
			t.Errorf("%+v\nwant %s", l, want)
		}
	}
}

// It does not make a limit that narrows nothing into one that does, and need not be named.
func TestWhatALimitLetsThroughIsNotItsOwn(t *testing.T) {
	k := withModels(limitKinds(), offer.Policy("Allow", []string{"m:Tune"}, []offer.Value{offer.Literal("*")}))
	_, ds := resolve(limitedWithModels(folder("shared/")), k.lookup)
	if len(ds) != 2 || ds[0].Code != diag.CodeLimitValueUnused || ds[1].Code != diag.CodeLimitValueUnused {
		t.Errorf("%+v", ds)
	}
	defs := limitedWithModels(folder("${user}/"), conn("small", nil))
	defs[0].Limits = defs[0].Limits[:1]
	_, ds = resolve(defs, k.lookup)
	if d := only(t, ds, diag.CodeLimitTargetCannotNarrow); d.Field != "limits.own.allow.small" || !strings.Contains(d.Summary, "not needed") || !strings.Contains(d.Hint, "keep the connection") {
		t.Errorf("%+v", d)
	}
}

// A limit lets an action through on anything, so another connection that gives it would be in
// every limit too, and nobody would have said so.
func TestNothingElseIsLetThroughWithIt(t *testing.T) {
	statements := func(actions ...string) offer.Effect {
		return offer.Access([]perm.Statement{{Actions: actions, Resources: []string{"arn:aws:m:::x"}}})
	}
	for name, c := range map[string]struct {
		gives offer.Effect
		ok    bool
	}{
		"a statement":           {offer.Policy("Allow", []string{"m:Use"}, []offer.Value{offer.Literal("x")}), false},
		"a denial":              {offer.Policy("Deny", []string{"m:Use"}, []offer.Value{offer.Literal("x")}), true},
		"access":                {statements("sns:Publish", "m:ask"), false},
		"access, by a wildcard": {statements("m:*"), false},
		"access to more":        {statements("m:Tune", "n:Use"), true},
		"a document":            {offer.Document(offer.PolicyDocument{Output: "p", Actions: []string{"m:U*"}, Size: 1}), false},
	} {
		t.Run(name, func(t *testing.T) {
			k := withModels(limitKinds(), c.gives)
			_, ds := resolve(limitedWithModels(folder("${user}/")), k.lookup)
			if c.ok {
				if len(ds) > 0 {
					t.Errorf("%+v", ds)
				}
				return
			}
			if d := only(t, ds, diag.CodeLimitLetsThrough); d.Field != "connections.last" || !strings.Contains(d.Summary, "big, small") {
				t.Errorf("%+v", d)
			}
			// Without limits, or without a model, there is nothing wrong.
			defs := limitedWithModels()
			defs[0].Limits = nil
			if _, ds := resolve(defs, k.lookup); len(ds) > 0 {
				t.Errorf("with no limits: %+v", ds)
			}
		})
	}
}

// Assuming a role loses the limit, however the action gets there.
func TestNoRoleIsLetThroughALimit(t *testing.T) {
	k := withModels(limitKinds())
	k["model"] = fakeTarget{name: "model", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Document(offer.PolicyDocument{Output: "p", Actions: []string{"sts:AssumeRole"}, Size: 1, InLimits: true})}, nil
	}}
	defs := limitedWithModels(folder("${user}/"))
	defs[0].Limits = defs[0].Limits[:1]
	_, ds := resolve(defs, k.lookup)
	if d := only(t, ds, diag.CodeInternal); !strings.Contains(d.Summary, "sts:AssumeRole") {
		t.Errorf("%+v", d)
	}
}
