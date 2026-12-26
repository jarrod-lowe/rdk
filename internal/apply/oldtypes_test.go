package apply

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestOldTypesInTheUsersOwnCode(t *testing.T) {
	const usesIt = "locals {\n  type = var.rdk.environment_type\n}\n"
	for name, tt := range map[string]struct {
		file, content string
		lines         string // to look at
	}{
		"bash":                      {"hooks/pre-plan", `if [ "$RDK_ENVIRONMENT_TYPE" != production ]; then`, "1"},
		"case":                      {"hooks/pre-plan", "case $RDK_ENVIRONMENT_TYPE in\n  development) y ;;\n  production) x ;;\nesac", "2,3"},
		"a script of the hooks":     {"hooks/lib/x.py", `if os.environ["RDK_ENVIRONMENT_TYPE"] == 'production':`, "1"},
		"the seeded comment":        {"hooks/pre-plan", "#   RDK_ENVIRONMENT_TYPE  development, stage or production\nset -e", ""},
		"the new name":              {"hooks/pre-plan", `[ "$RDK_ENVIRONMENT_TYPE" = prod ]`, ""},
		"correct, but the word":     {"hooks/pre-plan", `if [ "$RDK_ENVIRONMENT_TYPE" = prod ]; then NODE_ENV=production; fi`, "1"},
		"words with no use of it":   {"hooks/pre-plan", `NODE_ENV=production npm run build`, ""},
		"Terraform":                 {"terraform/m/main.tf", `state = var.rdk.environment_type == "production" ? "ENABLED" : "DISABLED"`, "1"},
		"Terraform, by key":         {"terraform/m/main.tf", `x = var.rdk["environment_type"] == "production"`, "1"},
		"Terraform, JSON":           {"terraform/m/main.tf.json", `{"locals": {"x": "${var.rdk[\"environment_type\"] == \"production\"}"}}`, "1"},
		"Terraform, a map":          {"terraform/m/main.tf", `days = { production = 365, stage = 30 }[var.rdk.environment_type]`, "1"},
		"Terraform, a local":        {"terraform/m/main.tf", usesIt + `x = local.type == "production"`, "4"},
		"Terraform, inner module":   {"terraform/m/inner/main.tf", `x = var.rdk.environment_type == "production"`, "1"},
		"Terraform, a comment":      {"terraform/m/main.tf", `#   state = var.rdk.environment_type == "production"`, ""},
		"Terraform, part of a name": {"terraform/m/main.tf", usesIt + `x = "arn:aws:s3:::acme-production-logs/production/x"`, ""},
		"Terraform's own directory": {"terraform/m/.terraform/main.tf", `x = var.rdk.environment_type == "production"`, ""},
		"another module":            {"terraform/other/main.tf", `x = var.rdk.environment_type == "production"`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			module := map[string]string{"rdk/m.yaml": "kind: terraform\nname: m\ndescription: m\n"}
			defs := defsOf(t, module)
			module[tt.file] = tt.content
			var lines []string
			for _, d := range oldTypeWarnings(repoOf(t, module), defs, "v0.2.4", "v0.3.5") {
				if d.Code != diag.CodeOldEnvironmentTypeMaybe || d.File != tt.file {
					t.Errorf("%+v", d)
				}
				lines = append(lines, strings.Fields(d.Summary)[1])
			}
			if got := strings.Join(lines, ","); got != tt.lines {
				t.Errorf("lines %q, want %q", got, tt.lines)
			}
		})
	}
}

// Every project has the hooks that rdk v0.2.4 wrote, with the old names in a comment.
// As they are, there is nothing to look at.
func TestTheHooksThatAnOlderRdkWroteGiveNoWarning(t *testing.T) {
	seeded, err := filepath.Glob(filepath.Join("testdata", "seeded-v0.2.4", "hooks", "*"))
	if err != nil || len(seeded) != 5 {
		t.Fatalf("%v, %v", seeded, err)
	}
	files := map[string]string{}
	old := 0
	for _, f := range seeded {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		files["hooks/"+filepath.Base(f)] = string(b)
		if strings.Contains(string(b), "development, stage or production") {
			old++
		}
	}
	if old == 0 {
		t.Fatal("no hook has the old names, so this tests nothing")
	}
	if ds := oldTypeWarnings(repoOf(t, files), nil, "v0.2.4", "v0.3.5"); len(ds) != 0 {
		t.Errorf("%+v", ds)
	}
	// The same file with a use of its own is found.
	files["hooks/post-apply"] = strings.Replace(files["hooks/post-apply"], "exit 0\n", "[ \"$RDK_ENVIRONMENT_TYPE\" = production ] || exit 0\n", 1)
	if ds := oldTypeWarnings(repoOf(t, files), nil, "v0.2.4", "v0.3.5"); len(ds) != 1 {
		t.Errorf("%+v", ds)
	}
}

// Only the apply that comes from the old names has the warnings, and no code of the
// user's stops one.
func TestOldTypesAreSaidOnceAtTheUpgrade(t *testing.T) {
	for _, tt := range []struct {
		from, to string
		warned   bool
	}{
		{"v0.2.4", "v0.3.5", true},
		{"v0.1.0", "dev", true},
		{"v0.2.5-0.20261226000000-aaaaaaaaaaaa", "v0.3.5", true},
		{"v0.2.4", "v0.2.4", false},
		{"v0.3.5", "v0.3.6", false},
		{"dev", "v0.3.5", false}, // it may have the new names already
		{"", "v0.3.5", false},    // the first apply
	} {
		m := movesRepo(t)
		m.Files()["hooks/post-apply"] = []byte("#!/bin/sh\n[ \"$RDK_ENVIRONMENT_TYPE\" = production ] && ./announce\n")
		if tt.from == "" {
			delete(m.Files(), manifestPath)
		} else {
			edit(t, m, manifestPath, "v0.2.0", tt.from)
		}
		for i, want := range []bool{tt.warned, false} {
			res, err := run(m, Options{Version: tt.to}, connect.Resolve, naming.Default{}, outsideSet{}.spec())
			if err != nil {
				t.Fatalf("%s to %s: %v", tt.from, tt.to, err)
			}
			if got := strings.Contains(strings.Join(codes(res.Warnings), ","), diag.CodeOldEnvironmentTypeMaybe); got != want {
				t.Errorf("%s to %s, apply %d: warned = %v", tt.from, tt.to, i+1, got)
			}
		}
	}
}

// Every definition is told in one run, and nothing is written.
func TestApplyRefusesTheOldTypesOfAllEnvironmentsAtOnce(t *testing.T) {
	m := movesRepo(t)
	edit(t, m, "rdk/dev.yaml", "type: dev", "type: development")
	edit(t, m, "rdk/prod.yaml", "type: prod", "type: production")
	before := snapshot(m)
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeOldEnvironmentType, diag.CodeOldEnvironmentType)
	for _, want := range []string{`dev.yaml: the type "development" is now called "dev"`, `prod.yaml: the type "production" is now called "prod"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
	for p, was := range before {
		if string(m.Files()[p]) != was {
			t.Errorf("a refused apply changed %s", p)
		}
	}
}
