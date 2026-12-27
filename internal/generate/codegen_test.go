package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

// materialize publishes set into an in-memory repo so a test can read back
// what Build produced; FileSet has no read API by design.
func materialize(t *testing.T, set *repofs.FileSet) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	// Build adds the pipeline's workflows, outside files that apply allow-lists.
	set.AllowOutside(".github/workflows/rdk.yml", ".github/workflows/rdk-security.yml")
	if err := m.Materialize("rdk-managed", set); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	return m
}

func read(t *testing.T, m *repofs.Mem, p string) string {
	t.Helper()
	b, err := m.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestEmitterSharedIsWrittenOnce(t *testing.T) {
	set := repofs.NewFileSet()
	e := newEmitter(set)
	for i := 0; i < 2; i++ {
		if err := e.Shared("lambdaruntime/a.go", []byte("package x\n")); err != nil {
			t.Fatalf("identical Shared emit #%d: %v", i+1, err)
		}
	}
	if got := read(t, materialize(t, set), "rdk-managed/lambdaruntime/a.go"); got != "package x\n" {
		t.Errorf("content = %q", got)
	}
}

func TestEmitterRefusesConflicts(t *testing.T) {
	cases := map[string]func(e *emitter) error{
		"shared with different content": func(e *emitter) error {
			_ = e.Shared("rt/a.go", []byte("one"))
			return e.Shared("rt/a.go", []byte("two"))
		},
		"managed twice": func(e *emitter) error {
			_ = e.Managed("lambda/x/main.go", []byte("one"))
			return e.Managed("lambda/x/main.go", []byte("one"))
		},
		"managed over shared": func(e *emitter) error {
			_ = e.Shared("rt/a.go", []byte("one"))
			return e.Managed("rt/a.go", []byte("one"))
		},
		"shared over managed": func(e *emitter) error {
			_ = e.Managed("rt/a.go", []byte("one"))
			return e.Shared("rt/a.go", []byte("one"))
		},
		"seed twice": func(e *emitter) error {
			_ = e.Seed("handlers/x/handler.go", []byte("one"))
			return e.Seed("handlers/x/handler.go", []byte("one"))
		},
		"executable seed twice": func(e *emitter) error {
			_ = e.SeedExecutable("hooks/x", []byte("one"))
			return e.SeedExecutable("hooks/x", []byte("one"))
		},
		"executable seed over seed": func(e *emitter) error {
			_ = e.Seed("hooks/x", []byte("one"))
			return e.SeedExecutable("hooks/x", []byte("one"))
		},
		"seed over executable seed": func(e *emitter) error {
			_ = e.SeedExecutable("hooks/x", []byte("one"))
			return e.Seed("hooks/x", []byte("one"))
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			err := run(newEmitter(repofs.NewFileSet()))
			if err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestEmitterErrorNamesThePath(t *testing.T) {
	e := newEmitter(repofs.NewFileSet())
	_ = e.Shared("rt/a.go", []byte("one"))
	err := e.Shared("rt/a.go", []byte("two"))
	if err == nil || !strings.Contains(err.Error(), "rt/a.go") {
		t.Errorf("err = %v, want it to name rt/a.go", err)
	}
}

func schemaType(name string) schema.TypeRef { return schema.TypeRef{Type: name} }

func lambdaDef(name, in, out string) parse.Definition {
	return parse.Definition{Kind: "lambda", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "description": "d",
		"input": schemaType(in), "output": schemaType(out),
	}}
}

func TestBuildGeneratesLambdaCode(t *testing.T) {
	set, err := Build([]parse.Definition{lambdaDef("thumbnailer", "ResizeRequest", "ResizeResult")}, nil, connect.Graph{}, naming.Table{}, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	m := materialize(t, set)
	for _, p := range []string{
		"rdk-managed/lambda/thumbnailer/main.go",
		"rdk-managed/lambdaruntime/lambdaruntime.go",
		"handlers/thumbnailer/handler.go",
		"handlers/thumbnailer/resize_request_type.go",
		"handlers/thumbnailer/resize_result_type.go",
	} {
		read(t, m, p)
	}
	if main := read(t, m, "rdk-managed/lambda/thumbnailer/main.go"); !strings.Contains(main, `"example.com/m/handlers/thumbnailer"`) {
		t.Errorf("main.go does not import the handlers package:\n%s", main)
	}
}

func TestBuildTwoLambdasShareTheRuntimeAndAreOrderIndependent(t *testing.T) {
	a := lambdaDef("alpha", "AIn", "AOut")
	b := lambdaDef("beta", "BIn", "BOut")
	ctx := Context{ModulePath: "example.com/m"}
	var trees []map[string]string
	for _, defs := range [][]parse.Definition{{a, b}, {b, a}} {
		set, err := Build(defs, nil, connect.Graph{}, naming.Table{}, ctx)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		m := materialize(t, set)
		tree := map[string]string{}
		for _, p := range []string{
			"rdk-managed/lambda/alpha/main.go", "rdk-managed/lambda/beta/main.go",
			"rdk-managed/lambdaruntime/lambdaruntime.go",
			"handlers/alpha/handler.go", "handlers/beta/handler.go",
		} {
			tree[p] = read(t, m, p)
		}
		trees = append(trees, tree)
	}
	for p := range trees[0] {
		if trees[0][p] != trees[1][p] {
			t.Errorf("%s depends on definition order", p)
		}
	}
}

func TestBuildWithoutModulePathFailsForCodeGeneratingKind(t *testing.T) {
	_, err := Build([]parse.Definition{lambdaDef("x", "In", "Out")}, nil, connect.Graph{}, naming.Table{}, Context{})
	if err == nil {
		t.Fatal("want an error: a lambda cannot be generated without a module path")
	}
}

func TestEmitterRefusesPathsBuildAlreadyWrote(t *testing.T) {
	set := repofs.NewFileSet()
	if err := set.Bytes(repofs.Managed("README.md"), []byte("banner")); err != nil {
		t.Fatal(err)
	}
	e := newEmitter(set)
	for name, emit := range map[string]func() error{
		"managed": func() error { return e.Managed("README.md", []byte("x")) },
		"shared":  func() error { return e.Shared("README.md", []byte("banner")) },
	} {
		if err := emit(); err == nil || !strings.Contains(err.Error(), "README.md") {
			t.Errorf("%s: err = %v, want a collision naming README.md", name, err)
		}
	}
}
