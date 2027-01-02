// Package scheduledtests is the scheduled-tests resource kind: tests in Go that run all the time in every
// environment, in a function that AWS starts on a schedule (DD-82). Its definitions, and the code that the
// tests use, are as for deploy-tests, so that package makes them for both.
package scheduledtests

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// runnerFS is the program that Lambda starts, which projects get as it is.
//
//go:embed runner/*.go
var runnerFS embed.FS

const (
	// Name is the kind's name.
	Name = "scheduled-tests"
	// Dir is where the user's tests are, a directory for each definition.
	Dir = Name

	runnerDir = "runner"
	// runnerOut is where the program is under rdk-managed/, from which the build program takes it.
	runnerOut = "testrunner"
)

// The settings of a policy, and what the default policy says. The defaults are also in the module's
// variables.tf. A test compares the two.
const (
	everyField      = "every"
	everyLoginField = "every_with_login"
	failuresField   = "failures_in_a_row"

	scheduleBlock = "schedule"

	defaultEvery      = "1 hour"
	defaultEveryProd  = "5 minutes"
	defaultEveryLogin = "1 hour"
	defaultFailures   = 2
)

// Kind is the scheduled-tests resource kind.
type Kind struct {
	module fs.FS
}

// New returns the kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that these tests accept.
func (Kind) Policies() []string { return []string{"policy/" + Name} }

// CodeChecks lists the checks for the Go code that the tests are.
func (Kind) CodeChecks() []codecheck.Name { return deploytests.Kind{}.CodeChecks() }

// Schema returns the kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Tests in Go that run all the time in every environment, in a function that AWS starts on a schedule. An alarm goes off when they fail, or when they no longer run. " +
			"The pipeline does not run them, and no deployment waits for them: that is what deploy-tests are for. " +
			"`connections:` to an http-api, or an external-api, names the calls that they may make. For calls that take a login token, another to a user-pool names one of its test_logins. Another to a cdn is for tests that open its site, alone or beside the others. " +
			"rdk writes a file with working tests for each call, and for each site, to scheduled-tests/<name>/, once, and it is yours from then on.",
		Validate: func(attrs map[string]any) *schema.FieldError {
			return deploytests.CheckName(attrs, Dir, diag.CodeBadScheduledTestsName)
		},
		Data: schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names in AWS from it, and it is the directory scheduled-tests/<name>/ and the Terraform module label always.",
				Example:     "health"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What these tests check, at most 256 characters; feeds generated documentation, and is the function's description.",
				Example:     "Checks all the time that the API answers"},
			schema.DataClassificationField(),
			{Name: schema.PolicyField(scheduleBlock), Type: schema.IdentifierType, EntriesIn: "schedules",
				Description: fmt.Sprintf("How often the tests run, by a name that a policy of yours defines. The default is a policy's. The default policy has every %s in environments of type prod, and every %s in the others. Tests that connect to a test login run every %s everywhere, as each login costs money.", defaultEveryProd, defaultEvery, defaultEveryLogin),
				Example:     "often",
				Entry: []schema.Field{
					{Name: everyField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, RdkDefault: defaultEvery, RdkDefaultIn: map[string]any{naming.TypeProd: defaultEveryProd},
						Pattern: `^(([5-9]|[1-9][0-9]{1,3}) minutes|1 hour|([2-9]|1[0-9]|2[0-3]) hours)$`, PatternHint: "a number of minutes, from 5, or of hours, up to 23, such as 5 minutes, 1 hour or 6 hours",
						Description: "How often tests run that connect to no test login. At least 5 minutes apart.", Example: "15 minutes"},
					{Name: everyLoginField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, RdkDefault: defaultEveryLogin,
						Pattern: `^((1[5-9]|[2-9][0-9]|[1-9][0-9]{2,3}) minutes|1 hour|([2-9]|1[0-9]|2[0-3]) hours)$`, PatternHint: "a number of minutes, from 15, or of hours, up to 23, such as 30 minutes, 1 hour or 6 hours",
						Description: "How often tests run that connect to a test login. At least 15 minutes apart, as each run logs in, which costs money and can take some minutes.", Example: "6 hours"},
				}},
			alarm.PolicyField("these tests", fmt.Sprintf("%d runs in a row that fail", defaultFailures),
				alarm.Count(failuresField, defaultFailures, "runs in a row that fail")),
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// CreatesRoles marks the module as one with roles: the tests' own, and the one with which AWS starts them.
func (Kind) CreatesRoles() {}

// MakesAlarms is always so.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of the tests.
func (Kind) ShownOnDashboard() {}

// loginAttr is where WithConnections says that the tests log in. No field can have a name with a space.
const loginAttr = "logs in"

func logsIn(attrs map[string]any) bool { return attrs[loginAttr] == true }

// apisAttr is where it puts the APIs of the project that the tests call, sorted.
const apisAttr = "calls apis"

func apisOf(attrs map[string]any) []string {
	apis, _ := attrs[apisAttr].([]string)
	return apis
}

// TestsNewVersions reports whether the tests also run on new versions of functions, during a rollout (DD-86): if they call
// an API of the project.
func (Kind) TestsNewVersions(attrs map[string]any) bool { return len(apisOf(attrs)) > 0 }

// WithConnections adds whether the tests log in, which is what decides how often they run and for how long, and the APIs.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	out := maps.Clone(attrs)
	if len(LoginPools(to)) > 0 {
		out[loginAttr] = true
	}
	var apis []string
	for _, c := range to {
		if c.Kind == (httpapi.Kind{}).Name() {
			apis = append(apis, c.Target)
		}
	}
	slices.Sort(apis)
	if apis = slices.Compact(apis); len(apis) > 0 {
		out[apisAttr] = apis
	}
	return out
}

// LoginPools is the user pools that definitions with these connections log in to, sorted.
func LoginPools(to []emit.Connected) []string {
	var out []string
	for _, c := range to {
		if userpool.TestLogin(c.Settings) != "" {
			out = append(out, c.Target)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// UnusedSetting is why one of the two times between runs is not the one that counts.
func (Kind) UnusedSetting(attrs map[string]any, name string) string {
	switch name {
	case schema.SettingName(scheduleBlock, everyField):
		if logsIn(attrs) {
			return "the tests connect to a test login"
		}
	case schema.SettingName(scheduleBlock, everyLoginField):
		if !logsIn(attrs) {
			return "the tests connect to no test login"
		}
	}
	return ""
}

// ModuleCall maps definition attrs to module inputs. How often, and from how many failures there is an
// alarm, come from the policies.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	name, _ := attrs["name"].(string)
	out := map[string]any{
		"tests":       name,
		"description": attrs["description"],
		"environment": "${var.environment}",
		// The logical name, as the build program knows nothing of environments.
		"zip_path": "${path.module}/../../.rdk/build/" + name + ".zip",
	}
	if logsIn(attrs) {
		out["logs_in"] = true
	}
	if apis := apisOf(attrs); len(apis) > 0 {
		canary := map[string]any{}
		for _, api := range apis {
			canary[deploytests.Kind{}.DeliveredKey(api, httpapi.ValueURL)] = map[string]any{
				"execution_arn": "${module." + api + "." + httpapi.OutputARN + "}", "url": "${module." + api + "." + httpapi.OutputCanaryURL + "}"}
		}
		out["canary_apis"], out["repository"] = canary, "${var.deployment.repository}"
	}
	return out, nil
}

// The limits of a run, and of the alarm's window. The first three are also in the module.
const (
	timeoutSeconds      = 120
	timeoutLoginSeconds = 480
	// slackSeconds is how late a run may start, and its numbers come.
	slackSeconds = 120
	// maxWindowSeconds is the most that one period of an alarm can be:
	// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_MetricStat.html
	maxWindowSeconds = 24 * 60 * 60
)

// RegionInputs is the Regions in which the tests may call AWS, as a function's are: they are code of the project's, with a
// role that is there all the time.
func (Kind) RegionInputs(_ map[string]any, rule schema.RegionRule) map[string]any {
	return map[string]any{"regions": lambda.RegionsIn(rule)} // kind.InputRegions, whose package imports this one
}

// DataHandled says that the function is in the environment's Region. What it calls is for its role: see RegionInputs.
func (k Kind) DataHandled(attrs map[string]any, in schema.DataIn) schema.DataHandled {
	logs := in.KeptLog("the tests' log")
	if k.TestsNewVersions(attrs) {
		logs = append(logs, in.KeptLog("the log of the tests on new versions")...)
	}
	return schema.DataHandled{Places: []schema.DataPlace{{}}, CallsAWS: true, OldestTLS: schema.TLSNoWayIn, AtRest: schema.AtRestNothing, Logs: logs}
}

// Records: each log has what the tests print, which is text with no levels. So every line is written.
func (Kind) Records(map[string]any) schema.Records {
	return schema.Records{Logs: true, NoTraces: "these tests send no traces"}
}

// seconds is what one of the two settings comes to. The schema has checked it.
func seconds(every string) int {
	number, unit, _ := strings.Cut(every, " ")
	n, _ := strconv.Atoi(number)
	if strings.HasPrefix(unit, "hour") {
		return n * 3600
	}
	return n * 60
}

// CheckSettings refuses an alarm that would have to look back more than a day, as AWS has none.
func (Kind) CheckSettings(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	setting, timeout := everyField, timeoutSeconds
	if logsIn(attrs) {
		setting, timeout = everyLoginField, timeoutLoginSeconds
	}
	for _, s := range in {
		every, _ := s.Get(scheduleBlock, setting)
		times, _ := s.Get("alarm", failuresField)
		text, ok := every.(string)
		failures, both := times.(int)
		if !ok || !both || failures <= (maxWindowSeconds-timeout-slackSeconds)/seconds(text) {
			continue
		}
		most := (maxWindowSeconds - timeout - slackSeconds) / seconds(text)
		field := schema.PolicyField("alarm")
		if _, named := attrs[field]; !named {
			field = schema.PolicyField(scheduleBlock)
		}
		hint := fmt.Sprintf("set %s to %d or less, or have the tests run more often", failuresField, most)
		if most == 0 {
			hint = "have the tests run more often"
		}
		return []schema.FieldError{{Code: diag.CodeScheduledTestsWindow, Field: field,
			Summary: fmt.Sprintf("%s the tests run every %s (%s), and the alarm is for %d failures in a row (%s). That takes more than a day, and an alarm of AWS's cannot look back further",
				s.Where, text, from(s, scheduleBlock, setting), failures, from(s, "alarm", failuresField)),
			Hint: hint}}
	}
	return nil
}

// from is where a setting's value is from, in words.
func from(s schema.Settings, block, setting string) string {
	o, ok := s.Origins[schema.SettingName(block, setting)]
	switch {
	case !ok:
		return setting + " of the default policy"
	case o.Entry == "":
		return setting + " in " + o.File
	}
	return fmt.Sprintf("%s of %s in %s", setting, o.Entry, o.File)
}

const (
	inputName         = "name"
	inputRole         = "role_name"
	inputLogs         = "log_group_name"
	inputGroup        = "schedule_group_name"
	inputSchedule     = "schedule_name"
	inputScheduleRole = "scheduler_role_name"
	inputAlarm        = "failures_alarm_name"

	// Of the tests on new versions. canary.sh knows the first and the last.
	inputCanary        = "canary_name"
	inputCanaryRole    = "canary_role_name"
	inputCanaryLogs    = "canary_log_group_name"
	inputCanaryStarter = "canary_starter_name"
)

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string {
	return []string{inputCanaryLogs, inputCanary, inputCanaryRole, inputCanaryStarter, inputAlarm, inputLogs, inputName, inputRole, inputGroup, inputSchedule, inputScheduleRole}
}

// NameNeeds is the names of the function, its role and log, the schedule with its group and role, the alarm, and the
// second function, for new versions, with its role and log and the role that starts it. Those are kept also for
// tests that have no such function. AWS wants a schedule's name to be the only one in its group, and each definition has a group.
func (Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	name, _ := attrs["name"].(string)
	flat := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}
	var out []naming.Need
	for _, n := range []struct {
		need  naming.Need
		what  string
		where []string
	}{
		{naming.Need{Input: inputName, Label: "function", Shape: flat}, "lambda-function", []string{env.Account, env.Region}},
		{naming.Need{Input: inputRole, Label: "tests' role", Shape: flat}, "iam-role", []string{env.Account}},
		{naming.Need{Input: inputLogs, Label: "log group", Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}}, "log-group", []string{env.Account, env.Region}},
		{naming.Need{Input: inputGroup, Label: "schedule group", Shape: flat}, "scheduler-group", []string{env.Account, env.Region}},
		{naming.Need{Input: inputSchedule, Label: "schedule", Shape: flat}, "scheduler-schedule", []string{env.Account, env.Region, name}},
		{naming.Need{Input: inputScheduleRole, Label: "scheduler role", Shape: flat, Qualifier: "scheduler"}, "iam-role", []string{env.Account}},
		{naming.Need{Input: inputCanary, Label: "function for new versions", Shape: flat, Qualifier: "canary"}, "lambda-function", []string{env.Account, env.Region}},
		{naming.Need{Input: inputCanaryRole, Label: "role of the tests of new versions", Shape: flat, Qualifier: "canary"}, "iam-role", []string{env.Account}},
		{naming.Need{Input: inputCanaryLogs, Label: "log group for new versions", Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}, Qualifier: "canary"}, "log-group", []string{env.Account, env.Region}},
		{naming.Need{Input: inputCanaryStarter, Label: "starter role", Shape: flat, Qualifier: "starter"}, "iam-role", []string{env.Account}},
	} {
		ns, err := naming.AWS(n.what, n.where...)
		if err != nil {
			return nil, err
		}
		n.need.Namespace = ns
		out = append(out, n.need)
	}
	failures, err := alarm.Need(env, inputAlarm, "alarm for failed runs", "failures")
	return append(out, failures), err
}

// What tests can connect to, and what they get of it, is as for deploy-tests, and a site beside it. Tests of a
// deployment cannot have one, as browser-tests are for that.

// TargetKinds is the kinds that tests can connect to.
func (Kind) TargetKinds() []string {
	return append([]string{deploytests.SiteKind}, deploytests.Kind{}.TargetKinds()...)
}

// NeedsConnection marks a definition without one as a mistake.
func (Kind) NeedsConnection() {}

// NamesItsCalls marks that each call is a connection, as in deploy-tests, so that a test login carries no data. Nor does a
// site change that: these tests open no page that logs in.
func (Kind) NamesItsCalls() {}

// Capabilities lists what tests can receive.
func (Kind) Capabilities() []offer.Capability {
	return append(deploytests.Kind{}.Capabilities(), offer.VisitsSite)
}

// CheckLinks refuses a login with no call to make with it, and a call that needs a login which they lack.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	return deploytests.Kind{}.CheckLinks(links)
}

// runVariables are the variables that the function always has, beside the two that say which environment it
// is in. The module sets them.
var runVariables = map[string]any{"RDK_DEPLOY_TESTS": "yes", "RDK_SCHEDULED_TESTS": "yes"}

// CheckReceived holds what the function gets to AWS's limit for the variables of one.
func (Kind) CheckReceived(_ map[string]any, effects []offer.Rendered, envs []naming.Environment) []schema.FieldError {
	return lambda.Kind{}.CheckReceived(map[string]any{"variables": runVariables}, effects, envs)
}

// DeliveredKey names a value as the environment variable that the tests get it in.
func (Kind) DeliveredKey(target, key string) string {
	if key == cdn.SiteURL {
		return deploytests.SiteVariable(target)
	}
	return deploytests.Kind{}.DeliveredKey(target, key)
}

// CheckKey takes every key.
func (Kind) CheckKey(key string) error { return deploytests.Kind{}.CheckKey(key) }

// ConnectionInputs maps received effects to the module's policy_statements and values.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	return deploytests.Kind{}.ConnectionInputs(effects)
}

// GoRequires lists the modules that the code needs, at the versions of rdk's own go.mod.
func (Kind) GoRequires() []emit.GoRequire {
	const runtime = "github.com/aws/aws-lambda-go"
	return append(deploytests.Kind{}.GoRequires(), emit.GoRequire{Path: runtime, Version: ownmod.Version(runtime)})
}

// Generate makes the code that the tests use, and once a file with tests for each call, as for deploy-tests. It
// also gives the project the program that runs them in AWS, and the one that builds both.
func (Kind) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	if err := (deploytests.Sort{Dir: Dir, Scheduled: true}).Generate(attrs, ctx, out); err != nil {
		return err
	}
	files, err := fs.ReadDir(runnerFS, runnerDir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if strings.HasSuffix(f.Name(), "_test.go") {
			continue // rdk's to run, and not the user's
		}
		b, err := runnerFS.ReadFile(path.Join(runnerDir, f.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(runnerOut, f.Name()), b); err != nil {
			return err
		}
	}
	return lambda.ShareBuild(ctx, out)
}
