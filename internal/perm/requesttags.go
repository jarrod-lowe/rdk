package perm

// changesWithTags are actions that change a thing which may exist already, and take
// tags for it in the same request. The tags are not in the action's name, so
// changesTags does not find them. With neither the project's tags required nor its
// names on every resource, one of these could put the tags on anyone's thing, and so
// take it over. With the names it is allowed: a service that does not count the tags
// of a new thing leaves no other way to make one.
//
// The table is AWS's service reference of 2026-12-25, reduced to the actions that
//
//   - are marked IsWrite, and begin with Put, Update, Modify or Alter;
//   - have a condition key for tags in the request (aws:RequestTag, aws:TagKeys or a
//     service's own req-tag), on the action or on a resource of it;
//   - do not have tags in their name (changesTags); and
//   - are not of a service that is refused altogether, or of API Gateway, which has a
//     rule of its own (see reaches).
//
// Actions that only make a new thing (Create, Copy, Register and others) are not in
// it: their tags go on the new thing.
//
// Of these, codebuild:UpdateReportGroup was seen to replace the tags of someone's
// report group with nothing else allowed, and cognito-idp:UpdateUserPool to do so
// for a user pool when cognito-idp:TagResource is allowed too. Four that the
// reference would put here were tried in AWS and do not change the tags of a thing that
// exists, so they are left out: cloudwatch:PutMetricAlarm and events:PutRule ignore the
// tags, and ssm:PutParameter and logs:PutDeliverySource refuse the call. The rest
// were not tried.
var changesWithTags = actionNames(map[string]string{
	"apiportal":                  "PutDiscoveryConfiguration PutOrganizationDiscoveryConfiguration PutProductSharingPolicy",
	"aws-marketplace":            "PutDeploymentParameter",
	"bedrock":                    "PutResourcePolicy",
	"cassandra":                  "Alter AlterMultiRegionResource",
	"cleanrooms-ml":              "PutMLConfiguration UpdateConfiguredAudienceModel",
	"cloudwatch":                 "PutAlarmMuteRule PutCompositeAlarm PutDashboard PutInsightRule PutLogAlarm PutManagedInsightRules PutMetricDataQueryDefinition PutMetricStream",
	"codebuild":                  "UpdateFleet UpdateProject UpdateProjectVisibility UpdateReportGroup",
	"codepipeline":               "PutWebhook",
	"codestar-notifications":     "UpdateNotificationRule",
	"cognito-idp":                "UpdateUserPool",
	"config":                     "PutAggregationAuthorization PutConfigRule PutConfigurationAggregator PutConfigurationRecorder PutConnector PutServiceLinkedConfigurationRecorder PutStoredQuery PutThirdPartyServiceLinkedConfigurationRecorder",
	"cur":                        "PutReportDefinition",
	"fis":                        "UpdateExperimentTemplate",
	"fms":                        "PutAppsList PutPolicy PutProtocolsList PutResourceSet",
	"frauddetector":              "PutDetector PutEntityType PutEventType PutExternalModel PutLabel PutOutcome UpdateEventLabel UpdateModelVersion UpdateRuleVersion",
	"inspector2":                 "UpdateConnector UpdateFilter",
	"lex":                        "PutBot PutBotAlias",
	"lightsail":                  "PutAlarm",
	"logs":                       "PutDeliveryDestination PutDestination UpdateDeliveryConfiguration",
	"macie2":                     "UpdateClassificationJob UpdateFindingsFilter",
	"medialive":                  "UpdateChannelPlacementGroup UpdateCluster UpdateInputSecurityGroup UpdateNetwork UpdateNode UpdateNodeState UpdateSdiSource",
	"mediatailor":                "PutFunction PutPlaybackConfiguration",
	"mobiletargeting":            "UpdateCampaign UpdateEmailTemplate UpdateInAppTemplate UpdateJourney UpdateJourneyState UpdatePushTemplate UpdateSegment UpdateSmsTemplate UpdateVoiceTemplate",
	"networkmanager":             "UpdateDirectConnectGatewayAttachment UpdateVpcAttachment",
	"payment-cryptography":       "UpdateAlias",
	"polly":                      "PutLexicon",
	"profile":                    "PutDomainObjectType PutIntegration PutIntentDefinition PutProfileObjectType",
	"purchase-orders":            "ModifyPurchaseOrders UpdatePurchaseOrder",
	"q":                          "UpdatePlugin",
	"quicksight":                 "UpdateDataSet UpdateDataSetPermissions UpdateDataSource UpdateDataSourcePermissions UpdateOAuthClientApplication UpdateTopic UpdateTopicPermissions UpdateVPCConnection",
	"route53-recovery-readiness": "UpdateCell UpdateReadinessCheck UpdateRecoveryGroup UpdateResourceSet",
	"s3tables":                   "PutStorageLensConfiguration",
	"sagemaker":                  "UpdateMonitoringSchedule UpdateProject",
	"signer":                     "PutSigningProfile",
	"sqlworkbench":               "UpdateChart UpdateConnection UpdateNotebook UpdateNotebookCellContent UpdateNotebookCellLayout UpdateSavedQuery",
	"ssm-incidents":              "UpdateResponsePlan",
	"states":                     "UpdateStateMachine",
	"storagegateway":             "UpdateSnapshotSchedule",
	"synthetics":                 "UpdateCanary",
	"tnb":                        "UpdateSolNetworkInstance",
	"vpc-lattice":                "UpdateServiceNetworkVpcAssociation",
})
