package secret

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// No part of it is a number: a time in a log or an address in memory can have the same digits.
const madeUp = "made-up-value-of-a-key"

// Every usual way to print a value by mistake shows no part of it.
func TestAValueIsNeverShown(t *testing.T) {
	v := NewValue(madeUp)
	values := Values{v, &v}
	hidden := struct {
		v Value
		p *Value
	}{v, &v}
	var out bytes.Buffer
	for _, x := range []any{v, &v, values, &values, hidden, &hidden, []Value{v}, map[string]Value{"a": v}, errors.Join(fmt.Errorf("x: %v", v))} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			fmt.Fprintf(&out, verb+"\n", x)
		}
		fmt.Fprintln(&out, x)
		if b, err := json.Marshal(x); err == nil {
			out.Write(b)
		}
		if b, err := xml.Marshal(x); err == nil {
			out.Write(b)
		}
		for _, l := range []*slog.Logger{slog.New(slog.NewJSONHandler(&out, nil)), slog.New(slog.NewTextHandler(&out, nil))} {
			l.Info("m", "x", x)
		}
	}
	for _, bad := range []string{madeUp, fmt.Sprintf("%x", madeUp), "of-a-key"} {
		if strings.Contains(out.String(), bad) {
			t.Errorf("%q is in:\n%s", bad, out.String())
		}
	}
	if b, _ := json.Marshal(values); string(b) != `{"Current":"[secret]","Previous":"[secret]"}` {
		t.Errorf("as JSON: %s", b)
	}
	if got := fmt.Sprint(v); got != "[secret]" {
		t.Errorf("printed: %s", got)
	}
	if v.Reveal() != madeUp || (Value{}).Reveal() != "" {
		t.Error("Reveal does not give the text")
	}
}
