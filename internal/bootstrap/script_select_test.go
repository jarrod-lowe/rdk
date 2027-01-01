package bootstrap

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// The deployment is chosen by the files that mention the account's name, and
// by nothing else (never by origin): the only one, or the one named.
func TestScriptSelectsItsDeployment(t *testing.T) {
	t.Parallel()
	reached := func(r result, repoID string) bool { // whose data reached the roles stack
		return strings.Contains(r.params["roles-dev.json"], `"ParameterValue": "`+repoID+`"`)
	}
	t.Run("the only deployment that uses the account", func(t *testing.T) {
		// A copy that uses only another account name is no candidate.
		r := runWith(t, options{deployments: []fakeDeployment{otherAccounts(t), theDeployment(t, nil)}})
		if r.code != 0 || !reached(r, "1508062318") {
			t.Fatalf("exit %d, parameters %v:\n%s", r.code, r.params, r.stderr)
		}
	})
	t.Run("several and no argument lists them", func(t *testing.T) {
		r := runWith(t, options{deployments: []fakeDeployment{aCopy(t), theDeployment(t, nil)}})
		want := "error: more than one deployment uses the account workloads-dev: run ./bootstrap.sh with the one to use, as ./bootstrap.sh <host>/<owner>/<repo> (github.com/Acme-Org/acme, github.com/someone/acme)"
		if r.code == 0 || !strings.Contains(r.stderr, want) {
			t.Fatalf("exit %d, want %q:\n%s", r.code, want, r.stderr)
		}
		if r.calls != "" {
			t.Errorf("aws was called before a deployment was chosen:\n%s", r.calls)
		}
	})
	t.Run("an argument chooses one", func(t *testing.T) {
		for arg, tc := range map[string]struct{ repoID, caller string }{
			"github.com/someone/acme":  {"777", "333333333333"},
			"github.com/Acme-Org/acme": {"1508062318", "111111111111"},
		} {
			r := runWith(t, options{args: []string{arg}, deployments: []fakeDeployment{aCopy(t), theDeployment(t, nil)}, caller: tc.caller})
			if r.code != 0 || !reached(r, tc.repoID) {
				t.Errorf("%s: exit %d, parameters %v:\n%s", arg, r.code, r.params, r.stderr)
			}
		}
	})
	t.Run("an argument naming the only deployment is accepted", func(t *testing.T) {
		r := runWith(t, options{args: []string{"github.com/Acme-Org/acme"}})
		if r.code != 0 {
			t.Fatalf("exit %d:\n%s", r.code, r.stderr)
		}
	})
	for name, tc := range map[string]struct {
		o    options
		want string
	}{
		"an argument naming no deployment": {options{args: []string{"github.com/nobody/acme"}},
			"error: no deployment github.com/nobody/acme under rdk-managed/deployments"},
		"an argument that differs only by case": {options{args: []string{"github.com/acme-org/acme"}},
			"error: no deployment github.com/acme-org/acme under rdk-managed/deployments"},
		"an argument that is not a deployment": {options{args: []string{"../../etc/passwd"}},
			"error: the argument is not a deployment as <host>/<owner>/<repo> (for example github.com/acme/app)"},
		"an argument with a control character": {options{args: []string{"github.com/a/b\nerror: forged"}},
			"error: the argument is not a deployment as <host>/<owner>/<repo>"},
		"two arguments": {options{args: []string{"github.com/a/b", "github.com/c/d"}},
			"usage: ./bootstrap.sh [--allow-new] [--allow-removal] [<host>/<owner>/<repo>]"},
		"an argument naming a deployment that does not use the account": {
			options{account: "workloads-prod", args: []string{"github.com/other/thing"}, deployments: []fakeDeployment{theDeployment(t, nil), otherAccounts(t)}},
			"error: the deployment github.com/other/thing does not use the account workloads-prod"},
		"no deployment files at all": {options{noDeploys: true},
			"error: there is no deployment under rdk-managed/deployments: add a deployment file under rdk/deployments, run rdk apply and commit the result"},
		"no deployment mentioning this name": {options{deployments: []fakeDeployment{otherAccounts(t)}},
			"error: no deployment under rdk-managed/deployments uses the account workloads-dev: add the account to a deployment file under rdk/deployments, run rdk apply and commit the result"},
		"a deployment that is not JSON": {options{deployments: []fakeDeployment{{"github.com/Acme-Org/acme", "{"}}},
			"error: cannot read rdk-managed/deployments/github.com/Acme-Org/acme.json: it is not valid JSON"},
		"a file with an unexpected name": {options{deployments: []fakeDeployment{theDeployment(t, nil), {"github.com/Acme-Org/we ird", "{}"}}},
			"error: rdk-managed/deployments holds a file whose name is not <host>/<owner>/<repo>.json: run rdk apply and commit the result"},
	} {
		t.Run(name+" fails", func(t *testing.T) {
			r := runWith(t, tc.o)
			if r.code == 0 || !strings.Contains(r.stderr, tc.want) {
				t.Fatalf("exit %d, want %q:\n%s", r.code, tc.want, r.stderr)
			}
			if r.calls != "" {
				t.Errorf("aws was called:\n%s", r.calls)
			}
			if strings.Contains(r.stderr, "\nerror: forged") {
				t.Errorf("a forged line reached the output:\n%s", r.stderr)
			}
		})
	}
}

// otherAccounts is a deployment of another repository that uses account names
// this directory's script is not for.
func otherAccounts(t *testing.T) fakeDeployment {
	t.Helper()
	d := aCopy(t)
	var doc map[string]any
	if err := json.Unmarshal([]byte(d.json), &doc); err != nil {
		t.Fatal(err)
	}
	accounts := sub(doc, "accounts")
	accounts["elsewhere"] = accounts["workloads-dev"]
	delete(accounts, "workloads-dev")
	delete(accounts, "workloads-prod")
	d.rel = "github.com/other/thing"
	d.json = jsonOf(t, doc)
	return d
}

// The selected deployment decides which repository the roles trust and which
// bucket the state goes to, so anything wrong with it stops the script before
// it so much as asks AWS who is calling.
func TestScriptRefusesADeploymentThatIsNotWellFormed(t *testing.T) {
	t.Parallel()
	envDev := func(d map[string]any) map[string]any { return sub(d, "environments", "dev") }
	param := func(d map[string]any, k string, v any) { sub(envDev(d), "stack_parameters")[k] = v }
	for name, tc := range map[string]struct {
		mutate func(map[string]any)
		want   string
	}{
		"another repository's name": {func(d map[string]any) { d["repository"] = "Acme-Org/other" }, "has a repository that is not the one its path names"},
		"a malformed repository":    {func(d map[string]any) { d["repository"] = "Acme-Org/ac me" }, "has a missing or malformed repository"},
		"a trailing newline in an id (refused with the control characters)": {func(d map[string]any) { d["repository_id"] = "1508062318\n" }, "has a control character"},
		"a non-numeric owner id":                         {func(d map[string]any) { d["owner_id"] = "4x" }, "has a missing or malformed owner_id"},
		"empty ids, as a deployment with none generates": {func(d map[string]any) { d["repository_id"] = ""; d["owner_id"] = "" }, "has a missing or malformed repository_id"},

		"no owner id":                        {func(d map[string]any) { delete(d, "owner_id") }, "has a missing or malformed owner_id"},
		"a bad state prefix":                 {func(d map[string]any) { d["state_prefix"] = "Rdk State" }, "has a missing or malformed state_prefix"},
		"a bad state profile":                {func(d map[string]any) { d["state_profile"] = "standard" }, "has a missing or malformed state_profile"},
		"a bad account number":               {func(d map[string]any) { sub(d, "accounts")["workloads-dev"] = "12345" }, "has a missing or malformed number for the account workloads-dev"},
		"an environment missing":             {func(d map[string]any) { delete(sub(d, "environments"), "dev") }, "has no environment dev"},
		"an environment in another account":  {func(d map[string]any) { envDev(d)["account_name"] = "workloads-prod" }, "has the environment dev in another account name"},
		"an environment with another number": {func(d map[string]any) { envDev(d)["account"] = "999999999999" }, "has the environment dev with a number other than the account's"},
		"no topic for alarms":                {func(d map[string]any) { delete(envDev(d), "alarm_topic") }, "has a missing or malformed alarm_topic for the environment dev"},
		"a topic for alarms with more in it": {func(d map[string]any) { envDev(d)["alarm_topic"] = ownTopic + ";x" }, "has a missing or malformed alarm_topic for the environment dev"},
		"a topic for alarms in another region": {func(d map[string]any) {
			envDev(d)["alarm_topic"] = strings.Replace(ownTopic, "ap-southeast-2", "eu-west-1", 1)
		}, "has alarm_topic for the environment dev in another region"},
		"roles that may read another topic":              {func(d map[string]any) { param(d, "AlarmTopic", theTopic) }, "has AlarmTopic for the environment dev that is not its alarm_topic"},
		"a bad region":                                   {func(d map[string]any) { envDev(d)["region"] = "ap southeast" }, "has a missing or malformed region for the environment dev"},
		"a trust parameter for another repository id":    {func(d map[string]any) { param(d, "RepositoryId", "999") }, "has RepositoryId for the environment dev that is not its repository_id"},
		"a trust parameter for another owner id":         {func(d map[string]any) { param(d, "RepositoryOwnerId", "999") }, "has RepositoryOwnerId for the environment dev that is not its owner_id"},
		"a trust parameter for another owner":            {func(d map[string]any) { param(d, "RepositoryOwner", "evil") }, "has RepositoryOwner and RepositoryName for the environment dev that are not its repository"},
		"a trust parameter for another name":             {func(d map[string]any) { param(d, "RepositoryName", "evil") }, "has RepositoryOwner and RepositoryName for the environment dev that are not its repository"},
		"a state bucket the account stack does not make": {func(d map[string]any) { param(d, "StateBucket", "someone-elses-bucket") }, "has StateBucket for the environment dev that is not the account stack's bucket"},
		"another environment's parameters":               {func(d map[string]any) { param(d, "Environment", "prod") }, "has Environment for the environment dev that is not dev"},
		"another project's parameters":                   {func(d map[string]any) { param(d, "Project", "other") }, "has Project for the environment dev that is not acme"},
		"a parameter that is not a string":               {func(d map[string]any) { param(d, "Extra", 1) }, "has stack_parameters for the environment dev that are not all strings"},
		"no account stack for the region": {func(d map[string]any) { delete(sub(d, "account_stacks", "workloads-dev"), "ap-southeast-2") },
			"has no account stack for workloads-dev in ap-southeast-2"},
		"an account stack with another prefix": {func(d map[string]any) {
			sub(d, "account_stacks", "workloads-dev", "ap-southeast-2", "with_oidc_provider")["StatePrefix"] = "other"
		}, "has an account stack for workloads-dev in ap-southeast-2 that is not for its state_prefix"},
		"the plan role is not the one rdk names": {func(d map[string]any) { param(d, "PlanRoleName", "OrganizationAccountAccessRole") },
			"has PlanRoleName for the environment dev that is not acme-dev-rdk-plan"},
		"the role path is not the one rdk names": {func(d map[string]any) { param(d, "RolePath", "/") },
			"has RolePath for the environment dev that is not /rdk/acme/dev/"},
		"the boundary is not the one rdk names": {func(d map[string]any) { param(d, "BoundaryPolicyName", "AdministratorAccess") },
			"has BoundaryPolicyName for the environment dev that is not acme-dev-rdk-boundary"},
		"the read policy is not the one rdk names": {func(d map[string]any) { param(d, "ReadPolicyName", "ReadOnlyAccess") },
			"has ReadPolicyName for the environment dev that is not acme-dev-rdk-read"},
		"the deploy policy is not the one rdk names": {func(d map[string]any) { param(d, "DeployPolicyName", "AdministratorAccess") },
			"has DeployPolicyName for the environment dev that is not acme-dev-rdk-deploy"},
		"the web policy is not the one rdk names": {func(d map[string]any) { param(d, "WebPolicyName", "AdministratorAccess") },
			"has WebPolicyName for the environment dev that is not acme-dev-rdk-web"},
		"the events policy is not the one rdk names": {func(d map[string]any) { param(d, "EventsPolicyName", "AdministratorAccess") },
			"has EventsPolicyName for the environment dev that is not acme-dev-rdk-events"},
		"the settings policy is not the one rdk names": {func(d map[string]any) { param(d, "SettingsPolicyName", "AdministratorAccess") },
			"has SettingsPolicyName for the environment dev that is not acme-dev-rdk-settings"},
		"the services policy is not the one rdk names": {func(d map[string]any) { param(d, "ServicesPolicyName", "AdministratorAccess") },
			"has ServicesPolicyName for the environment dev that is not acme-dev-rdk-services"},
		"the parameters' path is not the one rdk names": {func(d map[string]any) { param(d, "ParameterPath", "/payroll/") },
			"has ParameterPath for the environment dev that is not /acme/dev/"},
		"the addresses' path is not the one rdk names": {func(d map[string]any) { param(d, "PublishedPath", "/") },
			"has PublishedPath for the environment dev that is not /published/dev/"},
		"the project's own part of it is not the one rdk names": {func(d map[string]any) { param(d, "ProjectPublishedPath", "/published/dev/payroll/") },
			"has ProjectPublishedPath for the environment dev that is not /published/dev/acme/"},
		"the apply role is not the one rdk names": {func(d map[string]any) { param(d, "ApplyRoleName", "AdministratorAccess") },
			"has ApplyRoleName for the environment dev that is not acme-dev-rdk-apply"},
		"a plan role arn for another role": {func(d map[string]any) {
			envDev(d)["plan_role_arn"] = "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"
		},
			"has plan_role_arn for the environment dev that is not arn:aws:iam::111111111111:role/acme-dev-rdk-plan"},
		"an apply role arn in another account": {func(d map[string]any) {
			envDev(d)["apply_role_arn"] = "arn:aws:iam::222222222222:role/acme-dev-rdk-apply"
		},
			"has apply_role_arn for the environment dev that is not arn:aws:iam::111111111111:role/acme-dev-rdk-apply"},
		"a stack parameter the roles template does not take": {func(d map[string]any) { param(d, "PermissionsBoundary", "arn:aws:iam::aws:policy/AdministratorAccess") },
			"has stack_parameters for the environment dev with a parameter the roles template does not take"},
		"an account stack parameter the template does not take": {func(d map[string]any) {
			sub(d, "account_stacks", "workloads-dev", "ap-southeast-2", "with_oidc_provider")["Extra"] = "x"
		}, "has an account stack for workloads-dev in ap-southeast-2 with a parameter the account template does not take"},
		"an account name with a right-to-left override": {func(d map[string]any) { sub(d, "accounts")["evil\u202ename"] = "999999999999" },
			"has an account name that is not well formed"},
		"an account name with a line separator": {func(d map[string]any) { sub(d, "accounts")["evil\u2028error: forged"] = "999999999999" },
			"has an account name that is not well formed"},
		"an account name that is not ASCII": {func(d map[string]any) { sub(d, "accounts")["caf\u00e9"] = "999999999999" },
			"has an account name that is not well formed"},
		"an account stack for a badly named account": {func(d map[string]any) {
			sub(d, "account_stacks")["x\u202ey"] = map[string]any{}
		}, "has an account name that is not well formed"},
		"an account stack for a badly named region": {func(d map[string]any) {
			sub(d, "account_stacks", "workloads-dev")["us-east-1\u2028"] = map[string]any{}
		}, "has a region name that is not well formed"},
		"a control character anywhere": {func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"a\u0007b"} }, "has a control character"},
		"a control character in a key": {func(d map[string]any) { d["a\u001bb"] = "x" }, "has a control character"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, options{deployments: []fakeDeployment{theDeployment(t, tc.mutate)}})
			if r.code == 0 || !strings.Contains(r.stderr, tc.want) {
				t.Fatalf("exit %d, want %q:\n%s", r.code, tc.want, r.stderr)
			}
			if r.calls != "" || strings.Contains(r.stdout, "deploying") {
				t.Errorf("went on to AWS:\n%s", r.calls)
			}
			for _, bad := range []string{"\u202e", "\u2028", "\u00e9"} {
				if strings.Contains(r.stderr+r.stdout, bad) {
					t.Errorf("%q reached the output:\n%s", bad, r.stderr)
				}
			}
			if strings.Contains(r.stderr, "forged") {
				t.Errorf("a forged line reached the output:\n%s", r.stderr)
			}
		})
	}
}

// The role names are the naming policy's, written into the script when it is
// generated: it knows no shape of its own.
func TestScriptTakesTheRoleNamesFromThePolicy(t *testing.T) {
	t.Parallel()
	spec := sample()
	for i := range spec.Environments {
		e := &spec.Environments[i]
		e.PlanRole, e.ApplyRole = "reader-"+e.Name, "writer-"+e.Name
	}
	text := file(t, render(t, spec), "workloads-dev/bootstrap.sh")
	if want := `ROLE_NAMES='{"dev":{"plan":"reader-dev","apply":"writer-dev","path":"/rdk/acme/dev/","boundary":"acme-dev-rdk-boundary","read":"acme-dev-rdk-read","deploy":"acme-dev-rdk-deploy","web":"acme-dev-rdk-web","events":"acme-dev-rdk-events","settings":"acme-dev-rdk-settings","services":"acme-dev-rdk-services","parameters":"/acme/dev/","published":"/published/dev/","project_published":"/published/dev/acme/"},"stage":{"plan":"reader-stage","apply":"writer-stage","path":"/rdk/acme/stage/","boundary":"acme-stage-rdk-boundary","read":"acme-stage-rdk-read","deploy":"acme-stage-rdk-deploy","web":"acme-stage-rdk-web","events":"acme-stage-rdk-events","settings":"acme-stage-rdk-settings","services":"acme-stage-rdk-services","parameters":"/acme/stage/","published":"/published/stage/","project_published":"/published/stage/acme/"}}'`; !strings.Contains(text, want) {
		t.Errorf("the script lacks %s", want)
	}
	for _, shape := range []string{"-rdk-plan", "-rdk-apply"} {
		if strings.Contains(text, shape) {
			t.Errorf("the script builds a role name itself: it holds %q", shape)
		}
	}
}

// The credentials must be for the account the deployment gives this name.
func TestScriptRefusesAnotherAccountsCredentials(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{caller: "999999999999"})
	want := "error: these credentials are for account 999999999999, but the account workloads-dev is 111111111111 in the deployment github.com/Acme-Org/acme"
	if r.code == 0 || !strings.Contains(r.stderr, want) {
		t.Fatalf("exit %d, want %q:\n%s", r.code, want, r.stderr)
	}
	if strings.Contains(r.calls, "cloudformation") || strings.Contains(r.calls, "iam ") {
		t.Errorf("went on after the wrong credentials:\n%s", r.calls)
	}
}

// What is deployed comes from the deployment's JSON, written to a temporary
// directory only its owner can read, and removed afterwards, even on failure.
func TestScriptWritesItsParametersToATemporaryDirectory(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, r result) {
		t.Helper()
		if len(r.paramDirs) == 0 {
			t.Fatalf("aws was given no parameters file:\n%s", r.calls)
		}
		for _, d := range r.paramDirs {
			if _, err := os.Stat(d); !os.IsNotExist(err) {
				t.Errorf("the temporary directory %s was not removed (%v)", d, err)
			}
			if strings.Contains(d, "rdk-managed") {
				t.Errorf("parameters written inside the repository: %s", d)
			}
		}
		for _, line := range strings.Split(strings.TrimSpace(r.modes), "\n") {
			switch {
			case strings.HasPrefix(line, "d"):
				if !strings.HasPrefix(line, "drwx------") {
					t.Errorf("the directory is not private: %s", line)
				}
			default:
				if !strings.HasPrefix(line, "-rw-------") {
					t.Errorf("a parameters file is not private: %s", line)
				}
			}
		}
	}
	t.Run("on success", func(t *testing.T) {
		r := runWith(t, options{})
		if r.code != 0 {
			t.Fatalf("exit %d:\n%s", r.code, r.stderr)
		}
		check(t, r)
		for _, name := range []string{"account-ap-southeast-2-oidc.json", "roles-dev.json", "roles-stage.json"} {
			if _, ok := r.params[name]; !ok {
				t.Errorf("no %s among %v", name, slices.Sorted(maps.Keys(r.params)))
			}
		}
		if _, ok := r.params["roles-prod.json"]; ok {
			t.Error("another account's environment was deployed")
		}
	})
	t.Run("when a stack fails", func(t *testing.T) {
		r := runWith(t, options{}, rule{match: "create-change-set", err: "boom", rc: 254})
		if r.code == 0 {
			t.Fatal("the script succeeded")
		}
		check(t, r)
	})
	t.Run("another account", func(t *testing.T) {
		r := runWith(t, options{account: "workloads-prod"})
		if r.code != 0 {
			t.Fatalf("exit %d:\n%s", r.code, r.stderr)
		}
		check(t, r)
		if _, ok := r.params["account-us-east-1-oidc.json"]; !ok {
			t.Errorf("the account stack's parameters for us-east-1 are missing: %v", slices.Sorted(maps.Keys(r.params)))
		}
		if !strings.Contains(r.calls, "--region us-east-1 --stack-name acme-prod-rdk-bootstrap") {
			t.Errorf("the roles stack was not deployed in the environment's own region:\n%s", r.calls)
		}
	})
}

// Two account names that share a number: the script says so, because it
// deploys the one account stack once for each directory it is run from.
func TestScriptNotesAnotherNameWithTheSameNumber(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{deployments: []fakeDeployment{theDeployment(t, func(d map[string]any) {
		sub(d, "accounts")["workloads-prod"] = "111111111111"
	})}})
	want := "note: workloads-prod also has the number of account workloads-dev in the deployment github.com/Acme-Org/acme: its directory deploys the same account stack"
	if r.code != 0 || !strings.Contains(r.stdout, want) {
		t.Fatalf("exit %d, want %q:\n%s\n%s", r.code, want, r.stdout, r.stderr)
	}
	r = runWith(t, options{})
	if strings.Contains(r.stdout, "note:") {
		t.Errorf("a note without a shared number:\n%s", r.stdout)
	}
}

// The script never reads or parses the repository's origin, so it needs no
// git, and a remote's credentials cannot reach its output.
func TestScriptDoesNotUseGit(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"workloads-dev", "workloads-prod"} {
		text := file(t, render(t, sample()), name+"/bootstrap.sh")
		for _, banned := range []string{"git ", "origin", "remote"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s: the script mentions %q", name, banned)
			}
		}
	}
}

// sharing builds a deployment of another repository whose accounts include the
// number of workloads-dev (111111111111) under the given account name.
func sharing(t *testing.T, name string) fakeDeployment {
	t.Helper()
	spec := sample()
	spec.Repository, spec.RepositoryID, spec.RepositoryOwnerID = "someone/acme", "777", "888"
	doc := docFor(spec)
	if name != "" {
		sub(doc, "accounts")[name] = "111111111111"
	}
	return fakeDeployment{"github.com/someone/acme", jsonOf(t, doc)}
}

// Two deployments cannot share an account, as rdk apply says
// (deployment-account-shared): a fork that is consistent, and gives the same
// number, would otherwise be a second repository the roles trust, or the one a
// run is silently chosen for. Both are refused, whichever is named, before
// AWS is called.
func TestScriptRefusesAnAccountAnotherDeploymentShares(t *testing.T) {
	t.Parallel()
	both := []fakeDeployment{sharing(t, ""), theDeployment(t, nil)}
	for arg, want := range map[string]string{
		"github.com/someone/acme":  "error: the deployment github.com/Acme-Org/acme maps the account name workloads-dev to the account 111111111111, which the deployment github.com/someone/acme also uses: two deployments cannot share an account",
		"github.com/Acme-Org/acme": "error: the deployment github.com/someone/acme maps the account name workloads-dev to the account 111111111111, which the deployment github.com/Acme-Org/acme also uses: two deployments cannot share an account",
	} {
		t.Run(arg, func(t *testing.T) {
			r := runWith(t, options{args: []string{arg}, deployments: both})
			if r.code == 0 || !strings.Contains(r.stderr, want) {
				t.Fatalf("exit %d, want %q:\n%s", r.code, want, r.stderr)
			}
			if r.calls != "" {
				t.Errorf("aws was called:\n%s", r.calls)
			}
		})
	}
	t.Run("under another account name", func(t *testing.T) {
		r := runWith(t, options{args: []string{"github.com/Acme-Org/acme"}, deployments: []fakeDeployment{sharing(t, "sandbox"), theDeployment(t, nil)}})
		want := "the deployment github.com/someone/acme maps the account name sandbox to the account 111111111111"
		if r.code == 0 || !strings.Contains(r.stderr, want) || r.calls != "" {
			t.Fatalf("exit %d, want %q:\n%s\n%s", r.code, want, r.stderr, r.calls)
		}
	})
	t.Run("a deployment with other numbers is no problem", func(t *testing.T) {
		r := runWith(t, options{args: []string{"github.com/Acme-Org/acme"}, deployments: []fakeDeployment{aCopy(t), theDeployment(t, nil)}})
		if r.code != 0 {
			t.Fatalf("exit %d:\n%s", r.code, r.stderr)
		}
	})
	// A file that cannot be read for this check stops it: it is not known not
	// to share the account.
	for name, bad := range map[string]string{
		"not JSON":                  "{",
		"not an object":             "[]",
		"no accounts":               "{}",
		"accounts not an object":    `{"accounts": "x"}`,
		"a badly named account":     `{"accounts": {"evil\u202ename": "111111111111"}}`,
		"a line separator in a key": `{"accounts": {"a\u2028b": "999999999999"}}`,
	} {
		t.Run("another deployment that is "+name, func(t *testing.T) {
			r := runWith(t, options{args: []string{"github.com/Acme-Org/acme"}, deployments: []fakeDeployment{{"github.com/someone/acme", bad}, theDeployment(t, nil)}})
			want := "error: cannot check the deployment github.com/someone/acme for a shared account: it is not valid JSON, has no accounts object, or has an account name that is not well formed: run rdk apply and commit the result"
			if r.code == 0 || !strings.Contains(r.stderr, want) || r.calls != "" {
				t.Fatalf("exit %d, want %q:\n%s\n%s", r.code, want, r.stderr, r.calls)
			}
			for _, b := range []string{"\u202e", "\u2028"} {
				if strings.Contains(r.stderr, b) {
					t.Errorf("%q reached the output", b)
				}
			}
		})
	}
}

// Before the credentials are even looked at, the script says exactly what the
// roles it deploys will trust.
func TestScriptSaysWhatItWillTrust(t *testing.T) {
	t.Parallel()
	want := "Trusting Acme-Org/acme (repository id 1508062318, owner id 41766555) for environments dev, stage in account workloads-dev (111111111111), regions ap-southeast-2"
	r := runWith(t, options{caller: "999999999999"})
	if r.code == 0 || !strings.Contains(r.stdout, want+"\n") {
		t.Fatalf("exit %d, want %q on stdout:\n%s\n%s", r.code, want, r.stdout, r.stderr)
	}
	if strings.Contains(r.stdout, "deploying") {
		t.Errorf("deployed with the wrong credentials:\n%s", r.stdout)
	}
	r = runWith(t, options{account: "workloads-prod"})
	want = "Trusting Acme-Org/acme (repository id 1508062318, owner id 41766555) for environments prod in account workloads-prod (222222222222), regions us-east-1"
	if r.code != 0 || !strings.Contains(r.stdout, want+"\n") {
		t.Fatalf("exit %d, want %q:\n%s\n%s", r.code, want, r.stdout, r.stderr)
	}
}
