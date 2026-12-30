package pipeline

import (
	"fmt"
	"strings"
)

// Hook is one of the user-owned extension points (DD-10): a script the
// pipeline runs when it exists (an empty one is skipped; one that is not
// executable fails the job). rdk seeds each once and never touches it again
// (DD-3).
type Hook struct {
	Name    string
	Content []byte
}

// Path is where the hook lives, relative to the repository root.
func (h Hook) Path() string { return "hooks/" + h.Name }

type hookSpec struct {
	name string
	when string // when it runs
	job  string // which job
	// credentials says what the job's AWS credentials are, as comment lines;
	// empty for the jobs that have none.
	credentials []string
	// environment is the comment on the environment of a job with no credentials.
	environment string
	// note is what else to know before writing the hook, as comment lines.
	note string
}

// applyRole is what hooks in the apply job can do. It is less than an
// administrator (DD-21), so a hook that needs more finds out here, not from an
// AccessDenied.
var applyRole = []string{
	"the apply role. It is",
	"for the Lambda functions, log groups, buckets, vector buckets and tables named and tagged for this",
	"project and environment, and the IAM roles in its path that have its tags",
	"and permissions boundary. It can read and change nothing else, but for what",
	"permissions in a definition allow: a hook that writes, say, an SSM parameter",
	"gets AccessDenied. And it is refused what is stored in the account, the",
	"project's own data included: files, rows, messages, log events, parameters",
	"and secrets. Nor can it call a Lambda function.",
}

const buildEnvironment = `# Environment: the build runs once for every environment, so none of the
# RDK_* environment variables the plan and apply hooks get is set, and the
# job has no AWS credentials.
`

// checkEnvironment is the contract of the one hook that also runs outside the pipeline.
const checkEnvironment = `# Environment: none of the RDK_* environment variables the plan and apply hooks
# get is set, and the job has no AWS credentials. It has the tools of GitHub's
# Ubuntu runner.
#
# It also runs on laptops, with rdk-managed/pipeline/code-checks.sh, beside the
# other checks. So keep to what Linux and macOS both have, use no credentials
# that happen to be there, change no files, and ask no questions. If a tool is
# missing, say which, and exit with 1: a check that could not run has not passed.
`

// testsNote keeps a person from writing tests here, where they would only get AccessDenied.
const testsNote = `# To test what was deployed, define a kind: deploy-tests in rdk/, and do not
# do it here: its tests have a role that may call your API, which this one may not,
# and production waits for them. The README of rdk has an example.
#
`

var hookSpecs = []hookSpec{
	{"check", "as one of the code checks, on every pull request and before anything is deployed", "code-checks (hook-check)", nil, checkEnvironment, ""},
	{"pre-build", "before the Lambdas are built (go run ./rdk-managed/build)", "build", nil, buildEnvironment, ""},
	{"post-build", "after the Lambdas are built, before the build is saved for the plan and apply jobs", "build", nil, buildEnvironment, ""},
	{"pre-plan", "in each environment's plan job, after the bootstrap check and before terraform plans", "plan (pull requests)",
		[]string{
			"the plan role. It is read-only, for the settings of what this project has in",
			"this environment. It cannot read what is stored in the account, the project's",
			"own data included, nor call a Lambda function."}, "", ""},
	{"pre-apply", "in each environment's apply job, after the bootstrap check and before terraform applies", "apply (merges to main)",
		applyRole, "", ""},
	{"post-apply", "in each environment's apply job, after terraform has applied successfully", "apply (merges to main)",
		applyRole, "", testsNote},
}

// Hooks returns the six seeded hooks, in the order the pipeline reaches
// them. Each is a bash script that does nothing; its comments are the
// contract: when it runs, where, with what.
func Hooks() []Hook {
	out := make([]Hook, 0, len(hookSpecs))
	for _, s := range hookSpecs {
		out = append(out, Hook{Name: s.name, Content: []byte(s.script())})
	}
	return out
}

func (s hookSpec) script() string {
	var b strings.Builder
	w := func(format string, args ...any) { b.WriteString(fmt.Sprintf(format, args...)) }
	w("#!/usr/bin/env bash\n")
	w("# hooks/%s: runs %s.\n", s.name, s.when)
	w("#\n")
	w("# Created once by rdk and yours to edit: rdk never rewrites it. It must stay\n")
	w("# executable (chmod +x; the pipeline fails the job if it is not). To turn it\n")
	w("# off, leave it as just `exit 0`, or empty: an empty file is skipped.\n")
	w("#\n")
	w("# Job: %s.\n", s.job)
	w("# Working directory: the repository root.\n")
	w("#\n")
	if len(s.credentials) == 0 {
		b.WriteString(s.environment)
	} else {
		w("# Environment variables:\n")
		w("#   RDK_ENVIRONMENT       the environment's name\n")
		w("#   RDK_ENVIRONMENT_TYPE  dev, stage or prod\n")
		w("#   RDK_ACCOUNT           the AWS account id\n")
		w("#   RDK_ACCOUNT_NAME      the account's name, as the environment's definition has it\n")
		w("#   RDK_REGION            the AWS region\n")
		w("#\n")
		w("# AWS credentials: the job's own are active, for %s\n", strings.Join(s.credentials, "\n# "))
	}
	w("#\n")
	b.WriteString(s.note)
	w("# A non-zero exit fails the job.\n")
	w("#\n")
	w("# This is trusted code: it runs inside the pipeline's job, with whatever\n")
	w("# credentials that job holds, so review changes to hooks/ as carefully as\n")
	w("# changes to the pipeline.\n")
	w("set -euo pipefail\n")
	w("\n")
	w("exit 0\n")
	return b.String()
}
