package lambdalimits

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// with is a limit with the resource, and the values a and b.
func with(resource string) Limit {
	b, _ := json.Marshal(resource)
	return Limit{Name: "a-limit", Policy: `{"Statement":{"Resource":` + string(b) + `,"Also":"${b}"}}`, Values: []Value{InputField("a", "customer"), InputField("b", "shop")}}
}

func TestValuesThatAreRefused(t *testing.T) {
	f := newFakeSTS(t)
	l := limiterFor[order](t, f, with("arn:aws:s3:::files/x:${a}#${b}/*"))
	good := []string{"a", "x y", `"`, `\`, `\u002a`, "a{b}", "{aws}", "...", ".a", "~!@%^&()_+-=[]|;'<>,.", strings.Repeat("a", 256), strings.Repeat(`"`, 128)}
	bad := []string{"", "*", "a*", "?", "a?b", "$", "${b}", "${aws:username}", "\x00", "a\nb", "\t", "\x7f", "é", "\xff", "\u202e", "\uff0a",
		".", "..", "a:b", "a#b", ":", strings.Repeat("a", 257), strings.Repeat(`"`, 129)}
	for _, v := range good {
		if _, err := configFor(l, context.Background(), order{v, "s"}); err != nil {
			t.Errorf("%q is refused: %v", v, err)
		}
	}
	for _, v := range bad {
		_, err := configFor(l, context.Background(), order{v, "s"})
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%q gives %v", v, err)
			continue
		}
		if !strings.Contains(err.Error(), `"a"`) || len(v) > 2 && strings.Contains(err.Error(), v) {
			t.Errorf("%q gives the text %q", v, err)
		}
	}
	// Each value has its own separators, and those of every place that it is in.
	for v, ok := range map[string]bool{"a:b": true, "a/b": false, "a#b": false} {
		if _, err := configFor(l, context.Background(), order{"c", v}); (err == nil) != ok {
			t.Errorf("%q as the second value gives %v", v, err)
		}
	}
}

// policyOf is what the values become in the policy.
func policyOf(t *testing.T, limit Limit, in order) string {
	t.Helper()
	f := newFakeSTS(t)
	if _, err := configFor(limiterFor[order](t, f, limit), context.Background(), in); err != nil {
		t.Fatal(err)
	}
	return f.policies[0]
}

func TestAValueStaysOneValue(t *testing.T) {
	const evil = `x","y":["z\`
	var got struct {
		Statement struct{ Resource, Also string }
	}
	p := policyOf(t, with("files/${a}/*"), order{evil, "{a}"})
	if err := json.Unmarshal([]byte(p), &got); err != nil {
		t.Fatalf("%v: %s", err, p)
	}
	if got.Statement.Resource != "files/"+evil+"/*" || got.Statement.Also != "{a}" {
		t.Errorf("the policy is %s", p)
	}
	// Not \u003c, which would be longer than what is counted.
	if p := policyOf(t, with("files/${a}/*"), order{"<&>", "b"}); !strings.Contains(p, "files/<&>/*") {
		t.Errorf("the policy is %s", p)
	}
}

func TestThePolicyFromTheConnections(t *testing.T) {
	t.Setenv("FILES_ARN", `arn:aws:s3:::fi"les`)
	limit := with("${env:FILES_ARN}/${a}/*")
	f := newFakeSTS(t)
	l := limiterFor[order](t, f, limit)
	t.Setenv("FILES_ARN", "changed-later")
	if _, err := configFor(l, context.Background(), order{"env:FILES_ARN", "b"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.policies[0], `"arn:aws:s3:::fi\"les/env:FILES_ARN/*"`) {
		t.Errorf("the policy is %s", f.policies[0])
	}

	for name, value := range map[string]string{"empty": "", "a wildcard": "arn:*", "another wildcard": "arn:?", "a variable": "${a}", "not ASCII": "é", "a line": "a\nb"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FILES_ARN", value)
			wrongLimit[order](t, limit, "FILES_ARN")
		})
	}
	wrongLimit[order](t, with("${env:NOT_SET_AT_ALL}/${a}"), "NOT_SET_AT_ALL")
}

func TestPoliciesThatAreWrong(t *testing.T) {
	t.Setenv("FILES_ARN", "arn:aws:s3:::files")
	for resource, want := range map[string]string{
		"files/${a}*":                       "wildcard",
		"files/${a}?":                       "wildcard",
		"files/*${a}":                       "wildcard",
		"${env:FILES_ARN}*/${a}":            "wildcard",
		"files/${a}${b}":                    "directly",
		"${env:FILES_ARN}${a}":              "directly",
		"${a}${env:FILES_ARN}":              "directly",
		"files${a}/*":                       "letter or digit",
		"files/${a}x/*":                     "letter or digit",
		"files/${a}x${b}":                   "letter or digit",
		"files/none":                        `"a"`,
		"files/${a}/${other}":               `"other"`,
		"files/${a}/${aws:userid}":          `"aws:userid"`,
		"files/${a}/${env:_LOWER}":          `"env:_LOWER"`,
		"files/${a}/${ENV:FILES}":           `"ENV:FILES"`,
		"files/${a}/${b":                    "$",
		"files/$${a}":                       "$",
		"files/${a}/$":                      "$",
		"files/${a}/${*}":                   `"*"`,
		"files/${a}/\u00e9":                 "ASCII",
		"files/${a}/\n":                     "ASCII",
		strings.Repeat("x", 2020) + "/${a}": "2048",
	} {
		wrongLimit[order](t, with(resource), want)
	}

	values := with("").Values
	for name, c := range map[string]struct {
		limit Limit
		want  string
	}{
		// The wildcard is there for IAM, however it is written.
		"an escaped wildcard": {Limit{Name: "l", Policy: `{"R":"${a}\u002a","S":"${b}"}`, Values: values}, "wildcard"},
		"not JSON":            {Limit{Name: "l", Policy: `{"R":"${a}/${b}"`, Values: values}, "JSON"},
		"outside a text":      {Limit{Name: "l", Policy: `{"R":${a},"S":"${b}"}`, Values: values}, "JSON"},
		"as a key":            {Limit{Name: "l", Policy: `{"${a}" : "${b}"}`, Values: values}, "key"},
		"not an object":       {Limit{Name: "l", Policy: `"${a}/${b}"`, Values: values}, "object"},
		"a value of none":     {Limit{Name: "l", Policy: `{"R":"${a}"}`}, `"a"`},
		"a value twice":       {Limit{Name: "l", Policy: `{"R":"${a}"}`, Values: []Value{values[0], values[0]}}, "twice"},
		"a name like env:":    {Limit{Name: "l", Policy: `{"R":"${env:X}"}`, Values: []Value{InputField("env:X", "shop")}}, "name"},
		"a value of nothing":  {Limit{Name: "l", Policy: `{"R":"${a}"}`, Values: []Value{{}}}, "name"},
	} {
		t.Run(name, func(t *testing.T) { wrongLimit[order](t, c.limit, c.want) })
	}
	if _, err := newLimiter[order](Limit{Policy: `{"R":"${a}/${b}"}`, Values: values}, &baseCredentials); err == nil {
		t.Error("a limit without a name is accepted")
	}
}

func TestTheLengthOfThePolicy(t *testing.T) {
	f := newFakeSTS(t)
	l := limiterFor[order](t, f, with(strings.Repeat("x", 1900)+"/${a}"))
	fits := strings.Repeat("a", 2048-len(policyOf(t, with(strings.Repeat("x", 1900)+"/${a}"), order{"a", "b"}))+1)
	if _, err := configFor(l, context.Background(), order{fits, "b"}); err != nil || len(f.policies[0]) != 2048 {
		t.Fatalf("a policy of 2,048: %v", err)
	}
	// What counts is the length after escaping.
	for _, v := range []string{fits + "a", fits[1:] + `"`} {
		_, err := configFor(l, context.Background(), order{v, "b"})
		if err == nil || errors.Is(err, ErrRefused) || f.calls() != 1 {
			t.Errorf("a policy of 2,049: %v, and STS had %d calls", err, f.calls())
		}
		checkText(t, err, fits, `"a-limit"`, "2048")
	}
}
