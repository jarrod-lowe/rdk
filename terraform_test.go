package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testkit"
)

// Running terraform is most of this package's time, so these helpers share what
// can be shared. The provider is downloaded once for each program (providerMirror),
// and tests run in parallel, each in a directory of its own.
//
// Nearly all of that time is the AWS provider's own: terraform starts it several
// times for one plan or apply, and it is a very large program. So each start has to
// be cheap. See terraformCommand and terraformAt for what makes it so.

// terraformSlots bounds how many terraform processes run at once, whatever
// -parallel says: each starts the AWS provider, which takes a core and a good part
// of a gigabyte.
var terraformSlots = make(chan struct{}, 4)

const pinnedProvider = `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}}}`

// terraformBinary is tofu, or terraform. The suite must not pass without one.
func terraformBinary(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"tofu", "terraform"} {
		if tf, err := exec.LookPath(name); err == nil {
			return tf
		}
	}
	t.Fatal("neither tofu nor terraform is installed; rdk's suite validates generated Terraform and must not pass without it")
	return ""
}

// noAWS is where the provider finds AWS, unless a test gives it a fake: nothing listens there.
const noAWS = "http://127.0.0.1:1"

// terraformCommand is a command with no credentials that it could use, and no way
// to find any, or AWS itself. It lives for seconds, so it does not collect garbage unless its
// memory gets large: that was a quarter of the work.
func terraformCommand(tf, dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(tf, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AWS_EC2_METADATA_DISABLED=true", "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_PROFILE=", "AWS_ENDPOINT_URL="+noAWS, "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=", "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1",
		"GOGC=off", "GOMEMLIMIT=1536MiB")
	return cmd
}

// terraformOutput runs cmd when there is a slot for it.
func terraformOutput(cmd *exec.Cmd) (string, error) {
	terraformSlots <- struct{}{}
	defer func() { <-terraformSlots }()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// terraformAt runs terraform with api, a fake, in place of all of AWS. A provider's
// "endpoints" block would do the same, but the provider then takes some three
// seconds of CPU to check its configuration, each time that terraform starts it.
func terraformAt(api, tf, dir string, args ...string) (string, error) {
	cmd := terraformCommand(tf, dir, args...)
	cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+api)
	return terraformOutput(cmd)
}

// runTerraform runs terraform, which must succeed.
func runTerraform(t *testing.T, tf, dir string, args ...string) {
	t.Helper()
	if out, err := terraformOutput(terraformCommand(tf, dir, args...)); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

// initTerraform runs init in dir with the shared provider. If dir has a lock file,
// init still checks the provider against it. That the registry's provider matches
// the lock that rdk generates is TestTerraformChecksTheProviderLock's to show,
// which does not use this.
func initTerraform(t *testing.T, tf, dir string, args ...string) {
	t.Helper()
	runTerraform(t, tf, dir, append([]string{"init", "-input=false", "-no-color", "-plugin-dir=" + providerMirror(t, tf)}, args...)...)
}

// cloneTerraform copies an initialised directory, so that a test can have its own
// state. The provider in it is a link to the shared one, and stays a link.
func cloneTerraform(t *testing.T, dir string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "clone")
	if err := os.CopyFS(clone, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	return clone
}

type mirror struct {
	once sync.Once
	dir  string
	err  error
}

// mirrors has one for each program, as each takes the provider from its own registry.
var mirrors = map[string]*mirror{"tofu": {}, "terraform": {}}

// providerMirror downloads the pinned provider from the registry, the first time,
// and returns the directory it is in, for init's -plugin-dir or TF_PLUGIN_CACHE_DIR.
// Nothing writes to it after that, so any number of tests can use it at once.
func providerMirror(t *testing.T, tf string) string {
	t.Helper()
	mirror := mirrors[filepath.Base(tf)]
	mirror.once.Do(func() {
		if mirror.dir, mirror.err = os.MkdirTemp("", "rdk-provider"); mirror.err != nil {
			return
		}
		if mirror.err = os.WriteFile(filepath.Join(mirror.dir, "pin.tf.json"), []byte(pinnedProvider), 0o644); mirror.err != nil {
			return
		}
		if out, err := terraformOutput(terraformCommand(tf, mirror.dir, "init", "-input=false", "-no-color")); err != nil {
			mirror.err = fmt.Errorf("%w\n%s", err, out)
		}
	})
	if mirror.err != nil {
		t.Fatalf("cannot get the provider: %v", mirror.err)
	}
	return filepath.Join(mirror.dir, ".terraform", "providers")
}

// slowTests are the parts in which CI runs the slowest of these tests: some 25 seconds or
// more. The others, and any new one, are spread over the parts in otherTests by their names.
//
// Most of a queue's test is the provider's waits for SQS, which take minutes and no CPU. So it is
// in the part that has the slow tests of other packages. Go runs four tests of a package at once
// in CI, and starts them in no order: with its two halves and two more, none of them waits.
var slowTests = map[int][]string{
	1: {"TestGoldenProjectsPassTheirChecks", "TestACDNWithoutItsFreePlanStaysClosed", "TestACDNThatFailedIsDeletedByAPerson", "TestADashboardThroughItsProjectsChanges", "TestASecretThroughItsChanges", "TestANameAndThePlanOfACDNChangeTogether", "TestAFunctionGetsItsVariablesInOneApply"},
	2: {"TestTerraformValidate", "TestANewNameForAUserPoolStopsInThePipeline", "TestALoginNameComesAndGoes", "TestANameForAnAPIComesAndGoes", "TestALoginNameLeavesAnotherAccountsZone"},
	3: {"TestAStoppedQueueStaysStopped", "TestABadSourceIsRefusedAndCanStillBeDestroyed", "TestAddressesFromOneProjectToAnother", "TestAPermissionCanBeReplacedByANewOneFirst", "TestAUserPoolThroughItsChanges", "TestTheLastDefinitionCanBeRemoved", "TestWebPagesComeAndGo", "TestLiveUpdatesEndToEnd", "TestScheduledTestsThroughTheirChanges", "TestANameForACDNComesAndGoes"},
	4: {"TestAQueueThroughItsChanges", "TestATableThroughItsChanges", "TestAnAddressMovesToAnotherDefinition"},
	5: {"TestOtherGoldenProjectsPassTheirChecks"},
	6: {"TestAValueThatMovesToAPolicyHasNothingToChange", "TestASiteAndItsLoginNameStartTogether", "TestACDNThroughItsChanges", "TestOpenCallsComeAndGo"},
}

var otherTests = []int{1, 2, 3, 5, 6}

func TestMain(m *testing.M) {
	code := testkit.Main(m, otherTests, slowTests)
	for _, mirror := range mirrors {
		if mirror.dir != "" {
			_ = os.RemoveAll(mirror.dir)
		}
	}
	os.Exit(code)
}

// A test that forgets its fake fails on this computer, and asks nothing of AWS. Making an alarm did
// so once, with a key that AWS refused.
func TestNoTestReachesAWS(t *testing.T) {
	t.Parallel()
	tf, dir := terraformBinary(t), t.TempDir()
	writeFiles(t, dir, map[string]string{
		"pin.tf.json": pinnedProvider,
		"main.tf": `provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  max_retries                 = 1
}

resource "aws_cloudwatch_metric_alarm" "this" {
  alarm_name          = "x"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  threshold           = 1
  namespace           = "x"
  metric_name         = "x"
  statistic           = "Sum"
  period              = 60
}
`,
	})
	initTerraform(t, tf, dir)
	out, err := terraformOutput(terraformCommand(tf, dir, "apply", "-auto-approve", "-input=false", "-no-color"))
	if err == nil || !strings.Contains(out, "127.0.0.1:1") || strings.Contains(out, "amazonaws.com") {
		t.Errorf("want an apply that finds nothing at %s: %v\n%s", noAWS, err, out)
	}
}
