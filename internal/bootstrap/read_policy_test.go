package bootstrap

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

// These tests hold both deploy roles to R2: neither reads what is stored in the
// account, whatever else would allow it, and both read what a deployment needs (DD-34).

var (
	ownTags = keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}
	// otherTags are a project's whose names begin acme-dev- too.
	otherTags = keys{"aws:ResourceTag/rdk:project": {"acme-dev"}, "aws:ResourceTag/rdk:environment": {"x"}}
	// theirBusKey is what AWS says of the key of a bus in the environment of the same name of another project (DD-91).
	theirBusKey = keys{"aws:ResourceTag/rdk:project": {"billing"}, "aws:ResourceTag/rdk:environment": {"dev"}, "kms:EncryptionContext:aws:events:event-busv2:arn": {"arn:aws:events:us-east-1:111111111111:event-busv2/billing-dev-events/a1"}}
	viaLambda   = keys{"kms:ViaService": {"lambda.us-east-1.amazonaws.com"}}
)

const acct = ":us-east-1:111111111111:"

// readRefused is what neither role may do, though something allows everything. A
// resource policy that lets in the whole account is no different: a denial wins.
func readRefused() []policyCase {
	const (
		object   = "s3:GetObject s3:GetObjectVersion s3:GetObjectAttributes s3:GetObjectTagging s3:GetObjectTorrent"
		rows     = "dynamodb:BatchGetItem dynamodb:GetItem dynamodb:PartiQLSelect dynamodb:Query dynamodb:Scan dynamodb:ReadDataForReplication dynamodb:SearchVectors dynamodb:ConditionCheckItem"
		events   = "logs:FilterLogEvents logs:GetLogEvents logs:GetLogObject logs:GetLogRecord logs:GetQueryResults logs:StartLiveTail logs:StartQuery logs:Unmask logs:GetLookupTable logs:ListAnomalies"
		vectors  = "s3vectors:GetVectors s3vectors:ListVectors s3vectors:QueryVectors"
		oneParam = "ssm:GetParameter ssm:GetParameterHistory ssm:GetParameters ssm:GetParametersByPath"
		users    = "cognito-idp:AdminGetUser cognito-idp:AdminGetDevice cognito-idp:AdminListDevices cognito-idp:AdminListGroupsForUser cognito-idp:AdminListUserAuthEvents cognito-idp:ListUserSessions cognito-idp:ListUsers cognito-idp:ListUsersInGroup"
	)
	return []policyCase{
		{"an object of its own", false, object, bucketARN + "acme-dev-photos/a/b", ownTags},
		{"another project's object", false, object, bucketARN + "payroll/a", nil},
		{"another environment's state", false, object, stateARN + "/acme/prod/terraform.tfstate", nil},
		{"another project's state", false, object, stateARN + "/other/dev/terraform.tfstate", nil},
		{"a state whose project's name begins the same", false, object, stateARN + "/acme/dev-x/terraform.tfstate", nil},
		// The apply role may look for one there, which init does.
		{"beside the state outside every project", false, object, stateARN + "/terraform.tfstate.backup", nil},
		{"a key beside its state", false, object, stateARN + "/acme/dev/terraform.tfstate.backup", nil},
		{"objects by other ways", false, "s3:GetDataAccess s3:GetIncompleteUpload s3express:CreateSession s3tables:GetTableData s3-object-lambda:GetObject s3-outposts:GetObject glacier:GetJobOutput", "*", ownTags},
		{"rows", false, rows, "arn:aws:dynamodb" + acct + "table/acme-dev-x", ownTags},
		{"another project's rows", false, rows, "arn:aws:dynamodb" + acct + "table/payroll", nil},
		{"changes to rows", false, "dynamodb:GetRecords", "arn:aws:dynamodb" + acct + "table/acme-dev-x/stream/1", ownTags},
		{"records", false, "kinesis:GetRecords kinesis:SubscribeToShard kinesis:ReceiveQueueRecords kinesis:ReceiveDeadLetterQueueRecords", "arn:aws:kinesis" + acct + "stream/acme-dev-x", ownTags},
		{"archived mail", false, "ses:GetArchiveMessage ses:GetArchiveMessageContent ses:GetArchiveSearchResults", "arn:aws:ses" + acct + "mailmanager-archive/a", ownTags},
		{"messages", false, "sqs:ReceiveMessage", "arn:aws:sqs" + acct + "acme-dev-jobs", ownTags},
		{"its own log events", false, events, logARN + "/acme/dev/api:log-stream:x", ownTags},
		{"another project's log events", false, events, logARN + "/aws/lambda/payroll", nil},
		{"vectors", false, vectors, "arn:aws:s3vectors" + acct + "bucket/acme-dev-x/index/i", ownTags},
		{"secrets", false, "secretsmanager:GetSecretValue secretsmanager:BatchGetSecretValue", "arn:aws:secretsmanager" + acct + "secret:acme-dev-x", ownTags},
		{"its own parameters", false, oneParam, "arn:aws:ssm" + acct + "parameter/acme/dev/x", ownTags},
		{"another project's parameters", false, oneParam, "arn:aws:ssm" + acct + "parameter/payroll/x", nil},
		{"what is published in another environment", false, oneParam, publishedARN + "prod/acme/api/url", ownTags},
		{"another environment's path of it", false, "ssm:GetParametersByPath", publishedARN + "prod/acme", nil},
		{"the path of every environment", false, "ssm:GetParametersByPath", "arn:aws:ssm" + acct + "parameter/published", nil},
		{"an environment whose name begins the same", false, oneParam, publishedARN + "dev-x/acme/api/url", ownTags},
		{"the old values of what is published, and many at once", false, "ssm:GetParameterHistory ssm:GetParameters", publishedARN + "dev/acme/api/url", ownTags},
		{"users", false, users, "arn:aws:cognito-idp" + acct + "userpool/us-east-1_x", ownTags},
		{"the organisation's users", false, "identitystore:DescribeUser identitystore:ListUsers", "arn:aws:identitystore:::user/x", nil},
		{"a function's answer", false, "lambda:InvokeFunction lambda:InvokeFunctionUrl lambda:InvokeAsync", fnARN + "acme-dev-api", ownTags},
		{"what a function keeps between its steps", false, "lambda:GetDurableExecution lambda:GetDurableExecutionHistory lambda:GetDurableExecutionState lambda:GetDurableExecutionJob lambda:CheckpointDurableExecution", fnARN + "acme-dev-api:$LATEST/durable-execution/a/b", ownTags},
		{"documents", false, "es:ESHttpGet es:ESHttpPost", "arn:aws:es" + acct + "domain/acme-dev-x/_search", ownTags},
		{"an API's answer", false, "execute-api:Invoke", "arn:aws:execute-api" + acct + "abc/live/GET/x", nil},
		{"another role, though it trusts this one", false, "sts:AssumeRole", ownRole + "acme-dev-api", ownTags},
		{"another account's role", false, "sts:AssumeRole", "arn:aws:iam::222222222222:role/x", nil},
		{"a role with nearly the name of one that reaches a zone", false, "sts:AssumeRole", zoneReader + "s", nil},
		{"the same role of another account", false, "sts:AssumeRole", "arn:aws:iam::333333333333:role/dns-write", nil},
		{"what it decrypts itself", false, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", nil},
		{"an encrypted parameter", false, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", keys{"kms:ViaService": {"ssm.us-east-1.amazonaws.com"}}},
		{"one elsewhere", false, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", keys{"kms:ViaService": {"ssm.eu-west-1.amazonaws.com"}}},
		{"a secret", false, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", keys{"kms:ViaService": {"secretsmanager.us-east-1.amazonaws.com"}}},
	}
}

// readCalls is what the policy must allow by itself, and what it must not. The calls
// that it must are the ones the provider makes for rdk's kinds (6.75.0), from its source
// and from CloudTrail; and the pipeline's own.
func readCalls() []policyCase {
	const (
		role  = "iam:GetRole iam:GetRolePolicy iam:ListRolePolicies iam:ListAttachedRolePolicies iam:ListInstanceProfilesForRole"
		fn    = "lambda:GetFunction lambda:GetFunctionCodeSigningConfig lambda:GetFunctionConfiguration lambda:GetPolicy lambda:ListVersionsByFunction lambda:ListTags"
		group = "logs:ListTagsForResource logs:DescribeSubscriptionFilters logs:DescribeMetricFilters"
		// HeadBucket is s3:ListBucket.
		bucket = "s3:ListBucket s3:GetBucketPolicy s3:GetBucketAcl s3:GetBucketCORS s3:GetBucketWebsite s3:GetBucketVersioning s3:GetBucketRequestPayment " +
			"s3:GetBucketLogging s3:GetBucketTagging s3:GetBucketPublicAccessBlock s3:GetBucketAbac s3:GetBucketObjectLockConfiguration " +
			"s3:GetAccelerateConfiguration s3:GetEncryptionConfiguration s3:GetLifecycleConfiguration s3:GetReplicationConfiguration s3:ListTagsForResource"
		table = "dynamodb:DescribeTable dynamodb:DescribeContinuousBackups dynamodb:DescribeTimeToLive dynamodb:ListTagsOfResource"
	)
	var out []policyCase
	for _, own := range []struct{ name, actions, arn, other string }{
		{"role", role, ownRole + "acme-dev-api", ownRole + "payroll"},
		{"function", fn, fnARN + "acme-dev-api", fnARN + "payroll"},
		{"log group", group, logARN + "/acme/dev/api", logARN + "/aws/lambda/payroll"},
		{"bucket", bucket, bucketARN + "acme-dev-photos-111111111111-us-east-1-an", bucketARN + "payroll"},
		{"table", table, tableARN + "acme-dev-main", tableARN + "payroll"},
		{"alarm", "cloudwatch:DescribeAlarms cloudwatch:ListTagsForResource", alarmARN + "acme-dev-api-errors", alarmARN + "payroll"},
		{"dashboard", "cloudwatch:GetDashboard", dashboardARN + "acme-dev-health", dashboardARN + "payroll"},
		{"vector bucket", "s3vectors:GetVectorBucket s3vectors:ListTagsForResource", vectorARN + "acme-dev-search", vectorARN + "payroll"},
		{"queue", "sqs:GetQueueAttributes sqs:ListQueueTags", queueARN + "acme-dev-jobs", queueARN + "payroll"},
		{"event bus", "events:DescribeEventBus events:GetResourcePolicy events:ListTagsForResource", busARN + "acme-dev-events/a1", busARN + "payroll/a1"},
		{"subscriber of a bus", "events:DescribeSubscriber events:ListTagsForResource", subscriberARN + "acme-dev-reviews-events/b2", subscriberARN + "payroll/b2"},
		{"group of schedules", "scheduler:GetScheduleGroup scheduler:ListTagsForResource", scheduleGroupARN + "acme-dev-sweep", scheduleGroupARN + "payroll"},
		{"schedule", "scheduler:GetSchedule", scheduleARN + "acme-dev-sweep/acme-dev-sweep-jobs", scheduleARN + "default/acme-dev-sweep-jobs"},
		{"step function", "states:DescribeStateMachine states:ListStateMachineVersions states:ListTagsForResource", machineARN + "acme-dev-close-account", machineARN + "payroll"},
		{"secret", "secretsmanager:DescribeSecret secretsmanager:GetResourcePolicy", secretARN + "acme-dev-push-key-AbCdEf", secretARN + "payroll-AbCdEf"},
		{"function of a CDN", "cloudfront:DescribeFunction cloudfront:GetFunction cloudfront:ListTagsForResource", edgeARN + "acme-dev-site", edgeARN + "payroll"},
		{"firewall", "wafv2:GetWebACL wafv2:ListTagsForResource", wallARN + "acme-dev-site/0f", wallARN + "payroll/0f"},
	} {
		out = append(out,
			policyCase{"its " + own.name, true, own.actions, own.arn, ownTags},
			policyCase{"a " + own.name + " whose tags do not count yet", true, own.actions, own.arn, nil},
			policyCase{"a " + own.name + " that is gone", true, own.actions, gone(own.arn), nil},
			policyCase{"a " + own.name + " with another name, that is gone", false, own.actions, gone(own.other), nil},
			policyCase{"another project's " + own.name + " whose name fits", false, own.actions, own.arn, otherTags},
			policyCase{"another environment's " + own.name + " whose name fits", false, own.actions, own.arn, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
			policyCase{"a " + own.name + " with another name", false, own.actions, own.other, nil},
			policyCase{"a " + own.name + " with another name, by its tags alone", false, own.actions, own.other, ownTags})
	}
	const (
		live    = "appsync:GetApi appsync:ListTagsForResource"
		profile = "bedrock:GetInferenceProfile bedrock:ListTagsForResource"
		pool    = "cognito-idp:DescribeUserPool cognito-idp:DescribeUserPoolClient cognito-idp:DescribeResourceServer " +
			"cognito-idp:DescribeManagedLoginBranding cognito-idp:DescribeManagedLoginBrandingByClient cognito-idp:GetUserPoolMfaConfig " +
			"cognito-idp:GetUserPoolSessionConfiguration cognito-idp:GetUserPoolClientSessionConfiguration cognito-idp:ListTagsForResource cognito-idp:ListUserPoolClients"
	)
	return append(out,
		policyCase{"its model's profile", true, profile, profileARN, ownTags},
		policyCase{"a profile that is gone", true, profile, profileARN, nil},
		policyCase{"another project's profile", false, profile, profileARN, otherTags},
		policyCase{"another environment's profile", false, profile, profileARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"AWS's own profile", false, profile, crossARN, nil},
		// A pool's client can have a secret, and a pool's ARN has only an id. So these ask
		// for both tags, and one that shows none is refused.
		policyCase{"its user pool", true, pool, poolARN, ownTags},
		policyCase{"a user pool with no tags", false, pool, poolARN, nil},
		policyCase{"a user pool with only the project tag", false, pool, poolARN, keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		policyCase{"a user pool with only the environment tag", false, pool, poolARN, keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		policyCase{"another project's user pool", false, pool, poolARN, otherTags},
		policyCase{"another environment's user pool", false, pool, poolARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"the secret of another service that logs people in", false, "cognito-idp:DescribeIdentityProvider cognito-idp:GetIdentityProviderByIdentifier", poolARN, ownTags},
		policyCase{"which user pools and addresses there are", true, "cognito-idp:ListUserPools cognito-idp:DescribeUserPoolDomain", "*", nil},
		policyCase{"a thing by Cloud Control, which reads it as this role", true, "cloudformation:DescribeType cloudformation:GetResource cloudformation:GetResourceRequestStatus", "*", nil},
		policyCase{"what others asked of Cloud Control", false, "cloudformation:ListResourceRequests cloudformation:ListResources cloudformation:BatchDescribeTypeConfigurations", "*", nil},
		policyCase{"what gives a queue to its function", true, "lambda:GetEventSourceMapping lambda:ListTags", feedARN, ownTags},
		policyCase{"one of those that has no tags", true, "lambda:GetEventSourceMapping", feedARN, nil},
		// AWS checks a read of one that is gone on "*", and not on its ARN (measured, DD-44).
		policyCase{"one of those that is gone", true, "lambda:GetEventSourceMapping", noARN, nil},
		policyCase{"another project's", false, "lambda:GetEventSourceMapping lambda:ListTags", feedARN, otherTags},
		policyCase{"another environment's", false, "lambda:GetEventSourceMapping lambda:ListTags", feedARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		// Terraform asks for a CDN again until it is gone.
		policyCase{"its CDN", true, "cloudfront:GetDistribution cloudfront:ListTagsForResource", cdnARN, ownTags},
		policyCase{"a CDN with no tags, or that is gone", true, "cloudfront:GetDistribution cloudfront:ListTagsForResource", cdnARN, nil},
		policyCase{"another project's CDN", false, "cloudfront:GetDistribution cloudfront:ListTagsForResource", cdnARN, otherTags},
		policyCase{"another environment's CDN", false, "cloudfront:GetDistribution", cdnARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"how a CDN signs", true, "cloudfront:GetOriginAccessControl", accessARN, nil},
		policyCase{"how a CDN is paid for", true, "pricingplanmanager:GetSubscription", noARN, nil},
		policyCase{"what else CloudFront and its firewalls have", false, "cloudfront:ListDistributions cloudfront:GetPublicKey cloudfront:GetRealtimeLogConfig wafv2:ListWebACLs wafv2:GetIPSet wafv2:GetSampledRequests pricingplanmanager:ListSubscriptions", "*", nil},
		policyCase{"what else EventBridge has", false, "events:ListEventBuses events:ListSubscribers events:ListEventSources events:DescribeEventSource events:ListRules events:DescribeReplay", busARN + "acme-dev-events/a1", ownTags},
		policyCase{"its encryption key", true, "kms:DescribeKey kms:GetKeyPolicy kms:GetKeyRotationStatus kms:ListResourceTags", keyARN + "k", ownTags},
		policyCase{"an encryption key whose tags do not count yet", true, "kms:DescribeKey kms:GetKeyPolicy kms:GetKeyRotationStatus kms:ListResourceTags", keyARN + "k", nil},
		policyCase{"another project's encryption key", false, "kms:DescribeKey kms:GetKeyPolicy kms:GetKeyRotationStatus kms:ListResourceTags", keyARN + "k", otherTags},
		policyCase{"another environment's encryption key", false, "kms:DescribeKey", keyARN + "k", keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"which names of keys there are", true, "kms:ListAliases", noARN, nil},
		policyCase{"what else there is of keys", false, "kms:ListKeys kms:ListGrants kms:ListRetirableGrants kms:GetPublicKey kms:GetParametersForImport kms:ListKeyRotations", keyARN + "k", ownTags},
		policyCase{"what else there is of schedules", false, "scheduler:ListSchedules scheduler:ListScheduleGroups", "*", nil},
		policyCase{"whether the steps of a step function are right", true, "states:ValidateStateMachineDefinition", noARN, nil},
		// What a job was given, and what came of its steps, is content.
		policyCase{"the jobs of its step functions", false, jobs, machineARN + "acme-dev-close-account", ownTags},
		policyCase{"one of those jobs", false, jobs, jobARN + "acme-dev-close-account:a1", ownTags},
		policyCase{"what else there is of step functions", false, "states:ListStateMachines states:ListActivities states:DescribeActivity states:DescribeStateMachineAlias", machineARN + "acme-dev-close-account", ownTags},
		// A zone (DD-55). AWS cannot limit reading one to some of its names.
		policyCase{"its zone", true, "route53:GetHostedZone route53:ListResourceRecordSets", zoneID, nil},
		policyCase{"another zone", false, "route53:GetHostedZone route53:ListResourceRecordSets", "arn:aws:route53:::hostedzone/ZOTHER", nil},
		policyCase{"whether a change is done", true, "route53:GetChange", changeID, nil},
		policyCase{"what else Route 53 has", false, "route53:ListHostedZones route53:ListHostedZonesByName route53:ListTagsForResource route53:GetHealthCheck route53:GetDNSSEC route53:ListQueryLoggingConfigs", zoneID, nil},
		policyCase{"its certificate", true, "acm:DescribeCertificate acm:ListTagsForCertificate", certARN, ownTags},
		policyCase{"a certificate whose tags do not count yet, or that is gone", true, "acm:DescribeCertificate acm:ListTagsForCertificate", certARN, nil},
		policyCase{"another project's certificate", false, "acm:DescribeCertificate acm:ListTagsForCertificate", certARN, otherTags},
		policyCase{"another environment's certificate", false, "acm:DescribeCertificate acm:ListTagsForCertificate", certARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"what else there is of certificates", false, "acm:GetCertificate acm:ListCertificates acm:ExportCertificate acm:SearchCertificates", certARN, ownTags},
		policyCase{"its live updates", true, live, liveARN, ownTags},
		policyCase{"those with no tags, or that are gone", true, live, liveARN, nil},
		policyCase{"another project's live updates", false, live, liveARN, otherTags},
		policyCase{"another environment's live updates", false, live, liveARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"a namespace of its own", true, "appsync:GetChannelNamespace appsync:ListTagsForResource", namespaceARN + "acme-dev-changes", ownTags},
		policyCase{"another project's namespace", false, "appsync:GetChannelNamespace appsync:ListTagsForResource", namespaceARN + "acme-dev-x-changes", otherTags},
		// A data source has no tags.
		policyCase{"what asks its function", true, "appsync:GetDataSource", sourceARN + "acme_dev_changes", nil},
		policyCase{"what asks another project's function", false, "appsync:GetDataSource", sourceARN + "payroll_dev_changes", nil},
		policyCase{"what else AppSync has", false, "appsync:ListApiKeys appsync:ListApis appsync:ListChannelNamespaces appsync:ListDataSources appsync:GetGraphqlApi appsync:GetGraphqlApiEnvironmentVariables appsync:GetDomainName", liveARN, ownTags},
		policyCase{"its API", true, "apigateway:GET", apiARN, ownTags},
		policyCase{"what is in its API", true, "apigateway:GET", apiARN + "/stages/$default", ownTags},
		policyCase{"an API that is gone", true, "apigateway:GET", apiARN, nil},
		policyCase{"another project's API", false, "apigateway:GET", apiARN + "/routes", otherTags},
		policyCase{"another environment's API", false, "apigateway:GET", apiARN, keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		policyCase{"the list of APIs", false, "apigateway:GET", apisARN, nil},
		policyCase{"its API's name, and what that leads to", true, "apigateway:GET", apiNamesARN + "/api.example.com/apimappings/abc", ownTags},
		policyCase{"a name that is gone", true, "apigateway:GET", apiNamesARN + "/api.example.com", nil},
		policyCase{"another project's name", false, "apigateway:GET", apiNamesARN + "/api.example.com", otherTags},
		policyCase{"the list of names", false, "apigateway:GET", apiNamesARN, nil},
		policyCase{"the keys of APIs", false, "apigateway:GET", "arn:aws:apigateway:us-east-1::/apikeys/abc", nil},
		policyCase{"other things in Bedrock", false, "bedrock:GetModelInvocationLoggingConfiguration bedrock:ListInferenceProfiles bedrock:GetGuardrail", "*", ownTags},
		policyCase{"a role in another path", false, role, roleARN + "teams/acme-dev-api", nil},
		policyCase{"another project's role with no path, whose name fits", false, role, roleARN + "acme-dev-api", otherTags},
		policyCase{"an address of its own", true, "ssm:GetParameter ssm:ListTagsForResource", publishedARN + "dev/acme/api/url", ownTags},
		policyCase{"one that is gone", true, "ssm:GetParameter ssm:ListTagsForResource", publishedARN + "dev/acme/api/url", nil},
		policyCase{"another project's address", true, "ssm:GetParameter", publishedARN + "dev/payroll/api/url", otherTags},
		// AWS checks a look in a path by the path that the call gives, without a last slash.
		policyCase{"all that another project publishes", true, "ssm:GetParametersByPath", publishedARN + "dev/payroll", nil},
		policyCase{"the tags of another project's address", false, "ssm:ListTagsForResource", publishedARN + "dev/payroll/api/url", nil},
		policyCase{"which parameters there are", true, "ssm:DescribeParameters", "arn:aws:ssm" + acct + "*", nil},
		policyCase{"looking for log groups", true, "logs:DescribeLogGroups", logARN + "x", nil},
		policyCase{"checking a policy", true, "access-analyzer:ValidatePolicy", "*", nil},
		policyCase{"its own stack", true, "cloudformation:DescribeStacks", stackARN + "acme-dev-rdk-bootstrap/6f0d", nil},
		policyCase{"its own stack, by its name", true, "cloudformation:DescribeStacks", stackARN + "acme-dev-rdk-bootstrap/*", nil},
		policyCase{"another stack", false, "cloudformation:DescribeStacks cloudformation:GetTemplate", stackARN + "acme-dev-rdk-bootstrap-2/6f0d", nil},
		policyCase{"the state bucket's profile", true, "s3:GetBucketTagging", stateARN, nil},
		// Whether anyone gets the alarms, but not who.
		policyCase{"the topic for alarms, in another account", true, "sns:GetTopicAttributes", onCallARN, nil},
		policyCase{"who gets the alarms", false, "sns:ListSubscriptions sns:ListSubscriptionsByTopic sns:GetSubscriptionAttributes sns:ListTopics", onCallARN, nil},
		policyCase{"another topic", false, "sns:GetTopicAttributes", onCallARN + "-2", ownTags},
		policyCase{"the topic that rdk made before", false, "sns:GetTopicAttributes", topicARN + "rdk-alarms", ownTags},
		policyCase{"the topic of another region", false, "sns:GetTopicAttributes", "arn:aws:sns:eu-west-1:222222222222:on-call", nil},
		policyCase{"a topic of that name in this account", false, "sns:GetTopicAttributes", topicARN + "on-call", nil},
		policyCase{"other things in CloudWatch", false, "cloudwatch:DescribeAlarmHistory cloudwatch:DescribeAlarmsForMetric cloudwatch:GetMetricData cloudwatch:GetMetricStatistics cloudwatch:ListMetrics", alarmARN + "acme-dev-api-errors", ownTags},
		// The names alone hold these, as rdk's have no tags.
		policyCase{"another project's dashboard", false, "cloudwatch:GetDashboard", dashboardARN + "payroll-dev-health", nil},
		policyCase{"another environment's dashboard", false, "cloudwatch:GetDashboard", dashboardARN + "acme-prod-health", nil},
		policyCase{"which dashboards there are", false, "cloudwatch:ListDashboards", noARN, nil},
		policyCase{"the tracing layer", true, "lambda:GetLayerVersion", "arn:aws:lambda:ap-southeast-2:901920570463:layer:aws-otel-collector-arm64-ver-0-156-0:4", nil},
		policyCase{"another layer", false, "lambda:GetLayerVersion", "arn:aws:lambda" + acct + "layer:payroll:1", nil},
		policyCase{"what other services have", false, "ec2:DescribeInstances sqs:GetQueueAttributes kinesis:DescribeStream ssm:DescribeDocument", "*", ownTags})
}

// The two roles, each with a policy that allows everything, as a mistake or a
// resource's own policy could.
func TestNeitherDeployRoleReadsData(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		statements := append(roleStatements(t, rolesDoc(t), role, f), map[string]any{"Effect": "Allow", "Action": []any{"*"}, "Resource": "*"})
		for _, c := range readRefused() {
			for _, r := range c.requests() {
				if _, deny := verdict(t, statements, r); !deny {
					t.Errorf("%s: %s: %s on %s is not denied", role, c.name, r.action, r.resource)
				}
			}
		}
		// What must not be denied, as a deployment does it.
		for _, c := range append(readCalls(),
			policyCase{"a function's settings, which Lambda decrypts", true, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", viaLambda},
			policyCase{"what a service decrypts to make a thing with a key of its own", true, "kms:Decrypt", "arn:aws:kms" + acct + "key/k", keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}}},
			policyCase{"its state", true, "s3:GetObject", stateARN + "/acme/dev/terraform.tfstate", nil},
			policyCase{"its state's lock", true, "s3:GetObject", stateARN + "/acme/dev/terraform.tfstate.tflock", nil},
		) {
			for _, r := range c.requests() {
				if _, deny := verdict(t, statements, r); c.allowed && deny {
					t.Errorf("%s: %s: %s on %s is denied", role, c.name, r.action, r.resource)
				}
			}
		}
	}
}

// viaKMS is a use of a key with these tags through a service.
func viaKMS(service string, tags keys) keys {
	return merge(tags, keys{"kms:ViaService": {service}})
}

// What both roles can read, by what the template gives them and nothing else.
func TestBothDeployRolesReadWhatADeploymentNeeds(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		statements := roleStatements(t, rolesDoc(t), role, f)
		prefix := func(p string) keys { return keys{"s3:prefix": {p}} }
		for _, c := range append(readCalls(),
			policyCase{"its state", true, "s3:GetObject", stateARN + "/acme/dev/terraform.tfstate", nil},
			// init asks for it, and it is nobody's. A plan starts another way (plan.sh).
			policyCase{"the state outside every project", role == "ApplyRole", "s3:GetObject", stateARN + "/terraform.tfstate", nil},
			policyCase{"writing it", false, "s3:PutObject", stateARN + "/terraform.tfstate", nil},
			// Each role has its own way to a zone elsewhere, and not the other's.
			policyCase{"the role that reads a zone elsewhere", role == "PlanRole", "sts:AssumeRole", zoneReader, nil},
			policyCase{"the role that writes there", role == "ApplyRole", "sts:AssumeRole", zoneWriter, nil},
			policyCase{"what EventBridge decrypts to show a subscriber of a bus with a key", true, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", ownTags)},
			policyCase{"the same with another project's key", false, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", otherTags)},
			policyCase{"the same with a key that has no tags", false, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", nil)},
			policyCase{"the same in another Region", false, "kms:Decrypt", keyARN + "k", viaKMS("events.eu-west-1.amazonaws.com", ownTags)},
			policyCase{"the same with the key of another project's bus", true, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", theirBusKey)},
			policyCase{"that key through another service", false, "kms:Decrypt", keyARN + "k", viaKMS("sqs.us-east-1.amazonaws.com", theirBusKey)},
			policyCase{"another project's key for anything but a bus", false, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", keys{"aws:ResourceTag/rdk:project": {"billing"}, "aws:ResourceTag/rdk:environment": {"dev"}})},
			policyCase{"that key, used directly", false, "kms:Decrypt", keyARN + "k", theirBusKey},
			policyCase{"what DynamoDB decrypts with its key", role == "ApplyRole", "kms:Decrypt", keyARN + "k", viaKMS("dynamodb.us-east-1.amazonaws.com", ownTags)},
			policyCase{"what S3 or SQS decrypts with its key", false, "kms:Decrypt", keyARN + "k", viaKMS("s3.us-east-1.amazonaws.com", ownTags)},
			policyCase{"its key, used directly", false, "kms:Decrypt", keyARN + "k", ownTags},
			policyCase{"its workspaces", true, "s3:ListBucket", stateARN, prefix("acme/")},
			policyCase{"whether its state is there", true, "s3:ListBucket", stateARN, prefix("acme/dev/terraform.tfstate")},
			// Only what is merged can list the others' names (see State in roles.yaml).
			policyCase{"other projects' states", role == "ApplyRole", "s3:ListBucket", stateARN, prefix("")},
			policyCase{"a state that may not be there", role == "ApplyRole", "s3:ListBucket", stateARN, nil},
		) {
			for _, r := range c.requests() {
				if role == "ApplyRole" && !c.allowed && slices.Equal(r.key("aws:ResourceTag/rdk:environment"), []string{"dev"}) {
					continue // ChangeOwn's, which has cases of its own
				}
				if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
					t.Errorf("%s: %s: %s on %s: allowed %v, want %v", role, c.name, r.action, r.resource, !c.allowed, c.allowed)
				}
			}
		}
	}
}

// What both roles read beside ReadPolicy is written once, in SettingsPolicy, also when a definition
// opens a path. So both have to have that policy, and none of it may be anywhere else.
func TestBothRolesHaveSettingsPolicy(t *testing.T) {
	t.Parallel()
	for _, policy := range []perm.Policy{{}, policyOf(t, parameterGrant)} {
		text, err := RolesTemplate(policy)
		if err != nil {
			t.Fatal(err)
		}
		doc, f := parseYAML(t, string(text)), byDefault(t, "acme", "dev")
		settings := map[string]bool{}
		for _, s := range settingsStatements(t, doc, f) {
			settings[s["Sid"].(string)] = true
		}
		for _, sid := range []string{"ReadAlarms", "ReadWebsites", "ReadUntaggedParts", "ReadLiveUpdates", "ReadEvents", "ReadKeys", "ReadKeyNames", "ReadPublished", "ReadPublishedTags", "NeverReadUnpublished"} {
			if !settings[sid] {
				t.Errorf("SettingsPolicy has no %s", sid)
			}
		}
		for _, role := range []string{"PlanRole", "ApplyRole"} {
			if has := list(at(t, doc, "Resources."+role+".Properties.ManagedPolicyArns")); !slices.Contains(has, "SettingsPolicy") {
				t.Errorf("%s has the policies %v, and not SettingsPolicy", role, has)
			}
			times := map[string]int{}
			for _, s := range roleStatements(t, doc, role, f) {
				times[s["Sid"].(string)]++
			}
			for sid := range settings {
				if times[sid] != 1 {
					t.Errorf("%s has the statement %s %d times", role, sid, times[sid])
				}
			}
		}
	}
}

// Without a topic there is none to read, and the alarms are as before.
func TestWithoutATopicThereIsNoneToRead(t *testing.T) {
	t.Parallel()
	doc, f := rolesDoc(t), byDefault(t, "acme", "dev")
	f.topic = ""
	found := false
	for _, s := range settingsStatements(t, doc, f) {
		if s["Sid"] != "ReadAlarms" {
			continue
		}
		found = true
		if on := list(s["Resource"]); !slices.Equal(on, []string{dashboardARN + "acme-dev-*", alarmARN + "acme-dev-*"}) {
			t.Errorf("without a topic, the roles read %v", on)
		}
	}
	if !found {
		t.Error("there is no ReadAlarms")
	}
	if got := fmt.Sprint(at(t, doc, "Conditions.HasAlarmTopic")); got != "[[AlarmTopic ]]" {
		t.Errorf("there is a topic if %s", got)
	}
}

// This is written twice, in the plan role and in WebPolicy, as it has a list of the deployment's.
func TestBothRolesReadTheSameOfZones(t *testing.T) {
	t.Parallel()
	doc, f := rolesDoc(t), byDefault(t, "acme", "dev")
	reads := func(statements []map[string]any) []map[string]any {
		return slices.DeleteFunc(statements, func(s map[string]any) bool { return !strings.HasPrefix(s["Sid"].(string), "Read") })
	}
	plan, apply := reads(inlinePolicy(t, doc, "PlanRole", "domain-names", f)), reads(webStatements(t, doc, f))
	if len(plan) != 1 || !reflect.DeepEqual(plan, apply) {
		t.Errorf("the plan role has\n%v\nand the apply role\n%v", plan, apply)
	}
}

// A plan runs any branch's code, so nothing of a domain name is its to change, and the role
// that writes in a zone elsewhere is denied to it by name, whatever else allows that.
func TestThePlanRoleChangesNoName(t *testing.T) {
	t.Parallel()
	statements := roleStatements(t, rolesDoc(t), "PlanRole", byDefault(t, "acme", "dev"))
	made := merge(tags("RequestTag", "acme", "dev"), ownTags, keys{"acm:DomainNames": {ownName}, "acm:ValidationMethod": {"DNS"}, firstNameTag: {ownName}, "aws:CalledVia": {"cognito-idp.amazonaws.com"},
		recordNames: {ownName}, recordTypes: {"A"}})
	for _, c := range []policyCase{
		{actions: "route53:ChangeResourceRecordSets", on: zoneID, keys: made},
		{actions: "acm:RequestCertificate cloudfront:UpdateDistribution", on: noARN, keys: made},
		{actions: "acm:AddTagsToCertificate acm:RemoveTagsFromCertificate acm:DeleteCertificate", on: certARN, keys: made},
		{actions: "cloudfront:UpdateDistribution", on: cdnARN, keys: made},
	} {
		for _, r := range c.requests() {
			if allow, _ := verdict(t, statements, r); allow {
				t.Errorf("the plan role may %s", r.action)
			}
		}
	}
	for _, role := range []string{zoneWriter, ownRole + "acme-dev-api", "arn:aws:iam::222222222222:role/x"} {
		if _, deny := verdict(t, statements, request{action: "sts:AssumeRole", resource: role}); !deny {
			t.Errorf("the plan role is not denied the role %s", role)
		}
	}
	if _, deny := verdict(t, applyStatements(t, byDefault(t, "acme", "dev")), request{action: "sts:AssumeRole", resource: zoneReader}); !deny {
		t.Error("the apply role is not denied the role that only reads")
	}
}

// Without a name, the parameters hold what matches nothing, so the statements are there and
// allow nothing.
func TestWithoutNamesNothingIsAllowed(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	f.dns = names{}
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		statements := roleStatements(t, rolesDoc(t), role, f)
		for _, c := range []policyCase{
			{actions: "route53:GetHostedZone route53:ListResourceRecordSets", on: zoneID},
			{actions: "route53:ChangeResourceRecordSets", on: zoneID, keys: keys{recordNames: {ownName}, recordTypes: {"A"}}},
			{actions: "route53:ChangeResourceRecordSets", on: zoneID, keys: keys{recordNames: {"_0f." + ownName}, recordTypes: {"CNAME"}}},
			{actions: "acm:RequestCertificate", on: noARN, keys: merge(tags("RequestTag", "acme", "dev"), keys{"acm:DomainNames": {ownName}, "acm:ValidationMethod": {"DNS"}})},
			{actions: "cloudfront:UpdateDistribution", on: cdnARN, keys: keys{firstNameTag: {noName}, "aws:CalledVia": {"cognito-idp.amazonaws.com"}}},
			{actions: "sts:AssumeRole", on: zoneReader}, {actions: "sts:AssumeRole", on: zoneWriter},
		} {
			for _, r := range c.requests() {
				if allow, deny := verdict(t, statements, r); allow && !deny {
					t.Errorf("%s may %s on %s", role, r.action, r.resource)
				}
			}
		}
		for _, arn := range []string{zoneReader, zoneWriter, ownRole + "acme-dev-api"} {
			if _, deny := verdict(t, statements, request{action: "sts:AssumeRole", resource: arn}); !deny {
				t.Errorf("%s is not denied the role %s", role, arn)
			}
		}
	}
	// The tag of the apply role is what turns off the part that has no ARN of its own.
	if got := at(t, rolesDoc(t), "Resources.ApplyRole.Properties.Tags.2"); !reflect.DeepEqual(got, map[string]any{"Key": "rdk:domain-name", "Value": []any{uint64(0), "CertificateNames"}}) {
		t.Errorf("the apply role's tag is %v", got)
	}
	for _, s := range webStatements(t, rolesDoc(t), f) {
		if s["Sid"] == "LetCognitoServeNames" && !reflect.DeepEqual(at(t, s, "Condition.StringNotEquals"), map[string]any{firstNameTag: noName}) {
			t.Errorf("it is on for %v", s["Condition"])
		}
	}
}

// The apply role may change what AppSync asks a function through, and the plan role only read it. So each
// has a statement of its own, in DeployPolicy and in the plan role, on the same resource.
func TestBothRolesReadTheSameOfLiveSources(t *testing.T) {
	t.Parallel()
	doc, f := rolesDoc(t), byDefault(t, "acme", "dev")
	plan := inlinePolicy(t, doc, "PlanRole", "live-updates", f)
	apply := slices.DeleteFunc(deployStatements(t, doc, f), func(s map[string]any) bool { return !strings.HasSuffix(s["Sid"].(string), "LiveSources") })
	if len(plan) != 1 || len(apply) != 1 || !reflect.DeepEqual(plan[0]["Resource"], apply[0]["Resource"]) || !slices.Contains(actions(apply[0]), fmt.Sprint(plan[0]["Action"])) {
		t.Errorf("the plan role has\n%v\nand the apply role\n%v", plan, apply)
	}
}

// AppSync takes no dash in a data source's name, so the names there have _ for each.
func TestTheNamesOfDataSourcesFollowTheProject(t *testing.T) {
	t.Parallel()
	statements := applyStatements(t, byDefault(t, "my-shop", "pre-prod"))
	for name, want := range map[string]bool{"my_shop_pre_prod_changes": true, "my_shop_prod_changes": false, "my-shop-pre-prod-changes": false} {
		if allow, _ := verdict(t, statements, request{action: "appsync:UpdateDataSource", resource: sourceARN + name}); allow != want {
			t.Errorf("changing the data source %s: allowed %v, want %v", name, allow, want)
		}
	}
}

// Each action is there for a case, so that none is lost by accident.
func TestEveryActionOfTheReadPolicyIsTested(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	statements := append(readStatements(t, rolesDoc(t), f), inlinePolicy(t, rolesDoc(t), "PlanRole", "domain-names", f)...)
	statements = append(statements, inlinePolicy(t, rolesDoc(t), "PlanRole", "live-updates", f)...)
	statements = append(statements, inlinePolicy(t, rolesDoc(t), "PlanRole", "keys", f)...)
	refused := readRefused()
	calls := append(readCalls(), policyCase{"the role that reads a zone elsewhere", true, "sts:AssumeRole", zoneReader, nil},
		policyCase{"what EventBridge decrypts to show a subscriber of a bus with a key", true, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", ownTags)},
		policyCase{"the same with the key of another project's bus", true, "kms:Decrypt", keyARN + "k", viaKMS("events.us-east-1.amazonaws.com", theirBusKey)})
	everyActionMatters(t, statements, func() bool {
		return slices.ContainsFunc(refused, func(c policyCase) bool {
			return slices.ContainsFunc(c.requests(), func(r request) bool { _, deny := verdict(t, statements, r); return !deny })
		}) || slices.ContainsFunc(calls, func(c policyCase) bool {
			return slices.ContainsFunc(c.requests(), func(r request) bool {
				allow, deny := verdict(t, statements, r)
				return (allow && !deny) != c.allowed
			})
		})
	})
}

// The path is the naming policy's here too, and so is the policy's own name.
func TestTheReadPolicyFollowsTheNames(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	f.path, f.read, f.published, f.projectPublished = "/teams/blue/", "reads-of-dev", "/shared/dev/", "/shared/dev/of-acme/"
	statements := applyStatements(t, f)
	for arn, want := range map[string]bool{roleARN + "teams/blue/acme-dev-api": true, ownRole + "acme-dev-api": false, gone(ownRole + "acme-dev-api"): true} {
		if allow, _ := verdict(t, statements, request{action: "iam:GetRole", resource: arn}); allow != want {
			t.Errorf("reading %s: allowed %v, want %v", arn, allow, want)
		}
	}
	for path, want := range map[string]bool{"shared/dev/other/x": true, "published/dev/other/x": false} {
		if allow, deny := verdict(t, statements, request{action: "ssm:GetParameter", resource: "arn:aws:ssm" + acct + "parameter/" + path}); (allow && !deny) != want {
			t.Errorf("reading the address %s: allowed %v and denied %v, want %v", path, allow, deny, want)
		}
	}
	for path, want := range map[string]bool{"shared/dev/of-acme/x": true, "shared/dev/other/x": false, "published/dev/acme/x": false} {
		if allow, _ := verdict(t, statements, request{action: "ssm:PutParameter", resource: "arn:aws:ssm" + acct + "parameter/" + path, keys: ownTags}); allow != want {
			t.Errorf("writing the address %s: allowed %v, want %v", path, allow, want)
		}
	}
	change := request{action: "iam:CreatePolicyVersion", resource: policyARN + "reads-of-dev", keys: maps.Clone(ownTags)}
	if _, deny := verdict(t, statements, change); !deny {
		t.Error("a new version of the read policy is not denied")
	}
	if got := NamePrefix("acme", "dev", naming.Path); got != "/acme/dev/" {
		t.Errorf("log groups are under %s, and the policy reads /acme/dev/", got)
	}
}
