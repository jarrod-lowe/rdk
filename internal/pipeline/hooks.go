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
	// credentials says what the job's AWS credentials are; empty for the
	// build job, which has none.
	credentials string
}

var hookSpecs = []hookSpec{
	{"pre-build", "before the Lambdas are built (go run ./rdk-managed/build)", "build", ""},
	{"post-build", "after the Lambdas are built, before the build is saved for the plan and apply jobs", "build", ""},
	{"pre-plan", "in each environment's plan job, after the bootstrap check and before terraform plans", "plan (pull requests)",
		"the plan role: read-only (ReadOnlyAccess)"},
	{"pre-apply", "in each environment's apply job, after the bootstrap check and before terraform applies", "apply (merges to main)",
		"the apply role: administrator access to the environment's account"},
	{"post-apply", "in each environment's apply job, after terraform has applied successfully", "apply (merges to main)",
		"the apply role: administrator access to the environment's account"},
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
	if s.credentials == "" {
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
		w("# AWS credentials: the job's own are active, for %s.\n", s.credentials)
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
