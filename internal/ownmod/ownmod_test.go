package ownmod

import (
	"strings"
	"testing"
)

func panics(t *testing.T, f func()) (said string) {
	t.Helper()
	defer func() { said, _ = recover().(string) }()
	f()
	return ""
}

func TestVersionsComeFromGoMod(t *testing.T) {
	if got := panics(t, func() { Version("example.com/a") }); !strings.Contains(got, "Set was not called") {
		t.Errorf("before Set: %q", got)
	}
	Set([]byte("module x\n\ngo 1.24\n\nrequire example.com/a v1.2.3\n\nrequire (\n\texample.com/b v0.4.0 // indirect\n)\n"),
		[]byte("example.com/a v1.2.3 h1:A=\nexample.com/a v1.2.3/go.mod h1:B=\nexample.com/a v1.2.2/go.mod h1:C=\nexample.com/b v0.4.0/go.mod h1:D=\nexample.com/bb v0.4.0 h1:E=\n"))
	for module, want := range map[string]string{"example.com/a": "v1.2.3", "example.com/b": "v0.4.0"} {
		if got := Version(module); got != want {
			t.Errorf("%s is %s, want %s", module, got, want)
		}
	}
	if got := panics(t, func() { Version("example.com/c") }); !strings.Contains(got, "does not require example.com/c") {
		t.Errorf("a module that is not there: %q", got)
	}
	goMod, goSum := Module("rdk.example/x", []string{"example.com/a"}, []string{"example.com/b"})
	if want := "module rdk.example/x\n\ngo 1.24\n\nrequire (\n\texample.com/a v1.2.3\n)\n\nrequire (\n\texample.com/b v0.4.0 // indirect\n)\n"; string(goMod) != want {
		t.Errorf("go.mod is\n%s", goMod)
	}
	if want := "example.com/a v1.2.3 h1:A=\nexample.com/a v1.2.3/go.mod h1:B=\nexample.com/b v0.4.0/go.mod h1:D=\n"; string(goSum) != want {
		t.Errorf("go.sum is\n%s", goSum)
	}
}
