# The DynamoDB table kind

**Status:** approved on 29 December 2026 and built (DD-40). The live test below passed the same day. It builds on
policies (`2026-12-27-policies-design.md`) and on connections (`2026-12-21-connections-offers-design.md`).

A table that is charged by use, can't be deleted by mistake, and can never be scanned by a function.

## The definition

```yaml
kind: dynamodb-table
name: main
description: Accounts, threads and messages
```

| Field | Default | What it is |
| --- | --- | --- |
| `partition_key` | `PK` | The partition key's name. Always text |
| `sort_key` | `SK` | The sort key's name. Always text, and every table has one |
| `expiry` | `ttl` | The attribute that says when a row expires, in seconds since 1970. A row without it is kept |
| `capacity_policy` | On-demand | The name of a choice that a policy defines |
| `deletion_protection` | `true` | Whether AWS refuses to delete the table |

- The three names are 1 to 255 bytes and differ from each other.
- **An expired row can still be read for a while.** AWS [typically deletes one within two
  days](https://docs.aws.amazon.com/cli/v1/reference/dynamodb/update-time-to-live.html), so code that cares must check the time.
- `ttl` is a [reserved word](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/ReservedWords.html), so
  expressions need an alias, such as `#ttl`.
- **Another name for a key means a new table.** Deletion protection makes that deployment fail, and the old table stays.
- **Another name for `expiry` cannot be deployed in one step.** AWS [asks for Time to Live to be off
  first](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/aws-properties-dynamodb-table-timetolivespecification.html),
  and the AWS provider goes straight to the new name. An administrator turns it off by hand. The change [can take up to an
  hour](https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/API_UpdateTimeToLive.html), and AWS refuses another until
  then. Then the deployment works.
- Encryption uses the key that AWS owns, which is
  [free](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/encryption.howitworks.html).
- The tag `Purpose` has the description. DynamoDB [takes fewer characters in a
  tag](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/Tagging.html) than S3, so others become spaces.
- A name in AWS [has 3 to 255 of `a-z A-Z 0-9 _ . -`](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/HowItWorks.NamingRulesDataTypes.html),
  and is unique in the account and region.
- There are no indexes or streams. Both can be added later. **Superseded for backups by DD-75** (`2026-12-31-table-backups-design.md`):
  every table has them, unless a policy says otherwise.

## What a table costs

```yaml
kind: policy/dynamodb-table
name: tables
description: How tables are paid for
capacity:
  small:
    mode: { default: on-demand }
    max_read_units: { default: 1000 }
    max_write_units: { default: 500 }
defaults:
  capacity: { default: small }
```

| Setting | Default | For the mode |
| --- | --- | --- |
| `mode` | `on-demand` | |
| `max_read_units`, `max_write_units` | 12000 and 4000. One of them can be `unlimited` | `on-demand` |
| `read_units`, `write_units` | None. Both are needed | `provisioned` |

**With no policy, every table is on-demand in every environment, `prod` included.** A table is provisioned only where a policy says
so. `rdk apply` then warns that AWS charges for it all the time, and names the policy, the environments and the levels.

A level counts only in the environments whose mode is the one in the table above. It needs no value elsewhere. A level that
counts in no environment that exists is an error.

Prices in Sydney, from AWS's price list on 29 December 2026:

| | On-demand | Provisioned |
| --- | --- | --- |
| Reads | US$0.1425 for a million units | About US$0.11 a month for each unit a second |
| Writes | US$0.71 for a million units | About US$0.54 a month for each unit a second |
| Idle | Nothing | The same as busy |
| Storage | US$0.285 a GB each month, after the first 25 GB | The same |

- **The ceilings are for runaway code.** They cap it at about US$16 an hour. AWS's own limit of 40,000 units each allows about
  US$120. They are [what a new table can
  sustain](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/on-demand-capacity-mode.html). DynamoDB [does its best to
  keep to them, and does not guarantee it](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/on-demand-capacity-mode-max-throughput.html).
- **Another mode keeps the table and its rows.** AWS allows [up to four changes to on-demand in 24
  hours](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/bp-switching-capacity-modes.html).
- A provisioned table's levels are fixed. There is no auto scaling yet.

## Keeping the table

**[Deletion protection](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/WorkingWithTables.Basics.html) is on
everywhere.** If a definition is removed or renamed, the deployment fails and the table stays. To delete a table on purpose:

1. Set `deletion_protection: false`, and deploy.
2. Remove the definition, and deploy again.

A policy's `defaults` can turn it off by type of environment, as `deletion_protection: { default: true, dev: false }`. What the
table's own definition says wins. The plan in a pull request warns when a table loses its protection, and when one would be
deleted or replaced.

## What a function may do

```yaml
connections:
  main:
    - profile: read-write
      rows: ["A#*"]
    - profile: read-only
      rows: ["LOGIN#*", "ACCTS"]
```

| Profile | Actions |
| --- | --- |
| `read-only` | `BatchGetItem`, `ConditionCheckItem`, `GetItem`, `Query` |
| `read-write`, the default | The same, and `BatchWriteItem`, `DeleteItem`, `PutItem`, `UpdateItem` |

- **`Scan` is never allowed**, and nor is PartiQL, as [one of its queries can
  scan](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/ql-iam.html).
- **`rows` holds all of it to those partition keys**, for each row of a batch or a transaction. Only a `*` at the end is a wildcard, so
  `USER#12` does not open `USER#123`. The letters are those that [an IAM policy
  takes](https://docs.aws.amazon.com/IAM/latest/APIReference/API_PutRolePolicy.html).
- **One batch must fit one entry.** AWS checks a batch as a whole, and a transaction row by row. So `rows` is a list.
- A condition on the partition key [counts as met when a call has no
  key](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/specifying-conditions.html). So each statement also requires
  that there is one.
- The function gets `table_name` and `table_arn`.

A function with `limits` (DD-37) gets only the rows that a limit names, with that limit's credentials. There, `rows` can hold a value of
the caller, as in `A#${account}#*`. The caller's own rows can also say which accounts they may use (`from: rows`). Both are in
`2026-12-29-limited-credentials-design.md`.

## What the deploy roles may do

| | May | May not |
| --- | --- | --- |
| Plan role | Read the settings and tags of the project's own tables | Read rows |
| Apply role | Also create, change, tag and delete them | Read, write, export or restore rows, or share a table with another account |
| A function, at most | Use rows in the project's own tables of this environment | Scan |

- **The apply role has six actions, and not `dynamodb:*`:** `CreateTable`, `DeleteTable`, `UpdateTable`, `UpdateTimeToLive`,
  `TagResource` and `UntagResource`. (DD-75 adds `UpdateContinuousBackups`.) A write can return the old row, which would get round DD-34. The conditions are from AWS's
  [list of DynamoDB's actions](https://docs.aws.amazon.com/service-authorization/latest/reference/list_dynamodb.html).
- **Every environment needs a new bootstrap.** `RolesVersion` is 7. `docs/releases/SERIES` was 0.5 already, for changes that are not
  released yet and need a bootstrap too, so it stays.
- **A table's tags must count.** That is [on for most accounts, but not
  all](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/abac-enable-ddb.html), and is a setting of each region. Where it is
  off, AWS refuses to create a table. The README says how to turn it on.

| Characters, at the longest names | Before | Now | Limit |
| --- | --- | --- | --- |
| Apply role, inline | 5,447 | 5,679 | 10,240, and a test stops at 5,700 |
| Boundary, rdk's own part | 1,808 | 2,270 | 6,144 |
| What both roles may read, rdk's own part | 3,651 | 3,781 | 6,144 |

## The live test

Two environments in one account, with made-up rows:

1. A function does a transaction, and is refused a scan and PartiQL.
2. One with `read-only` is refused a write.
3. One held to `A#1#*` is refused `A#12#…`, in single calls, batches, queries and transactions.
4. The function of `dev` is refused the table of `prod`.
5. Removing the definition, and renaming a key, fail the deployment, and the rows stay.
6. The two steps delete the table.
7. From on-demand to provisioned and back, with the rows in place and nothing in the next plan. The same for the ceilings.
   With both `unlimited`, every plan showed a change that does nothing, so `rdk apply` now refuses that.
8. Another name for `expiry`, with the step by hand.
9. The deploy roles are refused reading, writing and exporting rows.
10. The table's settings are as they should be in AWS, expiry included.

It also shows whether AWS counts the tags of a new table in `CreateTable`, which its pages do not say plainly. Not tested: that AWS
deletes an expired row, which takes days.

## Left for later

- Streams, backups and restores (**since built, DD-75**), moving to a restored table (**since decided, DD-76**: by hand, under the same name), auto scaling, indexes, and the cheaper class of storage.
