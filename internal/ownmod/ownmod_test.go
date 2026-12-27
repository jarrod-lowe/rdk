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
	Set([]byte("module x\n\ngo 1.24\n\nrequire example.com/a v1.2.3\n\nrequire (\n\texample.com/b v0.4.0 // indirect\n)\n"))
	for module, want := range map[string]string{"example.com/a": "v1.2.3", "example.com/b": "v0.4.0"} {
		if got := Version(module); got != want {
			t.Errorf("%s is %s, want %s", module, got, want)
		}
	}
	if got := panics(t, func() { Version("example.com/c") }); !strings.Contains(got, "does not require example.com/c") {
		t.Errorf("a module that is not there: %q", got)
	}
}
