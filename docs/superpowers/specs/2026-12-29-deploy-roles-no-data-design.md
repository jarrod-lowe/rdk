# Deploy roles that cannot read data

**Status:** decided and built (2026-12-29, DD-34), all of it. The policies are tested against rdk's model of IAM, and
most of it was tried in AWS: [the live test](#live-in-the-sandbox) says what was, and what not.
[What building it changed](#what-building-it-changed) is in the text below too.
It meets R2 of [what jmail needs from rdk](https://github.com/jarrod-lowe/jmail-core/blob/main/docs/design/RDK-REQUIREMENTS.md).
It builds on DD-21, DD-22 and DD-24, and does the reading half of the backlog's "Narrow the GitHub deploy roles to
what each repo uses".

## What is needed

R2: nothing in the pipeline, on a branch or on `main`, can read what is stored in the account: files, rows, messages,
logs, vectors, parameters, secrets or users. That includes other projects' data. The exceptions are the project's own
Terraform state and, later, published addresses (R12). A definition can open one more: the project's own SSM
parameters ([below](#the-projects-own-parameters)).

**Done when** both roles are refused each of those, in an account that holds another project's data, and still deploy.
jmail needs it before rdk is set up in the account that holds stored email.

## Problem

- **Both roles have AWS's `ReadOnlyAccess`, on the whole account.** It reads S3 objects, table rows, log events, vectors,
  every kind of SSM parameter and Cognito's users. Only `sqs:ReceiveMessage` is refused (DD-24). It does not allow
  `secretsmanager:GetSecretValue`.
- **Any branch can use the plan role,** by opening a pull request.
- **Every project's state is in reach of both roles,** and state holds whatever Terraform knows.
- **The apply role has a second way.** `ChangeOwn` gives it `s3:*`, `logs:*` and `lambda:*` on the project's own things, so
  it could read their contents without `ReadOnlyAccess`.

## In short

1. `ReadOnlyAccess` goes from both roles. In its place is a short **allow list**: the settings of the environment's own
   things, by tag where AWS shows the tags, and by name.
2. Both roles get the same **denial** of reading contents, whatever else allows it. The two are one managed policy, which both
   roles have.
3. A project with custom Terraform (`kind: terraform`) can read the settings of the services that its `permissions` name, and
   the plain parameters under a path of its own that they name.
4. `RolesVersion` becomes 4 and the series 0.4, so every account is bootstrapped again.

## Why both an allow list and a denial

| | Stops what AWS adds later | Stops a resource's own policy | Stops the apply role's `s3:*` |
| --- | --- | --- | --- |
| Denial on top of `ReadOnlyAccess` | No | Yes, for what it lists | Yes |
| Allow list alone | Yes | **No** | **No** |
| Both | Yes | Yes, for what it lists | Yes |

- **A denial alone fails open.** `ReadOnlyAccess` changed 21 times in the last year. Among what appeared were
  `dynamodb:SearchVectors` and `s3vectors:QueryVectors`. Each would be open until rdk listed it.
- **An allow list alone is not enough.** Inside one account, a bucket's policy can let a role in although the role's own
  policy says nothing. One with `Principal: "*"` lets in everyone in the account. Only a denial stops that.
- **`SecurityAudit` and `ViewOnlyAccess` were considered.** `SecurityAudit` still lists vectors and users, and seems to lack
  `lambda:GetFunction`. `ViewOnlyAccess` lacks `iam:GetRole` and most settings of a bucket. AWS changes both too.

## Design

### What both roles may read

One statement for the environment's own things, and three short ones for what is not its own. They replace `ReadOnlyAccess`.

```yaml
- Sid: ReadOwnSettings
  Effect: Allow
  Action:
    - iam:Get*
    - iam:List*
    - lambda:Get*
    - lambda:List*
    - logs:Describe*
    - logs:List*
    - s3:Get*
    - s3:List*
  Resource:
    - !Sub arn:${AWS::Partition}:iam::${AWS::AccountId}:role/${Project}-${Environment}-*  # one that is not there
    - !Sub arn:${AWS::Partition}:iam::${AWS::AccountId}:role${RolePath}${Project}-${Environment}-*
    - !Sub arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:${Project}-${Environment}-*
    - !Sub arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:/${Project}/${Environment}/*
    - !Sub arn:${AWS::Partition}:s3:::${Project}-${Environment}-*
  Condition:
    StringEqualsIfExists:
      aws:ResourceTag/rdk:project: !Sub ${Project}
      aws:ResourceTag/rdk:environment: !Sub ${Environment}
- Sid: ReadToDeploy
  Effect: Allow
  Action:
    - access-analyzer:ValidatePolicy
    - logs:DescribeLogGroups
  Resource: "*"
- Sid: ReadBootstrap
  Effect: Allow
  Action:
    - cloudformation:DescribeStacks
    - s3:GetBucketTagging
  Resource:
    - !Sub arn:${AWS::Partition}:cloudformation:${AWS::Region}:${AWS::AccountId}:stack/${AWS::StackName}/*
    - !Sub arn:${AWS::Partition}:s3:::${StateBucket}
- Sid: ReadTracingLayer
  Effect: Allow
  Action: lambda:GetLayerVersion
  Resource: arn:aws:lambda:*:901920570463:layer:aws-otel-*
```

- **Wildcards for actions, and names for resources.** A list of single actions would break a deploy when the provider
  starts to make another call. The names are what limit this, and the denial below takes the contents out.
- **Tags wherever AWS shows them, and one statement for every kind.** *Decided by the owner* (2026-12-29): rely on tags where that is
  possible, so that statements can be put together and the policies stay small. A new kind adds two actions and a name here.
- **"If exists", and names beside the tags, because a thing may have no tags to show.** With `StringEquals` alone:
  - *a new thing* would be refused for a moment. In the Sandbox, calls on a new log group were refused for a second or two, until its tags
    counted. The provider tries a change again, and is not known to do so for a read;
  - *a deleted thing* would give "access denied" in place of "not found". The provider asks after a delete, and when something was
    deleted by hand, and needs to hear "not found". Past deploys got that answer for functions, tables, mappings and
    permissions;
  - *a bucket* shows its tags only once its access control by tag is on.

  Then the name alone decides. When the tags are there and are another project's, the read is refused.
- **A role is named with its path and without.** For a role that does not exist, IAM checks the ARN without its path, as it does not know it.
  With only the path, a role that was deleted by hand gave "access denied" to every plan. Without it, IAM answers "not found".
  - *For reads only.* Terraform reads first, drops a role that is gone, and makes a new one, for which IAM has the path from the request. So
    the apply role's statements stay as they are.
  - *Nothing else of rdk's has a path in IAM.* The names of log groups and parameters hold their slashes themselves. In a custom module, an
    instance profile with a path has the same fault: give it none, or name both ARNs in the statement.
  - *It opens little:* a role with no path whose name fits, and that shows no other project's or environment's tags.
- **`logs:DescribeLogGroups` cannot be held to a name.** So the names of all log groups stay visible.
- **`s3:ListBucket` is needed,** as it is what allows `HeadBucket`, which the provider calls. IAM cannot tell that from a
  listing, so the names of files in the project's own buckets stay visible. Other buckets' are not.
- **`cloudformation:DescribeStacks` is for the roles' own stack,** which is the one that `check-bootstrap.sh` reads.
- **`lambda:GetLayerVersion` is for the tracing layer,** which is in an account of AWS's. Lambda asks it of whoever gives a function
  a layer.
- **The apply role's statements for the state gain `s3:ListBucket` on the state bucket.** It had that only by
  `ReadOnlyAccess`. Terraform lists the workspaces, and S3 answers "not found" for a state that is not there yet only to a role
  that may list. It has no condition of a prefix, as S3 may not count one there. So code on `main` can list the names of all
  states in the bucket. The plan role's stay as they are, with the prefix.
- **`terraform init` asks for the state of the workspace `default`, at the top of the bucket.** rdk keeps nothing there.
  - *The apply role may read that one key* (`NoState`), so that S3 can answer "not found". Naming the workspace with `TF_WORKSPACE` instead
    does not do: `init` stops with "currently selected workspace does not exist" when the bucket has another environment's state and not yet
    this one's, which is the first apply of every second environment. The bucket's own policy stops the role from writing the key.
  - *The plan role may not.* `plan.sh` uses the bucket only once this environment's state is there, so it can name the workspace.

### What both roles are denied

It takes the place of `sqs:ReceiveMessage` in the `Never` statement of both roles, so the plan role's `guard-rdk` goes.

```yaml
# Files. The project's own state is the only exception.
- Sid: NeverReadFiles
  Effect: Deny
  Action: s3:GetObject*
  NotResource:
    - !Sub arn:${AWS::Partition}:s3:::${StateBucket}/${Project}/${Environment}/terraform.tfstate
    - !Sub arn:${AWS::Partition}:s3:::${StateBucket}/${Project}/${Environment}/terraform.tfstate.tflock
    - !Sub arn:${AWS::Partition}:s3:::${StateBucket}/terraform.tfstate  # nobody's; only the apply role is allowed it
- Sid: NeverReadData
  Effect: Deny
  Action:
    # Other ways to files
    - glacier:GetJobOutput
    - s3:GetDataAccess
    - s3:GetIncompleteUpload
    - s3-object-lambda:GetObject*
    - s3-outposts:GetObject*
    - s3express:CreateSession
    - s3tables:GetTableData
    # Rows and documents
    - dynamodb:BatchGetItem
    - dynamodb:ConditionCheckItem
    - dynamodb:GetItem
    - dynamodb:GetRecords
    - dynamodb:PartiQLSelect
    - dynamodb:Query
    - dynamodb:ReadDataForReplication
    - dynamodb:Scan
    - dynamodb:SearchVectors
    - es:ESHttp*
    # Messages
    - kinesis:GetRecords
    - kinesis:Receive*
    - kinesis:SubscribeToShard
    - ses:GetArchive*
    - sqs:ReceiveMessage
    # Logs
    - logs:FilterLogEvents
    - logs:GetLogEvents
    - logs:GetLogObject
    - logs:GetLogRecord
    - logs:GetLookupTable
    - logs:GetQueryResults
    - logs:ListAnomalies
    - logs:StartLiveTail
    - logs:StartQuery
    - logs:Unmask
    # Vectors
    - s3vectors:GetVectors
    - s3vectors:ListVectors
    - s3vectors:QueryVectors
    # Parameters and secrets
    - secretsmanager:BatchGetSecretValue
    - secretsmanager:GetSecretValue
    - ssm:GetParameter        # goes to a statement of its own when a path is opened
    - ssm:GetParameterHistory
    - ssm:GetParameters
    - ssm:GetParametersByPath
    # Users, and the secrets of an app that logs them in
    - cognito-idp:AdminGet*
    - cognito-idp:AdminList*
    - cognito-idp:ListUserPoolClientSecrets
    - cognito-idp:ListUsers*  # and ListUserSessions, as IAM ignores case
    - identitystore:DescribeUser
    - identitystore:ListUsers
    # Someone else's access: a function's answer, or another role. A durable execution
    # keeps what went into a function and came out
    - execute-api:Invoke
    - lambda:CheckpointDurableExecution
    - lambda:GetDurableExecution*
    - lambda:Invoke*
    - sts:AssumeRole
  Resource: "*"
# A direct call, and the two services that hand back what they decrypt.
- Sid: NeverDecrypt
  Effect: Deny
  Action: kms:Decrypt
  Resource: "*"
  Condition:
    "Null":
      kms:ViaService: "true"
- Sid: NeverDecryptSecrets
  Effect: Deny
  Action: kms:Decrypt
  Resource: "*"
  Condition:
    StringLike:
      kms:ViaService: [secretsmanager.*, ssm.*]
```

- **The project's own data is refused too.** Terraform never reads it: rdk's modules have no `aws_s3_object` and no
  `force_destroy`.
- **`kms:Decrypt` must not be refused outright.** Past deploys in the Sandbox show it in both roles, each time made by
  Lambda, for a function that was being read or changed. A custom module that makes a table with a KMS key of its own needs it through
  DynamoDB too. So only two ways are refused: a direct call, and a call through Parameter Store or Secrets Manager. What other services
  hold is refused at the service.
- **This denial is only what could be reached without `permissions`:** what the roles' own wildcards match, the apply role's `s3:*`,
  `lambda:*` and `logs:*`, and things whose own policy can let a role in. The rest comes with the service that a definition names
  ([below](#what-is-denied-in-a-service-that-is-named)).
- **Every action was judged,** in `internal/bootstrap/testdata/read_actions.txt`: all that read in `iam`, `lambda`, `logs` and `s3`, and
  those of any service that return contents or credentials. The tests hold the policy to that list, and not to a copy of the denial.
  A new version of cfn-lint knows the actions that AWS has added, and the tests fail for one that is not judged.
- **An API's method (`execute-api:Invoke`) answers as a function does.** A hook can still call an API that asks for no IAM signature.
- **`sts:AssumeRole` closes a way round.** The apply role may create a role, and a role whose trust names the apply role can
  be assumed with no permission of the caller's. The workflow's own login is another action,
  `sts:AssumeRoleWithWebIdentity`, which this does not touch.
- **`lambda:Invoke*` is refused** because a function can return what it reads. R5 (tests after a deploy) has to add calls that are
  declared. A `post-apply` hook that calls a function would stop working. A module's `lambda:*` does not help.
- **Parameters are refused everywhere, unless a definition opens a path** of the project's own. Only `ssm:GetParameter` can be
  opened. AWS does not apply a denial of single parameters to `GetParametersByPath`, so that stays refused.

### One policy for both roles

What both may read and what both are denied is the same, so it is written once: a customer managed policy in the roles stack, attached to
both roles.

- **Its name** is `<project>-<environment>-rdk-read` by the default policy.
- **It has its own limit,** of 6,144 characters, and takes nothing from the 10,240 of a role's inline policies. The apply role needs those
  for the kinds to come.
- **The apply role cannot change it or detach it.** Its ARN joins the boundary's in `KeepRdk`, which protects both roles already.
- **The naming policy names it,** as it names the boundary.

### Custom Terraform

Today `permissions` go to the apply role only, and `ReadOnlyAccess` does the reading for both. Without it, a module that makes a
queue could not be planned.

**The rule:** for each service that a statement in `permissions` names, both roles may do `BatchGet*`, `Describe*`, `Get*` and `List*`, but for the
calls that are known to return contents. The rest of the statement is for the apply role only.

- **They are one statement for all the services together,** in the policy that both roles have, with the same tag condition as above and
  `Resource: "*"`. It has no names, as many of these things have a generated id, and many `Describe` calls take no resource at all.
- **So another rdk project's tagged things are refused** wherever the service shows IAM their tags. What has no tags, or is in a call that
  shows none, can be read: its settings, and not the contents that the denial lists.
- **`iam`, `lambda`, `logs` and `s3` are held to the statement's own `Resource`** as well, in one more statement for the four. The base
  covers the environment's own things already, and settings of functions outside rdk, which have no tags, should stay closed.
  Each has only the ARNs of its own service. One that is asked for with `Resource: "*"` goes with the other services.
- **`ssm` gets only three calls:** `GetParameter` (for an opened path), `DescribeParameters` and `ListTagsForResource`. Its other reads return the
  output of commands (`GetCommandInvocation`) and credentials (`GetAccessToken`). A read of what else a module can make in it, such as
  `ssm:GetDocument`, goes to both roles when a statement writes it out in full.
- **So do some reads with other verbs,** such as `states:ValidateStateMachineDefinition`, which the provider calls in the first plan. AWS's access
  level is not in rdk, and actions such as `Search*` and `Query*` can return contents. So they are a short list
  (`otherReads` in `internal/perm/known.go`), all of which AWS calls reading. The advice for a plan that is refused knows it: it says
  whether any statement for the service is enough, whether the action must be written out, or that no permission helps.
- **The administrator sees it.** `permissions.json`, `bootstrap.sh` and the README list the services that both roles may read, and say that this
  is settings and whatever else those calls return that rdk does not deny.
- **AWS's `ValidatePolicy` is not asked about these reads,** as it is about `permissions`. rdk writes them, and a service may have no
  `Describe*`. An error from it would stop the bootstrap for something that no definition can correct.
- **The ids of the statements do not change,** so an upgrade does not ask for the same `permissions` again. The roles can read less than
  before.
- **No new field.** A module that only reads another service, such as a data source for a VPC, declares a statement with that
  read, such as `ec2:DescribeVpcs`.
- A project without `permissions` gets none of this. jmail is one.

**What custom modules lose:**

- An encrypted `aws_ssm_parameter` (`SecureString`). A plain one needs its path opened, as below. If a module makes an encrypted one,
  AWS has it before the read-back is refused, and every plan reads it back from then on, also when it is out of the module. Only deleting
  the parameter by hand helps. The advice, the README and the comment in a new module say so.
- `aws_s3_object`, `aws_lambda_invocation`, `aws_dynamodb_table_item`, `aws_cognito_user`, `aws_athena_database` (it reads the result of a query),
  and any data source that returns contents or a login: ECR's and CodeArtifact's tokens, and Redshift's credentials.
- Data sources for IAM policies, such as AWS's own, as `permissions` may not ask for `iam`. The ARN can be written out.

#### What is denied in a service that is named

`NeverReadContents` is one more statement in the shared policy, for both roles, with the calls of the named services that return
what is stored or a way in. A service that no definition names costs nothing. Some of them, from `contents` in `internal/perm/known.go`:

| Sort | Denied |
| --- | --- |
| Credentials | tokens of `ecr`, `ecr-public`, `codeartifact`, `codeconnections`, `cognito-identity`, `bedrock-agentcore`; `redshift`, `redshift-serverless`, `lakeformation`, `lightsail` and EMR logins; `ec2:GetPasswordData`; `ssm:GetAccessToken`; `acm:ExportCertificate` |
| Results | `athena:GetQueryResult*`, `redshift-data:GetStatementResult*`, `glue` statements and entity records, `cloudtrail` queries and events |
| What went through | `states` executions, `xray` traces, `ssm` command output, `ec2:GetConsole*`, `rds:Download*`, `wafv2:GetSampledRequests` |
| Records of people | `ses` contacts, `sns` endpoints, `connect`, `profile`, `chime`, `transcribe`, `textract`, `medical-imaging` |
| Files and messages | `codecommit`, `ebs`, `kinesisvideo`, `workdocs`, `workmailmessageflow`, `iot` shadows, `sagemaker` features, `bedrock` memory |

A pipeline can therefore not push an image to ECR, or a package to CodeArtifact, with these roles.

#### The project's own parameters

The provider always reads a parameter's value back, in a plan too. So `aws_ssm_parameter` needs `ssm:GetParameter` for both roles, and
an `Allow` cannot undo a denial. rdk writes each project's `roles.yaml`, so it can leave a declared path out of the denial:

```yaml
permissions:
  - Effect: Allow
    Action: [ssm:GetParameter, ssm:PutParameter, ssm:DeleteParameter, ssm:AddTagsToResource]
    Resource: "arn:aws:ssm:${region}:${account}:parameter${parameter_path}settings/*"
```

`ssm:GetParameter` then leaves `NeverReadData`, in both roles, for a statement of its own:

```yaml
- Sid: NeverReadParameters
  Effect: Deny
  Action: ssm:GetParameter
  NotResource:
    - !Sub arn:${AWS::Partition}:ssm:${AWS::Region}:${AWS::AccountId}:parameter${ParameterPath}settings/*
```

- **The naming policy decides which path is the environment's own,** as it decides the path of roles (DD-22). Nothing else builds
  it. *Decided by the owner* (2026-12-29); the next section has how.
- **Only a path of the environment's own.** In a statement whose actions include `ssm:GetParameter`, by a wildcard too, every
  resource must be `parameter${parameter_path}` and what follows it, with `${region}` and `${account}` before it. `rdk apply` refuses
  anything else, **with `without_tags` and a reason too.** Otherwise one definition could open another project's login tokens.
  So `ssm:*` is refused on `*`. An IAM variable, such as `${aws:PrincipalTag/team}`, is refused in the path too: a denial that depends
  on who asks could be open.
- **Only plain values.** An encrypted one is refused still, by `NeverDecrypt`. So a secret put under the path by hand stays closed, if it
  is a `SecureString`.
- **An administrator approves it.** The bootstrap says that any branch can read the plain parameters under the path.
- **It opens little that was closed.** Terraform keeps the value of an ordinary `aws_ssm_parameter` in the state, which a branch can
  read. What is new is a plain parameter under the path that Terraform did not make.
- **A project that declares none** has every parameter refused, as jmail has.
- `access` is not affected: it is for functions, which the denial does not hold.

It is for SSM only. The same could be done for files, for `aws_s3_object`, if something needs it. R12 may use the same way.

#### Where the path comes from

`naming.Namer` gains a method beside `RolePath`:

```go
ParameterPath(project string, env Environment) (string, error)
```

The default policy gives `/<project>/<env>/`, as for log groups. Like `RolePath`, it is told only the environment's name and type. The
answer goes to:

| Where | How |
| --- | --- |
| the roles stack | a parameter, `ParameterPath`, in every project, so that the template stays the same for each environment |
| `permissions`, and `access` | a seventh placeholder, `${parameter_path}` |
| a custom module | `var.rdk.parameter_path`, to name its parameters with |
| the pipeline, `bootstrap.sh` and the READMEs | as the path of roles |

**rdk does not trust the answer,** as the denial is built on it. It checks what it checks of a role's path:

- it begins and ends with `/`, has no empty segment, and holds only what SSM takes in a name, so no `*`, `?` or `$`;
- it is not `/`, and does not begin with `/aws` or `/ssm`, which AWS keeps: in the live test it refused `/aws-tools/…` and `/awsome/…` too. So a
  project's name cannot begin with either (the owner, 2026-12-29): `rdk apply` refuses the name
  itself, with `reserved-name`, and `rdk init` does not suggest it;
- it has 128 characters at most;
- no environment's path is equal to another's, or the start of it, and nor is a made-up second project's.

As for roles, that is a probe: rdk cannot see the other projects in the account. **An apply stops before Terraform when the deployed stack has
another path,** as it does for the path of roles.

The other names in this design (`${Project}-${Environment}-*` and the log groups' path) are written for the default policy, as the
roles stack is today. `rdk apply` refuses a policy whose names do not begin with them. The backlog's "Resource name prefixes from the
naming policy" is what would change both, and is not part of this.

#### What stays open, and what was not chosen

**What it does not refuse,** and why. Only an approved statement opens any of these, but for the ones marked *always*:

- **Secrets that come with settings the provider must read:** `cognito-idp:DescribeUserPoolClient` and `DescribeIdentityProvider` (a client's
  secret; R9 has to deal with it), `apigateway:GET` (values of API keys: `Get*` matches it, as IAM ignores case), `appsync:ListApiKeys`,
  `geo:DescribeKey`, `glue:GetConnection`, `ec2:DescribeVpnConnections` (the shared key), user data in `ec2`, the environment in `codebuild`,
  hosted `appconfig` versions, and `cloudfront-keyvaluestore`. Denying them would stop Terraform from managing the thing.
- **`cassandra:Select`,** which is how the settings of a keyspace are read, and also its rows.
- **Code:** `lambda:GetFunction` (*always*, for the project's own), images in ECR.
- **Names, times and queries' text:** names of files and log groups, `lambda:ListDurableExecutions*` and `logs:DescribeQueries` (*always*, for the
  project's own); `states:ListExecutions`, `athena:GetQueryExecution`, addresses in `sns:ListSubscriptions*`.
- **Numbers and findings:** CloudWatch metrics, and what GuardDuty, Security Hub, Inspector and Macie found.
- **Changes that return what was there.** `dynamodb:PutItem`, `UpdateItem` and `DeleteItem` return the old row if the caller asks, and so do PartiQL
  writes and `rds-data:ExecuteStatement`. That takes an approved statement that writes rows, and is for the apply role only.
- **What rdk does not know.** The sweep was of AWS's whole list, about 24,000 actions, by their names and descriptions. Rare services, and
  ones that AWS adds, can have a call that returns contents under a name that does not say so.

**Not chosen:**

- *Read actions derived from a list for each service.* rdk would have to know every service, which custom Terraform exists to avoid.
- *A key on a statement for the plan role.* The raw Terraform spec suggested it. It is more to write, and to forget.
- *`ReadOnlyAccess` for projects with `permissions`.* One custom module would open the whole account again.

### Messages

| Where | Change |
| --- | --- |
| `lib.sh`, `refusal_advice`, for a plan | It says that this cannot be allowed. It should say to name the service in `permissions`, and for an explicit denial that rdk never allows it. For `ssm:GetParameter`, it should say how to open a path, and that an encrypted value cannot be read |
| `hooks.go`, and the seeded hooks | What each role may do: no `ReadOnlyAccess`, and no calls to functions |
| `readme.go`, the bootstrap README | "What the roles can do" and "What the limits do not cover" |
| `docs/errors.md` | Whatever mentions the plan role's reads |

### Versions

- **`RolesVersion` becomes 4.** Its rule is to raise it when older roles must no longer be used. DD-24 did not, as taking
  messages was a smaller risk.
- **An apply stops until the bootstrap. A plan only warns.** So in an account that is deployed already, a branch keeps the old
  access until an administrator runs the bootstrap. In a new account nothing old exists, which is jmail's case.
- **The series becomes 0.4,** as an upgrade needs a bootstrap. The note is `docs/releases/v0.4/upgrade-deploy-roles-no-data.md`, named
  `upgrade-` as an administrator has to act. No code helps a project to migrate
  (`docs/releases/README.md`).

### Sizes

Measured in the code, with the longest names:

| | Before | With this | Limit |
| --- | --- | --- | --- |
| The shared policy | none | 3,519 characters | 6,144 |
| Apply role, inline | about 4,630 | 5,060, for the shared policy's ARN in `KeepRdk`, the listing of the state bucket and the state that `init` asks for | 10,240, and a test stops at 5,100 |
| Plan role, inline | about 500 | 470, as its `guard-rdk` goes | 10,240 |
| `roles.yaml` | 21.6 KB | 31.1 KB, and 37.0 KB in the golden project with the most `permissions` | 51,200 bytes, and a test stops at 45,000 |

Since DD-41 the shared policy is 3,651 characters, and the apply role's own are 5,447, and the test stops at 5,500. Since DD-40 they are 3,781 and 5,679, and it stops at 5,700. Since DD-42 they are 4,741 and 7,920, and it stops at 8,000. Since DD-43 they are 4,721 and 8,806, and it stops at 8,900; the plan role's are 1,143. `roles.yaml` has no comments since then, so it is 29,414 bytes, and the test stops at 30,000.

Written into each role instead, the reads and the denial would have taken the apply role to about 7,400. Custom Terraform adds to the shared policy, at the longest: 258
characters for a queue, 687 for a queue, an API and a layer, and 775 for a path of parameters and a schedule. `rdk apply` refuses what does not
fit, as it does for the boundary.

### What building it changed

The code showed the first text of this design wrong, or silent, in these places. Each is corrected above.

1. `terraform init` asked for a state that nobody has.
2. The apply role could list the state bucket only by `ReadOnlyAccess`.
3. A function's tracing layer needs `lambda:GetLayerVersion`.
4. A call that names a stack may be checked with `*` for its id, so the stack is by name.
5. `cognito-idp:ListUserSessions` was there twice.
6. IAM variables in an opened path, and projects whose names begin with `aws` or `ssm`, are refused.
7. A module's `lambda:*` no longer lets the apply role call the module's functions.
8. `check-bootstrap.sh` only warns if the shared policy has another name than the naming policy now gives: the roles have it all the same.
9. The first apply of a second environment failed, as its workspace was not there yet for `TF_WORKSPACE` to name.
10. `Get*` and `List*` reached more than settings: durable executions, samples of log events, and in `ssm` the output of commands. All
    of AWS's reading actions were then judged, and the denial of a named service was added.
11. `kms:Decrypt` through every service but Lambda was refused, so a table could not have a key of its own.
12. `Get*`, `List*` and `Describe*` are not all that the provider reads with. `BatchGet*` was added, and single actions.
13. An older plan fails with the new roles, so open pull requests have to be updated. An older apply works.
14. IAM leaves the path out of the ARN of a role that is not there. *Found by the live test.*
15. An encrypted parameter that a module made stops every later plan. *Found by the live test.*
16. cfn-lint's list of actions lacks `logs:GetLogObject`, and it does not take a `Describe*` that a service has none of. Its check
   of actions (W3037) is off for this policy, and rdk's test of the template checks the others.

## What it does not stop

**Merged code can still get at its own project's data.** Review is what guards this, as it does today:

- a new function, whose role may read the project's buckets, and which logs or sends what it reads;
- a bucket policy, or a role's trust, that names another account or GitHub;
- a log subscription that sends logs elsewhere.

The boundary (DD-22) holds the functions and roles among these to the project's own buckets.

**Still visible to a branch:**

- the names of all log groups, and of the files in the project's own buckets;
- the settings of the project's own functions, environment variables included, and their code;
- the project's own state;
- settings of things whose name fits by chance and that show no tags. `acme-dev-*` also matches a project named `acme-dev`, whose tagged things
  are refused.

**What it takes away from later plans:** the backlog's "IAM unit tests" counted on the policy simulator, which
`ReadOnlyAccess` allows. That work would have to add it.

## Testing

### In rdk's suite

- Both roles are refused each action of the denial, on the project's own things and on another's, also where a resource policy
  allows it.
- The own state can be read, and another environment's and project's cannot.
- Each call that the provider makes for rdk's kinds is allowed, by both roles, from the list below.
- Both roles have the shared policy, and none of AWS's. The apply role cannot change it, or detach it.
- A read is refused for another project's tags, and allowed by name for a thing that has no tags or is not there.
- A decryption for Lambda is not refused, and a direct one is.
- With `permissions`, both roles read the services that are named and no others.
- With a path opened, both roles may read a parameter under it, and are refused one beside it, another environment's, and the
  other three calls that read parameters. `rdk apply` refuses each wider form, with a reason too.
- With a naming policy that gives another parameter path, the default one appears nowhere in the result. Each bad path is refused.
- The sizes, the golden projects, and the messages. The model of IAM may need `NotResource`.

**The calls to allow** were read in the source of provider 6.75.0, and most were then seen in the Sandbox's CloudTrail. CloudTrail's
event history does not show reads of objects, or `HeadBucket`. The lookups were capped, so a rare call may be missing.

- *S3:* `ListBucket`; `GetBucket*` for the policy, ACL, CORS, website, versioning, request payment, logging, tags, public access
  block, access control by tag and object lock; `GetAccelerateConfiguration`, `GetEncryptionConfiguration`,
  `GetLifecycleConfiguration`, `GetReplicationConfiguration`; `ListTagsForResource`.
- *Lambda:* `GetFunction`, `GetFunctionCodeSigningConfig`, `ListVersionsByFunction`, `GetPolicy`.
- *Logs:* `DescribeLogGroups`, `ListTagsForResource`.
- *IAM:* `GetRole`, `GetRolePolicy`, `ListRolePolicies`, `ListAttachedRolePolicies`.

### Live, in the Sandbox

This comes before the pull request leaves draft. It costs money, so it needs a price and the owner's approval first.
The data is made up, and belongs to a second project.

1. *Another project's data:* an object, a table row, a queue message, a log event, a vector, a plain and an encrypted parameter, a
   secret, and a user in a pool. One bucket and one secret have a policy that lets in the whole account.
2. *From a branch,* with the plan role: each is refused. So are the state of the other project, and the project's own object and
   log event.
3. *From `main`,* with the apply role: the same, and a call to a function, and assuming a role made to trust it.
4. *A control:* an administrator can read each of them. Otherwise a refusal may only mean that nothing is there.
5. *It still deploys:* create, a plan with no changes, change, and destroy, with a function connected to a bucket. A function that is
   deleted by hand is made again, and does not give "access denied". Another project's function whose name fits is refused by its tags.
6. *An upgrade* from 0.3: the apply stops until the bootstrap, and works after it.
7. *Custom Terraform:* a queue and an event source mapping plan, apply and are destroyed. A plain `aws_ssm_parameter` under an opened
   path does too. One outside it, and an encrypted one, fail with the right advice.

**What it showed,** in December 2026, with two environments of a project and the made-up data in one account:

- *Reading.* All 30 reads of the made-up data were refused to all four roles, and allowed to an administrator. Direct decryption and
  decryption through SSM were refused, and Lambda's was allowed.
- *Deploying.* Both environments deployed with `apply.sh` and `plan.sh`. Another project's function whose name fits was refused by its tags.
  A function, a bucket, a log group and a table that were not there were answered "not found". The shared policy could not be
  detached, changed or deleted.
- *Custom Terraform,* in one of the environments: a queue, an event source mapping, a parameter in an opened path, a state machine, and a
  table with a key of its own.
- *Two faults, both corrected above.* A role that was deleted by hand stopped every plan and apply with "access denied" on `iam:GetRole`; with
  the ARN without the path allowed as well, IAM answered `NoSuchEntity`. And a `SecureString` in a custom module left the project stuck, until
  the parameter was deleted by hand; the advice did not say so.
- *Through GitHub.* With the roles of 0.3 a plan could do 34 of 38 reads in both environments, so the test can fail. With the new
  roles all 38 were refused: to the plan role from a branch that was not merged, and to the apply role before and after an apply.
- *The upgrade from 0.3.* The plan warned, the apply stopped before Terraform, and after the bootstrap it deployed with no
  changes. With new roles and the old files, an apply worked with a warning, and a plan was refused the state, as the release note says.
- *Custom Terraform through GitHub,* in both environments: a queue, a mapping and a parameter in an opened path were made and removed. The
  parameter's history, a read by path, and a parameter beside the path were refused.
- *The two corrections* worked through GitHub, in one environment: the role was made again, and the advice about the
  `SecureString` was shown, and was true.
- *Not tested:* Kinesis, and a decryption by a role through DynamoDB, of which only the grant was seen.
- *It cost* about US$0.65 in AWS, an estimate, most of it AWS Config's 166 recorded changes, and about 179 minutes of GitHub Actions.

The check in the account that holds stored email is jmail's own, in its step 1.1.

## What it touches

One pull request: `internal/bootstrap` (`roles.yaml`, `permissions.go`, `readme.go`, `bootstrap.go`), `internal/perm`, `internal/naming`, `internal/apply`,
`internal/pipeline` (`hooks.go`,
`lib.sh`), their tests, the golden projects, `SERIES` and the release note. In the documents: a new design decision, which amends DD-21, DD-23 and DD-24;
the raw Terraform spec's "Reading: the plan role"; and the backlog.

## Decisions

All made by the owner, on 29 December 2026:

1. **An allow list with a denial,** and not a denial alone, though it costs custom modules more.
2. **Custom modules can open a path of the project's own in SSM,** for plain parameters, through `permissions`. That is in
   place of refusing every parameter. The naming policy decides where the project's own paths begin.
3. **Hooks cannot call functions** until R5 lets a project declare it.
4. **`RolesVersion` 4,** which stops applies until a bootstrap, and not only a warning.
5. **What merged code can do is left to review.** Of the ways round, only assuming a role is closed.
6. **Tags where possible,** in few statements, to keep the policies small.
