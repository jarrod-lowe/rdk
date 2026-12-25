package perm

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// What rdk refuses whatever the reason or condition given. Every rule about which
// actions may be asked for is in this file, so that one can be added in one line.

// refusedServices are services whose actions the deploy role never gets from a
// definition, by their name in an action, in lower case.
var refusedServices = map[string]string{
	"iam":           "it changes roles and policies, which would remove every other limit",
	"sts":           "it can become another role",
	"rolesanywhere": "it can become another role",

	"cloudformation": "it changes stacks, rdk's own included, and can act with another role",
	"servicecatalog": "it can act with another role",

	"organizations":      "it reaches the whole organisation",
	"account":            "it reaches the whole account",
	"controltower":       "it reaches the whole organisation",
	"sso":                "it gives people access to accounts",
	"sso-directory":      "it gives people access to accounts",
	"sso-oauth":          "it gives people access to accounts",
	"identitystore":      "it gives people access to accounts",
	"identitystore-auth": "it gives people access to accounts",
	"identity-sync":      "it gives people access to accounts",
	"signin":             "it gives people access to accounts",

	"s3":     "Terraform's state is in a bucket, and the role can already do everything to the project's own buckets",
	"lambda": "changing another project's function is running code as its role, and the role can already do everything to the project's own functions",
}

// refusedActions are single actions of services that are otherwise allowed.
var refusedActions = lowerSet("sqs:ReceiveMessage")

// startsCode are actions that start code under a role that something has already.
// They are refused with the project's tags too: IAM asks for the tags only of what
// it checks, and what runs can be something else, named in a parameter. (AWS's
// service reference has ssm:RegisterTaskWithMaintenanceWindow checked only on the
// window, ecs:RunTask only on the task definition, and eks:CreateAccessEntry, which
// takes tags in the request, only on the cluster.) A wildcard that fits one is
// allowed, and Statements then denies those it fits.
//
// The names here and in changesCode were checked against that reference on
// 2026-12-25. The lists cannot be complete: the person who approves is the last guard.
var startsCode = actionNames(map[string]string{
	"airflow":              "CreateCliToken CreateWebLoginToken InvokeRestApi",
	"airflow-serverless":   "StartWorkflowRun",
	"amplify":              "StartDeployment StartJob",
	"apprunner":            "StartDeployment",
	"athena":               "CreatePresignedNotebookUrl StartCalculationExecution StartSession",
	"batch":                "SubmitJob",
	"bedrock-agentcore":    "InvokeAgentRuntimeCommand InvokeAgentRuntimeCommandShell InvokeCodeInterpreter StartCodeInterpreterSession",
	"cloud9":               "CreateEnvironmentToken UpdateSSHRemote",
	"codebuild":            "RetryBuild RetryBuildBatch StartBuild StartBuildBatch StartCommandExecution StartSandbox StartSandboxConnection",
	"codedeploy":           "CreateDeployment",
	"codepipeline":         "PutApprovalResult RetryStageExecution StartPipelineExecution",
	"config":               "StartRemediationExecution",
	"datapipeline":         "ActivatePipeline",
	"ec2-instance-connect": "OpenTunnel SendSSHPublicKey SendSerialConsoleSSHPublicKey",
	"ecs":                  "CreateService CreateTaskSet ExecuteCommand RunTask StartTask",
	"eks":                  "AccessKubernetesApi AssociateIdentityProviderConfig CreateAccessEntry CreateAddon CreateCapability CreateFargateProfile CreateNodegroup CreatePodIdentityAssociation MutateViaKubernetesApi",
	"elasticmapreduce":     "AddJobFlowSteps GetClusterSessionCredentials StartNotebookExecution StartSession",
	"emr-containers":       "StartJobRun",
	"emr-serverless":       "StartJobRun StartSession",
	"fis":                  "StartExperiment",
	"glue":                 "RunStatement StartBlueprintRun StartJobRun StartNotebook StartWorkflowRun",
	"imagebuilder":         "StartImagePipelineExecution",
	"kinesisanalytics":     "CreateApplicationPresignedUrl",
	"opsworks":             "CreateDeployment",
	"sagemaker":            "CreatePresignedDomainUrl CreatePresignedNotebookInstanceUrl RetryPipelineExecution StartPipelineExecution StartSession",
	"ssm":                  "CreateAssociation CreateAssociationBatch RegisterTaskWithMaintenanceWindow ResumeSession SendCommand StartAssociationsOnce StartAutomationExecution StartChangeRequestExecution StartSession UpdateAssociation UpdateMaintenanceWindowTask",
	"ssm-incidents":        "StartIncident",
	"states":               "RedriveExecution StartExecution StartSyncExecution",
})

// changesCode are actions that change what runs under such a role. Each is checked
// on the thing that it changes, so with the project's tags required that is the
// project's own. Without them it could be anyone's.
var changesCode = actionNames(map[string]string{
	"airflow-serverless": "UpdateWorkflow",
	"amplify":            "UpdateApp",
	"apprunner":          "UpdateService",
	"appsync":            "CreateResolver UpdateFunction UpdateResolver",
	"athena":             "UpdateNotebook",
	"bedrock-agentcore":  "UpdateAgentRuntime",
	"cloud9":             "CreateEnvironmentMembership",
	"codebuild":          "UpdateProject",
	"codecommit":         "GitPush",
	"codedeploy":         "UpdateDeploymentGroup",
	"codepipeline":       "UpdatePipeline",
	"cognito-identity":   "UpdateIdentityPool",
	"datapipeline":       "PutPipelineDefinition",
	"ec2":                "CreateLaunchTemplateVersion CreateReplaceRootVolumeTask ModifyInstanceAttribute ModifyLaunchTemplate",
	"ecr":                "PutImage",
	"ecs":                "UpdateService",
	"eks":                "AssociateAccessPolicy UpdateAccessEntry",
	"elasticbeanstalk":   "CreateApplicationVersion UpdateEnvironment",
	"fis":                "UpdateExperimentTemplate",
	"glue":               "StartTrigger UpdateDevEndpoint UpdateJob UpdateJobFromSourceControl UpdateTrigger",
	"imagebuilder":       "UpdateImagePipeline",
	"kinesisanalytics":   "StartApplication UpdateApplication",
	"sagemaker":          "UpdateCodeRepository UpdateNotebookInstance UpdateNotebookInstanceLifecycleConfig UpdatePipeline",
	"ssm":                "UpdateDocument UpdateDocumentDefaultVersion",
	"states":             "UpdateStateMachine UpdateStateMachineAlias",
	"synthetics":         "StartCanary StartCanaryDryRun UpdateCanary",
})

var (
	reads    = regexp.MustCompile(`^(list|get|describe|batchget|search)`)
	tagWords = regexp.MustCompile(`^(un)?tag|tags|tagging|tag$`)
)

// changesTags says whether an action is one that changes tags. With a reason it
// could put this project's tags on anyone's resource, which every other statement
// would then reach. Checked against the reference: it fits every action that AWS
// marks as only tagging, but for some that read.
func changesTags(name string) bool {
	name = strings.ToLower(name)
	return !reads.MatchString(name) && tagWords.MatchString(name)
}

func lowerSet(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[strings.ToLower(n)] = true
	}
	return out
}

// actionNames is every action of a table, sorted.
func actionNames(m map[string]string) []string {
	var names []string
	for svc, actions := range m {
		for _, a := range strings.Fields(actions) {
			names = append(names, svc+":"+a)
		}
	}
	slices.Sort(names)
	return names
}

// startedBy is the actions of startsCode that a pattern fits.
func startedBy(pattern string) []string {
	var out []string
	for _, a := range startsCode {
		if canMatch(pattern, a) {
			out = append(out, a)
		}
	}
	return out
}

func has(list []string, action string) bool {
	return slices.ContainsFunc(list, func(a string) bool { return strings.EqualFold(a, action) })
}

var (
	servicePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	actionPattern  = regexp.MustCompile(`^[A-Za-z0-9*?-]+$`)
)

// service is an action's service.
func service(action string) string { s, _, _ := strings.Cut(action, ":"); return s }

// actions checks a statement's actions, and returns them with the service in lower
// case, sorted, each once whatever its letters' case.
func (c *checker) actions(field string, n Node, untagged bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range c.texts(field, n) {
		if a, ok := c.action(field, a, untagged); ok && !seen[strings.ToLower(a)] {
			seen[strings.ToLower(a)] = true
			out = append(out, a)
		}
	}
	return sortedSet(out)
}

func (c *checker) action(field, written string, untagged bool) (string, bool) {
	bad := func(code, why, hint string) (string, bool) {
		c.add(code, field, fmt.Sprintf("%s has the action %s: %s", field, quote(written), why), hint)
		return "", false
	}
	if strings.Contains(written, "${") {
		return bad(diag.CodePermissionBadPlaceholder, "an action may hold no ${...}", "write the action out")
	}
	svc, name, ok := strings.Cut(written, ":")
	svc = strings.ToLower(svc)
	if strings.ContainsAny(svc, "*?") {
		return bad(diag.CodePermissionRefused, "the service must be written out", "list each service, as in [sqs:*, sns:*]")
	}
	if !ok || !servicePattern.MatchString(svc) || !actionPattern.MatchString(name) {
		return bad(diag.CodePermissionBadStatement, "it is not an IAM action", "write a service, a colon and an action, such as sqs:SendMessage or sqs:*")
	}
	if why := refusedServices[svc]; why != "" {
		return bad(diag.CodePermissionRefused, fmt.Sprintf("rdk never gives the deploy role %s, whatever the reason: %s", svc, why), "remove it; if the module cannot do without it, deploy that part in another way")
	}
	action := svc + ":" + name
	lower := strings.ToLower(action)
	if refusedActions[lower] {
		return bad(diag.CodePermissionRefused, "the deploy role is always refused it (DD-24)", "remove it: Terraform does not need it, and a function reads a queue with its own role")
	}
	wild := strings.ContainsAny(name, "*?")
	if !wild && has(startsCode, action) {
		if svc == "ecs" {
			return bad(diag.CodePermissionRefused, "running containers is not supported yet: the project's tags do not hold it to the project's own cluster", "use a lambda, or deploy that part in another way")
		}
		return bad(diag.CodePermissionRefused, "it starts code under another role, which the project's tags do not prevent", "remove it: Terraform makes and changes things, and seldom starts them")
	}
	if untagged {
		if wild {
			return bad(diag.CodePermissionRefused, "with without_tags, every action must be written in full", "list the actions, so that a person can read what is allowed")
		}
		if has(changesCode, action) {
			return bad(diag.CodePermissionRefused, "with without_tags it could change code that runs as any role in the account", "remove without_tags, so that it reaches only the project's own things")
		}
		if changesTags(name) {
			return bad(diag.CodePermissionRefused, "with without_tags it could put this project's tags on anyone's resource, and so take it over", "remove without_tags, so that it reaches only the project's own things")
		}
	}
	return action, true
}

// reaches refuses a statement whose limits are known not to hold it.
func (c *checker) reaches(field string, s Statement) {
	services := map[string]bool{}
	for _, a := range s.Actions {
		services[service(a)] = true
	}
	if !s.Untagged && services["events"] {
		for _, r := range s.Resources {
			if r == "*" || splitARN(r)[2] == "events" && !named(r) {
				c.add(diag.CodePermissionRefused, field+".Resource", fmt.Sprintf("%s has the resource %s: an EventBridge resource must have this environment's names, as a rule without tags could be replaced whoever owns it", field, r), `write "arn:aws:events:*:*:rule/${prefix}-*"`)
			}
		}
	}
	// API Gateway has no action of its own for tags: they are changed with these.
	if _, opens := s.opens(); s.Untagged && services["apigateway"] && !opens {
		for _, a := range s.Actions {
			if slices.ContainsFunc([]string{"apigateway:POST", "apigateway:PUT", "apigateway:PATCH"}, func(m string) bool { return strings.EqualFold(a, m) }) && !slices.ContainsFunc(s.Resources, stagePath.MatchString) {
				c.add(diag.CodePermissionRefused, field+".Action", fmt.Sprintf("%s has %s with without_tags, which could put this project's tags on anyone's API, and so take it over", field, a), "remove without_tags, so that it reaches only the project's own things; only opening stages may have it")
			}
		}
	}
}
