# Backups of tables

**Status:** approved on 31 December 2026 and built (DD-75). The live test below has not run yet. It adds to the table kind
(`2026-12-29-dynamodb-table-design.md`).

Every table can be restored to any second of its last 35 days, unless a policy says another number of days, or none.

## The policy

```yaml
kind: policy/dynamodb-table
name: backups
description: How far back tables can be restored
backup:
  personal-data:
    days: { default: 7, dev: none }
defaults:
  backup: { default: personal-data }
```

- **`days` is a whole number from 1 to 35, or `none`** for no backups. It can differ by type of environment, as every setting of a policy can.
- **The default policy is 35 days in every environment**, which is the most that AWS has.
- **A table asks for an entry by its name**, as `backup_policy: personal-data`. Without that it gets what `defaults` has, and else the default policy.
- There are no words for a length, such as `week`. The names of entries are the project's own, and can say what the data is.

This is AWS's point-in-time recovery, which is continuous. AWS also has backups that somebody makes by hand, or by a schedule. rdk makes none of
those.

## What AWS does

| | |
| --- | --- |
| Price in Sydney (31 December 2026) | US$0.228 a month for each GB of the table, whatever the number of days, on top of US$0.285 for storing it. A restore costs US$0.171 for each GB |
| The latest moment | About 5 minutes ago |
| Fewer days | [The older history goes at once](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/PointInTimeRecovery_Howitworks.html) |
| Off, and on again | [The history starts from nothing](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/Point-in-time-recovery.html) |
| A restore | [Always makes a new table](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/PointInTimeRecovery.Tutorial.html), without the old one's tags, expiry, deletion protection, backups, streams and alarms |
| A table that is deleted while it has backups | [AWS keeps its last state for 35 days](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/PointInTimeRecovery_Howitworks.html), free, whatever the number of days was |

## The module

`point_in_time_recovery` is always there, with `enabled` false for `none`. So a move between `none`, 7 and 35 is a change in place, and the next plan is empty. A
test does each move with the real AWS provider and a stand-in for DynamoDB.

## The warning in a plan

The summary of a plan warns when a change turns a table's backups off, or keeps them for fewer days. It names each table, with the days before and after. It counts every
`aws_dynamodb_table`, also in Terraform of the project's own. If the plan does not know the new number, it says so and warns.

- **It only warns.** Nothing is refused, as the rows stay, and a shorter time can be just what is wanted.
- There is no warning for more days, for backups that are turned on, or for a new table. A table that is deleted or replaced has a warning of its own.

## The roles

- **The apply role gets one more action**, `dynamodb:UpdateContinuousBackups`, for the project's own tables by their names and tags. AWS has no condition that tells turning on from turning off.
- **It still cannot make, export or restore a copy of a table**, and neither role can read or write a row (DD-34).
- The plan role could already read these settings.
- Every environment needs a new bootstrap, as older roles cannot turn backups on.

| Characters, at the longest names | Before | Now | Limit |
| --- | --- | --- | --- |
| `EventsPolicy`, of the apply role | 1,938 | 2,252 | 6,144, and a test stops at 2,400 |

The action is a statement of its own in `EventsPolicy`, although it is not about events: the inline policies, where the rest for tables is, are
nearly full.

## Restoring

An administrator does it with the AWS CLI, by the steps in the README. They restore to a new table beside the old one, turn on what AWS does not copy, and copy rows
back. The new table's name starts with the project and the environment, so that the tags and names that rdk goes by fit it.

A command of rdk's own was not chosen: rdk never touches the cloud (philosophy, rule 2), and the roles of the pipeline must not reach rows.

## The live test

1. A project with a table from before gets backups at the next deployment, and the next plan is empty.
2. From 35 days to 7, to `none`, and back, with the rows in place. The plans warn where they should.
3. The roles from before are refused, and the new ones are refused another project's table.
4. The steps in the README, copied as they are, bring a deleted row back.
5. A deleted table comes back from its last backup.

## Left for later

- Moving a project to a restored table.
- Backups in another account or Region, which would also survive the loss of the account.
