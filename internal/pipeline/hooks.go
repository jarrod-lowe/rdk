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
	// empty for the build job, which has none.
	credentials []string
}

// applyRole is what hooks in the apply job can do. It is less than an
// administrator (DD-21), so a hook that needs more finds out here, not from an
// AccessDenied.
var applyRole = []string{
	"the apply role. It is",
	"read-only (ReadOnlyAccess), except for the Lambda functions, log groups, S3",
	"buckets named and tagged for this project and environment, and the IAM roles",
	"in its path that have its tags and permissions boundary. It can change",
	"nothing else: a hook that writes, say, an SSM parameter gets AccessDenied.",
	"Nor can it receive messages from an SQS queue.",
}

var hookSpecs = []hookSpec{
	{"pre-build", "before the Lambdas are built (go run ./rdk-managed/build)", "build", nil},
	{"post-build", "after the Lambdas are built, before the build is saved for the plan and apply jobs", "build", nil},
	{"pre-plan", "in each environment's plan job, after the bootstrap check and before terraform plans", "plan (pull requests)",
		[]string{"the plan role: read-only (ReadOnlyAccess). It cannot receive messages from", "an SQS queue."}},
	{"pre-apply", "in each environment's apply job, after the bootstrap check and before terraform applies", "apply (merges to main)",
		applyRole},
	{"post-apply", "in each environment's apply job, after terraform has applied successfully", "apply (merges to main)",
		applyRole},
}

// Hooks returns the five seeded hooks, in the order the pipeline reaches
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
		w("# Environment: the build runs once for every environment, so none of the\n")
		w("# RDK_* environment variables the plan and apply hooks get is set, and the\n")
		w("# job has no AWS credentials.\n")
	} else {
		w("# Environment variables:\n")
		w("#   RDK_ENVIRONMENT       the environment's name\n")
		w("#   RDK_ENVIRONMENT_TYPE  development, stage or production\n")
		w("#   RDK_ACCOUNT           the AWS account id\n")
		w("#   RDK_ACCOUNT_NAME      the account's name, as the environment's definition has it\n")
		w("#   RDK_REGION            the AWS region\n")
		w("#\n")
		w("# AWS credentials: the job's own are active, for %s\n", strings.Join(s.credentials, "\n# "))
	}
	w("#\n")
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
