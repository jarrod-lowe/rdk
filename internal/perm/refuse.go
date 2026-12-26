package perm

import (
	"fmt"
	"maps"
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

	"s3": "Terraform's state is in a bucket, and the role can already do everything to the project's own buckets",
}

// accessRefuses is of those, the services that no role of the environment may have: with
// them, what an administrator approves would limit nothing.
var accessRefuses = map[string]string{
	"iam":            "it could make a role without the boundary, and nothing that is approved here would limit that",
	"cloudformation": "it could change stacks, rdk's own included, and so the boundary itself",
}

func init() {
	for _, svc := range strings.Fields("rolesanywhere servicecatalog organizations account controltower sso sso-directory sso-oauth identitystore identitystore-auth identity-sync signin") {
		accessRefuses[svc] = refusedServices[svc]
	}
}

// readsOnly are actions of a service that accessRefuses has, and that are allowed.
var readsOnly = regexp.MustCompile(`(?i)^(iam|cloudformation):(get|list|describe)`)

// rules is what differs between the deploy role's statements and those that `access`
// puts in the boundary of every other role.
type rules struct {
	holder   string            // whose policy it is, for a message
	empty    string            // what to do about an empty list
	services map[string]string // refused, and why
	access   bool
}

var (
	deployRules = rules{holder: "the deploy role", empty: "remove it: with no permissions, the deployment has rdk's own", services: refusedServices}
	accessRules = rules{holder: "the roles of the environment", empty: "remove it, or list what the profile gives", services: accessRefuses, access: true}
)

// Refused is every action that no definition may ask for, in lower case and sorted: a
// service's as service:*. The pipeline's advice leaves them out.
func Refused() []string {
	out := append(slices.Concat(startsCode, givesCredentials), slices.Collect(maps.Keys(refusedActions))...)
	for svc := range refusedServices {
		out = append(out, svc+":*")
	}
	for i := range out {
		out[i] = strings.ToLower(out[i])
	}
	slices.Sort(out)
	return slices.Compact(out)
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
	"gameliftstreams":      "CreateStreamSessionAdminShell",
	"glue":                 "RunStatement StartBlueprintRun StartJobRun StartNotebook StartWorkflowRun",
	"imagebuilder":         "StartImagePipelineExecution",
	"kinesisanalytics":     "CreateApplicationPresignedUrl",
	"lambda":               "ConnectMicrovm ResumeMicrovm RunMicrovm",
	"opsworks":             "CreateDeployment",
	"sagemaker":            "CreatePresignedDomainUrl CreatePresignedNotebookInstanceUrl RetryPipelineExecution StartPipelineExecution StartSession",
	"ssm":                  "CreateAssociation CreateAssociationBatch RegisterTaskWithMaintenanceWindow ResumeSession SendCommand StartAssociationsOnce StartAutomationExecution StartChangeRequestExecution StartSession UpdateAssociation UpdateMaintenanceWindowTask",
	"ssm-guiconnect":       "StartConnection",
	"ssm-incidents":        "StartIncident",
	"states":               "RedriveExecution StartExecution StartSyncExecution",
})

// givesCredentials are actions that answer with the credentials of another role, or
// with a way into a machine that has one. They are refused as startsCode is, and
// for the same reason: what a role may do would no longer be what limits the deploy.
var givesCredentials = actionNames(map[string]string{
	"appstream":        "CreateStreamingURL",
	"cloudwatch":       "AssumeAccessProfile GetSpaceCredentials GetSpaceCredentialsForOrganization",
	"cognito-identity": "GetCredentialsForIdentity GetOpenIdToken GetOpenIdTokenForDeveloperIdentity",
	"datazone":         "GetDomainExecutionRoleCredentials GetEnvironmentCredentials",
	"deadline":         "AssumeFleetRoleForRead AssumeFleetRoleForWorker AssumeQueueRoleForRead AssumeQueueRoleForUser AssumeQueueRoleForWorker",
	"eks-auth":         "AssumeRoleForPodIdentity",
	"emr-containers":   "GetManagedEndpointSessionCredentials",
	"finspace-api":     "GetProgrammaticAccessCredentials",
	"gamelift":         "GetComputeAccess GetInstanceAccess RequestUploadCredentials",
	"glue":             "GlueNotebookAuthorize GlueNotebookRefreshCredentials",
	"iq-permission":    "AssumePermissionRole",
	"lambda":           "CreateMicrovmAuthToken CreateMicrovmShellAuthToken",
	"lakeformation":    "GetDataAccess GetTemporaryGlueFunctionCredentials GetTemporaryGluePartitionCredentials GetTemporaryGlueTableCredentials",
	"lightsail":        "CreateGUISessionAccessDetails DownloadDefaultKeyPair GetInstanceAccessDetails",
	"opsworks":         "GrantAccess",
	"ssm":              "GetAccessToken RequestManagedInstanceRoleToken",
})

// opensData are actions that give a token or a password for the data of one thing, and
// not a role's credentials. Each is checked on that thing, so the project's tags
// or names hold it to the project's own. They are refused only without either.
var opensData = actionNames(map[string]string{
	"bedrock-agentcore":   "GetWorkloadAccessToken GetWorkloadAccessTokenForJWT GetWorkloadAccessTokenForUserId",
	"connect":             "GetFederationToken",
	"gamelift":            "GetComputeAuthToken",
	"redshift":            "GetClusterCredentials GetClusterCredentialsWithIAM",
	"redshift-serverless": "GetCredentials",
	"workmail":            "AssumeImpersonationRole",
})

// uncounted are actions that create a thing, and that IAM judges without the tags in
// the request (measured). With the project's tags required they never make one, nor
// with a condition on the request's tags. name is what a definition should write.
var uncounted = []struct{ action, resource, name string }{
	{"cloudwatch:PutMetricAlarm", "arn:*:cloudwatch:*:*:alarm:*", "cloudwatch:${region}:${account}:alarm:${prefix}-*"},
	{"codebuild:CreateReportGroup", "arn:*:codebuild:*:*:report-group/*", "codebuild:${region}:${account}:report-group/${prefix}-*"},
}

// FileProblem is a problem of one of several definitions.
type FileProblem struct {
	File string
	Problem
}

// Creations warns of statements that cannot create what they seem to. The deploy role
// gets every definition's statements in one policy, so another definition can allow the
// creation.
func Creations(declared []Declared) []FileProblem {
	var out []FileProblem
	for _, u := range uncounted {
		creates := func(r string) bool {
			return slices.ContainsFunc(declared, func(d Declared) bool {
				return slices.ContainsFunc(d.Statements, func(s Statement) bool {
					return s.Untagged && !s.asksRequestTags() && s.canDo(u.action, u.resource) &&
						slices.ContainsFunc(s.Resources, func(o string) bool { return canReach(o, u.resource) && canBeSame(o, r) })
				})
			})
		}
		for _, d := range declared {
			c := &checker{}
			for _, s := range d.Statements {
				if !s.canDo(u.action, u.resource) || s.Untagged && !s.asksRequestTags() {
					continue
				}
				i := slices.IndexFunc(s.Resources, func(r string) bool { return canReach(r, u.resource) && !creates(r) })
				if i < 0 {
					continue
				}
				r, partition := s.Resources[i], phPartition
				if r != "*" {
					partition = splitARN(r)[1]
				}
				why := "only on what has the project's tags already, and AWS does not count the tags of a new one there"
				if s.Untagged {
					why = "only with a tag in the request, by aws:RequestTag or aws:TagKeys, and AWS does not send the request's tags to IAM there"
				}
				c.add(diag.CodePermissionCannotCreate, s.field+".Action", fmt.Sprintf("%s.Action allows %s on %s %s: this can never create one", s.field, u.action, r, why),
					fmt.Sprintf("give it a statement of its own, with Action: %q, Resource: %q, without_tags and no condition on aws:RequestTag or aws:TagKeys; keep the region and account as they are here, as with a * there the name does not limit it", u.action, "arn:"+partition+":"+u.name))
			}
			for _, p := range c.problems {
				out = append(out, FileProblem{d.File, p})
			}
		}
	}
	return out
}

// asksRequestTags says that the statement holds only for a call that sends a tag. That
// AWS leaves the tags out was measured with aws:RequestTag; aws:TagKeys is the keys of
// the same tags, and was not tried.
func (s Statement) asksRequestTags() bool {
	return slices.ContainsFunc(s.Condition, func(op Operator) bool {
		return slices.ContainsFunc(op.Keys, func(k Key) bool {
			name := strings.ToLower(k.Name)
			return (strings.HasPrefix(name, "aws:requesttag/") || name == "aws:tagkeys") && !matchesMissing(Operator{Name: op.Name, Keys: []Key{k}})
		})
	})
}

// widens are actions that are allowed, and that let someone else do something. The
// approver sees each in words.
var widens = []struct{ action, means string }{
	{"cognito-identity:SetIdentityPoolRoles", "chooses the roles that people who sign in get, or people who do not"},
	{"kms:CreateGrant", "can let any role or account use a key"},
	{"kms:PutKeyPolicy", "can let any role or account use a key, or manage it"},
}

// Widens says what the statement can let others do, in words, for the approver.
func (s Statement) Widens() []string {
	var out []string
	for _, w := range widens {
		if slices.ContainsFunc(s.Actions, func(a string) bool { return canMatch(a, w.action) }) {
			out = append(out, w.action+" "+w.means)
		}
	}
	if s.newFunctions("lambda:CreateFunction") {
		means := "can make functions with any name that is free"
		if s.newFunctions("lambda:CreateFunctionUrlConfig") {
			means += ", and give them a public address"
		}
		out = append(out, means+": they have this project's tags, and not its names")
	}
	return out
}

// newFunctions says whether the statement allows an action on a function whose name is
// not this environment's. Without a statement, the deploy role needs the names too.
func (s Statement) newFunctions(action string) bool {
	return slices.ContainsFunc(s.Resources, func(r string) bool {
		one := s
		one.Resources = []string{r}
		return !named(r) && one.canDo(action, "arn:*:lambda:*:*:function:*")
	})
}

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

// startedBy is the actions of startsCode and givesCredentials that a pattern fits.
func startedBy(pattern string) []string {
	var out []string
	for _, a := range slices.Concat(startsCode, givesCredentials) {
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
	if !c.rules.access && strings.EqualFold(svc+":"+name, "iam:PassRole") {
		return bad(diag.CodePermissionRefused, "the deploy role can already pass the project's own roles to Lambda, and rdk cannot let it pass a role to another service yet (DD-23)", "remove it; if the module gives a role to another service, deploy that part in another way")
	}
	if why := c.rules.services[svc]; why != "" && !(c.rules.access && readsOnly.MatchString(svc+":"+name)) {
		return bad(diag.CodePermissionRefused, fmt.Sprintf("rdk never gives %s %s, whatever the reason: %s", c.rules.holder, svc, why), "remove it; if the module cannot do without it, deploy that part in another way")
	}
	action := svc + ":" + name
	lower := strings.ToLower(action)
	if !c.rules.access && refusedActions[lower] {
		return bad(diag.CodePermissionRefused, "the deploy role is always refused it (DD-24)", "remove it: Terraform does not need it, and a function reads a queue with its own role")
	}
	wild := strings.ContainsAny(name, "*?")
	if !c.rules.access && !wild && has(startsCode, action) {
		if svc == "ecs" {
			return bad(diag.CodePermissionRefused, "running containers is not supported yet: the project's tags do not hold it to the project's own cluster", "use a lambda, or deploy that part in another way")
		}
		return bad(diag.CodePermissionRefused, "it starts code under another role, which the project's tags do not prevent", "remove it: Terraform makes and changes things, and seldom starts them")
	}
	if !c.rules.access && !wild && has(givesCredentials, action) {
		return bad(diag.CodePermissionRefused, "it gives the credentials of another role, or a way into a machine that has one", "remove it: Terraform does not need it")
	}
	if untagged && svc == "lambda" && !c.rules.access {
		return bad(diag.CodePermissionRefused, "with without_tags it could change another project's function, which is running code as its role", "remove without_tags, so that it reaches only the project's own things")
	}
	if untagged {
		if wild {
			return bad(diag.CodePermissionRefused, "with without_tags, every action must be written in full", "list the actions, so that a person can read what is allowed")
		}
		if !c.rules.access && has(changesCode, action) {
			return bad(diag.CodePermissionRefused, "with without_tags it could change code that runs as any role in the account", "remove without_tags, so that it reaches only the project's own things")
		}
		if changesTags(name) {
			return bad(diag.CodePermissionRefused, "with without_tags it could put this project's tags on anyone's resource, and so take it over", "remove without_tags, so that it reaches only the project's own things")
		}
	}
	return action, true
}

// changesRules says whether an action of EventBridge may change a rule.
func changesRules(action string) bool {
	svc, name, _ := strings.Cut(strings.ToLower(action), ":")
	return svc == "events" && name != "putevents" && !reads.MatchString(name)
}

// reaches refuses a statement whose limits are known not to hold it.
func (c *checker) reaches(field string, s Statement) {
	services := map[string]bool{}
	for _, a := range s.Actions {
		services[service(a)] = true
	}
	if c.rules.access && !s.Untagged && slices.ContainsFunc(apiFamilies, func(f apiFamily) bool { return s.canDo(createStage, f.pattern()) }) {
		c.add(diag.CodePermissionRefused, field+".Action", field+".Action allows making a stage of an API: AWS does not hold a new stage to its API's tags, so it could be on another project's API", "list the other actions, or give a Resource that is not /apis/* or /restapis/*; make stages in the deployment")
	}
	if !s.Untagged && services["events"] && !(c.rules.access && !slices.ContainsFunc(s.Actions, changesRules)) {
		for _, r := range s.Resources {
			if r == "*" || splitARN(r)[2] == "events" && !named(r) {
				c.add(diag.CodePermissionRefused, field+".Resource", fmt.Sprintf("%s has the resource %s: an EventBridge resource must have this environment's names, as a rule without tags could be changed whoever owns it, and a rule could be added to someone else's event bus", field, r), `write "arn:aws:events:*:*:rule/${prefix}-*"; for a rule on an event bus that is not this project's, use without_tags`)
			}
		}
	}
	// The names must hold it: with a wildcard as the region or account they do not.
	if s.Untagged && s.Limit() != Names {
		const hint = `give every resource this environment's names, with the region and account in the ARN, as in "arn:aws:ssm:${region}:${account}:parameter/${prefix}/*"; or remove without_tags`
		for _, a := range s.Actions {
			if has(changesWithTags, a) {
				c.add(diag.CodePermissionRefused, field+".Action", fmt.Sprintf("%s has %s, which takes tags in its request, with without_tags and a resource that does not have this environment's names: it could put this project's tags on something that is not the project's, and so take it over", field, a), hint)
			}
			if !c.rules.access && has(opensData, a) {
				c.add(diag.CodePermissionRefused, field+".Action", fmt.Sprintf("%s has %s, which gives a way into the data of a service, with without_tags and a resource that does not have this environment's names: it could be another project's data", field, a), hint)
			}
		}
	}
	// API Gateway has no action of its own for tags: they are changed with these.
	if _, opens := s.opens(); s.Untagged && services["apigateway"] && (!opens || c.rules.access) {
		hint := "remove without_tags, so that it reaches only the project's own things"
		if !c.rules.access {
			hint += "; only opening stages may have it"
		}
		for _, a := range s.Actions {
			if slices.ContainsFunc([]string{"apigateway:POST", "apigateway:PUT", "apigateway:PATCH"}, func(m string) bool { return strings.EqualFold(a, m) }) && (c.rules.access || !slices.ContainsFunc(s.Resources, stagePath.MatchString)) {
				c.add(diag.CodePermissionRefused, field+".Action", fmt.Sprintf("%s has %s with without_tags, which could put this project's tags on anyone's API, and so take it over", field, a), hint)
			}
		}
	}
}
