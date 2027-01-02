# Audit report

**Status:** approved on 2 January 2027 (DD-88). It comes from B48 in the backlog. Both parts are built, and the live test passed.

Each project sends a full report about itself to an address that a policy names, and that address can refuse a deployment before anything changes. rdk sends everything that it knows about the project, and the receiver decides what matters.

## Using it

```yaml
# rdk/audit.yaml, here or in a shared policy repository
kind: policy/audit
name: audit
description: Where our audit reports go
places:
  compliance:
    address: { default: "https://audit.example.com/rdk" }
defaults:
  place: { default: compliance }
wait_seconds: { default: 120 }
when_unanswered: { default: continue, prod: stop }
```

- **`places` and `defaults` work as in `policy/alarms`.** A shared policy can name the place once for every repository. A repository's own default comes before the shared one.
- **`wait_seconds` is how long rdk waits for a decision,** with every try counted.
- **`when_unanswered` says what happens if there is none in that time.** The values shown for both are the default policy, so most policies can leave them out.
- **Without a place, nothing is sent,** and the pipeline is as it is today.
- **`rdk audit` prints the bypasses on your own machine,** with or without a place. `rdk audit --log-format=jsonl` gives the full report.

## When it is sent

Every request has the full set of data. Only the `moment`, and the result at the end, differ.

| Moment | Where in the pipeline | If refused | If unanswered |
| --- | --- | --- | --- |
| `pull_request` | The plan job of each environment. The plan is still shown | The job fails, so the pull request shows it before the merge | As `when_unanswered` says |
| `before_deployment` | The apply job of each environment, before it takes AWS credentials. For production, that is after the reviewers approve | The deployment stops, and nothing has changed | As `when_unanswered` says |
| `after_deployment` | The end of the same job, also when it failed. It says `succeeded`, `failed` or `cancelled` | No effect, as it is done | A warning |

- Pull requests from forks and from Dependabot can't ask, as they have no plan job. They are asked about when they deploy.
- The last report says how the apply went. Tests after the deployment run in later jobs, so their results are not in it.
- A run that somebody started by hand sends the same reports (DD-86). Its token has the `event_name` `workflow_dispatch`, and if it bypasses the rollout, `bypasses` says so.
- A run that GitHub kills sends no last report. The receiver sees a start without an end.

## What is in it

Everything that rdk knows, unless there is a reason to leave it out. rdk doesn't guess what a receiver wants to check. Logs kept too long can matter as much as logs not kept long enough.

It is one JSON document, with a version number for its format:

```json
{
  "audit_format": 1,
  "report": {
    "id": "…", "moment": "before_deployment", "environment": "prod",
    "repository": "acme/shop", "commit": "…",
    "run": "https://github.com/acme/shop/actions/runs/…", "attempt": 1
  },
  "source": {
    "clone_url": "https://github.com/acme/shop.git",
    "ref": "refs/heads/main", "commit": "…",
    "commit_url": "https://github.com/acme/shop/tree/…",
    "pull_request": null
  },
  "deployment": { "rdk_version": "v0.6.0", "approved_by": ["some-login"], "result": "succeeded" },
  "definitions": [
    { "name": "worker", "kind": "lambda", "file": "rdk/worker.yaml",
      "as_written": {},
      "settings": [
        { "setting": "log_retention_days", "environment": "prod",
          "value": 14, "rdk_default": 30, "differs": true,
          "from": "rdk/logs-policy.yaml" }
      ] }
  ],
  "connections": [], "permissions": [], "environments": [],
  "documents": [], "checks": [],
  "bypasses": [
    { "type": "deletion-protection-off", "resource": "orders",
      "file": "rdk/orders.yaml", "setting": "deletion_protection", "value": false,
      "rdk_default": true, "environments": ["dev", "prod"], "reason": null }
  ],
  "warnings": [],
  "not_seen": ["What the Terraform in terraform/mailer creates"]
}
```

**`source` points at the exact code,** so that the receiver can fetch and read it. On a pull request, `commit` is GitHub's trial merge, which is what the pipeline checks, and `pull_request` has the number, the address and the branch's own last commit. For a private repository the receiver needs its own right to read, as rdk sends no login for it.

**`deployment`** has `approved_by` for production only, and `result` only in the report after a deployment: `succeeded`, `failed` or `cancelled`.

| Part | What it has |
| --- | --- |
| `definitions` | Every definition and policy, also the shared ones: as it is written, and each setting in every environment |
| Each setting | Its value, where that comes from, rdk's default, and whether they differ, in either direction. Settings that nobody wrote are there too |
| `connections` | What sends to, reads or calls what, with the connection's own settings and data classification |
| `permissions` | The statements that authors wrote, who asked for each, and the reasons |
| `environments` | The whole deployment file: accounts, Regions, reviewers, alarm topics and domain names |
| `documents` | The API documents and the steps of step functions |
| `checks` | The accept files, a project's own settings files for checks, and comments that switch off a rule |
| `bypasses` | The same facts again, as a list of what is less safe than rdk's default, so that no receiver has to work that out |
| `warnings` | The warnings that `rdk apply` gives about the project, but for `pipeline-removed`, which is about what one apply changes |
| `not_seen` | What rdk can't look into: custom Terraform, the project's hooks, and workflows of its own |

Only these are left out:

- **Secrets:** a secret's value, and any text that the secret scanner's files hold. An accepted finding is its file, line and rule.
- **Code:** functions, apps and custom Terraform. The report has the commit, so a receiver that may read the repository can fetch them.

The report has account numbers, a list of weak points and the login of whoever approved. So few people should read what the receiver keeps.

## What counts as a bypass

A bypass is anything less safe than rdk's own default. rdk doesn't rank them. The list is a help and not a filter: what isn't in it is still in the report.

| Group | Bypasses | Reason today |
| --- | --- | --- |
| Protection turned off | `deletion_protection: false`, `account_local: false` or `versions: false` on a bucket, no table backups, key rotation `never`, a table with no limit on what it may cost (`unlimited`) | None |
| Alarms and logins | Alarms that don't send, test logins allowed in production | None |
| Open to anyone | API calls with `x-rdk-auth: open` | Required |
| Permissions | Statements that the author wrote, in custom Terraform and step functions | Only for those without tags |
| Events for other projects (added with DD-91) | A bus's `granted_to_roles` that is the same in every environment or names no project, and that check switched off | None |
| Data classification | Exceptions, lowered findings and lowered classifications | Required for exceptions and lowered classifications |
| Packages | `new_packages`, used before they are 7 days old | Required |
| Accepted findings | `.govulncheck-accept`, `.osv-accept`, `.betterleaksignore`, `.trivyignore` | Required in the first two, which also have a last day |
| Checks changed | A project's own settings file for a check, which replaces rdk's | None |
| Comments | Comments that switch off a rule, such as `//nolint`, and `x-lint-ignore` | Enforced in TypeScript only |
| Deployment | Production without reviewers, a rollout that is all at once or has no real calls before all of them | None |
| Deployment | A run that bypasses the rollout (DD-86). It has no file, and says who started it and which run it is | Required |
| The audit itself | `when_unanswered: continue` for production, or a place other than the shared one | None |

- Where no reason is written, the report says so. This design adds no new reason fields.
- Accepted findings, settings files and comments are found by reading the project's files. rdk looks for a fixed list of comment forms, and the report names them.
- **A new setting can't be forgotten.** Each field of a kind has to say which of its values are less safe, or that none are. A test fails for a field that says neither.

## What the receiver does

rdk documents this, and makes no receiver.

It takes a report in one request, and gives the decision in others:

```text
POST /rdk                     the report
  202 Accepted
  Location: /rdk/results/8f2c
  Retry-After: 10

GET /rdk/results/8f2c         after 10 seconds
  202 Accepted                still deciding
  Retry-After: 60

GET /rdk/results/8f2c         after 60 more seconds
  200 OK                      go, with messages
  or 403 Forbidden            stop, with messages
```

1. **rdk submits the report.** The only good answer is `202`, with the address of the result in `Location`. There is never a decision here, so a `403` is only an error.
2. **rdk asks that address for the result,** until there is one or the time is up. `202` means still deciding, `200` is go, and `403` is stop.

`Location` and `Retry-After` are standard HTTP headers. `Retry-After` says how many seconds to wait before asking, and the receiver can change it each time. Without it, rdk asks after 2 seconds, then 5, then 10, then every 20.
The header's other form, a date, counts as none. If it is longer than what is left of the time, rdk gives up at once.

**`Location` has to be on the same host as the address in the policy.** rdk sends GitHub's token with every request, and it mustn't go to anyone else. The path can be anything.

### The result

`200` and `403` have a body of the same form:

```json
{
  "audit_format": 1,
  "report": {
    "id": "…", "moment": "before_deployment", "environment": "prod",
    "repository": "acme/shop", "commit": "…",
    "run": "https://github.com/acme/shop/actions/runs/…", "attempt": 1
  },
  "reference": "AUD-1234",
  "messages": [
    { "level": "error", "text": "Production tables need deletion protection. For an exception, ask …",
      "resource": "orders", "file": "rdk/orders.yaml" },
    { "level": "warning", "text": "From March, logs must be kept for 90 days" },
    { "level": "notice", "text": "The last review of this project was in May" }
  ]
}
```

- **`report` is copied back from the request as it is.** So an answer says by itself which report it is for, wherever it is kept. Its `id` has to match the one that rdk sent. An answer to another report counts as unanswered.
- **`reference` is optional, and is the receiver's own name for its result.** The pipeline shows it, so that people can quote it when they ask.

| Level | For | Shown as |
| --- | --- | --- |
| `error` | What is wrong now, and how to fix it or get an exception | An error on the run |
| `warning` | What should change, or will be refused later | A warning on the run |
| `notice` | Anything else worth knowing | A notice on the run |

- **A level never changes the decision.** An `error` with a `200` still goes on, and a `403` with no `error`, or with no messages at all, still stops.
- **`audit_format` has to be there,** also when `messages` is empty. A firewall or gateway can send a `403` of its own, and a wrong address can send a `200` with a web page. This is how rdk knows that the receiver answered.
- **`resource` and `file` are optional.** With a `file`, GitHub shows the message at that file in the pull request.
- **All messages are also in the run's summary,** in the order `error`, `warning`, `notice`. A level that rdk doesn't know is shown as a warning.

### How long it can take

`wait_seconds` in the policy is the time for everything together, for each report: submitting, asking and trying again. It can be 10 to 900, and the default policy is 120. One request waits up to 30 seconds for its answer, and each gets a new token.

A receiver that takes 5 minutes needs, for example, `wait_seconds: { default: 600 }`. The job runs all that time, so it uses 5 more GitHub Actions minutes for each environment.

With the default 120, rdk gives up after 2 minutes, and `when_unanswered` decides: `prod` stops, and the others go on with a warning. The receiver can still finish. Someone who then runs the failed job again sends a report with a new `id`, for the same commit and environment. The receiver can find its decision by those, and have the result ready at once.

### Errors

Anything but the answers above is an error. The pipeline says what probably went wrong. It tries the same request again where that can help, and else the report is unanswered, so `when_unanswered` decides.

| What comes back | When submitting | When asking for the result | Tries again |
| --- | --- | --- | --- |
| `200`, or another `2xx` | Something else answered, or the receiver has a fault | The same, for a `200` without the right body or for another report | No |
| `202` without a `Location`, or with one on another host | The receiver has a fault | Means still deciding, and needs no `Location` | No |
| `3xx` | The address has moved. rdk never follows it | The same | No |
| `400` or `422` | The receiver can't read this format of report, and may need an update | The receiver has a fault | No |
| `401` | The receiver doesn't accept the token: its issuer or audience is set wrongly | The same | No |
| `403` | This repository may not submit, or a firewall refused | Stop. Without the right body, something else refused | No |
| `404`, `405` or `410` | The address in the policy is wrong | The receiver has lost the result | No |
| `413` | The report is too large for the receiver | Not expected | No |
| `408`, `425` or `429` | The receiver is busy | The same | Yes |
| Any other `4xx` | The receiver doesn't accept the request | The same | No |
| `5xx` | The receiver has a fault | The same | Yes |
| No connection, or no answer within 30 seconds | The receiver is down or slow, or the address is wrong | The same | Yes |

- **A report that is submitted again has the same `id`,** so the receiver should answer with the same `Location` and not start again.
- **`100` and the other `1xx` are not answers.** HTTP sends them before the real status, on the same connection. rdk waits for the status that follows.
- **After a deployment, rdk only submits.** A `202` is enough, with or without a `Location`, as there is nothing left to decide.

### What it should do with them

- **It gives a result only to the repository that submitted the report.** The requests for the result have the token too, so it can check that.
- **It knows who is asking from GitHub's signed token,** sent in the `Authorization` header and made for this address only. It must check the signature, the issuer and the audience, and take the repository from the token and not from the report.
- **Only reports of deployments are a record.** A pull request can change its own pipeline, and so what it sends. Its report is only a question.
- **Rules that no project may break live here.** So account-local buckets by policy (B1, which has left the backlog) and DD-7's mandates need nothing more in rdk.
- **It keeps the reports, and notices when one is missing.** Whoever can merge can also take out the policy, and rdk can't prevent that.
- **Messages are public in a public repository,** as they show in the pipeline's log.

## Limits

- Values that someone typed into a definition are sent as they are. If one of them is a secret, it is in the report too. The secret scanner is what finds those.
- This stops accidents and makes bypasses visible. It doesn't stop a determined bad actor, as with data classification.
- With `stop`, a fault at the receiver holds up production for every project that uses it. The way out is a change of policy, through a pull request.
- The address is in the repository, so it is public in a public one. The token is what protects it.
- A development build of rdk makes no report on GitHub, so that counts as unanswered.
- The report can be large. Its size is measured on rdk's test projects in the first part. AWS's API Gateway takes up to 10 MB.

## How it is built

| What | How |
| --- | --- |
| The report | A new `internal/audit`, used by `rdk audit`. It reuses what `rdk apply` and `rdk explain` already work out |
| Making it in the pipeline | The check job already installs rdk. It makes the report, and passes it on as an artifact |
| Sending it | A script in the plan and apply jobs, which can already ask GitHub for a token |
| Who approved | Only the production job may read this from GitHub, and it can already |
| Deploy roles | No change, and no new `RolesVersion` |

Two pull requests:

1. The report, the marks on every field, and `rdk audit`.
2. `policy/audit`, and sending it from the pipeline.

## Testing

Tests cover each bypass, each answer, and the policy's order.

Only GitHub can sign the token, so the second pull request had a live test there. Beforehand, AWS's documents said that API Gateway takes [RSA-signed tokens with a matching issuer and audience](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-jwt-authorizer.html), and [requests of up to 10 MB](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-quotas.html).

### The live test

It ran on 2 January 2027, with a development environment in a private repository, a production one in a public repository, and a receiver that was a small Lambda function behind an API Gateway JWT authorizer. The
authorizer took GitHub's address as the issuer and the receiver's own address as the audience, and needed nothing more.

| What was tried | What happened |
|---|---|
| A pull request that the receiver allows | The real token was accepted (without one the answer is `401`), and the plan was shown |
| Its deployment | Asked first, then deployed, then reported as `succeeded` |
| A pull request that it refuses | The plan stayed, the job failed, and the receiver's message was on the definition's file |
| A deployment that it refuses | Stopped before AWS credentials: nothing changed, and there was no report afterwards |
| A deployment whose `post-apply` hook fails | Reported as `failed` |
| A deployment to production, which a person approves on GitHub | Asked after the approval, and the report names that person in `approved_by`. Then deployed, and reported as `succeeded` |

**Not tried on GitHub:** a receiver that gives no answer. Local tests have that, for `stop` and for `continue`.

## Three choices

1. **A different number is marked, but isn't in the list of bypasses.** Logs kept for 14 or 400 days have `differs: true` beside rdk's default of 30. rdk can't say which of the two is less safe, as that depends on what the receiver checks.
2. **Every statement of permissions that an author wrote is a bypass,** even where an administrator approved it.
3. **A project's own settings file for a check is a bypass, whatever it says.** rdk can't tell whether it is stricter or looser, so the report has the file's text too.

## Left for the backlog

- Showing on a pull request which bypasses it adds or takes away
- A weekly report from projects that nobody deploys. Until then, the receiver has each accepted finding's last day
- Required reasons for the bypasses that have none
- A ready-made receiver
