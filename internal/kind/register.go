package kind

import (
	"github.com/jarrod-lowe/rdk/internal/kind/aimodel"
	"github.com/jarrod-lowe/rdk/internal/kind/alarms"
	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/kind/dashboard"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/dnszone"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/externaladdresses"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/kind/externaluserpool"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/kind/publishedaddresses"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/schedule"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/secret"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
)

// registry holds every kind keyed by name; regErr captures a duplicate-name
// programming error, surfaced by Validate. This var initializer is the one
// place the set of kinds is declared — adding a kind means adding one line here
// plus its package.
var registry, regErr = buildRegistry(withPolicies(
	aimodel.New(),
	alarms.New(),
	config.New(),
	dashboard.New(),
	environment.New(),
	httpapi.New(),
	lambda.New(),
	s3bucket.New(),
	dynamodbtable.New(),
	vectorbucket.New(),
	queue.New(),
	eventbus.New(),
	schedule.New(),
	stepfunction.New(),
	secret.New(),
	encryptionkey.New(),
	liveupdates.New(),
	cdn.New(),
	dnszone.New(),
	rawterraform.New(),
	publishedaddresses.New(),
	externaladdresses.New(),
	externalapi.New(),
	externaluserpool.New(),
	externalpolicies.New(),
	externalschemas.New(),
	userpool.New(),
	deploytests.New(),
	scheduledtests.New(),
	browsertests.New(),
	typescript.New(),
	policy.NewAlarms(),
	policy.NewLogs(),
	policy.NewTraces(),
	policy.NewRollout(),
	policy.NewAudit(),
	policy.NewClassification(),
	policy.NewPullRequest(),
	policy.NewSchemas(),
)...)

// withPolicies adds the kinds of policy that the others accept. (policy/alarms, policy/audit, policy/data-classification,
// policy/logs, policy/pull-request, policy/rollout, policy/schemas and policy/traces are in the list itself: they are about no one kind.) Each is about the kind
// that names it, so two kinds cannot name the same one: that is a duplicate.
func withPolicies(kinds ...Kind) []Kind {
	out := kinds
	for _, k := range kinds {
		if g, ok := k.(Governed); ok {
			for _, name := range g.Policies() {
				out = append(out, policy.New(name, k.Schema()))
			}
		}
	}
	return out
}
