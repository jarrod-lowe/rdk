# Encryption keys of the project's own

**Status:** approved on 1 January 2027 (DD-84), and part 1 is being built. The numbers that start with B are entries of `docs/backlog.md`.

A project can define its own encryption keys, and each store can name the one it uses. rdk makes the key in AWS KMS and gives connected functions the use of it. Facts about AWS come from its documents. Nothing here was tried in AWS yet.

## What a project writes

```yaml
kind: encryption-key
name: mail-key
description: For everything that holds mail
```

```yaml
kind: s3-bucket
name: files
description: Attachments
encryption_key: mail-key
```

- **A store with no `encryption_key` stays as it is,** with a key of AWS's that costs nothing. So nothing changes for a project that exists.
- **A project can have several keys.** One key can serve any number of stores.
- **The key is made in every environment,** as everything in rdk is.
- **Custom Terraform can use the key** with `{ ref: mail-key.arn }`.

| Field of `encryption-key` | Needed | What it says |
| --- | --- | --- |
| `name`, `description` | Yes | As for every kind |
| `rotation_policy` | No | How often AWS replaces the key's material, by a name from a policy |
| `deletion_protection` | No | Whether a deployment that would delete the key is refused. The default is `true` |
| `allowed_data_classifications` | No | The data classifications that the key may be used for. Without it, any |

The policy can differ by type of environment:

```yaml
kind: policy/encryption-key
name: keys
description: How often keys are rotated
rotation:
  yearly:
    rotate_every_days: { default: 365 }
  no-rotation:
    rotate_every_days: { default: never }
defaults:
  rotation: { default: yearly, dev: no-rotation }
```

`rotate_every_days` is 90 to 2,560, which are AWS's limits, or `never`. The default policy rotates every 365 days.

## How each kind uses it

| Kind | Part | What the key covers | If the store exists already |
| --- | --- | --- | --- |
| `s3-bucket` | 1 | Its files | New files use the key. Old files keep the old encryption |
| `dynamodb-table` | 1 | The table, its stream and backups, and the queues of its relay | AWS changes it in place |
| `queue` | 1 | The queue, its set-aside messages and its records of undelivered events | New messages use the key |
| `event-bus` | 1 | The events it keeps | Kept events stay readable |
| `secret` | 2 | Its value | An administrator has to do it, with a script |
| `vector-bucket` | 2 | Its vectors | Not possible. AWS takes a key only when the bucket is made |
| `user-pool` | 2 | Its users | To be tested |
| `stepfunction` | 2 | What goes in and out of each step | To be tested. This kind is new (PR 126) |

A new kind has to say whether it stores data and can take a key, or rdk's own tests fail.

## Who can use the key

- **Connected functions** get it with the connection they already have. Their permission works only through the store's service, so a function can't decrypt anything directly. It gets no more files, rows or messages than before.
- **Functions with `limits`** ask AWS for narrower credentials on each call. Those have to include the key too.
- **rdk's own helpers** get it in the same way: the relay of a table, a bus that delivers to a queue, and a schedule.
- **A CDN** that serves a bucket is named in the key's own policy, and so is the service of event buses. The first is held to its one distribution, and the second to the project's own buses. That is all of them, for every key, as a bus can only leave a key that still lets it in.
- **Other projects** that may send to a queue (`senders`) are named in the key's policy. An rdk project also needs an `access` entry for the key, as it does for the queue today.
- **The deploy roles** make the key, and may not decrypt with it directly (`NeverDecrypt` stays). Creating a table or a bus needs some use of the key, which is allowed only through those two services. Reading rows and events stays denied.
- **Administrators of the account** can use the key if their own permissions allow it, as with AWS's usual key policy. A stricter key could lock everyone out.

## Turning a key off, and deleting it

- **An administrator turns a key off in AWS,** and all its stores close. It can be turned on again. A deployment leaves the switch as it is, as for a stopped queue (DD-73), and the deploy roles can't touch it.
- **AWS can take some minutes to act on it,** as services remember a key for a short time.
- **A key that is off for long does harm.** AWS archives a table after 7 days without its key. A bus stops delivering, and its events still expire.
- **To delete a key takes two deployments,** as for a table: first `deletion_protection: false`, then remove the definition.
- **AWS then waits 30 days,** the longest it allows. The key can't be used in that time, and an administrator can still cancel. The apply role may not ask for fewer days.
- **After that, whatever still uses the key is lost,** backups included. rdk can't see which old files do. So the README says how to copy a bucket's old files to the new key first.

## What it costs

| What | Price |
| --- | --- |
| A key | US$1 a month in each environment |
| The same key after its first rotation | US$2 a month |
| After its second rotation, and from then on | US$3 a month |
| A key that waits for deletion | Nothing |
| Requests | 20,000 a month free, then US$0.03 for each 10,000 |

These are from [AWS's prices](https://aws.amazon.com/kms/pricing/), read on 1 January 2027. The rate for requests is from AWS's example, and not checked for Sydney.

- **`rdk apply` says nothing about the cost,** as such messages would teach people to ignore warnings. The README has the prices, and the coming `rdk costs` is the place to work them out.
- **Buckets use S3's Bucket Keys,** which AWS says saves up to 99% of the requests. CloudTrail then shows fewer uses of the key, and not one for each file.
- **A busy queue makes the most requests:** about 27,000 a month for one sender and one receiver at AWS's default. That is a few cents, so rdk keeps the default.

## Data classifications

R32 lets a classification ask for the least encryption. Its value `own-key` is refused today as not supported yet. This item makes it work:

- **It only checks.** A store whose classification asks for `own-key` has to name a key. Otherwise it is a new finding, `encryption_too_weak`, which is an error by default.
- **Levels and exceptions work as for the other findings,** and an exception for one resource needs a reason.
- **`own-key` is stronger than `aws-key`.** So data can't be upgraded from a classification with `own-key` to one without.
- **Until part 2, the kinds in it give the finding too,** as they can't take a key yet.
- **Logs and Terraform's state are not findings.** They keep AWS's key, also for data classified `own-key`. The generated README says so. Logs can get a key with B52.
- **The key's tag, `rdk:classification`, has the classifications it is kept to.** Several are in the order of the alphabet with a `+` between them, as in `health+protected`. A key with no list is tagged `rdk:any`. No classification can have that name, as names have no colon.

### A key for some classifications only

```yaml
kind: encryption-key
name: mail-key
description: For everything that holds mail
allowed_data_classifications: [protected]
```

- **A store may use the key only if its own classification is in the list.** Otherwise `rdk apply` gives an error. The list is exact: a classification that can become `protected` isn't included.
- **A store with no classification can't use such a key,** even if the project lowered `not_classified`.
- **Custom Terraform that refers to the key** is checked in the same way, by the classification that its definition states.
- **It is always an error,** with no level or exception. To allow another classification, add it to the list.
- **Two more errors:** a name that no policy defines, and a list whose names together are over 256 characters, which is AWS's limit for the tag.
- **`rdk apply` does this check, and AWS doesn't.** An administrator could still use the key for something else by hand.

## How it is built

1. **Part 1:** the key, its policy, the four kinds, and `own-key` in classifications. It merges after B4 and R32's parts.
2. **Part 2:** secrets, vector buckets, user pools and step functions.

Each part is a pull request of its own, and a draft until it is tested. Environments need a new bootstrap, as the roles change.

**Room in the roles' policies** is counted by hand from a first draft of the statements, with long names:

| Policy | Needed | Left |
| --- | --- | --- |
| Apply role, `ServicesPolicy` (B4) | About 2,000 characters | About 4,900 |
| Both roles, `SettingsPolicy` (B4) | About 420 | About 2,200 |
| Permissions boundary | About 90, more if tables need more actions | About 1,080 |

**Secrets, in part 2, need an exception to a denial.** To make a secret with a key, AWS asks for `kms:Decrypt` through Secrets Manager, which `NeverDecryptSecrets` denies to both deploy roles. AWS marks that check with a fixed text in place of the secret's version. So the denial could let through that text only, and still refuse every real value. If a test shows that it doesn't work, secrets stay out, and you hear of it before anything else is tried.

## Live tests

Each part needs one, with your approval and a price first. The key itself costs a few cents, as AWS charges for the part of the month that it exists. Part 1's has to show that:

- a function reads and writes each store, with and without `limits`, and is refused once the key is off
- a table's events reach a bus and a queue, all with the key
- a CDN serves a file from a bucket with a key
- a store that exists switches to a key, and its old data can still be read
- a second plan is empty, also after an administrator turned the key off
- the real apply role deletes everything, and can't delete a protected key or ask for fewer than 30 days

The test's key then waits 30 days in the Sandbox account, at no charge, unless an administrator shortens that to 7.

## Left out

- A key that someone else looks after, in this account or another.
- Logs (B52), and the bucket for Terraform's state (B38).
- A function's settings and code, which keep AWS's key. Secrets belong in `kind: secret`.
- A key that works in several Regions.
- Moving a bucket's old files to the key. The README has the steps.

## Decided on 1 January 2027

The user agreed that rdk makes the key, that each store names it, that a classification only checks, the two parts, logs in B52, rotation as a policy that is on by default, and protection from deletion with a wait of 30 days. The user also asked that a key can be kept to certain data classifications, and that rdk apply gives no messages about cost.

These came with the approval of the design:

1. Administrators of the account can use the key if their own permissions allow it.
2. A key that an administrator turned off stays off when the project is deployed.
3. `encryption_too_weak` is the name of the finding.
4. `stepfunction` joins part 2.
5. Buckets use Bucket Keys, so CloudTrail doesn't show each file.
6. A key's list of classifications is exact, and a store outside it is always an error, with no exceptions.
