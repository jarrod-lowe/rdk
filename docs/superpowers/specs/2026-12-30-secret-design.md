# A secret that only a function reads (DD-61)

**Status:** approved on 30 December 2026, and built. The live test in AWS passed on the same day (UTC).

A project can keep a secret, such as a signing key, in AWS Secrets Manager. The deployment makes an empty secret in each environment. An
administrator puts the value in by hand, and only connected functions read it. The value is never in the repository, Terraform's state, a plan or a
log of rdk's.

Secrets in SSM Parameter Store are not part of this. They would be a kind of their own, such as `ssm-secret`.

## The definitions

```yaml
kind: secret
name: push-key
description: Signs the notifications to phones
---
kind: lambda
name: notify
description: Sends notifications
connections:
  push-key: [{}]
```

- **There is one value for each environment,** and the definition says nothing of it. `deletion_protection` is the only other field, and it is true by default.
- **There is nothing to choose in the connection.** The function gets `PUSH_KEY_SECRET_ARN`, which rdk's code reads.

| `rdk apply` refuses | Why | Code |
| --- | --- | --- |
| `deploy-tests` that connect to a secret | They run what a pull request says | `connection-target-refused` |
| A custom module that connects to one | The value would be in Terraform's state | `connection-capability-missing` |
| To publish the address of one, or a `ref` to its ARN | It belongs to its own project's functions | `address-target-unsupported`, `reference-output-unknown` |
| A limit that names one | A secret is the same for every caller | `limit-target-cannot-narrow` |
| Two secrets of a function whose names give the same Go name | The package would have two functions of that name | `secret-name-clash` |

## The script

`rdk-managed/pipeline/secret.sh` runs on an administrator's computer, with their own login. It first checks that the login is for the environment's
account.

| Command | What it does |
| --- | --- |
| `set test push-key` | Asks for the value and does not show it, or takes it from a pipe |
| `status test push-key` | Says whether there is a value, and an old one, and since when |
| `end-previous test push-key` | Takes the old value away from the functions |
| `undo test push-key` | Makes the old value current again |

- **The value is in no argument, file or output.** It goes to the AWS CLI through a pipe. The script turns off `bash -x` and `-v` for itself, and points the
  history that the CLI can keep of what it sends at `/dev/null`.
- **Line breaks at the end are dropped, and all else is kept.** The value is text of up to 65,536 bytes. One that is empty or not text is refused. So is one with Windows line breaks,
  which the AWS CLI would change when it reads the pipe.
- **A paste of several lines at a terminal is refused,** and what is left of it is thrown away. Else the shell would run the other lines as commands, and
  keep them in its history.
- **A terminal gives a program about 1,000 bytes for a line,** so a longer one has to come from a pipe.
- **`set` asks before it replaces a value,** and says if an old one would be lost. In a pipe it wants `--replace`.
- **No command reads the value.**

## In a function

```go
key, err := secrets.PushKey(ctx)
if errors.Is(err, secret.ErrNotSet) { /* nobody has set it yet */ }
sign(key.Current.Reveal())
if key.Previous != nil { verify(key.Previous.Reveal()) }
```

- **A value that is printed by mistake is `[secret]`,** in a log, an error and JSON. Only `Reveal` gives the text.
- **It is in memory for five minutes,** and never written. That there is no value is not remembered.
- **If AWS cannot be reached,** the function goes on with what it has for up to an hour, and logs a warning. Then it gets an error. If AWS refuses, or the
  secret is gone, it gets one after the five minutes.
- **With `limits`,** rdk's code reads the secret with the role's own credentials, as for `from: rows`. The user's code never gets those.

## Replacing a value

1. `set`: the new value is current, and the old one is previous.
2. For up to five minutes some copies of a function use the new one, and others know only the old one. If two functions share a secret, a check that fails in that time
   should be tried again.
3. `end-previous`, when nothing uses the old one. A copy that is running can hold it for five minutes more.

The previous value has no time limit. There is only one, so a second replacement ends the first.

## Before there is a value

The deployment succeeds. Then the pipeline looks at the settings of each secret, which do not have the value, and warns about those without one, with the command to run. It never fails
a deployment.

## Who can do what

| Who | What |
| --- | --- |
| A connected function | Reads the current and the previous value of that secret. Nothing older, and it changes nothing |
| Other functions | Nothing |
| The apply role | Makes, tags and looks at the project's secrets, and deletes one with `deletion_protection: false`. It cannot read, set or replace a value, or change who may read it |
| The plan role | Looks at the settings |
| An administrator | Everything |

- **Reading was denied to both deploy roles already** (DD-34).
- **The apply role has no `UpdateSecret`,** which can replace a value. So the description is the tag `Purpose`, and not the description in Secrets Manager.
- **It can delete only with 30 days to restore.** IAM sees the number of days that is asked for.
- **AWS shows IAM nothing of a value that comes with a new secret,** so that the role can make one with a value cannot be prevented. It cannot do that to one that is there.
- **The permissions boundary** allows reading only secrets with the project's and environment's names and tags, and only by the two stages.
- **The key is AWS's own** (`aws/secretsmanager`), which is free and needs no permission.

- **Reading the settings** is in the policy that both deploy roles have, with the settings of the other kinds. Deleting is a statement in the apply role's inline policy. The sizes are
  in DD-61.

`RolesVersion` is 30, as the numbers up to 29 are taken, so an administrator bootstraps again in each account.

## Deleting

Deploy `deletion_protection: false`, and then remove the definition and its connections, and deploy. AWS keeps the secret for 30 days, for nothing. In that time an
administrator can restore it, and nothing else can have its name, so a deployment that tries fails. The README says how to restore it and give it back to Terraform, or
to delete it for good. rdk never takes over what is there already, and its messages say to look first. A new name counts as deleting.

## Costs

US$0.40 a month for each secret in each environment, and US$0.05 for 10,000 reads (Sydney, 30 December 2026). One copy of a function that is busy all month makes some 17,300
reads, for US$0.09.

## Risks

- Whoever can merge to `main` can write a function that gives a secret away.
- After `Reveal` the text is the code's to look after.
- Custom Terraform with `secretsmanager` in its `permissions` is outside this. A value that it sets is in the state.
- Nothing warns that a secret is old. That is in the backlog.

## Tests

In rdk's own suite: the definitions that are refused, the Terraform and Go that are generated, what the roles may do, the Terraform provider's calls for each change of a definition, and
the script against a stand-in for AWS. One test looks for a made-up value in all that the script prints and writes, and in every argument.

In AWS, in an account for tests:

1. Deploy with an empty secret. The pipeline warns, and the function gets "not set".
2. Set a value, and read it. Another function and both deploy roles are refused.
3. Deploy twice more, once with another description. The value and its date are the same.
4. Look for the value in the state, the plans, the logs and CloudTrail.
5. Replace it, read both values, undo, and end the old one. Do it with a function that has `limits` too.
6. As the apply role, try to set a value and to delete a protected secret. Both are refused.
7. Delete everything as the apply role, and then for good as an administrator.

## What the live test showed

The live test `w16a1230` ran in Sydney on 30 December 2026 (UTC), with two environments, test and prod, and the real deploy roles. All its checks passed.

- **Before there was a value,** the deployment succeeded, the pipeline warned, and the function got `ErrNotSet`.
- **A change reached the functions after 131 to 312 seconds,** as each keeps a value for up to five minutes.
- **Two more deployments,** one with another description, left the value and its date as they were.
- **`undo` moves `AWSPREVIOUS` by itself:** AWS puts it on the version that was current. So the script does not have to.
- **No KMS permission is needed** to read a secret that AWS's own key encrypts.
- **The stage is enforced twice.** The function's policy alone refuses a read that names no stage or another one, and so does the boundary alone.
- **The deploy roles were refused** each time that they tried to read, set or replace a value, or to delete a protected secret. AWS counts the tags in the request for a
  new secret, so the apply role can make one only with the project's.
- **The value was in no** state, plan, output or log of a function, nor in what the scripts printed.
- **Deleting:** it worked straight after `rdk:deletable` was set. Restoring a secret and giving it back to Terraform worked as the README says, and so did deleting it for good.
- **CloudTrail has none of the values:** it hides them.
- **It cost US$0.28:** 88 changes that AWS Config recorded, at US$0.003 each, and under two cents for the rest. It used no GitHub Actions minutes.

**Changed since:** the roles had version 24 in the test. The apply role's right to delete was in `DeployPolicy`, and reading the settings was a statement of its own in each role. They moved when live
updates (DD-60) and the dashboard (DD-62) were merged. What they allow, and their conditions, are the same, but this was not tried again in AWS. `roles.yaml` is indented less since then, too (DD-62, DD-55).

Not covered: rdk's own S3 state and a pipeline on GitHub, as the test deployed from a computer with the state in a file.

## Not chosen

- **Terraform's write-only arguments:** the pipeline would have to have the value.
- **Rotation by AWS:** it needs a function for each sort of secret.
- **The value in a function's variable:** everyone who can see the function sees it.
- **AWS's caching library for Go, or its Lambda extension.** The library (version 2.3.0) finds a value by its version's ID, which the policies do not allow. When AWS does not answer, or
  refuses, it goes on with an old value without an end and says nothing. The extension is a second program in each function.
