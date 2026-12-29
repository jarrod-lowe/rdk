package perm

import "slices"

// What rdk knows of single actions, from AWS's own list of them (its service
// authorization reference, December 2026). internal/bootstrap/testdata/read_actions.txt says
// how each was judged, and a test there compares it with this.

// contents are the reading actions that return what is stored, or something with which to
// get in, by service. Neither deploy role may do them once a definition names the
// service, as both can then do its other reads. A service that is not named needs no
// denial, unless its things can have a policy that lets a role in: those are in
// roles.yaml, with what every repository's roles could reach.
//
// Calling a model is here too, as calling a function is in roles.yaml: it stores nothing, but
// a deployment has no use for the answer, and each call costs money.
//
// It has no action that the provider makes to manage something. Such a one returns
// contents too at times (the secret of a Cognito client); the spec lists them.
var contents = map[string][]string{
	"acm":                  {"ExportCertificate", "GetAcmeExternalAccountBindingCredentials"},
	"amplify":              {"GetArtifactUrl"},
	"appsync":              {"GraphQL"},
	"athena":               {"GetQueryResult*", "GetSessionEndpoint"},
	"bedrock":              {"GetAgentMemory", "GetAnthropicMemor*", "GetAnthropicSession*", "GetDocumentContent", "GetInvocationStep", "InvokeModel*"},
	"bedrock-agentcore":    {"GetEvent", "GetMemoryRecord", "GetResourceApiKey", "GetResource*Token", "GetWorkloadAccessToken*", "ListEvents", "ListMemoryRecords"},
	"cassandra":            {"GetRecords"},
	"chime":                {"GetChannelMessage", "ListChannelMessages"},
	"cloudtrail":           {"GetEventDataStoreData", "GetQueryResults", "LookupEvents"},
	"cloudwatch":           {"GetProfileRecords", "GetRecords", "GetSpaceCredentials*", "GetSpaceDataAccess", "GetTelemetryQueryResults"},
	"codeartifact":         {"GetAuthorizationToken", "GetPackageVersionAsset", "ReadFromRepository"},
	"codecommit":           {"GetBlob", "GetFile"},
	"codeconnections":      {"Get*Token"},
	"codestar-connections": {"Get*Token"},
	"cognito-identity":     {"DescribeIdentity", "GetCredentialsForIdentity", "GetOpenIdToken*", "ListIdentities"},
	"cognito-idp":          {"Get*Token*"},
	"cognito-sync":         {"ListRecords"},
	"connect":              {"GetAttachedFile", "GetContactAttributes", "GetFederationToken", "ListRealtimeContactAnalysisSegments*"},
	"datazone":             {"GetDomainExecutionRoleCredentials", "GetEnvironmentCredentials"},
	"dax":                  {"BatchGetItem", "GetItem"},
	"ebs":                  {"GetSnapshotBlock"},
	"ec2":                  {"GetConsole*", "GetPasswordData"},
	"ec2messages":          {"GetMessages"},
	"ecr":                  {"GetAuthorizationToken"},
	"ecr-public":           {"GetAuthorizationToken"},
	"elasticmapreduce":     {"GetClusterSessionCredentials", "Get*PresignedURL", "GetSessionEndpoint"},
	"emr-containers":       {"GetManagedEndpointSessionCredentials"},
	"emr-serverless":       {"GetSessionEndpoint"},
	"gamelift":             {"GetComputeAccess", "GetComputeAuthToken"},
	"geo":                  {"*GetDevicePosition*", "ListDevicePositions"},
	"glue":                 {"BatchGetStageFiles", "GetDashboardUrl", "GetDataPreviewStatement", "GetEntityRecords", "GetSessionEndpoint", "GetStageFiles", "GetStatement", "GetSystemLogs*"},
	"inspector2":           {"BatchGetCodeSnippet"},
	"iot":                  {"GetRetainedMessage", "GetThingShadow"},
	"iotanalytics":         {"GetDatasetContent"},
	"iotsitewise":          {"*GetAssetPropertyValue*"},
	"ivs":                  {"*GetStreamKey"},
	"kinesisvideo":         {"GetClip", "GetMedia*", "Get*StreamingSessionURL"},
	"lakeformation":        {"GetDataAccess", "GetTableObjects", "GetTemporary*", "GetWorkUnitResults"},
	"lightsail":            {"GetInstanceAccessDetails", "GetRelationalDatabaseLogEvents", "GetRelationalDatabaseMasterUserPassword"},
	"macie2":               {"GetSensitiveDataOccurrences"},
	"mediastore":           {"GetObject"},
	"medical-imaging":      {"GetDICOMBulkdata", "GetDICOMInstance*", "GetDICOMSeries*", "GetImageFrame", "GetImageSetMetadata"},
	"mobiletargeting":      {"GetEndpoint", "GetInAppMessages", "GetUserEndpoints"},
	"omics":                {"GetReadSet", "GetReference"},
	"opensearch":           {"GetDirectQueryResult"},
	"profile":              {"BatchGetProfile", "GetProfileHistoryRecord", "ListProfileObjects"},
	"qbusiness":            {"GetDocumentContent", "GetMedia", "ListMessages"},
	"quicksight":           {"Get*EmbedUrl"},
	"rds":                  {"Download*"},
	"redshift":             {"GetClusterCredentials*", "GetIdentityCenterAuthToken"},
	"redshift-data":        {"GetStatementResult*"},
	"redshift-serverless":  {"GetCredentials", "GetIdentityCenterAuthToken"},
	"rum":                  {"GetAppMonitorData"},
	"sagemaker":            {"BatchGetRecord", "GetRecord"},
	"ses":                  {"*OfAddressList", "GetContact", "GetMessageInsights", "GetSuppressedDestination", "ListContacts", "ListSuppressedDestinations"},
	"sns":                  {"GetEndpointAttributes", "ListEndpoints*", "ListPhoneNumbersOptedOut"},
	"states":               {"DescribeExecution", "GetActivityTask", "GetExecutionHistory", "RevealSecrets"},
	"swf":                  {"GetWorkflowExecutionHistory"},
	"ssm":                  {"GetAccessToken", "GetAutomationExecution", "GetCommandInvocation", "ListCommandInvocations"},
	"textract":             {"GetDocument*", "GetExpenseAnalysis", "GetLendingAnalysis*"},
	"transcribe":           {"GetMedicalTranscriptionJob", "GetTranscriptionJob"},
	"wafv2":                {"GetSampledRequests"},
	"workdocs":             {"GetDocumentVersion"},
	"workmailmessageflow":  {"GetRawMessageContent"},
	"xray":                 {"BatchGetTrace*", "GetTraceSummaries", "ListRetrievedTraces"},
}

// otherReads are the actions that AWS calls reading, that a plan may need, and that do not
// begin as readVerbs do. Both roles get those that a statement allows. A plan cannot do any
// that is not here, as `permissions` themselves are for the apply role only.
var otherReads = []string{
	"acm:SearchCertificates",
	"appsync:EvaluateCode", "appsync:EvaluateMappingTemplate",
	"bedrock:ValidateFlowDefinition",
	"budgets:ViewBudget",
	"cloudfront:VerifyDnsConfiguration",
	"datapipeline:ValidatePipelineDefinition",
	"ds:CheckAlias", "ds:VerifyTrust",
	"ec2:SearchLocalGatewayRoutes", "ec2:SearchTransitGatewayMulticastGroups", "ec2:SearchTransitGatewayRoutes",
	"ecr:BatchCheckLayerAvailability", "ecr:ValidatePullThroughCacheRule",
	"elasticbeanstalk:CheckDNSAvailability", "elasticbeanstalk:ValidateConfigurationSettings",
	"elastictranscoder:ReadPipeline", "elastictranscoder:ReadPreset",
	"es:CompareDomainConfiguration",
	"events:TestEventPattern",
	"gamelift:ResolveAlias", "gamelift:ValidateMatchmakingRuleSet",
	"glue:CheckSchemaVersionValidity", "glue:QuerySchemaVersionMetadata", "glue:SearchTables",
	"iot:ValidateSecurityProfileBehaviors",
	"lakeformation:SearchDatabasesByLFTags", "lakeformation:SearchTablesByLFTags",
	"lightsail:IsVpcPeered",
	"logs:TestMetricFilter", "logs:TestTransformer",
	"observabilityadmin:ValidateTelemetryPipelineConfiguration",
	"osis:ValidatePipeline",
	"resource-groups:SearchResources",
	"route53domains:CheckDomainAvailability", "route53domains:CheckDomainTransferability",
	"sagemaker:BatchDescribeModelPackage",
	"schemas:SearchSchemas",
	"sdb:DomainMetadata",
	"servicecatalog:SearchProducts", "servicecatalog:SearchProductsAsAdmin", "servicecatalog:SearchProvisionedProducts",
	"servicediscovery:DiscoverInstances",
	"states:ValidateStateMachineDefinition",
	"wafv2:CheckCapacity", "wafv2:ValidateNetworkSecurityManagerRuleConfiguration", "wafv2:ValidateNetworkSecurityManagerWebACLConfiguration",
}

// ssmReads are all that both roles may read of ssm when a statement names it. Its other
// reads return the output of commands, sessions and credentials. The value of a
// parameter needs an open path too.
var ssmReads = []string{"ssm:DescribeParameters", readParameter, "ssm:ListTagsForResource"}

// ssmSettings are more of its reads, of what a module can make in it. Both roles get only
// those that a statement writes out in full.
var ssmSettings = []string{
	"ssm:DescribeActivations", "ssm:DescribeAssociation", "ssm:DescribeDocument", "ssm:DescribeDocumentPermission",
	"ssm:DescribeMaintenanceWindows", "ssm:DescribeMaintenanceWindowTargets", "ssm:DescribeMaintenanceWindowTasks",
	"ssm:DescribePatchBaselines", "ssm:DescribePatchGroups", "ssm:GetDefaultPatchBaseline", "ssm:GetDocument",
	"ssm:GetMaintenanceWindow", "ssm:GetMaintenanceWindowTask", "ssm:GetPatchBaseline", "ssm:GetPatchBaselineForPatchGroup",
	"ssm:GetResourcePolicies", "ssm:GetServiceSetting", "ssm:ListAssociations", "ssm:ListDocuments", "ssm:ListResourceDataSync",
}

// Contents is what neither deploy role may do in a service, for the tests of the template.
func Contents(svc string) []string {
	var out []string
	for _, a := range contents[svc] {
		out = append(out, svc+":"+a)
	}
	return out
}

// CountContents is how many denials there are, so that a test can tell it saw them all.
func CountContents() int {
	n := 0
	for _, a := range contents {
		n += len(a)
	}
	return n
}

// OtherReads is every single action that Reads can give both roles, for the same tests.
func OtherReads() []string { return slices.Concat(otherReads, ssmReads, ssmSettings) }
