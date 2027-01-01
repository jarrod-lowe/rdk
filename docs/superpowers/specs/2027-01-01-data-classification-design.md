# Data classifications

**Status:** approved on 1 January 2027 (DD-78), and built, in three parts (see [How it is built](#how-it-is-built)). Parts 1 and 3 were tested in AWS that day, and part 2 changes nothing there. It covers what jmail-core calls R32. The numbers
that start with B are entries of `docs/backlog.md`, some of which are still in open pull requests.

A project names its data classifications, and gives one to everything that handles data. `rdk apply` then reports data that would go to a
classification it can't become, or to a place where it may not be. Everything rdk creates is tagged with its classification.

## Scope

**The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.** rdk's README says so where it
introduces classifications, and so does the generated README of each project that uses them.

rdk believes what the definitions say. It doesn't look at the data or at what code does with it. A project with no classifications works as before,
with no new tags or messages.

## The classifications

```yaml
kind: policy/data-classification
name: our-data
description: The data that this project handles
classifications:
  public:
    description: Anyone may see it
    regions: anywhere
    may_be_public: true
    can_become: [internal]
  internal:
    description: IDs, counts and settings that identify nobody
    regions: anywhere
    can_become: [protected]
  protected:
    description: Mail, addresses and logins
    regions: [ap-southeast-2]
    encryption: aws-key
    minimum_tls: "1.2"
    maximum_log_retention_days: 30
```

| Field | Needed | What it says |
| --- | --- | --- |
| `description` | Yes | What data this is |
| `regions` | Yes | `anywhere`, or the AWS Regions where it may be stored, processed and sent |
| `may_be_public` | No | Whether everyone may get it, with no login. The default is `false` |
| `can_become` | No | The classifications that its data may be upgraded to |
| `encryption` | No | The least encryption at rest. Only `aws-key` works at first, which every rdk store has. `own-key` is refused as not supported yet, until B51 |
| `minimum_tls` | No | `"1.2"` or `"1.3"`, for data in flight |
| `maximum_log_retention_days` | No | The longest that logs of this classification are kept |

- **Upgrades follow on.** Public can become protected through internal. A circle is an error.
- **An upgrade may not loosen a rule.** The target may not allow more Regions, weaker encryption, older TLS or longer logs than the source, or be
  public where the source may not.
- **Two sensitive classifications can be unrelated,** such as health and payment. To mix them, a project makes a third that both can become.
- **Several files add up.** The same classification in two files is an error.

### Shared between repositories

This is a policy, so an external policy source (B14) can carry it with no extension. In a shared file, `can_become` may name only classifications of
the same source. A project's own file may name shared ones.

| Case | What happens |
| --- | --- |
| The same classification in the project and a source, or in two sources | An error that names both files, as for a size |
| A project whose classifications are all shared | It has some, so `not_classified` applies |
| A source with levels, and a project with no classifications at all | Nothing. The project didn't write them, so it is no error |
| A source with only levels, checked by itself with `rdk fetch` or `rdk apply` | Accepted |
| `exceptions` in a source | An error, in `rdk fetch` and in `rdk apply` |

## Giving things a classification

Every kind that handles data has the field `data_classification`. It says what the resource is prepared to handle.

```yaml
kind: s3-bucket
name: files
data_classification: protected
```

| Kinds | Field |
| --- | --- |
| `s3-bucket`, `dynamodb-table`, `vector-bucket`, `secret`, `queue`, `event-bus` | Yes |
| `lambda`, `stepfunction`, `ai-model`, `http-api`, `live-updates`, `cdn`, `user-pool` | Yes |
| `external-api` | Yes. It says what this project takes the other one to be prepared for |
| `deploy-tests`, `browser-tests` | Yes. They run on GitHub's machines |
| `scheduled-tests` (DD-82) | Yes. They run in AWS, in the environment's Region |
| `terraform` | Yes, as its author says. rdk can't check inside it |
| `schedule` | No. Its messages are fixed text in the repository |
| `typescript`, `dns-zone`, `alarms`, `dashboard`, `config`, `environment`, policies | No |
| `published-addresses`, `external-addresses`, `external-user-pool` | No. They carry addresses only |

A new kind has to say which it is, or rdk's own tests fail.

## Connections

A connection carries data of the sender's classification, unless it states another. For a read, the sender is what is read.

```yaml
kind: lambda
name: api
data_classification: protected
connections:
  live:
    - profile: send
      data_classification: internal
      classification_lowered_from: protected
      classification_reason: Only the IDs of threads that changed
```

| The data's classification | Result |
| --- | --- |
| Is the receiver's | Fine |
| Can become the receiver's, and a bucket, table or vector bucket keeps it | Warning, `upgraded` |
| Can become the receiver's, and nothing keeps it | Fine |
| Can't become the receiver's | Error, `not_allowed` |
| One end has no classification, and `not_classified` was lowered to allow that | Error, `not_allowed`, unless the connection states one |

- **A statement that lowers needs a reason, and what it lowers from.** It lowers when the sender's classification can't become the stated one. If the
  sender is given another classification later, `classification_lowered_from` no longer matches, and that is an error until somebody looks again. It
  is a list if data goes both ways and both ends are lowered.
- **It covers all that the connection carries,** in both directions if it reads and writes.
- **Folders, rows and single events need no field of their own.** A connection already names them, so it states their classification.
- **Some connections carry no data:** a user pool's app settings, a live-updates address, names in a zone, and a test login of `deploy-tests` or `scheduled-tests`, whose
  calls are connections of their own. Each kind says this in its code.
- **A test login of `browser-tests` does carry data,** as the page then shows what the API answers, on GitHub's machine. It counts as a read of every
  `http-api` that takes that pool's logins. For an `external-user-pool` rdk can't see those, so the connection always needs a statement.
- **A CDN's bucket becomes a connection.** Today it is a field, `bucket`, so nothing would compare the two. It moves under the CDN's `connections`,
  and the bucket keeps `served_by`. A protected bucket behind a public CDN is then `not_allowed`.
- **Other fields that link two resources** have to say in their kind's code whether they carry data. A `typescript` app's `bucket` carries only code.
  A live-updates `function` gets the caller's login and channel, which count as the live-updates' classification. Its answer is yes or no, and no data.

### What a function returns

The returned result is a connection with a name of rdk's own. Only one is permitted.

```yaml
kind: lambda
name: redact
data_classification: protected
connections:
  $output:
    - data_classification: public
      classification_lowered_from: protected
      classification_reason: Names and addresses are removed first
```

It covers only the result, so anything else that the function sends to still needs a statement. It is an error on a function whose result goes
nowhere, such as one that only a schedule starts. The yes or no of a live-updates function is no data.

### The calls of an API

An `http-api` connects to its functions in its OpenAPI document, so a call states its classification there. It covers the request and the answer.

```yaml
/v1/clients/{name}:
  get:
    x-rdk-function: clients
    x-rdk-data-classification: public
    x-rdk-classification-lowered-from: [protected, internal]
    x-rdk-classification-reason: Only the names of apps, before anyone logs in
```

OpenAPI's registry has an extension called [x-data-classification](https://spec.openapis.org/registry/extension/x-data-classification.html), which
isn't used here. It describes one field of a schema and not a call, it needs a masking rule, and its four levels have fixed names. It suits
classifications of single fields, which come with schemas (B50).

### People

People who log in to call an API or listen to live updates are not a connection. A person who reads their own data abroad is not a transfer.

Where nobody has to log in, everyone is the receiver. A `cdn` serves everyone, and so does a call with `x-rdk-auth: open`. The classification of the
CDN, or of what the call carries, then has to have `may_be_public: true`. Otherwise it is an error, `open_to_everyone`.

## Findings and their levels

| Finding | Default | When |
| --- | --- | --- |
| `not_classified` | Error | Something that handles data has no classification, and the project has some |
| `not_allowed` | Error | Data goes to a classification that it can't become |
| `upgraded` | Warning | Data is kept under a higher classification |
| `open_to_everyone` | Error | Something that may not be public is served with no login |
| `outside_regions` | Error | Data is stored, processed or sent outside its Regions |
| `tls_too_old` | Error | A way in or out accepts older TLS than the least |
| `logs_kept_too_long` | Error | A log is kept longer than the classification allows |

A project chooses `error`, `warning` or `ignore` for each, for a kind, or for one resource. The narrowest wins.

```yaml
kind: policy/data-classification
name: our-levels
description: How strict this project is
findings:
  upgraded: ignore
findings_by_kind:
  cdn: { tls_too_old: warning }
exceptions:
  - resource: reranker
    finding: outside_regions
    level: ignore
    accepted_regions: [us-west-2]
    reason: No model of this sort runs in Australia
```

- **An exception needs a reason,** and names a resource, so a shared source can't have one.
- **An exception covers no more than was meant.** One for `outside_regions` lists the Regions, and any other is still a finding. There is none for
  `not_allowed`, `upgraded` or `open_to_everyone`, as it would cover later connections too: a statement on the connection or call is the way. One that
  matches nothing is an error.
- **Lowering `not_classified` hides only that message.** The README lists what has no classification.
- **The project's own level wins over a shared one for the same scope:** the project, or the same kind. The narrowest scope is looked at first, and
  only then who set it. So a shared level for `cdn` holds against the project's own for everything, until the project sets its own for `cdn`. A source
  can then be strict about one kind, and nobody undoes that without naming it. This differs from defaults (DD-79), where `{ default: 7 }` in the project replaces a shared
  `{ prod: 365 }`.
- **Two sources that set a level for the same scope are an error,** unless the project's own policy sets it.
- **The generated README lists each level that was loosened,** also by a source, and each shared one that the project replaced. The audit report (B48) can
  use the same lists.
- **Mistakes in the classifications themselves are always errors,** such as an unknown name, a circle or a missing reason.

## Regions, TLS and logs

| Way out | What rdk checks |
| --- | --- |
| Every resource | Its environment's Region |
| `ai-model` | Its own Region. For a model that runs in several, the Regions that AWS lists, when Terraform runs. A `global.` one is always outside a list |
| `cdn` | Always outside a list of Regions, as copies are kept worldwide. At AWS's own address it accepts TLS 1.0 ([AWS](https://repost.aws/knowledge-center/cloudfront-security-protocols-ciphers)) |
| `deploy-tests`, `browser-tests` | Always outside a list, as they run on GitHub's machines |
| `http-api` | TLS 1.2 is the least, and AWS has no setting to raise it ([AWS](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-ciphers.html)). So `"1.3"` is a finding |
| `live-updates` | AWS documents 1.2 and 1.3 only for names of one's own ([AWS](https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-custom-domains.html)). `"1.3"` is a finding |
| `lambda`, `http-api` logs | How long they are kept. rdk's other logs are kept 30 days |

**Functions get a limit in AWS too.** If a function's classification lists Regions, its own role is denied calls to AWS in any other. This also
catches a mistake in code. Models are left out, as their connection already limits them. It doesn't stop calls to the open internet.

The README lists these, as rdk can't check them or offers no choice:

- A user pool's login pages go through CloudFront. AWS sets the TLS of those at its own address, and doesn't state the least
  ([AWS](https://docs.aws.amazon.com/cognito/latest/developerguide/data-protection.html)).
- A user pool's email. A pool in Melbourne sends it through Sydney and Singapore.
- What a function sends to the internet.
- Custom Terraform and hooks.

## Tags

Everything rdk creates and AWS can tag gets `rdk:classification`, in a project with classifications.

- **What belongs to a resource is tagged like it:** its log group, its role and its queue of failed messages.
- **What handles no data gets `rdk:none`,** such as an alarm or a certificate. A name can't have a colon, so no classification can be called that.
- **Traces can't have tags,** so rdk's code in each function adds `rdk_classification` to each trace as an annotation. X-Ray can search those.
  A step function has no trace of its own, and rdk's own functions (the relay of a table's events, and the numbers of CDNs) say nothing. A function that gets a table's
  events is in no trace at all (B56), and nor is one that runs `scheduled-tests`.
- **Not tagged:** a single schedule and an API's stage, as today; what takes events from a bus to a queue (a subscriber), as AWS keeps its tags as a list in an
  order of its own, so that a change of this tag could go to another one. The queue has the tag. Also what `bootstrap.sh` makes; and custom Terraform, which its author tags.
- **Logs and traces always have their resource's classification,** until they have settings of their own (B52).

Each module gets the tag as an input. A second AWS provider for each classification would be less code, but Terraform then fails when a classification
and its last resource are removed together.

## The generated README

It gets a section with the scope, each resource with its classification and Regions, each statement and exception with its reason, and what rdk can't
check. `rdk explain` shows the new fields and kind.

## jmail-core as an example

This was worked through by hand from its definitions on 1 January 2027. It needs 11 classifications and 4 statements.

| Connection | Result |
| --- | --- |
| `api`, `ingest`, `made-up-rows` and `may-listen` with `main` and `files` | Fine, all are protected |
| `api` and `ingest` send to `live` | One statement each: only the IDs of threads |
| `core` calls `clients` for `getClient` | One statement: only the names of apps. It has to be public, as the call is open to everyone |
| `smoke` calls `core` from GitHub's machines | One statement: made-up data |
| `live` asks `may-listen` | Fine. The answer is yes or no |
| `clients` uses `people` and `live` | Fine. It gets addresses only |
| Later: a reranker in `us-west-2` | Error, unless an exception gives a reason |

`live`, `clients` and `smoke` are internal, and the other eight are protected.

## How it is built

A CDN's bucket moves under `connections` first, in a pull request of its own. It changes a kind that is released: a project with a CDN has to edit its
definition, as jmail-web does. What is made in AWS stays the same, which a plan with no changes has to show. Then three pull requests, each useful
alone and each a draft until it is tested:

1. **The policy, the field and the tags,** with `not_classified` and the README section. It needs a live test.
2. **The connections:** `upgraded`, `not_allowed`, `open_to_everyone`, `$output` and the calls of an API. Nothing in AWS changes, so it needs no live
   test.
3. **Regions, TLS, logs and the limit on functions.** It needs a live test. This completes R32.

- **In the code:** each kind says whether it handles data, and each connection whether it carries any. A missing answer is a failure in rdk's tests,
  as it already is for which way data goes. The same holds for each field that links two resources. A message's level is fixed by its code today, so
  messages need a level of their own.
- **Deploy roles:** no change is expected. They check only the project and environment tags, and an extra one passes. The live test has to show this,
  also for a project that adds classifications later.
- **Tests first:** each finding at each level, each row of the connection table in both directions, shared and own files together, a project with no
  classifications whose output doesn't change, and a check that every resource AWS can tag has the tag.
- **Live tests:** deploy with the real roles, add classifications to a project that exists, read the tags back, and delete as the apply role. The
  third also shows that a function is refused in another Region. Each needs the user's approval first, with a price.
- **Existing projects:** nothing changes until they add classifications. Adding them changes the tags of every resource once. The plan then shows the
  policies of a few roles as known after apply, as they name something whose tags change. Their text stays.

### Settled while building the second part

The design didn't say these, or two parts of it disagreed. Each is the reading that is safer against an accident.

1. **A statement on a connection with an unclassified end needs a reason,** though it names nothing that it lowers from, as there is nothing to compare.
2. **The level between two ends** is the one with the narrowest scope at either end. Of two for a kind, the strictest counts.
3. **An unneeded statement is an error,** also one where no data goes. One that names the receiver's classification is needed, as it accepts `upgraded`.
4. **An open call with no statement** needs `may_be_public` for the classification of the API and for the function's or its `$output`. The table says "what the
   call carries", which is both. A CDN with no classification gets `open_to_everyone`, too.
5. **`live-updates` count for a test login of `browser-tests`,** like an `http-api`, as a page listens with the same login.
6. **Every profile of a `vector-bucket` carries data,** also one that only makes or lists indexes, as their names can be personal.
7. **A function that custom Terraform lets an AWS service call** sends its result back there, so `$output` counts. EventBridge, S3, SNS, the scheduler and
   CloudWatch Logs take no answer.
8. **A value that custom Terraform takes with `ref`** carries no data, being an address or a name. The README lists it with what rdk can't check.
9. **An exception for `not_allowed`, `upgraded` or `open_to_everyone`** is a mistake with a message of its own, which says to use a statement.
10. **What the live-updates' function is asked** has no place for a statement. If it isn't allowed, one of the two classifications has to change.
11. **`classification_lowered_from` takes one name or a list,** and has to be exactly the senders' classifications that can't become the stated one.
12. **A step function (R30) sends what a job has to the functions of its steps, and gets their results,** of which `$output` counts. So it does for a step that waits
    for an answer, though AWS drops that function's own result. Who starts a job or answers a step sends data to it. An express job's result can go back to who
    started it, so that counts both ways. AWS keeps what each step got for 90 days, but as with a queue's messages that is no `upgraded`.

### Settled while building the third part

Here too, each is the reading that is safer against an accident.

1. **`accepted_regions` is needed in an exception for `outside_regions`,** and takes a list, or `anywhere` for what is all over the world: a CDN, tests, and a `global.` model. Anything else with
   `anywhere` is an error, and so is a Region in the list that isn't needed. With `level: error` there is none, as the exception is then for every Region.
2. **An exception for `tls_too_old` or `logs_kept_too_long` has no limit of its own.** The design asks for one only for Regions. So it also covers an older version or a longer time that somebody sets later.
3. **Something with no classification is held to the rules of the data that its connections say it gets,** of all of them. Otherwise an accepted `not_classified` would
   also hide that protected data goes to another Region.
4. **A cross-Region model is checked on the profile that rdk makes,** as the deploy roles may not read AWS's own. A new one is therefore found in the deployment and not in the plan. The
   profile is there by then, and nothing may use it. An accepted Region that such a model doesn't need isn't noticed.
5. **The limit on a function follows its classification, and not the level of the finding.** The Regions that an exception accepts are added, and so is the function's own, as its log and traces
   are there. An accepted Region of a function is never called unneeded, as only its code knows.
6. **Only functions get the limit.** The design names no other role. Those of tests, of rdk's relay and of a user's own modules don't have it. Nor has the function of `scheduled-tests` (DD-82), whose
   role can only make the calls, and get the logins, that its connections name. All of those are in its own Region.
7. **Global services are let through,** as AWS takes each call to them as one to us-east-1: IAM, STS, Organizations, Route 53, CloudFront, Shield, billing and account settings. Every Region has an
   STS too, and STS's old global address counts as us-east-1, so STS is let through everywhere.
8. **A CDN's TLS counts for each environment.** Where a zone has the type `none`, the CDN has no name of its own, and accepts TLS 1.0.
9. **A log that has no setting counts too,** which is that of what sends a table's events. It is kept for 30 days. Traces aren't logs, and the README says that they are kept for 30 days.
10. **An `external-api` counts as in the environment's Region,** as its address is published there, and as a function can call no other.
11. **Custom Terraform counts as in the environment's Region,** and its TLS isn't checked. The README says so.
12. **The log of an express step function counts,** at 30 days, with no setting. AWS's own history of a standard job isn't a log, as traces aren't. AWS keeps it for 90 days, and the README says so.
13. **The role of a step function doesn't have the limit,** as its steps can only call the project's own functions, in the same Region, which have it. Steps that use other things (B53) will need it.

## Left out

- Classifications of single fields. Schemas (B50) could give them.
- Looking at data in flight (B49).
- Keys of the project's own (B51), and settings for logs and traces (B52).
- Reading another project's classifications. `external-api` states them here instead.
- Keeping functions off the open internet, which needs a private network and costs money.

## Decided on 1 January 2027

The user decided the scope, the four things that a classification controls, and `may_be_public` as a fifth, one field for every kind, a classification
on each connection, what a statement lowers from, `$output`, the tags, an error for what isn't classified, a warning only where data is kept, and that
it is a policy.

These came with the approval of the design, as they had not been agreed before:

1. `can_become`, as the form of the list of upgrades.
2. For logs, the classification sets the longest time they are kept.
3. A call in an OpenAPI document can state its classification.
4. Folders and rows get theirs on the connection, not on the bucket or table.
5. `data_classification` names a policy's entry but doesn't end in `_policy`, as an exception to that rule.
6. A function whose classification lists Regions is denied calls to AWS in others.
7. A CDN's bucket moves under `connections`, which changes the definitions of projects that have a CDN.
8. Login pages and email of a user pool are listed in the README, and are not findings.

One more differs from the earlier idea of a central file, where anything below error needed a reason: here only an exception for one resource needs
one. A level for the whole project or for a kind doesn't.
