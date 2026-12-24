package parse

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// The deployments directory is where deployment files live: it is not part of
// the definitions, so parse skips it (and only it) instead of refusing a
// directory in rdk/.
func TestDeploymentsDirectoryIsSkipped(t *testing.T) {
	defs, warns, err := Dir(memWith(t, map[string]string{
		"config.yaml":                          goodConfig,
		"deployments/github.com/acme/app.yaml": "this: is not a definition\n",
		"deployments/anything-at-all.txt":      "not even yaml",
	}), "rdk")
	if err != nil {
		t.Fatalf("a deployments directory was refused: %v", err)
	}
	if len(defs) != 1 || defs[0].Kind != "config" || len(warns) != 0 {
		t.Errorf("defs = %+v, warnings = %+v", defs, warns)
	}
}

func TestAnyOtherDirectoryIsStillRefused(t *testing.T) {
	for _, dir := range []string{"other", "deployment", "Deployments", "environments"} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, dir + "/x.yaml": goodBucket}), "rdk")
		if d := diagOf(t, err); d.Code != diag.CodeDirInDefs {
			t.Errorf("%s: code = %s, want dir-in-defs: %v", dir, d.Code, err)
		}
	}
}

// movedCodes lists the code of every diagnostic in err and its text.
func movedErrors(err error) (codes []string, text string) {
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var d *diag.Error
		if errors.As(e, &d) {
			codes = append(codes, d.Code)
			text += d.Field + ": " + d.Summary + " | " + d.Hint + "\n"
		}
	}
	if err != nil {
		walk(err)
	}
	return codes, text
}

// Each field that moved gives field-moved, naming where it went, and all of
// them are reported together, so one run shows everything to migrate.
func TestConfigFieldsThatMovedSayWhereTheyWent(t *testing.T) {
	cfg := "kind: config\nname: demo\nrepository: Acme-Org/acme\nrepository_id: \"1508062318\"\nrepository_owner_id: \"41766555\"\nstate: { prefix: my-state }\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": cfg}), "rdk")
	codes, text := movedErrors(err)
	if len(codes) != 4 {
		t.Fatalf("codes = %v, want four field-moved: %v", codes, err)
	}
	for _, c := range codes {
		if c != diag.CodeFieldMoved {
			t.Errorf("code %s, want field-moved", c)
		}
	}
	for _, want := range []string{
		"repository: ", "rdk/deployments/github.com/Acme-Org/acme.yaml",
		"repository_id: ", "github.repository_id",
		"repository_owner_id: ", "github.owner_id",
		"state: ", "aws.state_prefix", "aws.state_profile",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the messages lack %q:\n%s", want, text)
		}
	}
}

func TestEnvironmentFieldsThatMovedSayWhereTheyWent(t *testing.T) {
	env := "kind: environment\nname: prod\ndescription: Production\ntype: production\naccount: workloads-prod\nregion: us-east-1\nreviewers: [alice]\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "prod.yaml": env}), "rdk")
	codes, text := movedErrors(err)
	if len(codes) != 2 || codes[0] != diag.CodeFieldMoved || codes[1] != diag.CodeFieldMoved {
		t.Fatalf("codes = %v: %v", codes, err)
	}
	for _, want := range []string{"region: ", "environments.<env>.region", "reviewers: ", "environments.<env>.reviewers", "rdk/deployments/<host>/<owner>/<repo>.yaml"} {
		if !strings.Contains(text, want) {
			t.Errorf("the messages lack %q:\n%s", want, text)
		}
	}
}

// An account that is still a 12-digit number (quoted or not) is the old field:
// the number moved to aws.accounts and account now names it.
func TestAnAccountNumberInAnEnvironmentIsMoved(t *testing.T) {
	for name, account := range map[string]string{"quoted": `"123456789012"`, "unquoted": "123456789012", "octal looking": "012345670123", "short number": "12345"} {
		env := "kind: environment\nname: dev\ndescription: Dev\ntype: development\naccount: " + account + "\n"
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "dev.yaml": env}), "rdk")
		codes, text := movedErrors(err)
		if len(codes) != 1 || codes[0] != diag.CodeFieldMoved {
			t.Errorf("%s: codes = %v: %v", name, codes, err)
			continue
		}
		for _, want := range []string{"aws.accounts", "account: <name>", "rdk/deployments/<host>/<owner>/<repo>.yaml"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the message lacks %q:\n%s", name, want, text)
			}
		}
		// The account number is never echoed back into the diagnostic.
		if strings.Contains(text, "1234567") || strings.Contains(text, "0123456") {
			t.Errorf("%s: the message repeats the number:\n%s", name, text)
		}
	}
}

func TestAnEnvironmentTakesAnAccountName(t *testing.T) {
	env := "kind: environment\nname: dev\ndescription: Dev\ntype: development\naccount: workloads-dev\n"
	defs, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "dev.yaml": env}), "rdk")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Kind == "environment" && d.Attrs["account"] != "workloads-dev" {
			t.Errorf("attrs = %+v", d.Attrs)
		}
	}
	// A name follows the resource-name rule.
	for _, bad := range []string{"Workloads", "workloads_dev", "1abc", "dev-", ""} {
		e := strings.Replace(env, "workloads-dev", `"`+bad+`"`, 1)
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "dev.yaml": e}), "rdk")
		if err == nil {
			t.Errorf("account %q accepted", bad)
		}
	}
}

// Migrating an old repository shows everything at once: a moved field in each
// of several definition files is reported in the one run, not one file per run.
func TestMovedFieldsInEveryFileAreReportedTogether(t *testing.T) {
	cfg := "kind: config\nname: demo\nstate: { prefix: my-state }\n"
	dev := "kind: environment\nname: dev\ndescription: Dev\ntype: development\naccount: workloads-dev\nregion: ap-southeast-2\n"
	prod := "kind: environment\nname: prod\ndescription: Prod\ntype: production\naccount: workloads-prod\nregion: us-east-1\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": cfg, "dev.yaml": dev, "prod.yaml": prod}), "rdk")
	codes, text := movedErrors(err)
	if len(codes) != 3 {
		t.Fatalf("codes = %v, want three field-moved, one for each file: %v", codes, err)
	}
	for _, c := range codes {
		if c != diag.CodeFieldMoved {
			t.Errorf("code %s, want field-moved", c)
		}
	}
	// Each file's own error, and no spurious complaint that the config is
	// missing because its file was set aside.
	for _, want := range []string{"state: ", "region: "} {
		if !strings.Contains(text, want) {
			t.Errorf("the messages lack %q:\n%s", want, text)
		}
	}
	var files []string
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var d *diag.Error
		if errors.As(e, &d) {
			files = append(files, d.File)
		}
	}
	walk(err)
	if strings.Join(files, ",") != "config.yaml,dev.yaml,prod.yaml" {
		t.Errorf("files = %v, want config.yaml, dev.yaml, prod.yaml in order", files)
	}
}

// Any other error still stops at the first file, as before, and is reported
// alone.
func TestAnotherErrorStillStopsAtTheFirstFile(t *testing.T) {
	dev := "kind: environment\nname: dev\ndescription: Dev\ntype: development\naccount: workloads-dev\nregion: ap-southeast-2\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "a.yaml": "kind: nope\n", "dev.yaml": dev}), "rdk")
	codes, _ := movedErrors(err)
	if len(codes) != 1 || codes[0] != diag.CodeUnknownKind {
		t.Errorf("codes = %v, want only unknown-kind: %v", codes, err)
	}
}

// Emacs's lock file for an open definition ends in .yaml, but it is a machine
// file to mention, not a definition to parse.
func TestAnEmacsLockFileIsAMachineFile(t *testing.T) {
	_, warns, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, ".#config.yaml": "jarrod@host.1234"}), "rdk")
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || warns[0].Code != diag.CodeMachineFile || warns[0].File != ".#config.yaml" {
		t.Errorf("warnings = %+v", warns)
	}
}
