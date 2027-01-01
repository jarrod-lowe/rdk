# Room in the deploy roles' policies

**Status:** approved on 1 January 2027, and built and tried in AWS the same day (DD-81). It follows on from DD-22, which made the first three managed policies of the apply role.

The apply role's policies were almost full, so the next kind might not have fitted. Statements move between policies, and two policies are new. What the roles may do stays the same.

## What was full

IAM takes 10,240 characters for a role's inline policies together, and 6,144 for each managed policy. At the longest names, the apply role's inline policies had 9,591 and
`DeployPolicy` had 5,975.

Part of that was written twice. Both roles read the same settings of alarms, CDNs, live updates, events and published addresses, and each had its own copy. A test compared the copies.

## The two policies

| Policy | Its name by the default | Who has it | What is in it |
| --- | --- | --- | --- |
| `SettingsPolicy` | `<project>-<environment>-rdk-settings` | Both roles | `ReadAlarms`, `ReadWebsites`, `ReadUntaggedParts`, `ReadLiveUpdates`, `ReadEvents`, `ReadPublished`, `ReadPublishedTags` and `NeverReadUnpublished`, once each |
| `ServicesPolicy` | `<project>-<environment>-rdk-services` | The apply role | `CreateApiNames`, `ChangeOwnApis`, `ApiTags` and `LogsOfStages`, which were inline |

`DeleteOwnSecrets` moves from the inline policies to `DeployPolicy`, beside the other statements that let something be deleted only with a tag.

Each statement moves as it is. The one that changes is `KeepRdk`, which names the two new policies as well. So the apply role can neither change, delete nor detach them.

## The sizes

These are the characters that IAM counts, at the longest names and with no domain name.

| | Before | Now | Limit |
| --- | --- | --- | --- |
| The apply role's inline policies | 9,591 | 7,655 | 10,240 |
| The plan role's inline policies | 4,868 | 1,069 | 10,240 |
| `DeployPolicy` | 5,975 | 5,117 | 6,144 |
| `WebPolicy` | 4,762 | 3,834 | 6,144 |
| `EventsPolicy` | 3,852 | 2,929 | 6,144 |
| `SettingsPolicy` | None | 3,837 | 6,144 |
| `ServicesPolicy` | None | 1,226 | 6,144 |

`ReadPolicy` and the permissions boundary stay as they are. A test has a limit a little above each of the sizes, so that growth is noticed.

## Where a new kind's permissions go

- **What both roles read of it** goes in `SettingsPolicy`. `ReadPolicy` keeps its room for what definitions add.
- **Its actions and its ARN** go in `ChangeOwn`, which is inline, if AWS holds it by its tags as it does most kinds.
- **A statement of its own** goes in `ServicesPolicy`, whatever the service.

## What stays inline

- **The denials of the apply role,** in `guard-rdk`, where they can be read together. The exception is `NeverReadUnpublished`, as both roles have it.
- **The zones of domain names,** `ReadZones`, `ReachZones` and `OnlyRolesOfZones`. They hold lists of the deployment's, which can be long, and `rdk apply` counts them.
- **The state.** Each role has its own statements for it.
- **`ReadLiveSources`,** in the plan role. The apply role may change what the plan role only reads there.

## Upgrading

`RolesVersion` stays at 40, as roles from the older template can deploy the same Terraform. Each plan and apply warns until an administrator has run `bootstrap.sh` again.

CloudFormation changes the policies that are there before it changes the roles. So for a moment during the update both roles are refused some things, and nothing should be deploying or planning then.

## Tried in AWS

On 1 January 2027, a roles stack from the older template was made in an account for tests, updated to the new one and deleted. IAM's simulator was asked about 29 cases for both roles: what they may do, and what they may not.

- **Before and after the update,** all 82 answers were as they should be, three times in a row.
- **During it,** one round of four had five wrong answers. Four were the apply role's: two about alarms and two about changing an API. One was the plan role's, about a vector bucket. All were refusals, and nothing was allowed that should not be.
- **How long it lasts:** CloudFormation's events put the change of the policies and that of the roles at most 19 seconds apart. A round of questions took about half a minute, so the test does not say it more exactly.

It was the simulator that answered. No deployment ran with these roles, and the trust in GitHub was not part of it.

## Not chosen

- **Another split of the boundary.** A role can have only one, so it cannot be divided this way. A second boundary, for roles that are not a function's, is [B55](../../backlog.md#b55-a-second-permissions-boundary) in the backlog.
- **A managed policy for each service.** AWS lets a role have 20 managed policies, and 25 at most if it is asked (IAM's quotas page, 1 January 2027). The apply role has 6 now, and 7 when definitions ask for permissions.
- **Shorter names and statements.** They would gain little, and be harder to read.
