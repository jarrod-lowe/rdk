package diag

// Every error code rdk can emit, in one flat vocabulary. Centralised rather
// than scattered per package so that uniqueness and documentation coverage are
// both testable — see codes_test.go and docs/errors.md.
const (
	CodeInvalidYAML         = "invalid-yaml"
	CodeEmptyFile           = "empty-file"
	CodeMissingKind         = "missing-kind"
	CodeKindNotString       = "kind-not-string"
	CodeEmptyKind           = "empty-kind"
	CodeUnknownKind         = "unknown-kind"
	CodeUnknownField        = "unknown-field"
	CodeMissingField        = "missing-field"
	CodeFieldNotString      = "field-not-string"
	CodeEmptyField          = "empty-field"
	CodeFieldNotIdentifier  = "field-not-identifier"
	CodeTemplateSyntax      = "template-syntax"
	CodeFieldNotInt         = "field-not-int"
	CodeFieldNotBool        = "field-not-bool"
	CodeIntOutOfRange       = "int-out-of-range"
	CodeBadTypeRef          = "bad-type-ref"
	CodeUnknownAWSType      = "unknown-aws-type"
	CodeMultiDocument       = "multi-document"
	CodeDuplicateName       = "duplicate-name"
	CodeConfigCardinality   = "config-cardinality"
	CodeDirInDefs           = "dir-in-defs"
	CodeWrongExtension      = "wrong-extension"
	CodeUnprocessableFile   = "unprocessable-file"
	CodeSetAside            = "set-aside"
	CodeEditorArtifact      = "editor-artifact"
	CodeIgnoredByGit        = "ignored-by-git"
	CodeMachineFile         = "machine-file"
	CodeReadDefsDir         = "read-defs-dir"
	CodeReadFile            = "read-file"
	CodeGitInit             = "git-init"
	CodeGitUnusable         = "git-unusable"
	CodeWriteManagedDir     = "write-managed-dir"
	CodePublishFailed       = "publish-failed"
	CodeScratchNotRemoved   = "scratch-not-removed"
	CodeScratchTarget       = "scratch-target"
	CodeStateInManagedDir   = "state-in-managed-dir"
	CodeUnsafePath          = "unsafe-path"
	CodeSeedNotAFile        = "seed-not-a-file"
	CodeSeedFailed          = "seed-failed"
	CodeInterrupted         = "interrupted"
	CodeApplyComplete       = "apply-complete"
	CodeInitComplete        = "init-complete"
	CodeVersion             = "version"
	CodeInternal            = "internal"
	CodeInvalidFlag         = "invalid-flag"
	CodeApplyLocked         = "apply-locked"
	CodeLockMismatch        = "lock-mismatch"
	CodeLockTarget          = "lock-target"
	CodeLockLost            = "lock-lost"
	CodeLockNotReleased     = "lock-not-released"
	CodeLockNotDurable      = "lock-not-durable"
	CodeLockHeld            = "lock-held"
	CodeUnlocked            = "unlocked"
	CodeOutputFailed        = "output-failed"
	CodeModulePathUnknown   = "module-path-unknown"
	CodeModuleIgnored       = "module-ignored"
	CodeGoModMissing        = "go-mod-missing"
	CodeGoModInvalid        = "go-mod-invalid"
	CodeGoModIncomplete     = "go-mod-incomplete"
	CodeStringTooLong       = "string-too-long"
	CodeBadLambdaName       = "bad-lambda-name"
	CodeOrphanedHandler     = "orphaned-handler"
	CodeHandlersUnreadable  = "handlers-unreadable"
	CodeHandlerOutdated     = "handler-outdated"
	CodeBadDeployTestsName  = "bad-deploy-tests-name"
	CodeOrphanedDeployTest  = "orphaned-deploy-tests"
	CodeDeployTestOutdated  = "deploy-tests-outdated"
	CodeOrphanedBrowserTest = "orphaned-browser-tests"

	CodeBadScheduledTestsName = "bad-scheduled-tests-name"
	CodeOrphanedScheduledTest = "orphaned-scheduled-tests"
	CodeScheduledTestOutdated = "scheduled-tests-outdated"
	CodeScheduledTestsWindow  = "scheduled-tests-window"
	CodeScheduledTestsLogin   = "scheduled-tests-login-off"

	CodeOrphanedTypeScript = "orphaned-typescript"

	CodeFieldNotInChoices           = "field-not-in-choices"
	CodeNotSupportedYet             = "not-supported-yet"
	CodeConnectionsNotAccepted      = "connections-not-accepted"
	CodeBadConnections              = "bad-connections"
	CodeConnectionEmpty             = "connection-empty"
	CodeConnectionMultiple          = "connection-multiple-entries"
	CodeConnectionSelf              = "connection-self"
	CodeConnectionTargetUnknown     = "connection-target-unknown"
	CodeConnectionTargetNoOffer     = "connection-target-no-offer"
	CodeConnectionTargetRefused     = "connection-target-refused"
	CodeConnectionMissing           = "connection-missing"
	CodeConnectionCapabilityMissing = "connection-capability-missing"
	CodeConnectionKeyCollision      = "connection-key-collision"
	CodeConnectionBadKey            = "connection-bad-key"
	CodeConnectionCallUnknown       = "connection-call-unknown"
	CodeConnectionCallsOverlap      = "connection-calls-overlap"
	CodeConnectionCallToken         = "connection-call-token"
	CodeConnectionWhereVariable     = "connection-where-variable"
	CodeConnectionCallOpen          = "connection-call-open"
	CodeConnectionCallSecurity      = "connection-call-security"
	CodeConnectionCallDiffers       = "connection-call-differs"
	CodeConnectionTestLoginUnknown  = "connection-test-login-unknown"
	CodeConnectionTestLoginMissing  = "connection-test-login-missing"
	CodeConnectionNoCalls           = "connection-no-calls"
	CodeConnectionAppUnknown        = "connection-app-unknown"
	CodeConnectionAppsRefused       = "connection-apps-refused"
	CodeConnectionIndexRefused      = "connection-index-refused"
	CodeLimitsNotAccepted           = "limits-not-accepted"
	CodeBadLimits                   = "bad-limits"
	CodeLimitSourceUnknown          = "limit-source-unknown"
	CodeLimitNotConnected           = "limit-not-connected"
	CodeLimitTargetCannotNarrow     = "limit-target-cannot-narrow"
	CodeLimitRowsNoTable            = "limit-rows-no-table"
	CodeLimitRowsNotReadable        = "limit-rows-not-readable"
	CodeLimitRowsWritable           = "limit-rows-writable"
	CodeLimitExceedsConnection      = "limit-exceeds-connection"
	CodeLimitLetsThrough            = "limit-lets-through"
	CodeLimitValueUnused            = "limit-value-unused"
	CodeLimitValueUndefined         = "limit-value-undefined"
	CodeLimitCallersMixed           = "limit-callers-mixed"
	CodeLimitInputMismatch          = "limit-input-mismatch"
	CodeLimitValueUnsafe            = "limit-value-unsafe"
	CodeLimitPolicyTooLarge         = "limit-policy-too-large"
	CodeLimitPolicyUnchecked        = "limit-policy-unchecked"
	CodeLimitNameClash              = "limit-name-clash"
	CodeLimitVariableRemoved        = "limit-variable-removed"
	CodeEnvironmentTooLarge         = "environment-too-large"
	CodeEnvironmentSizeUnchecked    = "environment-size-unchecked"
	CodeFieldBadFormat              = "field-bad-format"
	CodeModelSourceUnclear          = "model-source-unclear"
	CodeNumberNotString             = "number-not-string"
	CodeNoEnvironments              = "no-environments"
	CodeNameNotPossible             = "name-not-possible"
	CodeNameClash                   = "name-clash"
	CodeFieldNotObject              = "field-not-object"
	CodeFieldNotList                = "field-not-list"
	CodeFieldNeedsAnother           = "field-needs-another"
	CodeStatePrefixTooLong          = "state-prefix-too-long"
	CodeStatePrefixReserved         = "state-prefix-reserved"
	CodeReservedName                = "reserved-name"
	CodeProductionUnreviewed        = "production-unreviewed"
	CodeListDuplicate               = "list-duplicate"
	CodeListTooLong                 = "list-too-long"
	CodeOutsideFileCollision        = "outside-file-collision"
	CodeOutsideFileEdited           = "outside-file-edited"
	CodeOutsideFileStaleEdited      = "outside-file-stale-edited"
	CodeOutsideFileFailed           = "outside-file-failed"
	CodeOutsideFileWritten          = "outside-file-written"
	CodeOutsideFileRemoved          = "outside-file-removed"
	CodePipelineRemoved             = "pipeline-removed"
	CodeManifestUnreadable          = "manifest-unreadable"
	CodeManagedDirChanged           = "managed-dir-changed"
	CodeOlderRdk                    = "older-rdk"
	CodeRdkVersionChanged           = "rdk-version-changed"
	CodeProjectRenamed              = "project-renamed"
	CodeEnvironmentMoved            = "environment-moved"
	CodeMovesUnchecked              = "moves-unchecked"
	CodeSizeUnknown                 = "size-unknown"
	CodeSizeWithSetting             = "size-with-setting"
	CodeSizeIncomplete              = "size-incomplete"
	CodeSizeDuplicate               = "size-duplicate"
	CodeDefaultDuplicate            = "default-duplicate"
	CodePolicyTypeUnknown           = "policy-type-unknown"
	CodePolicyEntryUnknown          = "policy-entry-unknown"
	CodePolicyEntryIncomplete       = "policy-entry-incomplete"
	CodePolicyEntryUnused           = "policy-entry-unused"
	CodePolicyEntryDuplicate        = "policy-entry-duplicate"
	CodeFolderKeepsLonger           = "folder-keeps-longer"
	CodeGlacierRemovedEarly         = "glacier-removed-early"
	CodeLockWithoutVersions         = "lock-without-versions"
	CodeLockOutlastsRetention       = "lock-outlasts-retention"
	CodeTableAttributeTwice         = "table-attribute-twice"
	CodePoolAddress                 = "pool-address"
	CodePoolScopeUnknown            = "pool-scope-unknown"
	CodePoolTestLoginsPolicy        = "pool-test-logins-policy"
	CodePoolLoginOwnProject         = "pool-test-login-own-project"
	CodePoolLoginUnpublished        = "pool-test-login-unpublished"
	CodeTableNoCeiling              = "table-no-ceiling"
	CodeTableProvisioned            = "table-provisioned"
	CodeEnvironmentTypeUnknown      = "environment-type-unknown"
	CodeEnvironmentValueMissing     = "environment-value-missing"
	CodeResourceUnknown             = "resource-unknown"
	CodeEnvironmentUnknown          = "environment-unknown"
	CodeExplained                   = "explained"
	CodeAudited                     = "audited"

	CodeDeploymentPathBad            = "deployment-path-bad"
	CodeDeploymentPathCase           = "deployment-path-case"
	CodeDeploymentHostUnsupported    = "deployment-host-unsupported"
	CodeDeploymentRegionUnsupported  = "deployment-region-unsupported"
	CodeDeploymentAccountMissing     = "deployment-account-missing"
	CodeDeploymentAccountUnused      = "deployment-account-unused"
	CodeDeploymentAccountShared      = "deployment-account-shared"
	CodeDeploymentEnvironmentMissing = "deployment-environment-missing"
	CodeDeploymentEnvironmentUnknown = "deployment-environment-unknown"
	CodeDeploymentAlarmTopicRegion   = "deployment-alarm-topic-region"
	CodeDeploymentAlarmTopicMissing  = "deployment-alarm-topic-missing"
	CodeDeploymentZoneMissing        = "deployment-zone-missing"
	CodeDeploymentZoneUnknown        = "deployment-zone-unknown"
	CodeDeploymentZoneSettings       = "deployment-zone-settings"
	CodeDeploymentZoneRole           = "deployment-zone-role"
	CodeDeploymentZonePartition      = "deployment-zone-partition"
	CodeDeploymentZoneNone           = "deployment-zone-none"
	CodeDomainNameTwice              = "domain-name-twice"
	CodeDomainNameUnknown            = "domain-name-unknown"
	CodeDomainNameTooLong            = "domain-name-too-long"
	CodeDomainNamesTooMany           = "domain-names-too-many"
	CodeDeploymentMissingForOrigin   = "deployment-missing-for-origin"
	CodeDeploymentIDsMissing         = "deployment-ids-missing"
	CodeFieldMoved                   = "field-moved"

	CodeFieldNotScalar           = "field-not-scalar"
	CodeInputValueOrRef          = "input-value-or-ref"
	CodeInputNameReserved        = "input-name-reserved"
	CodeInputNameClash           = "input-name-clash"
	CodeReferenceSelf            = "reference-self"
	CodeReferenceResourceUnknown = "reference-resource-unknown"
	CodeReferenceOutputUnknown   = "reference-output-unknown"
	CodeReferenceKind            = "reference-kind"
	CodeModuleDirUnusable        = "module-dir-unusable"
	CodeModuleDirMissing         = "module-dir-missing"
	CodeModuleOutputMissing      = "module-output-missing"
	CodeModuleOutputsUnchecked   = "module-outputs-unchecked"
	CodeModuleCreated            = "module-created"
	CodeOrphanedModule           = "orphaned-module"
	CodeModulesUnreadable        = "modules-unreadable"

	CodeAddressTargetUnsupported = "address-target-unsupported"
	CodeAddressValues            = "address-values"
	CodeAddressValueName         = "address-value-name"
	CodeAddressDuplicate         = "address-duplicate"
	CodeAddressVariableClash     = "address-variable-clash"
	CodeExternalOwnProject       = "external-own-project"
	CodeExternalProjectDuplicate = "external-project-duplicate"
	CodeExternalAPIDuplicate     = "external-api-duplicate"

	CodeFetchedMissing      = "fetched-missing"
	CodeFetchedUnusable     = "fetched-unusable"
	CodeFetchedOtherVersion = "fetched-other-version"
	CodeFetchedEdited       = "fetched-edited"
	CodeFetchedUnwanted     = "fetched-unwanted"
	CodeFetchFailed         = "fetch-failed"
	CodeFetchNameUnknown    = "fetch-name-unknown"
	CodeFetchWrite          = "fetch-write"
	CodeFetchChanged        = "fetch-changed"
	CodeFetchOutdated       = "fetch-outdated"
	CodeFetchUnchecked      = "fetch-unchecked"
	CodeFetchedFile         = "fetched-file"
	CodeFetchedValue        = "fetched-value"
	CodeFetchComplete       = "fetch-complete"

	CodeAccessEmpty               = "access-empty"
	CodePermissionBadStatement    = "permission-bad-statement"
	CodePermissionBadResource     = "permission-bad-resource"
	CodePermissionBadPlaceholder  = "permission-bad-placeholder"
	CodePermissionBadCondition    = "permission-bad-condition"
	CodePermissionRefused         = "permission-refused"
	CodePermissionPartition       = "permission-partition"
	CodePermissionsTooLarge       = "permissions-too-large"
	CodePermissionServiceMismatch = "permission-service-mismatch"
	CodePermissionKeyMayBeMissing = "permission-key-may-be-missing"
	CodePermissionNoLimit         = "permission-no-limit"
	CodePermissionNameWrittenOut  = "permission-name-written-out"
	CodePermissionCognitoSecret   = "permission-cognito-secret"

	CodeAPIDocumentUnreadable = "api-document-unreadable"
	CodeAPISyntax             = "api-document-syntax"
	CodeAPIStructure          = "api-document-structure"
	CodeAPIReference          = "api-document-reference"
	CodeAPIExtension          = "api-document-extension"
	CodeAPIUnsupported        = "api-document-unsupported"
	CodeAPIName               = "api-document-name"
	CodeAPICallFunction       = "api-call-function"
	CodeAPICallOpen           = "api-call-open"
	CodeAPICallToken          = "api-call-token"
	CodeAPIOperation          = "api-call-operation"
	CodeAPIPathReserved       = "api-path-reserved"
	CodeAPIPathCanary         = "api-path-canary"
	CodeAPIPath               = "api-call-path"
	CodeAPIUserPoolUnknown    = "api-user-pool-unknown"
	CodeAPIScopeNoClient      = "api-scope-no-client"
	CodeAPIFunctionUnknown    = "api-function-unknown"
	CodeAPIFunctionShared     = "api-function-shared"
	CodeAPIFunctionTypes      = "api-function-types"
	CodeAPIFunctionTimeout    = "api-function-timeout"

	CodeFunctionCallersMixed  = "function-callers-mixed"
	CodeQueueFunctionsSeveral = "queue-functions-several"
	CodeQueueFunctionTypes    = "queue-function-types"
	CodeQueueMethodClash      = "queue-method-clash"
	CodeQueueSender           = "queue-sender"

	CodeSecretNameClash = "secret-name-clash"

	CodeLiveUpdatesName            = "live-updates-name"
	CodeLiveUpdatesChannel         = "live-updates-channel"
	CodeLiveUpdatesFunctionUnknown = "live-updates-function-unknown"
	CodeLiveUpdatesFunctionTypes   = "live-updates-function-types"
	CodeLiveUpdatesFunctionShared  = "live-updates-function-shared"

	CodeCDNBucket  = "cdn-bucket"
	CodeCDNStorage = "cdn-storage"

	CodeAppBucketShared  = "app-bucket-shared"
	CodeAppBucketWritten = "app-bucket-written"
	CodeAppBucketRemoves = "app-bucket-removes"
	CodeAppBucketKey     = "app-bucket-key"
	CodeAppAddress       = "app-address"
	CodeAppSampleMissing = "app-sample-missing"

	CodeCORSOrigin = "cors-origin"

	CodeAlarmTooSoon = "alarm-too-soon"
	CodeAlarmLimit   = "alarm-limit"

	CodeRolloutShares   = "rollout-shares"
	CodeRolloutTooLong  = "rollout-too-long"
	CodeRolloutTooShort = "rollout-too-short"
	CodeRolloutUntested = "rollout-untested"

	CodeDashboardSecond = "dashboard-second"
	CodeDashboardEmpty  = "dashboard-empty"

	CodeEventTestInvalid    = "event-test-invalid"
	CodeEventTestInRefine   = "event-test-in-refine"
	CodeEventCopyMissing    = "event-copy-missing"
	CodeEventReshapeInvalid = "event-reshape-invalid"
	CodeEventNameTaken      = "event-name-taken"
	CodeEventFilterTooLarge = "event-filter-too-large"
	CodeEventPoliciesDiffer = "event-policies-differ"
	CodeEventRelayTooLarge  = "event-relay-too-large"
	CodeEventWithoutFilter  = "event-without-filter"

	CodeScheduleWhen           = "schedule-when"
	CodeScheduleEvery          = "schedule-every"
	CodeScheduleTimeZone       = "schedule-time-zone"
	CodeScheduleTimeSkipped    = "schedule-time-skipped"
	CodeScheduleMessage        = "schedule-message"
	CodeScheduleFunctionTypes  = "schedule-function-types"
	CodeScheduleStartsFunction = "schedule-starts-function"
	CodeStepsUnreadable        = "steps-unreadable"
	CodeStepsSyntax            = "steps-syntax"
	CodeStepsStructure         = "steps-structure"
	CodeStepsFlow              = "steps-flow"
	CodeStepsFunction          = "steps-function"
	CodeStepsWait              = "steps-wait"
	CodeStepsNotYet            = "steps-not-yet"
	CodeStepsConnection        = "steps-connection"
	CodeStepsAction            = "steps-action"
	CodeStepsArgument          = "steps-argument"
	CodeStepsSecret            = "steps-secret"
	CodeStepsPermission        = "steps-permission"
	CodeStepsPermissionUnused  = "steps-permission-unused"
	CodeStepsRetry             = "steps-retry"
	CodeStepsRetryUnused       = "steps-retry-unused"
	CodeStepsUploadUnsure      = "steps-upload-unsure"
	CodeStepsFunctionTypes     = "steps-function-types"
	CodeStepsName              = "stepfunction-name"
	CodeEventUnknown           = "event-unknown"
	CodeEventFieldUnknown      = "event-field-unknown"
	CodeEventTwice             = "event-twice"
	CodeEventEntriesTooMany    = "event-entries-too-many"
	CodeEventEntryUnclear      = "event-entry-unclear"
	CodeStepsStarter           = "steps-starter"
	// Of a bus whose events other projects may have (DD-91). The level of the last one is for the project to choose.
	CodeSubscribeRole          = "subscribe-role"
	CodeSubscribeClassesDiffer = "subscribe-classifications-differ"
	CodeSubscribeTooLarge      = "subscribe-policy-too-large"
	CodeRoleEverywhere         = "role-in-every-environment"
	// Of data classifications (DD-78). The first eight are findings, whose level the project chooses.
	CodeNotClassified         = "not-classified"
	CodeNotAllowed            = "not-allowed"
	CodeUpgraded              = "upgraded"
	CodeOpenToEveryone        = "open-to-everyone"
	CodeOutsideRegions        = "outside-regions"
	CodeTLSTooOld             = "tls-too-old"
	CodeLogsKeptTooLong       = "logs-kept-too-long"
	CodeTracesKeptTooLong     = "traces-kept-too-long"
	CodeEncryptionTooWeak     = "encryption-too-weak"
	CodeNoSchema              = "no-schema"
	CodeFindingNoException    = "finding-no-exception"
	CodeUpgradeCircle         = "upgrade-circle"
	CodeUpgradeLoosens        = "upgrade-loosens"
	CodeUpgradeOtherSource    = "upgrade-other-source"
	CodeStatementLoweredFrom  = "statement-lowered-from"
	CodeStatementNoReason     = "statement-no-reason"
	CodeStatementUnused       = "statement-unused"
	CodeFindingLevelDuplicate = "finding-level-duplicate"
	CodeFindingLevelUnused    = "finding-level-unused"
	// What an encryption key may be used for (DD-84).
	CodeKeyNotAllowed             = "encryption-key-not-allowed"
	CodeKeyClassificationsTooLong = "encryption-key-classifications-too-long"
	// A key that a store names as its key and as an old one.
	CodeKeyOldAndCurrent = "encryption-key-old-and-current"
	// Of the schemas in schemas/ (DD-89).
	CodeSchemaInvalid      = "schema-invalid"
	CodeSchemaUnsupported  = "schema-unsupported"
	CodeSchemaName         = "schema-name"
	CodeSchemaFileIgnored  = "schema-file-ignored"
	CodeSchemaUnknown      = "schema-unknown"
	CodeSchemaAndType      = "schema-and-type"
	CodeSchemaNotTaken     = "schema-not-taken"
	CodeSchemaNotToldApart = "schema-not-told-apart"
	CodeSchemaMismatch     = "schema-mismatch"
	CodeSchemaCanBeNull    = "schema-can-be-null"
)

// all lists every code so the documentation coverage tests can check them.
// Unexported: nothing outside this package's own tests reads it, and an
// exported mutable slice would be shared state anyone could reorder.
var all = []string{
	CodeInvalidYAML, CodeEmptyFile, CodeMissingKind, CodeKindNotString,
	CodeEmptyKind, CodeUnknownKind, CodeUnknownField, CodeMissingField,
	CodeFieldNotString, CodeEmptyField, CodeFieldNotIdentifier, CodeTemplateSyntax, CodeFieldNotInt, CodeFieldNotBool, CodeIntOutOfRange, CodeBadTypeRef, CodeUnknownAWSType, CodeMultiDocument, CodeDuplicateName,
	CodeConfigCardinality, CodeDirInDefs, CodeWrongExtension,
	CodeUnprocessableFile, CodeSetAside, CodeEditorArtifact, CodeIgnoredByGit, CodeMachineFile,
	CodeReadDefsDir,
	CodeReadFile, CodeGitInit, CodeGitUnusable, CodeWriteManagedDir, CodePublishFailed,
	CodeScratchNotRemoved, CodeScratchTarget, CodeStateInManagedDir, CodeUnsafePath, CodeSeedNotAFile, CodeSeedFailed,
	CodeInterrupted,
	CodeApplyComplete, CodeInitComplete,
	CodeVersion, CodeInternal, CodeInvalidFlag,
	CodeApplyLocked, CodeLockMismatch, CodeLockTarget, CodeLockLost, CodeLockNotReleased, CodeLockNotDurable, CodeLockHeld, CodeUnlocked,
	CodeOutputFailed, CodeModulePathUnknown, CodeModuleIgnored,
	CodeGoModMissing, CodeGoModInvalid, CodeGoModIncomplete, CodeStringTooLong, CodeBadLambdaName,
	CodeOrphanedHandler, CodeHandlersUnreadable, CodeHandlerOutdated,
	CodeBadDeployTestsName, CodeOrphanedDeployTest, CodeDeployTestOutdated, CodeOrphanedTypeScript, CodeConnectionTargetRefused, CodeConnectionMissing, CodeOrphanedBrowserTest,
	CodeBadScheduledTestsName, CodeOrphanedScheduledTest, CodeScheduledTestOutdated, CodeScheduledTestsWindow, CodeScheduledTestsLogin,
	CodeFieldNotInChoices, CodeNotSupportedYet, CodeConnectionsNotAccepted, CodeBadConnections,
	CodeConnectionEmpty, CodeConnectionMultiple, CodeConnectionSelf,
	CodeConnectionTargetUnknown, CodeConnectionTargetNoOffer, CodeConnectionCapabilityMissing, CodeConnectionKeyCollision, CodeConnectionBadKey,
	CodeLimitsNotAccepted, CodeBadLimits, CodeLimitSourceUnknown, CodeLimitNotConnected, CodeLimitTargetCannotNarrow,
	CodeLimitRowsNoTable, CodeLimitRowsNotReadable, CodeLimitRowsWritable,
	CodeLimitExceedsConnection, CodeLimitLetsThrough, CodeLimitValueUnused, CodeLimitValueUndefined, CodeLimitCallersMixed, CodeLimitInputMismatch,
	CodeLimitValueUnsafe, CodeLimitPolicyTooLarge, CodeLimitPolicyUnchecked, CodeLimitNameClash, CodeLimitVariableRemoved,
	CodeEnvironmentTooLarge, CodeEnvironmentSizeUnchecked,
	CodeFieldBadFormat, CodeModelSourceUnclear, CodeNumberNotString, CodeNoEnvironments,
	CodeNameNotPossible, CodeNameClash,
	CodeFieldNotObject, CodeFieldNotList, CodeFieldNeedsAnother,
	CodeStatePrefixTooLong, CodeStatePrefixReserved, CodeReservedName, CodeProductionUnreviewed,
	CodeListDuplicate, CodeListTooLong,
	CodeOutsideFileCollision, CodeOutsideFileEdited, CodeOutsideFileStaleEdited, CodeOutsideFileFailed,
	CodeOutsideFileWritten, CodeOutsideFileRemoved, CodePipelineRemoved, CodeManifestUnreadable, CodeManagedDirChanged, CodeOlderRdk, CodeRdkVersionChanged,
	CodeProjectRenamed, CodeEnvironmentMoved, CodeMovesUnchecked,
	CodeSizeUnknown, CodeSizeWithSetting, CodeSizeIncomplete, CodeSizeDuplicate, CodeDefaultDuplicate, CodePolicyTypeUnknown, CodePolicyEntryUnknown, CodePolicyEntryIncomplete, CodePolicyEntryUnused, CodePolicyEntryDuplicate, CodeFolderKeepsLonger, CodeGlacierRemovedEarly, CodeLockWithoutVersions, CodeLockOutlastsRetention, CodePoolAddress, CodePoolScopeUnknown, CodePoolTestLoginsPolicy, CodePoolLoginOwnProject, CodePoolLoginUnpublished, CodeTableAttributeTwice, CodeTableNoCeiling, CodeTableProvisioned, CodeEnvironmentTypeUnknown, CodeEnvironmentValueMissing, CodeResourceUnknown, CodeEnvironmentUnknown, CodeExplained, CodeAudited,
	CodeDeploymentPathBad, CodeDeploymentPathCase, CodeDeploymentHostUnsupported,
	CodeDeploymentRegionUnsupported, CodeDeploymentAccountMissing, CodeDeploymentAccountUnused, CodeDeploymentAccountShared,
	CodeDeploymentEnvironmentMissing, CodeDeploymentEnvironmentUnknown, CodeDeploymentAlarmTopicRegion, CodeDeploymentAlarmTopicMissing,
	CodeDeploymentZoneMissing, CodeDeploymentZoneUnknown, CodeDeploymentZoneSettings, CodeDeploymentZoneRole, CodeDeploymentZonePartition, CodeDeploymentZoneNone,
	CodeDomainNameTwice, CodeDomainNameUnknown, CodeDomainNameTooLong, CodeDomainNamesTooMany,
	CodeDeploymentMissingForOrigin, CodeDeploymentIDsMissing, CodeFieldMoved,
	CodeFieldNotScalar, CodeInputValueOrRef, CodeInputNameReserved, CodeInputNameClash,
	CodeReferenceSelf, CodeReferenceResourceUnknown, CodeReferenceOutputUnknown, CodeReferenceKind,
	CodeModuleDirUnusable, CodeModuleDirMissing, CodeModuleOutputMissing, CodeModuleOutputsUnchecked, CodeModuleCreated, CodeOrphanedModule, CodeModulesUnreadable,
	CodeAddressTargetUnsupported, CodeAddressValues, CodeAddressValueName, CodeAddressDuplicate, CodeAddressVariableClash, CodeExternalOwnProject, CodeExternalProjectDuplicate, CodeExternalAPIDuplicate,
	CodeFetchedMissing, CodeFetchedUnusable, CodeFetchedOtherVersion, CodeFetchedEdited, CodeFetchedUnwanted, CodeFetchFailed, CodeFetchNameUnknown, CodeFetchWrite, CodeFetchChanged, CodeFetchOutdated, CodeFetchUnchecked, CodeFetchedFile, CodeFetchedValue, CodeFetchComplete,
	CodeAccessEmpty,
	CodeConnectionCallUnknown, CodeConnectionCallsOverlap, CodeConnectionCallToken, CodeConnectionWhereVariable, CodeConnectionCallOpen, CodeConnectionCallSecurity, CodeConnectionCallDiffers, CodeConnectionTestLoginUnknown, CodeConnectionTestLoginMissing, CodeConnectionNoCalls, CodeConnectionAppUnknown, CodeConnectionAppsRefused, CodeConnectionIndexRefused,
	CodeAPIDocumentUnreadable, CodeAPISyntax, CodeAPIStructure, CodeAPIReference, CodeAPIExtension, CodeAPIUnsupported, CodeAPIName,
	CodeAPICallFunction, CodeAPICallOpen, CodeAPICallToken, CodeAPIUserPoolUnknown, CodeAPIScopeNoClient, CodeAPIOperation, CodeAPIPath, CodeAPIPathReserved, CodeAPIPathCanary,
	CodeAPIFunctionUnknown, CodeAPIFunctionShared, CodeAPIFunctionTypes, CodeAPIFunctionTimeout,
	CodeFunctionCallersMixed, CodeQueueFunctionsSeveral, CodeQueueFunctionTypes, CodeQueueMethodClash, CodeQueueSender, CodeSecretNameClash,
	CodeLiveUpdatesName, CodeLiveUpdatesChannel, CodeLiveUpdatesFunctionUnknown, CodeLiveUpdatesFunctionTypes, CodeLiveUpdatesFunctionShared,
	CodeCDNBucket, CodeCDNStorage,
	CodeAppBucketShared, CodeAppBucketWritten, CodeAppBucketRemoves, CodeAppBucketKey, CodeAppAddress, CodeAppSampleMissing,
	CodeCORSOrigin,
	CodeAlarmTooSoon, CodeAlarmLimit,
	CodeRolloutShares, CodeRolloutTooLong, CodeRolloutTooShort, CodeRolloutUntested,
	CodeDashboardSecond, CodeDashboardEmpty,
	CodeScheduleWhen, CodeScheduleEvery, CodeScheduleTimeZone, CodeScheduleTimeSkipped, CodeScheduleMessage, CodeScheduleFunctionTypes, CodeScheduleStartsFunction,
	CodeStepsUnreadable, CodeStepsSyntax, CodeStepsStructure, CodeStepsFlow, CodeStepsFunction, CodeStepsWait, CodeStepsNotYet, CodeStepsConnection, CodeStepsAction, CodeStepsArgument, CodeStepsSecret, CodeStepsPermission, CodeStepsPermissionUnused, CodeStepsRetry, CodeStepsRetryUnused, CodeStepsUploadUnsure, CodeStepsFunctionTypes, CodeStepsName,
	CodeEventTestInvalid, CodeEventTestInRefine, CodeEventCopyMissing, CodeEventReshapeInvalid, CodeEventNameTaken, CodeEventFilterTooLarge, CodeEventPoliciesDiffer, CodeEventRelayTooLarge, CodeEventWithoutFilter, CodeEventUnknown, CodeEventFieldUnknown, CodeEventTwice, CodeEventEntriesTooMany, CodeEventEntryUnclear, CodeStepsStarter,
	CodeSubscribeRole, CodeSubscribeClassesDiffer, CodeSubscribeTooLarge, CodeRoleEverywhere,
	CodePermissionBadStatement, CodePermissionBadResource, CodePermissionBadPlaceholder, CodePermissionBadCondition, CodePermissionRefused, CodePermissionPartition, CodePermissionsTooLarge, CodePermissionServiceMismatch, CodePermissionKeyMayBeMissing, CodePermissionNoLimit, CodePermissionNameWrittenOut, CodePermissionCognitoSecret,
	CodeNotClassified, CodeNotAllowed, CodeUpgraded, CodeOpenToEveryone, CodeOutsideRegions, CodeTLSTooOld, CodeLogsKeptTooLong, CodeTracesKeptTooLong, CodeEncryptionTooWeak, CodeNoSchema, CodeKeyNotAllowed, CodeKeyClassificationsTooLong, CodeKeyOldAndCurrent, CodeFindingNoException, CodeUpgradeCircle, CodeUpgradeLoosens, CodeUpgradeOtherSource, CodeStatementLoweredFrom, CodeStatementNoReason, CodeStatementUnused, CodeFindingLevelDuplicate, CodeFindingLevelUnused,
	CodeSchemaInvalid, CodeSchemaUnsupported, CodeSchemaName, CodeSchemaFileIgnored, CodeSchemaUnknown, CodeSchemaAndType, CodeSchemaNotTaken, CodeSchemaNotToldApart, CodeSchemaMismatch, CodeSchemaCanBeNull,
}

// warnings are the codes that are warnings, not errors: they never stop an
// apply. It must match the Warnings section of docs/errors.md (a test checks).
var warnings = map[string]bool{
	CodeSetAside: true, CodeEditorArtifact: true, CodeIgnoredByGit: true, CodeMachineFile: true,
	CodeModulePathUnknown: true, CodeGoModIncomplete: true, CodeOrphanedHandler: true, CodeHandlersUnreadable: true, CodeHandlerOutdated: true, CodeOrphanedDeployTest: true, CodeDeployTestOutdated: true, CodeOrphanedBrowserTest: true, CodeOrphanedTypeScript: true,
	CodeOrphanedScheduledTest: true, CodeScheduledTestOutdated: true, CodeScheduledTestsLogin: true,
	CodeEnvironmentSizeUnchecked: true, CodeLimitPolicyUnchecked: true, CodeNoEnvironments: true, CodePipelineRemoved: true,
	CodeProductionUnreviewed:       true,
	CodeRolloutTooShort:            true,
	CodeRolloutUntested:            true,
	CodeMovesUnchecked:             true,
	CodeDeploymentMissingForOrigin: true,
	CodeDeploymentZoneNone:         true,
	CodeOrphanedModule:             true, CodeModulesUnreadable: true, CodeModuleOutputsUnchecked: true,
	CodePermissionServiceMismatch: true, CodePermissionKeyMayBeMissing: true, CodePermissionNoLimit: true, CodePermissionNameWrittenOut: true, CodePermissionCognitoSecret: true,
	CodeGlacierRemovedEarly: true, CodeLockOutlastsRetention: true, CodeTableProvisioned: true,
	CodeFetchedUnwanted: true, CodeFetchOutdated: true, CodeFetchUnchecked: true,
	CodeSchemaFileIgnored:  true,
	CodeEventWithoutFilter: true, CodeScheduleStartsFunction: true, CodeStepsRetryUnused: true, CodeStepsUploadUnsure: true, CodeStepsPermissionUnused: true,
}

// leveled are the codes whose level the project chooses, in a policy/data-classification, a policy/schemas or a policy/event-bus: a
// Diagnostic with one says by itself whether it is a warning (Diagnostic.IsWarning). It must match
// the Findings section of docs/errors.md (a test checks).
var leveled = map[string]bool{CodeNotClassified: true, CodeNotAllowed: true, CodeUpgraded: true, CodeOpenToEveryone: true,
	CodeOutsideRegions: true, CodeTLSTooOld: true, CodeLogsKeptTooLong: true, CodeTracesKeptTooLong: true, CodeEncryptionTooWeak: true,
	CodeNoSchema: true, CodeRoleEverywhere: true}

// HasLevel reports whether the project chooses the level of code.
func HasLevel(code string) bool { return leveled[code] }

// IsWarning reports whether code is always a warning rather than an error. With
// Diagnostic.IsWarning, which also knows the codes that have no level of their own, it is the
// single registry: anything that must tell the two apart (connect.Split, for
// the codes a kind's CheckReceived returns) asks here.
func IsWarning(code string) bool { return warnings[code] }

// Known reports whether code is a registered diagnostic code. Kind hooks
// supply their own codes as strings, so parse uses this to catch a hook that
// invents one (or forgets it) instead of emitting an undocumented contract.
func Known(code string) bool {
	for _, c := range all {
		if c == code {
			return true
		}
	}
	return false
}
