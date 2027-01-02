# rdk

rdk, the Repository Development Kit, writes the common machinery of a service's
repository, so that you write only the application. You describe each resource in a
small YAML file in `rdk/`. `rdk apply` turns them into Terraform, least-privilege IAM
roles, the start of each Lambda function in Go, and a GitHub Actions pipeline that
plans every pull request and deploys when it is merged.

rdk is for Go services on AWS, in repositories on GitHub. It never calls AWS itself:
it writes files, you review and commit them, and the pipeline deploys them. The
directory `rdk-managed/` is rdk's, and is written again at every apply. `rdk-fetched/` is
rdk's too: `rdk fetch` keeps copies of other projects' documents, policies and schemas there. The code in
`handlers/`, `typescript/`, `deploy-tests/`, `scheduled-tests/`, `browser-tests/`, `hooks/` and `terraform/` is yours.

## Install

You need Go and git. Install the newest release:

```sh
go install github.com/jarrod-lowe/rdk@latest
rdk version
```

If `rdk` is not found, add Go's directory of programs to your `PATH`:
`export PATH="$PATH:$(go env GOPATH)/bin"`.

`rdk version` prints the exact version, such as `v0.1.0`. Everyone who
works on a project should use the same one: `go install github.com/jarrod-lowe/rdk@<version>`.
`rdk-managed/manifest.json` records it, and the pipeline installs that one to check
that the committed files are what it generates. A build from a checkout calls itself
`dev`, and the pipeline then skips the check.

## Start a project

GitHub needs a first commit on `main` before it can take a pull request. If the repository
is empty, make one, with a `README.md` for example, and push it.

1. In a clone of the repository, on a new branch, run `rdk init`. It writes
   `rdk/config.yaml`, a `go.mod` if there is none, and a deployment file,
   `rdk/deployments/github.com/<owner>/<repo>.yaml`.
   Check the project's name in `rdk/config.yaml` now: it comes from the name of the
   directory, and it goes into the name of every resource in AWS. It cannot be changed
   once something is deployed. Nor can an environment's name, account or region.
   `rdk apply` refuses such a change, except of an environment's name. If nothing is
   deployed yet, run `rdk apply --allow-renames`.
2. Add a file for each resource, and one for each environment. For example,
   `rdk/notes.yaml`:

   ```yaml
   kind: s3-bucket
   name: notes
   description: Notes, as text files
   ```

   and `rdk/dev.yaml`:

   ```yaml
   kind: environment
   name: dev
   description: Development
   type: dev
   account: workloads-dev
   ```

   [Write a function](#write-a-function) adds one that uses the bucket.
3. In the deployment file, give the number of the AWS account `workloads-dev` and the
   region of `dev`. A function, an API, a queue, a schedule, a step function or a CDN also needs [a topic for its alarms](#get-the-alarms) there. If `rdk init` could not look up GitHub's ids of the repository, they are
   needed too. The comments in the file show how.
4. Run `rdk apply`, read what it wrote, commit everything, and push the branch.
5. **Before you open the pull request**, an administrator of each AWS account prepares it,
   once, from this branch: the plan needs what this makes. Read
   `rdk-managed/bootstrap/<account name>/README.md` first. The script needs AWS CLI 2 and
   `jq`. It checks everything and then deploys without asking, unless your definitions ask
   for permissions of their own:

   ```sh
   AWS_PROFILE=<an administrator's profile> ./rdk-managed/bootstrap/<account name>/bootstrap.sh
   ```

6. Open a pull request to `main`. The pipeline comments what it would change in each
   environment. Read that.
7. **Before you merge**, an administrator of the repository runs
   `rdk-managed/bootstrap/github.sh`, once. It needs GitHub's CLI, `gh`, logged in, and
   `jq`. It makes GitHub's environments, with who approves production. It also protects
   `main`, so that it changes only by pull requests whose checks passed, and switches on
   GitHub's security features. For these two it shows what it will change, and asks; with
   `--yes` it goes on without asking. Until then, the pull request warns that production
   will be refused, if you have a production environment with `reviewers`.
8. Merge. The pipeline deploys to `dev` and `stage` environments, and then to production,
   [when someone approves](#approve-production).

`rdk-managed/README.md` describes your own project: its names, its connections, its
pipeline and how to deploy by hand.

## Write a function

`rdk/save-note.yaml` describes a function, and connects it to the bucket:

```yaml
kind: lambda
name: save-note
description: Keeps a note in the bucket
input: { type: Note }
output: { type: Saved }
connections:
  notes: [{ profile: write-only }]
```

`input` and `output` are Go types of your own. For an event of AWS's, write
`{ aws: S3Event }`. The `profile` says what the function may do with the bucket: `read-only`,
`write-only`, `read-write`, or `add-only`, which
[never changes a file](#let-a-function-only-add-files). rdk makes an IAM role that
allows that, [logs and traces](#logs-and-traces), and nothing more.

1. Run `rdk apply`. It writes the start of the function in `handlers/save-note/`, once, and
   then that code is yours. It also prints a `go get` command, for the modules that the
   generated code needs: run it.
2. Say what is in the two types, in `note_type.go`:

   ```go
   package savenote

   // Note is the input of the save-note function.
   type Note struct {
   	ID   string `json:"id"`
   	Text string `json:"text"`
   }
   ```

   and in `saved_type.go`:

   ```go
   package savenote

   // Saved is the output of the save-note function.
   type Saved struct {
   	Key string `json:"key"`
   }
   ```

3. Write what the function does, in `handler.go`. `New` runs once, when Lambda starts a copy
   of the function, and `Handle` runs for each call. The connection gives the bucket's name
   in an environment variable. `rdk-managed/README.md` lists each function's, under
   "Connections".

   ```go
   package savenote

   import (
   	"context"
   	"fmt"
   	"log/slog"
   	"os"
   	"strings"

   	"github.com/aws/aws-sdk-go-v2/aws"
   	"github.com/aws/aws-sdk-go-v2/config"
   	"github.com/aws/aws-sdk-go-v2/service/s3"

   	"github.com/acme/notes/rdk-managed/lambdaruntime" // your module's path, from go.mod
   )

   // The compiler checks this line against the types in the rdk definition.
   var _ lambdaruntime.Handler[Note, Saved] = (*Handler)(nil)

   // Handler keeps notes in a bucket.
   type Handler struct {
   	bucket string
   	client *s3.Client
   }

   // New runs once per cold start.
   func New(ctx context.Context) (*Handler, error) {
   	cfg, err := config.LoadDefaultConfig(ctx)
   	if err != nil {
   		return nil, fmt.Errorf("load the AWS configuration: %w", err)
   	}
   	return &Handler{bucket: os.Getenv("NOTES_BUCKET_NAME"), client: s3.NewFromConfig(cfg)}, nil
   }

   // Handle keeps one note.
   func (h *Handler) Handle(ctx context.Context, in Note) (Saved, error) {
   	key := in.ID + ".txt"
   	_, err := h.client.PutObject(ctx, &s3.PutObjectInput{
   		Bucket: aws.String(h.bucket), Key: aws.String(key), Body: strings.NewReader(in.Text),
   	})
   	if err != nil {
   		return Saved{}, fmt.Errorf("save the note: %w", err)
   	}
   	slog.InfoContext(ctx, "note saved", "key", key)
   	return Saved{Key: key}, nil
   }
   ```

   An error that `Handle` returns goes to the caller, and to the function's log.
4. Get the modules that your code uses, check that it compiles, and commit everything:

   ```sh
   go get github.com/aws/aws-sdk-go-v2/config github.com/aws/aws-sdk-go-v2/service/s3
   go mod tidy
   go vet ./...
   ```

### Settings of its own

A function can have environment variables that you choose, under `variables`, as in
`rdk/list-notes.yaml`:

```yaml
kind: lambda
name: list-notes
description: Lists the notes, a page at a time
input: { type: Page }
output: { type: Notes }
variables:
  PAGE_SIZE: { default: 50, prod: 200 }
  LOG_BODIES: false
  GREETING: Kia ora
```

The code reads them by the same names, always as text: `os.Getenv("PAGE_SIZE")` is `"200"`
in production, and `"50"` elsewhere. A value is a string, a whole number, or `true` or
`false`. Quote a number that has a fraction or starts with 0. A name that one of the
function's connections also gives is an error.

One value is for every environment. To have it differ, give one for each type of
environment: `dev`, `stage` and `prod`, whatever the environments are called. `default` is
for each type that is not listed. `rdk apply` refuses an environment that has no value.

Every function also gets `RDK_ENVIRONMENT`, the name of the environment it is in, and
`RDK_ENVIRONMENT_TYPE`, which is `dev`, `stage` or `prod`. `RDK_LOWEST_LEVEL` and `RDK_RECORD_TRACES` are for rdk's own code.

**Do not put secrets here.** The values are in your repository and in Terraform's state, and
whoever can view the function in AWS sees them. For those there is [`kind: secret`](#keep-a-secret).

### Its versions

Each deployment that changes a function's code or settings makes a new numbered version of it in AWS. Everything that rdk connects to the
function calls the name `live`, which the pipeline then moves to that version, [step by step](#try-new-code-on-a-few-calls-first) or at once.
There is nothing to set up, and AWS has no charge for it. The pipeline keeps the newest 10 versions, and deletes the older ones.
[A policy](#sizes-and-defaults) can change the number.

**To go back, revert the commit,** and deploy that. In an emergency, an administrator can point `live` at an older version at once:

```sh
aws lambda get-alias --function-name notes-prod-save-note --name live --query FunctionVersion
aws lambda list-versions-by-function --function-name notes-prod-save-note \
  --query 'Versions[].[Version,LastModified]' --output text
aws lambda update-alias --function-name notes-prod-save-note --name live --function-version 41
```

- **The next deployment moves `live` towards the newest version again, even if it changes something else.** So the commit that undoes the
  fault has to be the next one that is deployed.
- **Only the function's code and its own settings go back,** such as its memory and variables. Its role, and the tables, buckets and secrets that it
  uses, are the same for all versions. Old code can fail if what it needs is gone.
- **A version that `live` points at is never deleted,** however old it is.
- **After an apply by hand,** `rdk-managed/pipeline/canary.sh <environment>` gives callers the new versions. Without it they stay on the old code. Then
  `versions.sh <environment>` deletes old versions. The README in `rdk-managed` has both, and what goes before the plan, in their place.

**If a module of your own calls a function,** `function_arn` is the address of `live`, and is what to use. `function_name` is the bare name, and
a call to that runs whatever was deployed last, also in the middle of a deployment. If the module makes an `aws_lambda_permission` itself, in place of
connecting to the function with `profile: invoke`, it has to give the two parts separately, or Terraform replaces the permission in every deployment:

```hcl
function_name = trimsuffix(var.save_note.function_arn, ":live")
qualifier     = "live"
```

In a project from before functions had versions, keep the permission that is there, with only `function_name` changed as above, and add a second one
with `qualifier`. What calls the function can go on using the old address for some seconds.

### Try new code on a few calls first

New code of a function gets no calls at first, then a small share, and then all of them. On the way the pipeline runs
[your scheduled tests](#test-all-the-time) on the new code, and looks at the alarms of the project in that environment. If the tests fail twice, or an alarm goes off,
every call goes back to the old code, with nobody having to act.

There is nothing to set up. In `stage` and `prod` the steps are 0%, 10% and 50% of the calls, and take about 11 minutes beside the tests. In `dev` there is one
step with no calls and no wait. To have it otherwise, write a policy, such as `rdk/rollout.yaml`:

```yaml
kind: policy/rollout
name: rollout
description: How new code gets its share of the calls
rollouts:
  slow:
    strategy: canary
    steps:
      - { share: 0%, test_runs: 1, wait_after_each: 20 seconds }
      - { share: 5%, test_runs: 10, wait_after_each: 1 minute }
      - { share: 50%, test_runs: 5, wait_after_each: 2 minutes }
    alarms_already_on: stop
defaults:
  rollout: { prod: slow, stage: careful, dev: immediate }
```

| Setting | What it means |
| --- | --- |
| `strategy` | `canary` goes step by step. `all_at_once` gives the new code every call as soon as it is deployed, and takes none of the other settings |
| `share` | How much of the calls the new version gets in this step, from `0%` to `100%`. It can't go down from one step to the next |
| `test_runs` | How often the step runs the tests on the new version and then waits |
| `wait_after_each` | How long each wait is, in seconds or minutes. The pipeline looks at the alarms after it, and every minute of a longer one |
| `alarms_already_on` | `ignore` passes over an alarm that was on before, with a warning, until it has been off. `stop` leaves the old code in place and fails the deployment. Without it, `ignore` holds |

rdk has three rollouts that you can name without writing them: `careful`, for `stage` and `prod`, `quick`, for `dev`, and `immediate`, which is all at once. One of yours with
such a name takes its place. `rdk explain save-note` shows which one each environment has, its steps, and the file that it comes from.

- **All waits together can be 30 minutes at most.** `rdk apply` refuses more. It warns if the steps with real calls have less than 5 minutes, as an alarm comes
  1.5 to 4.5 minutes after a failure. In a live test every call was back on the old code 58 seconds after the first error, at 10%.
- **After going back the deployment fails,** and later environments don't get it. `main` is then not what runs. Merge a fix or a revert: the next deployment tries again.
- **Only the function's code and settings go back.** New tables, routes and permissions stay, and so does what the new code wrote. Web apps are not published, as they may need the new code.
- **Old and new code run side by side** for these minutes, with the same tables, role and queues. Take away what the old code needs in a later deployment. AWS picks by chance for each call, so
  one person can get both. It does the same for events from a queue and for calls that nobody waits for: in a live test at 50%, 99 of 200 calls of an API, 63 of 120 messages and 42 of 70 such calls went to the new code.
- **Few calls show little.** With ten calls an hour, 10% for 5 minutes is probably none. The tests are what sees a fault then.
- **Everything else in a deployment still reaches everyone at once.** The plan on a pull request says which functions have new code. A function's first version gets every call, as there is no other.

**The tests on the new version are those of each `scheduled-tests` that calls an API of the project.** They need no change. rdk makes a second function of them, which calls the API's second address, and which only the pipeline starts.

- **All tests of that definition run,** so one that opens a site, or calls another project's API, can also stop a rollout.
- **A test that fails is run again at once.** If it fails then too, the calls go back. The run's summary has each result, and the message names the log group.
- **The alarm of the tests does not count these runs,** and the dashboard shows them apart.
- **Without such tests only the alarms decide,** and `rdk apply` and the pipeline warn of it. Tests can reach only what an API leads to: functions behind queues and schedules are for the alarms.
- **Tests with a login cost about US$0.002 for each run,** so about 3 cents for a `careful` rollout.

**If a fix has to get out although it still fails some tests,** bypass the rollout for one deployment:

1. Merge the fix, as any other change. Let its deployment fail, or cancel it.
2. On GitHub choose **Actions**, **rdk**, **Run workflow**, and the branch `main`.
3. Tick **Bypass the rollout**, write why, and start it. rdk refuses a bypass without a reason.

- **New code gets every call at once in every environment,** whatever the policy and the alarms say. It doesn't go back by itself.
- **The tests after a deployment run,** and the run's summary lists those that failed, but they don't keep production from being deployed.
- **All else still holds:** the code checks, the check of what a plan deletes, and the approval of production.
- **The run's summary says who started it, and why.** So does [the audit report](#let-a-system-of-yours-refuse-a-deployment), and the system that gets it can still refuse. In a public repository anyone can read the reason.
- **It is for that one run.** The next merge has the normal rollout. If something is merged while the bypass waits for another run, GitHub drops it: start it again.
- **Without the tick** it is a normal deployment of `main` again.

**Each API has a second address for the new version,** which ends in `/canary`, such as `https://<id>.execute-api.<region>.amazonaws.com/canary/notes`. It has the same calls, logins and limits, and
only on AWS's own address. Your code sees the same path at both. Errors there set off no alarm. So no path of an API can begin with `/canary`, and `rdk apply` refuses one. If a path
begins with a variable, as `/{id}` does, nobody can reach it on that address with the value `canary`.

## Sizes and defaults

A function can ask for its memory by the name of a size, such as `size_policy: large`, and
`rdk/sizes.yaml` then says what each size means in each type of environment. The names
and the numbers are yours:

```yaml
kind: policy/lambda
name: sizes
description: What each size means
sizes:
  small: { memory_mb: { default: 128, prod: 256 } }
  large: { memory_mb: { default: 384, prod: 512 } }
```

`default` is for each type that is not listed. The types are `dev`, `stage` and `prod`,
whatever the environments are called.

A policy can also give defaults, for what a definition leaves out. rdk lets a
function run for 10 seconds. With this in `rdk/house.yaml`, it is 25 seconds in
production, and 15 elsewhere:

```yaml
kind: policy/lambda
name: house
description: What holds unless a definition says otherwise
defaults:
  timeout_seconds: { default: 15, prod: 25 }
versions_kept: { default: 10, prod: 20 }
```

`versions_kept` is how many [versions](#its-versions) of each function stay in AWS. It counts the live one, so the least is 2. It is
for every function alike, and rdk's own number is 10.

`memory_mb` can have a default too. How long logs are kept is in [a policy of its own](#logs-and-traces).

`rdk explain save-note` says what each of these settings is in each environment, and
which file says so. A function's own variables are there too, and where its alarms go. It only reads the
definitions and the deployment files. `rdk explain save-note prod` is for one environment. For a script, add `--log-format=jsonl`:

```sh
rdk explain save-note prod --log-format=jsonl | jq 'select(.setting == "memory_mb").value'
```

### Logs and traces

Every function has a log in CloudWatch and sends traces to X-Ray, without a word in its definition. **The default policy**
keeps logs for 30 days, from `info` up, and records traces. Two policies of yours can say something else for the whole project, by type of
environment. This is `our-logs.yaml`:

```yaml
kind: policy/logs
name: our-logs
description: How long logs are kept, and what is recorded
logs:
  normal:
    keep_days: { default: 7, prod: 90 }
    lowest_level: { default: debug, prod: info }
  brief:
    keep_days: { default: 7, prod: 30 }
    lowest_level: { default: info, prod: warn }
defaults:
  log: { default: normal }
```

And this is `our-traces.yaml`:

```yaml
kind: policy/traces
name: our-traces
description: Which functions send traces
traces:
  always:
    record: { default: true }
  never:
    record: { default: false }
defaults:
  trace: { default: always }
```

A definition that differs names an entry, with `$logs` and `$traces` among its connections. Each has exactly one item.
This is `import-notes.yaml`:

```yaml
kind: lambda
name: import-notes
description: Brings in notes from a file
input: { type: File }
output: { type: Imported }
connections:
  $logs:
    - log_policy: brief
  $traces:
    - trace_policy: never
```

- **`keep_days`** is one of the numbers that CloudWatch takes, from 1 to 3653. A lower number deletes the older lines at the next
  deployment, and the plan in the pull request warns of that. Removing a policy can lower it as well, back to 30.
- **`lowest_level`** is `debug`, `info`, `warn` or `error`. A line below it is not written, if your code logs with `slog` or `log`.
- **`record: false`** means that no trace is stored, whatever the code does. rdk turns AWS's tracing off, its own code records nothing, and
  the function's role may not send any. The `trace_id` stays in the lines of the log, and finds nothing in X-Ray.
- **An entry that leaves something out** has the default policy's value for it.

| Kind | `$logs` | `lowest_level` | `$traces` |
| --- | --- | --- | --- |
| `lambda` | Yes | Yes | Yes |
| `http-api` | Yes, [the log of its requests](#floods-and-the-log) | No: it has one line for each call | No: AWS has none for this sort of API |
| `stepfunction` of the type `express` | Yes | No: it has errors only | No |
| `stepfunction` of the type `standard` | No: AWS keeps the history of each job, for 90 days | No | No |
| `scheduled-tests` | Yes, what the tests print, also [on new code](#try-new-code-on-a-few-calls-first) | No: it is text with no levels, and all of it is kept | No |
| `dynamodb-table` that sends events | Yes, that of rdk's function which sends them | No: it is always `info` | No |

Anywhere else, `$logs` and `$traces` are errors. A default is for all kinds, so its level is no error where there are none.
rdk's function for [the numbers of CDNs](#change-when-they-go-off) has no definition, and follows the default `keep_days`. Your own Terraform
looks after its own logs.

Know this before you raise `lowest_level`:

- **It is for what your code logs with `slog` or `log`,** which rdk sets up. At `warn` and `error`, whatever other code writes by itself stays, as JSON or as text. Except at `debug`,
  AWS drops the JSON of another logger that has a `level` below `info`.
- **The text with which a Go program crashes stays,** at every level. So does that of a panic in your handler, as an error.
- **What the `log` package writes counts as `info`.** So at `warn` nobody sees it, and that includes the last words of `log.Fatal`.
- **[An alarm on a line of the log](#alarms-of-your-own) goes quiet** if the line is below the level. rdk cannot see at which level your code logs it.
- **Lambda's own lines stay,** at every level. They have the start and the end of each run, its time and its memory.

`$logs` can also name [an encryption key of yours](#encrypt-with-a-key-of-your-own) for the log, with `encryption_key`.

`rdk explain import-notes` shows each value and the file that it is from.

### Share policies between repositories

Several repositories can take the same policies from one git repository on github.com, each at a version that it
chooses. That repository has ordinary policy files in its own `rdk/`. One that wants them has a definition,
`rdk/house-rules.yaml`:

```yaml
kind: external-policies
name: house-rules
description: What all our repositories share
repository: https://github.com/acme/rdk-policies
version: v1.2.0
```

1. **Run `rdk fetch`.** It writes copies of the policies to `rdk-fetched/house-rules/`, with a record of what they are copies of.
2. **Run `rdk apply`,** which uses the copies beside the policies in `rdk/`, and never the network.
3. Commit both. A function can now ask for a size that is in a shared policy.

To take a new version, change `version` and do the same again. `rdk fetch` lists each value that was added, changed or removed.

For each setting and each type of environment, the first of these that says something holds:

1. the definition, by a value of its own or the name of an entry in a policy
2. a default in the repository's own policies
3. a default in a shared policy
4. rdk's own default

So `{ dev: 3 }` in `rdk/` and a shared `{ default: 30, prod: 365 }` make 3 for `dev`, 30 for `stage` and 365 for `prod`. But
`{ default: 7 }` in `rdk/` makes 7 for every type, `prod` too. `rdk explain` shows what a value is in place of, and
`rdk-managed/README.md` lists the sources, and the shared defaults that a policy in `rdk/` replaces.

- **A named entry cannot be replaced.** If `rdk/` and a source both define a size called `large`, `rdk apply` stops, and names both files.
  So it does if two sources do, or if two sources give a default for the same setting and type, unless a policy in `rdk/` gives it too.
- **Do not edit the copies.** `rdk apply` stops if one was changed, or if `version` was changed without `rdk fetch`.
- **On a pull request, the pipeline compares the copies with the tag.** The check fails if they differ. It has no login of yours, so
  for a private repository it only warns that it did not look. `rdk fetch --check` does the same on your own computer, with your login of `gh`.
- **The weekly run opens an issue when a source has a newer version,** with the steps to take it, and closes it when you have. There is one
  issue for all sources. For a private repository it only warns, in the run, that it cannot look. If you remove your last
  `external-policies`, close the issue yourself. [Schemas of other repositories](#use-the-schemas-of-another-repository) are in the same issue.
- **A repository can always choose something else,** or remove its source. rdk does not hold it to the shared policies.

To make such a source, run `rdk init` in a new repository, add policies to `rdk/`, and push a tag of the form `v1.2.0`. `rdk apply` checks
them there. In addition, `rdk fetch` refuses a source where:

- anything in `rdk/` is not a policy, but for `config.yaml` and `deployments/`;
- an entry has no value for a type of environment: it needs `default`, or all of `dev`, `stage` and `prod`;
- a default names an entry that the same source does not have.

A tag should never move. Give the source a new major version when an existing value changes or goes, as its users can then see it
coming. rdk does not check that. The copies are committed, so in a public repository everyone can read them.

## What a bucket keeps

With nothing said, a bucket works like this:

- **A file that is replaced or deleted stays for 30 days, as an old version.** In the S3
  console, **Show versions** has them, and you can get one back.
- **Files are never removed**, but for uploads that were not finished in 7 days.
- **A file of 128 KB or more moves to Intelligent-Tiering on the first day**, which costs less
  for files that are seldom read.
- **Plain HTTP is refused.**

A policy can say something else, by type of environment. This is `rdk/files.yaml`, with
names and numbers of your own:

```yaml
kind: policy/s3-bucket
name: files
description: How long files are kept, and where
retention:
  keep:
    remove_after_days: { default: never }
    remove_old_versions_after_days: { default: 7, prod: 30 }
  ninety-days:
    remove_after_days: { default: 90 }
storage:
  archive:
    class: { default: glacier-instant }
defaults:
  retention: { default: keep }
```

A bucket asks for one by its name, as in `rdk/originals.yaml`. One that asks for nothing gets
what `defaults` has:

```yaml
kind: s3-bucket
name: originals
description: Original mail and its parts
retention_policy: keep
storage_policy: archive
folders:
  purges: { retention_policy: ninety-days }
```

- **A folder is the start of the files' names.** `purges` is for `purges/…`. It can only remove
  files sooner than the rest of the bucket, as S3 goes by the shorter time.
- **What an entry leaves out is as with nothing said**, and in a folder's entry, as in the rest of
  the bucket.
- **`storage_policy` is for the whole bucket.** Its class is `intelligent-tiering`, or `glacier-instant`, which
  costs less to keep and more to read. S3 cannot move a file back from there, and charges for at
  least 90 days, so `rdk apply` warns if files are removed before that.
- **`versions: false` keeps no old versions.** On a bucket that had them it only pauses them: those
  that there are stay until their time.

**A removed file is first an old version.** So it is really gone after both numbers together, and
up to a day or two more, as S3 does this once a day. For files that must be gone in days, use
`versions: false` as well.

A shorter time deletes files that are already older than it. The plan in the pull request warns
of that, and when versions would be paused. `rdk explain originals` says what holds in each
environment, and which file says so.

**A bucket with an old version left in it cannot be deleted**, even if it looks empty. If you remove
the definition of one, the deployment fails, and its versions are then paused. Put the definition
back to turn them on again.

### Lock new files for some days

A lock stops everyone from deleting a file for good until its days are over: your functions, a deployment, and a script
that is wrong. A policy says how long, by type of environment. Add this to `rdk/files.yaml`:

```yaml
lock:
  keep-safe:
    mode: { default: governance }
    days: { default: 1, prod: 30 }
```

A bucket asks for it with `lock_policy: keep-safe`. With nothing said, the mode is `disabled`, and there is no lock.

| `mode` | Who can delete a locked file for good |
| --- | --- |
| `disabled` | There is no lock |
| `governance` | Only someone with the permission `s3:BypassGovernanceRetention`, who asks for the bypass. An administrator has it, and **the S3 console asks by itself** |
| `compliance` | Nobody, not even the account's root user |

- **S3 can never undo a lock for the bucket.** You can change the days, or go back to `disabled`, but only for files that are written
  afterwards. The bucket can never have `versions: false` again.
- **In `compliance` mode, check the days twice.** Nothing can shorten them for a file that is there, and the bucket cannot be deleted before
  they are over.
- **A plain delete still works.** It hides the file, and the locked version stays. In the S3 console, **Show versions** has it.
- **Only new files are locked**, and the lock is for the whole bucket. Keep files that must go sooner in a bucket of their own.
- **Old versions stay until their lock ends**, even if a retention has fewer days. `rdk apply` warns of that.
- **Sign a checksum into upload links.** A bucket with a lock refuses every upload without a `Content-MD5` or an
  `x-amz-checksum-` header, also of a part of a file. So links that work today can stop working when a bucket gets a lock.
  The AWS SDKs send one with an ordinary upload.

The plan in the pull request warns of a new lock, of `compliance` with its days, and of a lock that goes or gets weaker.

### Let a function only add files

A connection can be for one folder, and a function can have several for one bucket, as in
`rdk/keep-original.yaml`:

```yaml
kind: lambda
name: keep-original
description: Keeps each email as it came
input: { type: Email }
output: { type: Kept }
connections:
  originals:
    - { profile: add-only, folder: mail }
    - { profile: read-only, folder: settings }
```

This one can add files under `mail/`, and never replace or delete one. It can read and list those
under `settings/`, and touch nothing else. Every upload with `add-only` must say that the file is new,
or S3 refuses it. In Go, add this line to `s3.PutObjectInput`, and for an upload in parts, to
`s3.CompleteMultipartUploadInput`:
`IfNoneMatch: aws.String("*"),`

S3 answers `PreconditionFailed` if there is a file with that name. A function that may only read or
list one folder must list with a `Prefix` that starts with it, such as `settings/`.

### Let each caller reach only what is theirs

A function's role has to reach what all of its callers need. With `limits`, the code gets AWS
credentials that can do only what one call may, by who made it, or [by what it is about](#hold-each-call-to-what-its-path-names). This is `rdk/my-notes.yaml`, for a
function behind an HTTP API that a module of yours makes, which checks the login token. With rdk's own
[`http-api`](#let-people-in-with-a-login-token), `input` and `output` go, and each call's method has the argument:

```yaml
kind: lambda
name: my-notes
description: Gives people their own notes
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections:
  notes: [{ profile: read-only, folder: people }]
limits:
  own-notes:
    description: The caller's own folder
    values:
      user: { from: token.sub }
    allow:
      notes: [{ profile: read-only, folder: "people/${user}" }]
```

`Handle` then has a third argument, with a method for each limit. This is `handler.go` in
`handlers/my-notes/`:

```go
package mynotes

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/acme/notes/rdk-managed/lambda/my-notes/limits"
)

// Handler gives people their own notes.
type Handler struct{}

// New runs once per cold start.
func New(context.Context) (*Handler, error) { return &Handler{}, nil }

// Handle gives the caller the note that the path names.
func (h *Handler) Handle(ctx context.Context, in events.APIGatewayV2HTTPRequest, caller limits.Limits) (events.APIGatewayV2HTTPResponse, error) {
	cfg, err := caller.OwnNotes(ctx)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	client := s3.NewFromConfig(cfg) // for this call only: the next has another caller
	key := "people/" + in.RequestContext.Authorizer.JWT.Claims["sub"] + in.RawPath
	note, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(os.Getenv("NOTES_BUCKET_NAME")), Key: aws.String(key)})
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, fmt.Errorf("get the note: %w", err)
	}
	defer func() { _ = note.Body.Close() }()
	text, err := io.ReadAll(note.Body)
	return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: string(text)}, err
}
```

- **The code has no other credentials.** A client that you make in the usual way, or in `New`, has none, and says so. AWS
  does the refusing, so a mistake in the code cannot give one person another's files.
- **`connections` is still the most that the function may do**, and `rdk apply` refuses a limit that allows more.
- **A value comes from** `token.<claim>`, from `caller.role`, the name of the AWS role that signed the request, or from
  `input.<field>`, a field of an input type of your own. The last is only as true as whoever calls the function. What a
  person types, such as a path or a header, cannot say who they are. For calls that roles sign, a value can also come
  from [the path](#hold-each-call-to-what-its-path-names).
- **A caller whose value is missing or unsafe gets a 403**, and `Handle` does not run. A value cannot have a `/` in it here,
  as that is what ends it in the folder's name.
- **Put a `/`, or another character that no value has, on both sides of a value.** Else the user `1` could reach the files of `12`.
- **A bucket's `folder` can hold a value, and so can the `rows` of a table**, as [below](#let-each-caller-reach-only-their-own-rows). An `ai-model` that the function connects to is in every limit
  already, so do not name it. Nor name a `secret`: the function reads it [in another way](#read-it-in-a-function). The same goes for a queue, [with schemas](#send-to-a-queue-from-a-function).

This is for mistakes, and not for code that means harm: the role's credentials are in the same process, though nothing
gives them to the code. The call that gets the credentials, `sts:GetScopedCredentials`, is recorded in CloudTrail
with the caller's value.

### Hold each call to what its path names

Sometimes a caller may use everything, and each call is about one thing. Here another service adds mail to any account, and the path
says which. The calls are in the document of an [`http-api`](#give-functions-an-api), and roles sign them: `POST /types/{type}/accounts/{acct}/messages:prepare`, and
`POST /types/{type}/addresses:resolve`, which comes before the account is known. This is `rdk/ingest.yaml`:

```yaml
kind: lambda
name: ingest
description: Adds messages to the accounts that its callers name
connections:
  originals: [{ profile: add-only, folder: mail }]
  main:
    - { profile: read-write, rows: ["A#*"] }
    - { profile: read-only, rows: ["ADDR#*"] }
limits:
  one-account:
    description: The rows and files of the account that the path names
    values:
      account: { from: path.acct }
    allow:
      originals: [{ profile: add-only, folder: "mail/${account}" }]
      main: [{ profile: read-write, rows: ["A#${account}#*"] }]
  addresses:
    description: Which account has an address
    allow:
      main: [{ profile: read-only, rows: ["ADDR#*"] }]
```

- **This guards against mistakes in the function, and not against its callers.** If the code mixes up two accounts, AWS refuses it. But a
  role that may make the call may name any account in the path, and gets that one. If a caller may use only some, take the value from who
  they are: `caller.role`, `token.<claim>` or [their own rows](#let-each-caller-reach-only-their-own-rows).
- **`path.acct` is the variable `{acct}`** of the path. It has to be a whole segment, and not `{acct+}`.
- **Only calls that roles sign can have it** (`x-rdk-auth: iam`). `rdk apply` refuses it for a function whose calls take login tokens, as a
  person can type any path.
- **An unsafe value gets a 403**, as any other does, before your code runs.
- **A call without the variable still works.** Only the method for that limit fails there, with an error that says so, and if
  your code returns it, the caller gets a 500.
- **A limit can have no `values`**, as `addresses` has none. It is then the same for every caller, and its credentials can do less than all that
  the function may.

## Let a web page use a bucket

A page can upload a file to a bucket, or read one, with a signed link that your own function gives it. A browser first
asks S3 whether the page may, and by default no page may. `cors_origins` lists those that can, as in `rdk/attachments.yaml`:

```yaml
kind: s3-bucket
name: attachments
description: Files that people attach in the web app
cors_origins:
  dev: [https://app.test.example.com, http://localhost:5173]
  prod: [https://app.example.com]
```

- **It is one list, or a list for each type of environment**, with the keys `dev`, `stage`, `prod` and `default`. Every environment needs a
  list. An empty one, `[]`, is for no page.
- **Each entry is what a browser sends**: `https://`, the host, and the port if the page's address has one. There is no path, no slash at the end
  and no `*`. `rdk apply` refuses anything else and says what to write.
- **`http` is only for a page on your own computer**, at `localhost`, `127.0.0.1` or `[::1]`. No address of your own computer can be in
  production. So with one, `prod` needs a list of its own. In a list inside `{ }`, write an address with a port in quotes.
- **A page can upload (`PUT`) and read (`GET` and `HEAD`)**, and not list or delete. It has to send the headers that the
  link was signed with. Of the reply it can read the usual headers, `ETag`, `Content-Range`, `Accept-Ranges` and S3's checksums.
- **This opens nothing.** The bucket stays closed, and the signed link is what protects the files. Programs that are not browsers ignore the list.
- **It is not needed to show a picture or to download a file by a link**, and it is not for a [CDN](#show-a-buckets-files-as-a-website)'s address.

Browsers remember the answer for up to 2 hours. So a page that you take out of the list may still send an upload for that long, with a
link that still works.

## Show a bucket's files as a website

A CDN serves the files of one bucket to everyone, over HTTPS, from an address that ends in `cloudfront.net`, or from [a name of your own](#give-the-site-a-name-of-your-own). `rdk/site.yaml` makes one:

```yaml
kind: cdn
name: site
description: The web app
connections:
  site-files:
    - {}
unknown_paths: start-page
```

The CDN connects to one bucket, and there is nothing to set in that connection. The bucket has to name the CDN too, in `rdk/site-files.yaml`.
Without that `rdk apply` stops, so one wrong name cannot show everyone the files of another bucket:

```yaml
kind: s3-bucket
name: site-files
description: The web app's files
served_by: site
```

- **Everyone can read every file in that bucket,** old versions excepted, so keep nothing else in it. The bucket itself stays closed: only the CDN can read it.
- **`/` is the file `index.html`.** With `unknown_paths: start-page`, so is a path such as `/inbox/42`, for an app that has pages of its own. A path whose
  last part has a dot, such as a missing `/app.js`, is still a 404. Without the setting, every path that is not a file is a 404.
- **The CDN keeps a file for as long as its `Cache-Control` says,** and for a day if it says nothing. rdk marks the files of a
  [web app](#publish-it). If you upload others yourself, give `index.html` `Cache-Control: no-cache`, and the CDN serves an old one for a second at most.
- **Safe headers are sent with every file.** Browsers then use HTTPS only, and no other site can show yours inside itself.
- **To put a web app in the bucket,** [name the bucket in the app](#publish-it). The generated README says how to find the address. Another project can [find it](#let-another-project-find-an-address)
  too, as `url`.
- A bucket whose storage is `glacier-instant` cannot have a CDN, as each read costs much more there.

### Give the site a name of your own

A site can be at `app.example.com`, or at `example.com` itself. A `dns-zone` holds the domain, and the deployment file says what it is in each
environment, both [as for a login page](#log-in-at-a-name-of-your-own). The CDN asks the zone for one name, beside the connection to its bucket in `rdk/site.yaml`:

```yaml
connections:
  site-files: [{}]
  public: [{ name: app }]
```

- **The full name** is the name, a dot and the domain. For the domain itself, add `names: { app: example.com }` to the zone's entry in the deployment file.
  It can have 64 characters at most.
- **rdk makes the certificate, the record that proves it, and the address records,** for IPv4 and IPv6. Browsers need TLS 1.2 or newer.
- **The `cloudfront.net` address stays, and redirects to the name,** with the same path and query. The CDN's `url`, which other projects and the
  browser tests get, is the name.
- **Logins can be right inside the site's name,** such as `login.example.com` for a site at `example.com`. If both ask the same `dns-zone`, one deployment makes
  them in the right order.
- **An administrator runs `bootstrap.sh` first,** and `dns-roles.sh` too for `by-role`, as for every new name.

**To add a name to a site that people use,** first let the new address in wherever the old one is written down: the `cors_origins` of an API or a bucket, and
the `return_to` and `log_out_to` of a login client. Deploy that, and then add the name. For about 5 minutes the old address already redirects, and the new one does
not work yet. It can take longer for somebody who tried the name before it was there. The plan warns of this.

**To change or remove a name takes two deployments,** as installed apps, and what they keep on a device, belong to the address:

1. Set `deletion_protection: false` in the CDN's definition, and deploy.
2. Change the name, or remove the connection to the zone, and deploy again.

The pipeline stops if you start with the second step. If you remove the name, the deployment will probably fail at its end, after 20 minutes or more, as AWS
holds on to the certificate for up to about an hour. The site is fine: run the job again later, and it deletes the certificate. Nobody can use the site while a name changes, which takes some minutes. A zone can become `none` only after
the connection to it is gone and that is deployed.

### What a website costs

A CDN is on CloudFront's Free plan, which costs nothing however many visitors come. AWS may slow it down after 1 million requests or 100 GB in
a month. S3 still charges for files that are not in the cache, so a firewall refuses an address that asks for more than 2,000 in 5
minutes (`requests_per_address`).

Its [alarm](#know-when-something-goes-wrong) costs under US$1 a month in each environment, on either plan.

**AWS allows three Free plans in an account**, for all its projects together, and none while the account is on the AWS Free Tier. A deployment that needs one
more fails, and a new site stays closed. **But its CDN and firewall then exist, and are charged by use**, about US$6 a month or more. Choose the other way
to pay, or delete the CDN. A CDN that was already open on `pay-as-you-go` stays open if AWS refuses its move to the Free plan, and the
firewall is charged too.

A policy can choose the other way to pay, by type of environment, as in `rdk/cdns.yaml`:

```yaml
kind: policy/cdn
name: cdns
description: How CDNs are paid for
defaults:
  plan: { default: pay-as-you-go, prod: free }
```

**`pay-as-you-go` has no hard limit**, and no firewall. The first 10 million requests and 1 TB in a month are free. A change of plan keeps the CDN and
its address. Leaving the Free plan takes a minute longer, as rdk waits until CloudFront knows that the plan has ended.

### Delete a CDN

Every CDN has deletion protection, as its address is gone for good with it:

1. Set `deletion_protection: false` in its definition, and deploy.
2. Remove the definition, and the bucket's `served_by`, and deploy again.

If you start with the second step, the pipeline stops before it changes anything. The check also covers an `aws_cloudfront_distribution` in Terraform of
your own, which needs the tag `rdk:deletable` with the value `true` first.

**If the first deployment of a CDN fails halfway**, the next may stop because it would delete that CDN. Nobody can reach the site yet, so
disable that distribution and delete it in the CloudFront console, and deploy again.

## Keep rows in a table

`rdk/main.yaml` is all that a DynamoDB table needs:

```yaml
kind: dynamodb-table
name: main
description: Accounts, threads and messages
```

- **The keys are text, and are named `PK` and `SK`.** Every table has both. `partition_key` and `sort_key` give
  other names.
- **A row can expire.** Put the time in the attribute `ttl`, as a number: the seconds since 1970. A row without it
  stays. `expiry` gives another name. DynamoDB deletes a row some time after that, typically within two days, so
  code that cares must look at the time itself. `ttl` is one of DynamoDB's own words, so in an expression write
  `#ttl`, and say what it is in `ExpressionAttributeNames`.
- **Choose these names before the first deployment.** Another key needs a new table, and AWS refuses to delete the old
  one, so the deployment fails and the table stays. For another `expiry`, somebody first has to turn off Time to Live on the
  table by hand, and wait for up to an hour.
- **An administrator can get rows back**, from any second of the [last 35 days](#what-a-tables-backups-keep), unless a policy says
  otherwise.
- **It has no indexes yet.** It has a stream only while it [sends events](#send-events-from-a-table).

### Who may use which rows

A connection can be for some partition keys, as in `rdk/open-thread.yaml`:

```yaml
kind: lambda
name: open-thread
description: Opens a thread
input: { type: Open }
output: { type: Thread }
connections:
  main:
    - { profile: read-write, rows: ["A#*"] }
    - { profile: read-only, rows: ["LOGIN#*", ACCTS] }
```

This one can read and change the rows whose partition key starts with `A#`. It can read those that start with
`LOGIN#`, and those of `ACCTS`. A `*` can only be at the end, and without one the key is exact, so `USER#12` is not
for `USER#123`. Without `rows` a profile is for the whole table.

- **No function can scan a table.** Neither profile allows it, nor PartiQL, as one of its queries can scan.
- **One batch must fit one entry**, as AWS checks a batch as a whole. A transaction it checks row by row.
- The function gets the table's name in `MAIN_TABLE_NAME`, and its ARN in `MAIN_TABLE_ARN`.

### Let each caller reach only their own rows

`limits` work for `rows` as they do for a bucket's `folder`. With `user: { from: token.sub }`, the setting
`rows: ["USER#${user}"]` is one partition key, the caller's own.

Often what a person may use is itself in the table. Here each login has a row for each of its accounts, with the
partition key `LOGIN#<issuer>#<user>` and the sort key `ACCT#<account>`. This is `rdk/show-account.yaml`:

```yaml
kind: lambda
name: show-account
description: Shows people the threads of an account that they may use
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections:
  main:
    - { profile: read-write, rows: ["A#*"] }
    - { profile: read-only, rows: ["LOGIN#*"] }
limits:
  one-account:
    description: One of the caller's accounts
    values:
      account:
        from: rows
        in: main
        partition: "LOGIN#${token.iss}#${token.sub}"
        sort: "ACCT#${account}"
    allow:
      main: [{ profile: read-write, rows: ["A#${account}#*"] }]
```

For each call, rdk reads the caller's rows before `Handle` runs. The method for the limit takes the id of an account, and
gives credentials only if that id is in those rows. This is `handler.go` in `handlers/show-account/`:

```go
package showaccount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/acme/notes/rdk-managed/lambda/show-account/limits"
)

// Handler shows people their accounts.
type Handler struct{}

// New runs once per cold start.
func New(context.Context) (*Handler, error) { return &Handler{}, nil }

// Handle lists the caller's accounts, or counts the threads of the one that the path names.
func (h *Handler) Handle(ctx context.Context, in events.APIGatewayV2HTTPRequest, caller limits.Limits) (events.APIGatewayV2HTTPResponse, error) {
	id := strings.TrimPrefix(in.RawPath, "/")
	if id == "" {
		list, err := json.Marshal(caller.Accounts())
		return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: string(list)}, err
	}
	cfg, err := caller.OneAccount(ctx, id)
	if errors.Is(err, limits.ErrRefused) {
		return events.APIGatewayV2HTTPResponse{StatusCode: 404}, nil
	}
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	threads, err := dynamodb.NewFromConfig(cfg).Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(os.Getenv("MAIN_TABLE_NAME")),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": &types.AttributeValueMemberS{Value: "A#" + id + "#THREADS"}},
	})
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, fmt.Errorf("read the threads: %w", err)
	}
	return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: fmt.Sprint(threads.Count)}, nil
}
```

- **A mistake can still open the wrong one of the caller's own accounts.** It cannot open an account that is not theirs.
- **`caller.Accounts()` lists the ids.** It has the name of the value, with an `s`. A caller with no rows has an empty list, and
  `Handle` still runs.
- **`partition` says whose rows they are.** It has one or more of `${token.<claim>}`, `${caller.role}` and `${input.<field>}`. If
  one is missing or unsafe, the caller gets a 403, as for any other value.
- **`sort` is how the sort key starts, and then the value.** Put a character such as `#` before the value. rdk skips a row whose
  id could not be used safely, such as `ACCT#1#NOTE`.
- **The function needs a connection that can read those rows**, here `LOGIN#*`. `rdk apply` refuses a limit of the
  function that could write them, as a mistake could then add an account to the caller's list.
- **An expired row does not count**, even while DynamoDB still has it.
- **It costs a read for each call**, and a little time. A caller can have 1,000 ids. With more, the call fails.
- A limit can have one value from rows, and others beside it. Limits that use the same rows read them once.

### What a table costs

A table is on-demand in every environment: AWS charges for what is read and written, and for what is kept. A ceiling on
reads and writes a second, 12000 and 4000 units, stops runaway code. A policy can say something else, by type of
environment, as in `rdk/tables.yaml`:

```yaml
kind: policy/dynamodb-table
name: tables
description: How tables are paid for
capacity:
  small:
    max_read_units: { default: 1000 }
    max_write_units: { default: 500 }
defaults:
  capacity: { default: small }
```

With `defaults`, every table gets `small`. A table asks for another one by its name, as `capacity_policy: big`. One of
the two ceilings can also be `unlimited`.

A choice can make a table provisioned, here in `prod` alone: `mode: { default: on-demand, prod: provisioned }`, with
`read_units: { prod: 20 }` and `write_units: { prod: 10 }`. **AWS charges for those all the time, whether the table is used or
not**, so `rdk apply` warns. It refuses levels that no environment uses, so add them when there is a `prod`.

### What a table's backups keep

With the default policy, AWS keeps the last 35 days of every table, in every environment. An administrator can
[get back](#get-rows-back-from-a-backup) the rows of any second in that time, up to about 5 minutes ago. AWS calls this
point-in-time recovery. A policy can say another number of days, 1 to 35, or `none` for no backups, by type of environment,
as in `rdk/backups.yaml`:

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

With `defaults`, every table gets `personal-data`. A table asks for another one by its name, as `backup_policy: long`.

- **The price is by size, and the same for any number of days**: US$0.228 a month for each GB of the table, on top of US$0.285 for
  storing it. A restore costs US$0.171 for each GB (Sydney, December 2026). Only `none` saves money.
- **Fewer days, or `none`, drops the older history at once.** It cannot be got back, and backups that are turned on again
  start from nothing. The rows in the table stay. The plan in the pull request warns of both, for tables in Terraform of your
  own too.
- **A row that you delete can be restored for as many days.** If your project promises to erase data sooner, choose fewer.
  A [deleted table](#a-table-that-was-deleted) is kept for longer than that.

### Get rows back from a backup

An administrator does this with the AWS CLI. rdk's own roles cannot, as they may not read or write rows. AWS restores to a new
table beside the old one, which stays as it is and in use. These steps copy back the rows that you need. If most rows are damaged,
[put the whole table back](#put-a-whole-table-back) instead.

1. Say which table, and see how far back it goes. The table's name is in the DynamoDB console:

   ```sh
   export AWS_REGION=ap-southeast-2
   table=notes-prod-main
   aws dynamodb describe-continuous-backups --table-name "$table" \
     --query 'ContinuousBackupsDescription.PointInTimeRecoveryDescription'
   ```

   Choose a time from `EarliestRestorableDateTime` to `LatestRestorableDateTime`, just before the rows were lost.

2. Restore to a new table. Its name has to start with the project and the environment, as the old one's does, so add to
   that. The time has its offset from UTC at the end, or `Z`:

   ```sh
   restored="$table-2026-12-31"
   aws dynamodb restore-table-to-point-in-time --source-table-name "$table" --target-table-name "$restored" \
     --restore-date-time 2026-12-31T09:30:00+13:00
   aws dynamodb wait table-exists --table-name "$restored"
   ```

   This can take from minutes to hours. The last command gives up after some 8 minutes: run it again until it ends without
   an error. The table is then `ACTIVE`.

3. Turn on what AWS does not copy: deletion protection, backups, for the days that your policy says, and the tags:

   ```sh
   days=35
   aws dynamodb update-table --table-name "$restored" --deletion-protection-enabled
   aws dynamodb update-continuous-backups --table-name "$restored" \
     --point-in-time-recovery-specification "PointInTimeRecoveryEnabled=true,RecoveryPeriodInDays=$days"
   arn=$(aws dynamodb describe-table --table-name "$table" --query Table.TableArn --output text)
   tags=$(aws dynamodb list-tags-of-resource --resource-arn "$arn" --query Tags --output json)
   aws dynamodb tag-resource --resource-arn "${arn%/*}/$restored" --tags "$tags"
   ```

   Leave out the second command if the policy says `none`. Alarms and streams are not copied either, and the project's
   dashboard does not show this table.

4. Look at the rows, and copy back what you need. This is for one row, by its keys:

   ```sh
   key='{"PK": {"S": "A#1"}, "SK": {"S": "THREAD#1"}}'
   row=$(aws dynamodb get-item --table-name "$restored" --key "$key" --query Item --output json)
   echo "$row"
   aws dynamodb put-item --table-name "$table" --item file:///dev/stdin <<<"$row"
   ```

   **The last command replaces the whole row in the table that is in use**, with whatever was changed in it since. If the table
   [sends events](#send-events-from-a-table), this can send one, as for any other change.

5. If you keep the restored table, turn on expiry. **DynamoDB then deletes the rows in it that have expired**, so copy those
   that you need first. `ttl` is the name in the table's `expiry`:

   ```sh
   aws dynamodb update-time-to-live --table-name "$restored" \
     --time-to-live-specification Enabled=true,AttributeName=ttl
   ```

   Otherwise delete it, as it costs the same as any table, and no deployment touches it:

   ```sh
   aws dynamodb update-table --table-name "$restored" --no-deletion-protection-enabled
   aws dynamodb delete-table --table-name "$restored"
   ```

#### Put a whole table back

If most rows are damaged, an administrator can replace the table with a good copy that has the same name. Your definitions stay as
they are. Nothing is lost, as both tables are backed up first, but **the table is gone for some minutes, or for hours if it is
large**, and what was written after the moment that you choose is then only in a backup.

1. Do steps 1 and 2 above, and leave out the others. Look at the restored table, and be sure that it is the one you want: this
   section replaces `$table` with `$restored`.

2. Stop what writes to the table, and see that nobody merges a pull request until you have finished. **A deployment
   halfway would make an empty table.** This stops a function, until the next deployment starts it again:

   ```sh
   aws lambda put-function-concurrency --function-name notes-prod-api --reserved-concurrent-executions 0
   ```

   For a function that a queue runs, turn off its trigger in the Lambda console instead, or its messages use up their tries.
   If the table [sends events](#send-events-from-a-table), wait some minutes, until its queue `<table>-waiting` is empty. What the relay has not
   read when the table goes gives no event.

3. Back up both tables, and wait until each backup is `AVAILABLE`:

   ```sh
   damaged=$(aws dynamodb create-backup --table-name "$table" --backup-name "$table-damaged" \
     --query BackupDetails.BackupArn --output text)
   good=$(aws dynamodb create-backup --table-name "$restored" --backup-name "$table-good" \
     --query BackupDetails.BackupArn --output text)
   for backup in "$damaged" "$good"; do
     aws dynamodb describe-backup --backup-arn "$backup" --query BackupDescription.BackupDetails.BackupStatus
   done
   ```

4. Keep the tags, and delete the damaged table. **Its history of the last days goes with it**, so go on only when both backups are `AVAILABLE`:

   ```sh
   arn=$(aws dynamodb describe-table --table-name "$table" --query Table.TableArn --output text)
   tags=$(aws dynamodb list-tags-of-resource --resource-arn "$arn" --query Tags --output json)
   aws dynamodb update-table --table-name "$table" --no-deletion-protection-enabled
   aws dynamodb wait table-exists --table-name "$table"
   aws dynamodb delete-table --table-name "$table"
   aws dynamodb wait table-not-exists --table-name "$table"
   ```

5. Restore the good copy under the old name. Give it the tags, without which rdk's roles may not change it, and deletion protection,
   which AWS refuses to turn on together with a table's stream:

   ```sh
   aws dynamodb restore-table-from-backup --target-table-name "$table" --backup-arn "$good"
   aws dynamodb wait table-exists --table-name "$table"
   aws dynamodb tag-resource --resource-arn "$arn" --tags "$tags"
   aws dynamodb update-table --table-name "$table" --deletion-protection-enabled
   ```

   As before, run the `wait` again if it gives up. Leave out the last command if the table's definition says `deletion_protection: false`.

6. Deploy. In the repository's **Actions** tab, open the last run on `main` and choose **Re-run all jobs**. If that run is more than 30
   days old, merge any pull request. The deployment finds the table by its name, puts its settings back, connects its events again,
   and starts the functions that you stopped. The first events can take a minute or two to arrive. It also turns on expiry, and
   **DynamoDB then deletes the rows that have expired.**

7. See that the project works, and turn on the triggers that you turned off. Copy newer rows from the damaged table's backup if you need
   them: restore it to another name, and go on as in step 4 of [the section above](#get-rows-back-from-a-backup). Then delete `$restored`, as in its step 5.

8. When you are sure, delete the two backups. **They stay, and AWS charges for them, until you do**, also if your project promised to
   erase what is in them:

   ```sh
   aws dynamodb delete-backup --backup-arn "$damaged"
   aws dynamodb delete-backup --backup-arn "$good"
   ```

Until then you can go back: do steps 2 and 4 to 6 again, with `$damaged` in place of `$good`. If the table has new rows by then, back it up
first, under another name. The table's history of the last days starts from nothing at the deployment. What AWS keeps of a deleted table is [below](#a-table-that-was-deleted).

#### A table that was deleted

If a table has backups when it is deleted, AWS keeps one more, of its last moment, for 35 days, **even if the policy says
fewer**. It is free, and is called `<table>$DeletedTableBackup`. If your project promises to erase data sooner than that,
deploy `days: none` for the table before you delete it: AWS then keeps nothing.

To find it and restore from it, set `AWS_REGION`, `table` and `restored` as above, and then:

```sh
aws dynamodb list-backups --table-name "$table" --backup-type SYSTEM \
  --query 'BackupSummaries[].[BackupCreationDateTime, BackupExpiryDateTime, BackupArn]' --output text
```

Copy the ARN, the last thing in the line. If there are more lines, the table was deleted more than once:

```sh
backup='<the ARN>'
aws dynamodb restore-table-from-backup --target-table-name "$restored" --backup-arn "$backup"
aws dynamodb wait table-exists --table-name "$restored"
```

Then go on with step 3, but without its last three commands, as the old table is gone and so are its tags. Give the new one
the two that rdk's roles go by, with your project's name and the environment's:

```sh
arn=$(aws dynamodb describe-table --table-name "$restored" --query Table.TableArn --output text)
aws dynamodb tag-resource --resource-arn "$arn" --tags Key=rdk:project,Value=notes Key=rdk:environment,Value=prod
```

If the project should have the table again, put its definition back and deploy. That makes an empty table with the old name, to which you
can copy rows.

### Delete a table

AWS refuses to delete a table that has deletion protection, which every table has. If you remove or rename a
definition, the deployment fails, and the table stays with its rows. To delete one and all of its rows:

1. Set `deletion_protection: false` in its definition, and deploy.
2. Remove the definition, and deploy again.

The plan in the pull request warns of both. AWS changes deletion protection only by itself: if one deployment also changes
the table's capacity or ceilings, it fails and changes neither, so deploy one first. A policy's `defaults` can turn protection off by type of environment, as
`deletion_protection: { dev: false }`.

AWS keeps a [last backup](#a-table-that-was-deleted) of a deleted table for 35 days, unless its backups were off.

### If a table cannot be made

rdk's roles go by a table's tags, and DynamoDB counts those only where access control by tag is on. It is on in most
accounts. Where it is not, the deployment gets `AccessDenied` for `dynamodb:CreateTable`. An administrator turns it on
in the DynamoDB console, for each region: **Settings**, then **Attribute-based access control**, then **Enable**.

## Search by meaning

An S3 vector bucket keeps vectors: lists of numbers that an AI model makes from a text or a picture. Things that mean much the
same have vectors that are close, so a search finds them without the same words. `rdk/search.yaml` is all that a bucket needs:

```yaml
kind: vector-bucket
name: search
description: Finds notes by their meaning
```

The vectors are in indexes, and your functions make those. This is `rdk/index-notes.yaml`:

```yaml
kind: lambda
name: index-notes
description: Makes the index of each person's notes, and fills it
input: { type: NoteChanged }
output: { type: NoteIndexed }
connections:
  search:
    - { profile: make-indexes }
    - { profile: fill }
```

There is no default, so each entry says its `profile`:

| Profile | What the function may do |
| --- | --- |
| `search` | Search an index, and read and list its vectors |
| `fill` | Add, replace and remove vectors, but not read them |
| `make-indexes` | Make an index, and change which of its fields are for text search |
| `delete-indexes` | Delete an index, with all its vectors |
| `list-indexes` | See the names of all indexes in the bucket |

- **`index` holds a profile to some indexes:** `index: notes` is that one, and `index: "notes-*"` is each whose name starts so. A `*`
  can only be at the end. Without `index` the profile is for every index. `list-indexes` cannot have it, as AWS cannot limit that to some.
- The function gets the bucket's name in `SEARCH_VECTOR_BUCKET_NAME`, and its ARN in `SEARCH_VECTOR_BUCKET_ARN`.
- **Choose an index's settings with care.** Its name, the size of its vectors, the distance measure and which fields are not for filters cannot
  be changed after it is made. For other settings, make a new index, fill it, and then search that one.
- **A search with a filter also needs to read vectors**, and so does one that returns what is stored with them. `search` allows that, and `fill` does not.
- **Keep what the vectors were made from**, such as the notes. AWS has no backups of vectors, so you can only make them again.
- **Do not give an index tags.** AWS then asks for a permission that no function has, and refuses to make it.
- **For some seconds after a deployment** AWS may refuse a function what is new. Try again, a few times. What you took away can work for some minutes more:
  in a test, now and then for about seven.
- **Terraform does not know the indexes**, so a deployment neither changes nor deletes one.
- AWS charges for what is stored, written and searched.

### Let each caller search only their own index

`limits` work for `index` as they do for a bucket's `folder`. Here each person has an index, whose name is their ID. This is
`rdk/search-notes.yaml`:

```yaml
kind: lambda
name: search-notes
description: Searches the caller's own notes
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections:
  search: [{ profile: search }]
limits:
  own-index:
    description: The caller's own index
    values:
      user: { from: token.sub }
    allow:
      search: [{ profile: search, index: "${user}" }]
```

- **An ID cannot contain a character that is right beside its `${…}`**, or the caller gets a 403. With `index: "notes-${user}"` that is a `-`, which the IDs of
  Cognito have. With `"${user}"` alone they are fine.
- **An index's name has 3 to 63 characters:** `a` to `z` in small letters, digits, `.` and `-`, with a letter or a digit at each end. For IDs with
  others, such as capital letters, no index can have that name.
- **A limit cannot have `list-indexes`**, which would show each caller the names of everyone's indexes.

### Delete a vector bucket

AWS refuses to delete a vector bucket that has an index. If you remove or rename a definition, the deployment fails, and the bucket
stays with its vectors. The plan in the pull request warns of it. To delete one and all of its vectors:

1. Delete its indexes, in the S3 console or by a function with `delete-indexes`. Make sure that no function makes them again.
2. Remove the definition, and what connects to it, and deploy.

## Give functions an API

An HTTP API of API Gateway's comes from an OpenAPI document, 3.0 or 3.1, in your repository. `rdk/core.yaml` points to it:

```yaml
kind: http-api
name: core
description: Everything that the app asks for
openapi: api/openapi.yaml
```

This is `api/openapi.yaml`:

```yaml
openapi: 3.1.0
info:
  title: Mail
  version: "1"
  description: Mail for the app
  contact: { name: Acme, url: "https://acme.test/help" }
  license: { name: MIT, url: "https://opensource.org/license/mit" }
servers: [{ url: "https://mail.acme.test" }]
tags: [{ name: threads, description: Conversations }]
x-rdk-function: mail            # answers every call that names no other
security: [{ aws: [] }]         # for every call that has none of its own
paths:
  /v1/threads/{id}:
    get:
      operationId: getThread
      summary: One thread
      tags: [threads]
      parameters: [{ $ref: "#/components/parameters/Id" }]
      responses:
        "200": { $ref: "#/components/responses/Thread" }
        "403": { $ref: "#/components/responses/Forbidden" }
        "404": { description: There is no such thread }
        "429": { $ref: "#/components/responses/TooMany" }
  /v1/{path+}:
    x-amazon-apigateway-any-method: { operationId: other, x-rdk-function: old }
components:
  parameters:
    Id: { name: id, in: path, required: true, description: Its ID, schema: { type: string, pattern: "^[a-z0-9]+$", maxLength: 64 }, example: a1 }
  responses:
    Forbidden: { description: You may not make this call }
    Thread: { description: The thread, content: { application/json: { schema: { $ref: "#/components/schemas/Thread" }, example: { subject: Lunch } } } }
    TooMany: { description: Too many calls at once, content: { application/json: { schema: { $ref: "#/components/schemas/Message" }, example: { message: Slow down } } } }
  schemas:
    Message:
      type: object
      description: What AWS answers by itself
      properties: { message: { type: string, pattern: "^.*$", example: Slow down } }
    Thread:
      type: object
      description: One conversation
      required: [subject]
      properties: { subject: { type: string, pattern: "^.*$", example: Lunch }, unread: { type: boolean, example: true } }
  securitySchemes:
    aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam, description: Signed by a role of AWS }
```

- **Each call goes to one function.** `{path+}` takes the rest of a path, and `x-amazon-apigateway-any-method` any method.
  A more exact call wins. AWS answers 404 to what is in no call.
- **No call is open to everybody by mistake.** AWS lets in only a request that is signed by a role which may make that call, or one with
  [a login token](#let-people-in-with-a-login-token).
  `rdk apply` refuses a call with no `security`, with `[]`, or with a check that rdk does not know. You can
  [open a call on purpose](#open-a-route-on-purpose), by name. rdk itself opens one, for [the document](#let-others-read-the-document).
- **A function belongs to one API,** and answers in 30 seconds or less. Its own definition has no `input` or `output`, as the
  document has them.
- **Mistakes in the document stop `rdk apply`,** with the file and the line.
- **A schema can have a file of its own in `schemas/`,** which [a queue can use as well](#use-a-schema-in-an-apis-document).
- **The code check `openapi` looks for what is allowed and poor,** with [vacuum](https://github.com/daveshanley/vacuum). All of what it
  finds are errors. To look on your laptop: `rdk-managed/pipeline/code-checks.sh openapi`.
  - The document has a description, a contact, a licence, servers and tags. Each call has a tag and says what it does. Each component has a
    description, and something uses it. There are examples, and they fit their schemas.
  - Each reply 200, 201 or 202 says what is in it. Each call has a reply 403, as AWS gives it to a role that may not make the call, and
    a reply 429 with a schema. A call with a login token has a reply 401 too. A call that is open on purpose needs no 403.
  - Each field has a type, and each text a `pattern`, a `format`, an `enum` or a `const`.
  - In a request, each text has a `maxLength`, also one with a `format`, each list a `maxItems`, and each integer a least and a greatest
    value or an `enum`. Each object has `additionalProperties: false`, or a schema for the fields that it does not name. rdk refuses a
    request that does not fit.
- **To accept what the check finds,** put `x-lint-ignore: <rule>` in the part of the document that it names, and the reason in a comment
  above that. A path such as `/v1/threads:modify` needs it, with `paths-kebab-case`.

### Write the calls

Every call has a method, in a file of its own in `handlers/<function>/`. rdk makes that file once, and until you write the method the
caller gets a 501. This is `get_thread_call.go` in `handlers/mail/`:

```go
package mail

import (
	"context"

	api "github.com/acme/notes/rdk-managed/api/mail"
)

func (h *Handler) GetThread(ctx context.Context, request api.GetThreadRequest) (api.GetThreadReply, error) {
	if request.Id != "a1" {
		return api.GetThread404{}, nil
	}
	return api.GetThread200{Body: api.Thread{Subject: "Hello"}}, nil
}
```

- **The request has been checked** against the document before the method gets it. One that does not fit gets a 400 that names each wrong
  field, and never shows its value. `request.Caller.Role` is the role that signed it.
- **Each answer in the document has a type.** One that does not fit its schema is logged, and still sent.
- **An error that you return is logged,** and the caller gets a 500 that says nothing about it. So does a panic.
- **`problem.go` has the format of those answers,** which is yours to change. `handler.go` has `New`, for what all calls share.
- **A call that takes any path,** such as `/v1/{path+}`, gets AWS's request as it came. rdk checks only the caller.
- **With [`limits`](#let-each-caller-reach-only-what-is-theirs),** each method has one more argument, as `Handle` does there. The values
  come from `caller.role` or [the path](#hold-each-call-to-what-its-path-names), or from the token, as in `token.sub`, if the function's calls take login tokens.

`rdk apply` makes a file for a call that you add. If you rename or remove one, or take a function out of an API, your files stay: `rdk apply`
says which no longer fit and what to do, and the function does not compile until then. You may keep your methods in any files.

If you change only the name of a variable in a path, such as `/notes/{id}` to `/notes/{note}`, the first deployment may fail with "has a conflicting variable". Deploy again, and
it works. Until then the call answers 404.

### Let people in with a login token

A call can ask for a login token of a [`user-pool`](#let-people-log-in) in the same project, with one of the pool's scopes. This is what
the document `api/openapi.yaml` then has as well:

```yaml
paths:
  /v1/my/threads:
    get:
      operationId: listMyThreads
      summary: The threads of the person who is logged in
      tags: [threads]
      x-rdk-function: my-mail
      security: [{ login: [api] }]      # one scope, by its name in the pool
      responses:
        "200": { description: The threads, content: { application/json: { schema: { type: array, items: { $ref: "#/components/schemas/Thread" } }, example: [{ subject: Lunch }] } } }
        "401": { description: There is no login token or it is too old }
        "403": { $ref: "#/components/responses/Forbidden" }
        "429": { $ref: "#/components/responses/TooMany" }
components:
  securitySchemes:
    login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people, description: The login of a person }
```

- **AWS checks the token before any code runs:** that this pool issued it to one of its apps, that it has not expired, and that it has the
  scope. rdk's code in the function checks again. The app sends its access token as `Authorization: Bearer <token>`. An ID token is refused.
- **`request.Caller` is the login.** `Issuer` and `Subject` together say who it is, and nothing else does. `Client` is the ID of the app.
  `LoggedInAt` is when the person last really logged in, and renewing a token does not change it. If it is the zero time, the token does
  not say, so treat it as too long ago.
- **In a call that takes any path,** `httpapi.LoginOf(request)` gives the same.
- **A function has one kind of caller.** Put calls for logins and calls for roles in two functions, which can share Go packages. One API can have both.
- **Another function cannot make such a call,** as it has a role and no login. The tests of what was deployed can, with [a login of their own](#let-the-tests-log-in).
- **Logging out is not instant.** An access token works until it expires, up to 15 minutes later.
- **A 401 or a 403 can be AWS's own,** with a short body that is not in your format. Let the app go by the status.
- **If you rename a scope,** people are refused until their app asks for the new one.

### Let others read the document

Every API answers one more call, `GET /openapi.json`, with its own document. You write nothing for it. Whoever writes a client can read
it, also without a login or any access to AWS.

- **It has nothing of rdk's in it.** Every `x-*` key is taken out, so it does not name your functions or user pools. **Descriptions and
  examples stay, so put no secrets in them.**
- **It is plain OpenAPI.** A call that takes any method is there once for each method, as `otherGet`, `otherPost` and so on. A signed call
  has the scheme `aws4-hmac-sha256`, a call for logins `bearer`, with its scope, and [an open call](#open-a-route-on-purpose) `security: []`. OpenAPI 3.0
  has no place for that scope, so there the call's description says it. Only `{path+}` is AWS's own, as OpenAPI has no word for the rest
  of a path.
- **It is whole.** A schema that has [a file of its own](#use-a-schema-in-an-apis-document) is copied into `components`.
- **The same file is in your repository,** as `rdk-managed/openapi/<name of the API>.json`.
- **It takes 1 request a second,** and 10 at one moment, so a flood of requests for it does not use up what the API takes. rdk's code
  answers it in the function of the document's first call, before any of your code gets the request.
- **The path is taken.** `rdk apply` refuses a document with a `GET /openapi.json` of its own. A call such as `/{path+}` is fine.

### Who may make which calls

A function names the calls that it makes, by their `operationId`, as in `rdk/nightly.yaml`:

```yaml
kind: lambda
name: nightly
description: Labels the threads of the day
input: { type: NightlyRequest }
output: { type: NightlyResult }
connections:
  core: [{ calls: [getThread] }]
```

It gets the API's address in `CORE_URL`, and leave to make those calls and no other. It signs its requests with its own role,
[as for any AWS service](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv.html), for the service `execute-api`.

- **In a policy of AWS's, a variable also matches a `/`.** So leave for `GET /threads/{id}` would reach
  `GET /threads/{id}/messages` too. rdk denies each call that was not named. Where a denial would also block a call that was named,
  `rdk apply` stops and says which two are too alike.
- **A `/` inside a variable's value does not work here,** nor `%2F`.
- **`where` allows one value of a variable**, in calls that a role signs: `core: [{ calls: [prepareMessage], where: { type: email } }]`. If the path is
  `/v1/messages/{type}`, the function may send `/v1/messages/email`, and AWS refuses any other type. Every call that is named must
  have the variable. A value is one part of a path, with letters, digits and `- . _ ~`, and `{path+}` cannot have one.
- **Another project of rdk's** connects to it [with an `external-api`](#call-another-projects-api).
- Anyone else, such as a person, needs a role whose policy allows `execute-api:Invoke`.

### Open a route on purpose

Some calls have to work before anyone can log in, such as one that tells an app where its login page is. Only the OpenAPI document can open
a call, by a security scheme that says so. This is what the document then has as well:

```yaml
paths:
  /v1/clients/{name}:
    get:
      operationId: getClient
      summary: Where an app logs people in
      tags: [threads]
      x-rdk-function: clients
      security: [{ anyone: [] }]
      parameters: [{ name: name, in: path, required: true, description: The app, schema: { type: string, pattern: "^[a-z]+$", maxLength: 20 }, example: web }]
      responses:
        "200": { description: The address of the login page, content: { application/json: { schema: { type: string, format: uri }, example: "https://login.acme.test" } } }
        "429": { $ref: "#/components/responses/TooMany" }
components:
  securitySchemes:
    anyone:
      type: http
      scheme: none
      x-rdk-auth: open
      x-rdk-requests-per-second: 5   # may be left out
      x-rdk-burst: 20                # may be left out
      description: An app needs this before anyone can log in
```

- **Anyone can make the call, as often as its limit lets them.** So answer only what everybody may know. rdk still checks the request against
  the document, and `request` has no `Caller`, as nobody knows who it is.
- **The description says why the call is open,** and has to be there. `rdk-managed/README.md` lists each open call with its reason and its limit,
  so a pull request that opens one shows it.
- **You open one call at a time.** `rdk apply` refuses an open scheme for the whole document, for a call that takes any method, and for one with
  `{path+}`. It still refuses a call with `security: []` or none.
- **Each open call has a limit of its own,** so a flood of it uses up neither the other calls nor the API. If its scheme says none, it is 5 requests a second, and 20 at
  one moment. `open_requests_per_second` and `open_burst` change that for all open calls of an API, in its definition or
  [in a policy](#floods-and-the-log).
- **Give open calls a function of their own,** which can share Go packages with others. It cannot also answer calls for roles or logins, and
  it cannot have [`limits`](#let-each-caller-reach-only-what-is-theirs), as nobody has been checked. Connect it to nothing that it does not need.
- **Another function needs no connection to make such a call,** only the address. [Tests of what was deployed](#test-what-was-deployed) can name one.
- **In the document that the API publishes,** the call has `security: []`, and the open scheme is left out.

**Terraform of your own can open a route too.** Write a module for a route that is not in your document. This is `rdk/status-route.yaml`:

```yaml
kind: terraform
name: status-route
description: Lets anyone ask whether the app is up
inputs:
  url: { ref: core.url }
```

`rdk apply` makes `terraform/status-route/` for the module. There, add an `aws_apigatewayv2_route` with `authorization_type = "NONE"`.

- **Only the review of the pull request guards such a route.** The deploy role may make open routes, and AWS cannot limit that to a path. So with
  Terraform of your own it can open any route of this project's APIs in that environment. Look in reviews for `NONE`, and for a route
  without `authorization_type`, which is open too. The route has no limit of its own, and is not in the list in `rdk-managed/README.md`.
- **What keeps all other routes closed** is that `rdk apply` refuses any other open call in the document, and that rdk's module for an API stops
  the deployment if a route would be open that the document does not open by name.
- **A route that checks a token (`JWT`)** needs a scope: without one, AWS also lets in ID tokens.
- **A route that a function of yours checks (`CUSTOM`)** is refused until the definition asks for it, and an administrator approves that
  by running `bootstrap.sh` again. In `permissions` it is a statement with the actions `apigateway:POST`, `apigateway:PATCH` and
  `apigateway:DELETE`, on `arn:aws:apigateway:${region}::/apis/*/routes` and `arn:aws:apigateway:${region}::/apis/*/routes/*`.

### Let a web page call the API

Before most calls, a browser asks the API whether the page may make them, and by default no page of another address may. `cors_origins`
in the API's definition, `rdk/core.yaml`, lists those that can:

```yaml
cors_origins:
  dev: [https://app.test.example.com, http://localhost:5173]
  prod: [https://app.example.com]
```

It is the same field as [for a bucket](#let-a-web-page-use-a-bucket), with the same rules for what an address looks like.

- **This opens no call.** AWS checks who makes each call as before, and that is what protects the API. Programs that are not browsers ignore the
  list. A page that is not in it can still send a simple request, but not read the answer.
- **rdk works out the rest from the document.** A page may use the methods of your calls. It may send `Authorization`, `Content-Type` and each header that is
  a parameter. It can read each header that a reply has. Cookies are never let through. A call with `{path+}` can list its headers too.
- **AWS answers the browser itself,** so your code never sees that check. AWS leaves out CORS headers that your code sends.
- **A call for any method becomes six routes:** `DELETE`, `GET`, `HEAD`, `PATCH`, `POST` and `PUT`, without those that have a call of their own at that path. `OPTIONS` no
  longer reaches your code. The log names the route, such as `PUT /v1/{path+}`. Everything else of the call stays the same. Each route counts
  towards the 299 that an API can have. When you add the field to a live API or take it out, the routes
  are swapped, and requests of such a call may fail for a moment, from every caller. The plan in the pull request warns of it. With the field from the
  first deployment, that never happens.
- **An `options` call in the document is an error** here, as it would catch the browser's check.
- **A page sees a call that does not exist as a failed connection,** as AWS's 404 has no CORS headers. A 401, 403 and 429 have them, so the
  page can read the status.
- **A browser asks again for each different URL,** and remembers the answer for up to 2 hours. A page that you take out of the list may still
  make calls for that long.
- **A call that a role signs needs more headers,** such as `x-amz-date`. A page can make such a call only if the document has them as parameters.

### Give an API a name of its own

An API can answer at `api.example.com` as well as at the address that AWS gives it. A zone holds the domain, and the deployment file says what
that is in each environment: see [how a login gets its name](#log-in-at-a-name-of-your-own). The API asks the zone for a name:

```yaml
connections:
  public: [{ name: api }]
```

- **AWS's own address stays open,** with the same checks, limits and log. So adding a name breaks nobody's calls.
- **The project's functions go on calling AWS's address,** as it works also while the name is being made or changed. A module of yours that connects
  to the API gets that address too. The tests after a deployment use the name, and so does the `url` that
  [other projects find](#let-another-project-find-an-address).
- **An API has one name, and a name is for one API.** It is the whole host, with no path before those of your calls. It can have 64 characters.
- **The first name in an account needs a role of AWS's own,** `AWSServiceRoleForAPIGateway`. `bootstrap.sh` looks for it, and asks before it makes it.
- **Changing or removing a name stops the old one at once,** and a new one takes some minutes to work. Pages and other projects that have the old
  name fail until they get the new address. Other projects get it when they are deployed again. The plan warns, and nothing stops the change. AWS's address works throughout.
- **Do not cancel a deployment that makes or changes a name.** The next one can fail, as AWS has something that Terraform does not know: see `ApiMapping key already exists` in
  [the list of errors](docs/errors.md#messages-from-the-generated-scripts).
- **A web page has to be told of the new address.** `cors_origins` lists pages and not APIs, so it stays as it is. For a site that rdk publishes, change
  the address in `settings_allowed_addresses`.
- **Whoever signs requests signs for the name,** as the host is part of a signature. The Region is not in the name, so a program has to know it.
- **The log says which address was called,** as `domainName`. So you can see who still uses the other one.
- **Make no other certificate for the same name in that Region,** and that includes one with a `*`. AWS advises against two.
- **A name answers over IPv4 and IPv6.** AWS's own address answers over IPv4 alone.

### Floods, and the log

An API takes 50 requests a second, and 100 at one moment. AWS answers more with 429. That is a target, so a flood can go
somewhat over it. There is always a log, kept for 30 days unless [a policy](#logs-and-traces) says otherwise. For each request it has the time, the method, the call as your document
writes it, the status, how long it took, the role and its session, or the person's ID in the user pool and the app's (`sub` and `client`), the address it came from, and the host name that it was sent to.
It never has a token, nor the path or the query as sent. A policy can change the numbers by type of environment, as in `rdk/apis.yaml`:

```yaml
kind: policy/http-api
name: apis
description: How much an API takes
defaults:
  requests_per_second: { default: 10, prod: 50 }
  burst: { default: 20, prod: 100 }
  open_requests_per_second: { default: 2, prod: 5 }   # for each call that is open to anyone
  open_burst: { default: 5, prod: 20 }
```

A definition can also set its own number, as `burst: 40`. No value means "no limit".

## Give a function work that can wait

A queue holds messages, and gives them to a function one at a time. `rdk/index-mail.yaml` makes one:

```yaml
kind: queue
name: index-mail
description: Emails that wait to be indexed
connections:
  indexer:
    - message: { type: IndexJob }
      retry_policy: patient
senders:
  - rule: { default: mail-arrived-test, prod: mail-arrived }
```

- **The queue connects to its function,** `indexer` here. `message` is the Go type of a message (or name [a schema](#describe-data-once-with-a-schema)), and the other settings of the connection say how
  the function gets them. You can leave those out.
- **A function can have several queues,** but not a queue and an API. A queue has one function. The function's own definition has no `input` or `output`.
- **`senders` names what may send from outside the project:** a rule of EventBridge's (`rule`, and `bus` if it is not the default
  one) or an IAM role (`role`, with its path), in the same account and Region. A name can differ by type of environment. A rule
  that is not named is refused. The role has to exist before you deploy.
- **A function in the project sends** with `index-mail: [{ profile: send }]` under `connections`. It gets the address in
  `INDEX_MAIL_QUEUE_URL`, and cannot read or delete messages. If the connection names [schemas](#send-to-a-queue-from-a-function), rdk makes the methods that send.
- **`max_concurrent`, in the connection, is the most copies of the function that the queue runs at once,** 5 if you say nothing.
- **`messages_per_call`, there too, is 1.** With more, a crash or a timeout repeats all the messages of that call.
- **Without a connection to a function** a queue only holds messages. It can also connect to event buses, and [get events](#get-events-in-a-queue).
- **A queue can make each new message wait first,** as [below](#make-messages-wait-first) says.

### Write what handles a message

Each queue has a method, in a file that rdk makes once, and that is then yours. Until you write it, every message fails, so none is
lost. In `handlers/indexer/`, this is `index_job_type.go`:

```go
package indexer

type IndexJob struct {
	Email string `json:"email"`
}
```

And this is `index_mail_queue.go`:

```go
package indexer

import (
	"context"
	"log/slog"

	"github.com/acme/notes/rdk-managed/queue"
)

func (h *Handler) IndexMail(ctx context.Context, m queue.Message[IndexJob]) error {
	slog.InfoContext(ctx, "indexing", "message", m.ID, "try", m.Try)
	return nil // the message is done
}
```

- **Return an error if the message failed.** A panic counts as one, and so does a message that is not JSON of your type.
- **The log has the text of your error,** so leave out of it what is in the message. rdk never logs that.
- **A message can come twice, and not in the order of sending.** Your code has to cope with both.
- **With [`limits`](#let-each-caller-reach-only-what-is-theirs),** the method has one more argument, and a value comes from the message,
  as `{ from: input.account }`. It is only as true as whoever sent the message.

A project with a queue needs one more Go module, which `rdk apply` names.

### When a message fails

It waits, and is tried again. The policy says how long, and the number of waits is also the number of tries after the first. The default policy
waits 1, 5, 15 and 60 minutes, which makes five tries. A policy of yours replaces that, as in `rdk/queues.yaml`:

```yaml
kind: policy/queue
name: queues
description: How queues try again
retries:
  patient:
    waits_seconds: { default: [60, 300, 900, 3600] }
  quick:
    waits_seconds: { default: [10, 10], prod: [10, 60, 60, 60] }
defaults:
  retry: { default: patient }
  max_concurrent: { default: 2, prod: 5 }
```

If the function crashes or runs out of time, the wait is 6 times its timeout instead. After the last try, SQS moves the message
to a second queue, whose name ends in `-set-aside`. **SQS deletes a message 14 days after it was sent,** from either queue.

To try the messages there again, once the cause is gone, an administrator opens the set-aside queue in the SQS console, and chooses **Start
DLQ redrive**, **Redrive to source queue(s)** and **Redrive messages**. Or with the AWS CLI:

```sh
aws sqs start-message-move-task --source-arn <the set-aside queue's ARN>
```

SQS sees them as new messages. Each has a new ID and all its tries, and its 14 days start again.

### Make messages wait first

With a delay, each new message waits before the function gets it. That gives a thing time to settle, for example, or a person time to cancel. The queue
names a delay with `delay_policy: settle`, beside its `description`, and `rdk/queues.yaml` says how long it is in each type of environment:

```yaml
delays:
  settle:
    delay_seconds: { default: 5, prod: 120 }
```

- **It is for the whole queue,** whoever sends. At most 900 seconds, which is 15 minutes. For two delays, make two queues. Both can connect to the same function.
- **It comes once, before the first try.** The waits after a failed try are the `retry_policy`'s, and nothing is added to them.
- **A changed delay is only for messages that are sent after the change.** Those in the queue keep the old one.
- **`m.SentAt` is when the message was sent,** and so before the delay.
- **The default policy has no delay.** `defaults: { delay: { default: settle } }` in the policy is for every queue that names none.

### Stop and start a queue

An administrator can stop a queue, so that its messages wait and the function gets none, such as while something that the function needs is
down. No definition changes. The switch is AWS's own, on the trigger that gives the function its messages:

1. Open the function in the Lambda console, then its alias `live` under **Aliases**, and then **Configuration** and **Triggers**.
2. Choose the trigger with the queue's name, and **Edit**.
3. Switch the trigger off, and save. To start the queue, switch it on again there.

Or with the AWS CLI. The first command shows the trigger's ID:

```sh
aws lambda list-event-source-mappings --event-source-arn <the queue's ARN> \
  --query 'EventSourceMappings[].[UUID,State]' --output text
aws lambda update-event-source-mapping --uuid <the trigger's ID> --no-enabled   # stops the queue
aws lambda update-event-source-mapping --uuid <the trigger's ID> --enabled      # starts it again
```

- **The function may still get messages for about 2 minutes** after you stop the queue. A message that waits uses up none of its tries.
- **SQS still deletes each message 14 days after it was sent.** So do not leave a queue stopped for long.
- **It stays stopped through deployments,** until somebody starts it. Each plan in a pull request says that the queue is stopped, also if nothing
  changes, and [an alarm](#know-when-something-goes-wrong) goes off after 10 minutes or more.
- **A new trigger is switched on,** and starts the queue again. You get one if you rename the queue, if you take its connection to the function away and put
  it back, or if somebody deletes the trigger. The plan warns if a deployment deletes or replaces the trigger of a stopped queue.
- **This is for queues only.** The next deployment switches on any other trigger that rdk makes, such as those of a table that sends events.

### Delete a queue

The deploy role can delete a queue only when its definition allows it:

1. Set `deletion_protection: false` in the definition, and deploy.
2. Remove the definition, and deploy again. All messages go with it.

Without the first step the deployment fails, and both queues stay with their messages. The function may be disconnected by then: put the
definition back and deploy, and it goes on. A new name for a queue takes the same two steps, and so does removing its connection to the
function, as that deletes the set-aside queue. The plan in the pull request warns of each.

## Run something at set times

A schedule starts something at the times that you say. `rdk/daily-sweep.yaml` sends a message to a queue each night:

```yaml
kind: schedule
name: daily-sweep
description: Finds anything that was missed
time: "03:30"
time_zone: Pacific/Auckland
connections:
  index-mail:
    - message: { email: all, due: "${due_at}" }
```

The queue is the one [above](#give-a-function-work-that-can-wait), and its function gets the message as any other.

- **It connects to queues, functions and [step functions](#run-a-job-in-steps),** one or more. Each is started separately.
- **`message` is what the queue or the step function gets,** as JSON. rdk cannot check that it fits the Go type of the queue's messages, but it does compare it with
  [a schema](#describe-data-once-with-a-schema). One that does not fit is set aside with an alarm, and is not lost. `${due_at}` becomes the time at which the run was due, in UTC, such as `2027-01-01T14:30:00Z`.
- **A start can be up to a minute late.** In rare cases one comes twice, or while the last run still goes on, so your code has to bear that.

### Say when

| Field | What it is |
| --- | --- |
| `time` | A time of the day, as `HH:MM` |
| `time_zone` | Where it is that time, such as `Pacific/Auckland`, or `UTC`. Needed with `time` |
| `days` | Days of the week, such as `[monday, thursday]`. Every day if you say nothing |
| `days_of_month` | Numbers from 1 to 28, such as `[1, 15]`, or `[last]`. Not with `days` |
| `every` | In place of all these: `15 minutes`, `6 hours`. It has to divide an hour or a day, and counts from midnight UTC |
| `enabled` | `false` to start nothing. It can differ: `{ default: true, dev: false }` |

**When summer time starts, the clocks skip an hour, and AWS does not run what is due in it.** So `rdk apply` refuses such a time, and names the
nearest that work. In Auckland that is anything from 02:00 to 02:59 that can fall on such a Sunday. A time that comes twice when summer time ends runs once.

To stop a schedule at once, disable it in the EventBridge Scheduler console. The next deployment switches it on again, so set `enabled: false` as well.

### Start a function directly

`rdk/refresh-prices.yaml` starts the function `prices` four times an hour:

```yaml
kind: schedule
name: refresh-prices
description: Gets the latest prices
every: 15 minutes
connections:
  prices: [{}]
```

That function has no `input` or `output`. Each schedule has a method, in a file that rdk makes once, and that is then yours. This is
`refresh_prices_schedule.go`:

```go
package prices

import (
	"context"
	"log/slog"

	"github.com/acme/notes/rdk-managed/schedule"
)

func (h *Handler) RefreshPrices(ctx context.Context, run schedule.Run) error {
	slog.InfoContext(ctx, "refreshing the prices", "due", run.DueAt)
	return nil // get them here
}
```

- **After an error AWS tries twice more,** one and then two minutes later. Then that run is lost, and the function's alarm goes off. `rdk apply` warns
  of this. If each run counts, connect the schedule to a queue, and the queue to the function.
- **A function can have several schedules,** each with its own method, but not a schedule and a queue, an API or live updates. If the function has a
  queue already, send to that.
- **It has no `limits`,** as nobody calls it whose things they could be about.

### When AWS cannot start it

The schedule's alarm goes off at the first failure. If the reason can pass, such as a limit, AWS keeps trying for 24 hours. If the schedule's role may not
start it, as after a change by hand, AWS loses that run at once. The next deployment gives the role its permission again. The alarm costs US$0.10 a month in each environment. AWS charges nothing for
the first 14 million starts in a month. **Nothing tells you of a schedule that AWS never tried to run.**

## Run a job in steps

A step function runs a job in steps: one after the other, in parallel, or after a wait of up to a year. AWS Step Functions keeps its place, so nothing of yours
has to run in between. `rdk/close-account.yaml` closes an account a week after its owner asked, if the owner still says yes:

```yaml
kind: stepfunction
name: close-account
description: Erases an account after a week of grace
steps: workflows/close-account.yaml
connections:
  ask-owner: [{}]
  erase-files: [{ retry_policy: gentle }]
```

The steps are in a file of yours, `workflows/close-account.yaml`, in AWS's own [Amazon States
Language](https://docs.aws.amazon.com/step-functions/latest/dg/concepts-amazon-states-language.html):

```yaml
StartAt: Grace
States:
  Grace:
    Type: Wait
    Seconds: 604800 # a week
    Next: AskOwner
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: ask-owner
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 1209600 # two weeks to answer
    Assign: { account: "{% $states.context.Execution.Input.account %}" }
    Next: Decide
  Decide:
    Type: Choice
    Choices:
      - Condition: "{% $states.input.yes %}"
        Next: EraseFiles
    Default: Kept
  EraseFiles:
    Type: Task
    x-rdk-function: erase-files
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    Arguments: { account: "{% $account %}" }
    End: true
  Kept:
    Type: Succeed
```

- **`x-rdk-function` is the function that a step calls,** and `x-rdk-input` and `x-rdk-output` are your Go types for what it gets and gives, or you name [schemas](#say-where-a-schema-is-used). The definition
  connects to each such function. rdk fills in the rest for AWS, and never changes your file.
- **`Arguments` is what the function gets,** and without it that is the step's whole input. `Output` can change what the next step gets, with
  `$states.result.Payload` for what the function gave.
- **Expressions are in [JSONata](https://docs.aws.amazon.com/step-functions/latest/dg/transforming-data.html),** between `{%` and `%}`. A file in the older language says `QueryLanguage: JSONPath` at its
  top. Its steps that call functions still have to be in JSONata, so each says `QueryLanguage: JSONata`. That counts for the step alone: a step inside a `Map` or `Parallel` has the language of the file, or its own.
- **`rdk apply` checks the file,** and names the line of a mistake. AWS checks it again in the plan. **Neither knows what is wrong inside an expression,** so a wrong one
  fails the job when it runs.
- **A step can also use a table, a queue and other things [without a function](#use-a-table-or-a-queue-in-a-step).**
- **`type: express`** is for jobs of up to 5 minutes that come often. They keep no history and cannot wait for an answer, and AWS charges for their time in place of their
  steps. A change of the type replaces the step function, so first stop the jobs that still run, as when you delete one.

### Write what a step does

Each step has a method with its name, in a file that rdk makes once, and that is then yours. This is `erase_files_step.go`:

```go
package erasefiles

import (
	"context"
	"log/slog"
)

func (h *Handler) EraseFiles(ctx context.Context, input EraseJob) (Erased, error) {
	slog.InfoContext(ctx, "erasing the files", "account", input.Account)
	return Erased{}, nil // erase them here
}
```

And this is `erase_job_type.go`:

```go
package erasefiles

type EraseJob struct {
	Account string `json:"account"`
}
```

- **It must be safe to do twice.** A step can fail after it did its work, and is then tried again.
- **Pass IDs, not content.** AWS keeps what each step of a standard job got and gave for 90 days, and the text of its errors. It also sends what the job got and gave to the account's default
  event bus. rdk cannot turn that off. What a step gets or gives can be 256 KiB at most.
- **One function can do several steps,** and steps of several step functions. It has no `input` or `output` in its definition, and no `limits`, and serves no queue, schedule or API.
- **A running job keeps the steps that it started with,** and calls the newest code of its functions. So before you remove or rename a step, keep its method until the old jobs
  are over. `rdk apply` warns of such a method.

A project with a step function that a function starts or answers needs one more Go module, which `rdk apply` names.

### Use a table or a queue in a step

A step can use something that the definition connects to without a function, which saves the function's code. This step keeps a note in a table that the owner said no, if `Decide` has `Default: Remember`:

```yaml
  Remember:
    Type: Task
    x-rdk-connection: answers
    Resource: arn:aws:states:::dynamodb:putItem
    Arguments:
      Item: { id: { S: "{% $account %}" }, kept: { BOOL: true } }
    Next: Kept
```

The definition connects to it as a function would, with `answers: [{ profile: read-write }]`, and the role gets what a function's would. `x-rdk-connection` names the connection, `Resource` says what to do, and
`Arguments` is what AWS asks for that. rdk fills in which table it is.

| Kind | `Resource`, after `arn:aws:states:::` | rdk fills in |
| --- | --- | --- |
| `dynamodb-table` | `dynamodb:getItem`, `putItem`, `updateItem` and `deleteItem`, and `aws-sdk:dynamodb:query` | `TableName` |
| `s3-bucket` | `aws-sdk:s3:getObject` and `aws-sdk:s3:putObject` | `Bucket`, and `IfNoneMatch` where the profile is `add-only`. If other profiles let the step replace files in some folders, and an expression makes the `Key`, you write `IfNoneMatch: "*"` yourself |
| `queue` | `sqs:sendMessage`, also with `.waitForTaskToken` | `QueueUrl` |
| `vector-bucket` | `aws-sdk:s3vectors:queryVectors`, `getVectors`, `listVectors`, `putVectors` and `deleteVectors` | `VectorBucketName` |
| `ai-model`, in the project's own Region | `bedrock:invokeModel` and `aws-sdk:bedrockruntime:converse` | `ModelId` |
| `http-api` | `apigateway:invoke` | `ApiEndpoint` and `AuthType` |
| `stepfunction` | `states:startExecution`, also with `.waitForTaskToken` | `StateMachineArn` |
| `terraform` | Whatever the profile lets it do | Nothing. Write `${outputs.<name>}` for a value of the profile's |

- **What the step gets back is AWS's own answer,** with the names that AWS uses. `Output` can change it. A file comes as a text, also when it is JSON: `$parse($states.result.Body)` reads that.
- **The step is tried again** as under [When a step fails](#when-a-step-fails), but not after an error that would be the same each time, such as a condition of `putItem` that is not met. S3 has one name, `S3.S3Exception`, for "there is a file with that name" and for "busy", so with `add-only` such a step fails only after some tries, in a minute or two. To go on at once, give the step a `Retry` of its own and a `Catch` for that name. Its connection takes no `retry_policy`. Write a `Retry` in the step for other waits.
- **It must be safe to do twice here too.** A second try can put a message in the queue again, or start a second job.
- **A step that waits for an answer** sends the token itself, as `{% $states.context.Task.Token %}` in the message, and has an `x-rdk-output`. A function answers it in the [same way](#wait-for-an-answer).
- **A step never reads a secret,** as AWS would keep it in the job's history. That includes calls to other web addresses (`http:invoke`), whose login is in one. Call a function for these.
- **Anything that is not in the table is for a function,** such as deleting a file or listing them.

### Use something that rdk does not manage

A step without `x-rdk-connection` can use whatever else is in the account. You write what AWS has to allow for it, in `extra_permissions`, as in `rdk/night-report.yaml`:

```yaml
kind: stepfunction
name: night-report
description: Tells the other team that the night's work is done
steps: workflows/night-report.yaml
extra_permissions:
  - Effect: Allow
    Action: sns:Publish
    Resource: "arn:${partition}:sns:${region}:${account}:reports"
    without_tags: Another team's topic
```

And the step, the only one in `workflows/night-report.yaml`:

```yaml
  Tell:
    Type: Task
    Resource: arn:aws:states:::sns:publish
    Arguments:
      TopicArn: "arn:${partition}:sns:${region}:${account}:reports"
      Message: "The work of ${project} is done in ${environment}"
    End: true
```

- **An administrator approves these statements,** by running `bootstrap.sh` again. Until then a deployment stops before it changes anything. The approval shows the definition's `description`, so say what the job is for.
- **rdk holds each statement to things with the tags of this project and environment,** unless `without_tags` says why they cannot have them. The whole project has room for about 1,000 characters of them.
- **`${account}`, `${region}`, `${partition}`, `${environment}`, `${project}` and `${prefix}`** work in the statements and in the `Arguments` of such a step.
- **To call a function outside rdk,** use `arn:aws:states:::lambda:invoke` with its `FunctionName`.

**Such a step can wait for the end of what it starts,** with a `Resource` that ends in `.sync`, or in `.sync:2` for another step function. AWS then needs more than the right to start it. For another step function that is:

| Action | Resource |
| --- | --- |
| `states:StartExecution` | The step function |
| `states:DescribeExecution`, `states:StopExecution` | Its jobs, `…:execution:<name>:*` |
| `events:PutTargets`, `events:PutRule`, `events:DescribeRule` | AWS's own rule, `…:rule/StepFunctionsGetEventsForStepFunctionsExecutionRule` |

For other services, AWS's page on each has [the list](https://docs.aws.amazon.com/step-functions/latest/dg/integrate-optimized.html).

- **The whole account shares that rule,** in each Region: every step function there that waits in this way uses it. So a role that may change it could stop the others from hearing that a job ended.
- **Rights over `iam` are refused,** as they are everywhere in rdk. So a step cannot start what needs `iam:PassRole`, such as a task of ECS. Something that has that right has to start it.
- **A step with an `x-rdk-connection` cannot wait in this way.** For a step function of the project's, use `.waitForTaskToken`, give the job the token in its `Input`, and let a function answer at its end.

### Start a job

- **A function** connects with `close-account: [{ profile: start }]`, and rdk makes a Go package for it, `rdk-managed/step-functions/close-account`. `NewStarter(cfg)`
  gives it `Start`, and `StartOnce`, which takes a name for the job: AWS does not start a second one with that name until 90 days after the first is over. For
  the type `express` there is `Run` in place of `StartOnce`, which waits for the result.
- **A [schedule](#run-something-at-set-times)** connects to it with a `message`, which is what the first step gets.
- **An [event](#use-events-in-a-step-function)** starts one if the step function connects to an event bus.
- **An API or a queue** starts one through its function.

**A schedule or an event can start a job twice,** in rare cases, so the steps have to bear that.

### Let something outside the project start a job

A rule of EventBridge's or an IAM role that rdk does not manage starts a job with a role that rdk makes for it. `close-account.yaml` then has this too:

```yaml
starters:
  - rule: { default: shop/account-closed-test, prod: shop/account-closed }
  - role: "arn:aws:iam::${account}:role/billing"
```

- **A `rule`** is one in the same account and Region, by its name. If it is not on the account's default bus, the bus and a slash come first. The rule's owner sets rdk's role on its target.
- **A `role`** is the whole ARN of one IAM role, which can be in another account. It switches to rdk's role to start a job. It has to be there before you deploy. For the type `express` it can also wait for the result.
- **Each can differ by type of environment,** and `${account}`, `${region}` and `${partition}` are those of the environment.
- **Each gets a role of its own,** which can start jobs of this step function and do nothing else, and which only that one rule or role can use. `rdk-managed/README.md` lists the roles for each environment, and says what
  the other owner has to do.
- **No administrator has to approve a starter.** Nobody but the reviewer of the pull request sees it before it works, so look at each as you would at a key that you hand out.
- **rdk does not know what they send.** That includes its [classification](#classify-your-data), and whether it is what your first step expects.

### Wait for an answer

A step whose `Resource` ends in `.waitForTaskToken` calls its function, and then the job waits, for free. The function gets a token as well, as in
`AskOwner(ctx, input, token)`, and passes it on, such as in a link in an email. The function that gets the answer has the profile `answer`, as in `rdk/take-answer.yaml`:

```yaml
kind: lambda
name: take-answer
description: Takes the owner's answer from the link
input: { type: Reply }
output: { type: Taken }
connections:
  close-account: [{ profile: answer }]
```

Here `Reply` has the fields `Token` and `Yes`, and `Taken` has `TooLate`. It sends the answer to the job with rdk's package. This is its `handler.go`:

```go
package takeanswer

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/config"

	closeaccount "github.com/acme/notes/rdk-managed/step-functions/close-account"
	"github.com/acme/notes/rdk-managed/stepfunction"
)

type Handler struct{ answers *closeaccount.Answers }

func New(ctx context.Context) (*Handler, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return &Handler{closeaccount.NewAnswers(cfg)}, nil
}

func (h *Handler) Handle(ctx context.Context, in Reply) (Taken, error) {
	err := h.answers.AnswerAskOwner(ctx, in.Token, closeaccount.Answer{Yes: in.Yes})
	if errors.Is(err, stepfunction.ErrNotWaiting) {
		return Taken{TooLate: true}, nil
	}
	return Taken{}, err
}
```

The answer's type is the step's `x-rdk-output`. As it is no single function's, it is in `handlers/close-account/`, here in `answer_type.go`:

```go
package closeaccount

type Answer struct {
	Yes bool `json:"yes"`
}
```

- **Such a step needs `TimeoutSeconds`,** or it could wait for a year. If the time runs out the step fails, and is not tried again. A `Catch` for `States.Timeout` can lead to another step.
- **Whoever has the token can answer,** so treat it as a secret. It shows as `(a token)` if you log it by mistake.
- **AWS cannot limit the profile `answer` to one step function.** A function with it can answer any step in the account whose token it has.
- **`Fail` makes the step fail,** and it is then tried again like after any error, with a new token. Give a no as an answer, as here. `StillWorking` is for a step with `HeartbeatSeconds`.

### When a step fails

It is tried again. After the last try the job fails, and [an alarm](#know-when-something-goes-wrong) goes off.

| What went wrong | Standard | Express |
| --- | --- | --- |
| Lambda was briefly unavailable, or had too many calls | 6 more tries, from 2 seconds | 3 more tries, from 1 second |
| Any other error | 4 more tries, after 1, 4, 16 and 60 minutes | 3 more tries, after 1, 2 and 4 seconds |
| Nobody answered in time | No more tries | It cannot wait for answers |

A policy of yours can change the second row, as in `rdk/jobs.yaml`. A connection asks for it with `retry_policy: gentle`, as above:

```yaml
kind: policy/stepfunction
name: jobs
description: How jobs try again
retries:
  gentle:
    first_wait_seconds: { default: 300 }
    times_longer: { default: 2 }
    longest_wait_seconds: { default: 3600 }
    more_tries: { default: 8, dev: 1 }
```

- **A step's own `Retry` in the file replaces all of this,** and a `Catch` says which step comes next after the last try. If every step that calls a function has its own, a `retry_policy` for it does nothing, and rdk warns of that (`steps-retry-unused`).
- **To carry on a failed job** from the step that failed, an administrator chooses **Redrive** in the Step Functions console, within 14 days. The job uses the steps as they were when
  it started. This is for the type `standard` only.
- **An express job has no history.** Its log group has the errors, without what the step got or gave.

### Delete a step function

As for a queue, this takes two steps: set `deletion_protection: false` in the definition and deploy, then remove the definition and deploy again. **First stop the jobs that
still run,** in the Step Functions console. AWS deletes a step function only when its last job has ended, and a job that waits can take long: the deployment gives up after 5 minutes. Then stop
the jobs, and deploy again. A new name takes the same two steps.

### What step functions cost

In Sydney, 1,000 steps of the type standard cost US$0.025, and the first 4,000 in a month are free. Each try counts as a step, and waiting is free. The alarm costs US$0.20 a month for each step function and environment.

## Tell open pages what changed

An open web page can hear at once that something happened, without asking again and again. `rdk/live.yaml` makes an address of AWS
AppSync Events, which pages connect to and functions send to:

```yaml
kind: live-updates
name: live
description: Tells open pages which notes changed
user_pool: people
scope: api
function: may-listen
channels:
  notes:
    description: Notes that changed, of one person
    values: [person]
    message: { type: NotesChanged }
```

And `rdk/may-listen.yaml` is the function that decides who may listen:

```yaml
kind: lambda
name: may-listen
description: Decides who may hear of whose notes
```

- **A listener needs a login token** of a [`user-pool`](#let-people-log-in) in the same project, with the one `scope` that you name.
- **`values` says whose updates a channel has,** in one to three names. Here each person has a channel of their own.
- **One definition makes one address,** so a page needs one connection for all its channels.
- **The function has no `input` or `output`,** and nothing else can call it: no API, no queue, no schedule and no other `live-updates`.
- **The name in AWS,** `<project>-<environment>-<name>`, can have 50 characters, and `rdk apply` refuses a longer one.

### Decide who may listen

Each channel has a method, in a file that rdk makes once, and that is then yours. Until you write it, it refuses everyone. In
`handlers/may-listen/`, this is `notes_channel.go`:

```go
package maylisten

import (
	"context"

	"github.com/acme/notes/rdk-managed/channels/may-listen"
	"github.com/acme/notes/rdk-managed/live"
)

func (h *Handler) Notes(ctx context.Context, l live.Listener[channels.NotesChannel]) (live.Answer, error) {
	if l.Channel.Person == l.Login.Subject {
		return live.Allow, nil
	}
	return live.Refuse, nil
}
```

- **`l.Login` is who asks,** with the same fields as [in an API](#let-people-in-with-a-login-token). AWS and rdk have checked the token, which your
  code never gets.
- **`l.Channel` is what they ask for.** They chose it, so compare it with what is theirs.
- **An error refuses too,** and so does a crash or a timeout. Each sets off the function's alarm. The log has the text of your error, so
  leave the person and the channel out of it.
- **With [`limits`](#let-each-caller-reach-only-what-is-theirs),** the method has one more argument, and a value can come from the token, or
  [from the caller's own rows](#let-each-caller-reach-only-their-own-rows).

### Send a message

You write what a message has, or name [a schema](#say-where-a-schema-is-used) for it. In `handlers/live/`, this is `notes_changed_type.go`:

```go
package live

type NotesChanged struct {
	IDs []string `json:"ids"`
}
```

A function that has `live: [{ profile: send }]` under `connections` can send. rdk writes a client for it, in the package
`rdk-managed/live-updates/live`:

- In `New`, `live.NewFromConfig(cfg)` makes it, of the same `cfg` as AWS's own clients.
- Then `client.SendNotes(ctx, person, live.NotesChanged{IDs: ids})` sends to everyone who listens to that person's channel.
- **It tries up to three times, for about two seconds.** An error means that the message may not have arrived. Mostly it is best to log that
  and go on.
- **A message can be lost, come twice, or come out of order.** So a page also has to catch up by itself, such as when it connects again.
- **A value has 1 to 50 letters, digits and dashes.** Anything else is refused before it is sent.
- **A function with `limits` can send to every channel of the definition,** whoever its caller is. AWS cannot narrow that to one channel. So no
  limit names `live`, and your code must give the right value. Make the client there of the `cfg` that a limit gives, for one call.

### Listen in a page

`profile: address` under `connections` gives a function the address and nothing more, to pass on to a page. Both profiles give three
variables: `LIVE_URL` is where a page connects, `LIVE_HOST` is the name that its token is for, and `LIVE_CHANNELS` is how each
channel begins. A page listens to that, then `/notes/`, and then the person. `kind: published-addresses` can publish the same three. AWS
describes [the messages of the WebSocket](https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-websocket-protocol.html).
rdk writes no code for the page.

A page sends its access token when it connects, and again for each channel. An ID token can connect, but hears nothing. Nobody can listen
with a `*`, or send with a login token.

To start listening takes about half a second, and 3 to 4 seconds if the function that decides was idle and has to start, at the default
memory. If that is too slow, give the function more memory.

### Losing access

**Your method runs once, when a page starts to listen.** Someone who loses access, logs out, or whose token expires keeps getting
messages for as long as the connection stays open. AWS ends it after 24 hours at most. So:

- **Send only what does little harm if someone sees it late,** such as IDs, and never content. The page gets the content from your API, which
  checks again.
- **When someone loses access, change the value in the channel's name,** and send to the new one from then on.
- **Close the connection when the person logs out.** That is for the code of the page to do.

Keep an eye on Terraform of your own, too. AWS lets a project that knows the ID of another project's API add a namespace to it, but not
change or read what is there.

### What live updates cost

AWS charges for use, with nothing fixed. A million operations cost US$1, and a million minutes of connection US$0.08. An operation is a
connection, a request to listen, a check, or a message in or out. A page that is open all month costs less than US$0.01.

## Keep events on a bus

An event bus takes events from tables and step functions, gives them to the queues and step functions that ask for them, and keeps each one for some days, so that it can be sent again. `rdk/events.yaml` makes one, a Custom Event
Bus of Amazon EventBridge:

```yaml
kind: event-bus
name: events
description: What happens in the shop
```

Tables [send events to it](#send-events-from-a-table), and queues [get them](#get-events-in-a-queue). A [step function](#use-events-in-a-step-function) can do both. The bus lists none of them.

- **It keeps each event for 14 days,** if no policy says otherwise.
- **The name in AWS** is `<project>-<environment>-<name>`. A new name makes a new bus, without the events of the old one.
- **AWS allows 5 buses in an account and Region.** Each environment uses one for each `event-bus`, and a sixth fails in the deployment. AWS raises the
  limit on request.
- **An idle bus costs nothing.**
- **A Terraform module of your own can take its `arn` and `name`**, as `{ ref: events.arn }` under `inputs`.

A policy can change how long, by type of environment, as in `rdk/buses.yaml`:

```yaml
kind: policy/event-bus
name: buses
description: How long events are kept, and how long rdk tries
retention:
  two-weeks:
    days: { default: 14 }
  short:
    days: { default: 1 }
retries:
  patient:
    keep_trying_minutes: { default: 1440 }
defaults:
  retention: { default: two-weeks, dev: short }
  retry: { default: patient }
```

- **`days`** is 1 to 365. A bus can ask for its own with `retention_policy: short`. With fewer days, AWS deletes the events that are older.
- **`keep_trying_minutes`** is 1 to 1,440, which is a day. It is for the way from a [table](#send-events-from-a-table) to the bus, and
  for the way from the bus to a [queue](#get-events-in-a-queue) or a [step function](#use-events-in-a-step-function).

### Send events from a table

A table that connects to a bus sends it an event when a row changes. This is `rdk/orders.yaml`:

```yaml
kind: dynamodb-table
name: orders
description: Orders and their items
connections:
  events:
    - event: order-needs-review
      on: [changed]
      filter: # pick out the changes that could matter
        new:
          discountCode: [{ exists: true }]
          delivery:
            country: [NZ]
          tags: [{ has_item: express }]
      refine: # narrow them down with closer tests
        changed: [orderTotal]
        new:
          orderTotal: [{ above: 100 }]
          delivery:
            notes: [{ contains_text: Fragile }]
      reshape: # write the event
        orderId: ${new.orderId}
        country: ${new.delivery.country}
        total:
          now: ${new.orderTotal}
          was: ${old.orderTotal}
```

When the total of such an order goes from 80 to 250, the bus gets this, and nothing else of the row:

```json
{ "country": "NZ", "orderId": "1001", "total": { "now": 250, "was": 80 } }
```

| Setting | Default | What it is |
| --- | --- | --- |
| `event` | Required | The event's name. Only one entry on a bus can use it |
| `on` | `[added]` | Any of `added`, `changed`, `removed` and `expired` |
| `filter` | Every row | Simple tests. AWS does them, and what they drop costs nothing |
| `refine` | No more tests | Closer tests, on the changes that `filter` lets through. A small function of rdk's, the relay, does them |
| `reshape` | Required | What the event looks like |
| `schemas` | None | The [schema](#describe-data-once-with-a-schema) of the event, in a list |
| `retry_policy` | The default policy's | How long to keep trying to reach the bus |
| `alarm_policy` | The default policy's | When the [alarms](#know-when-something-goes-wrong) go off. All the events of a table share one |

There are two copies of a row. `new` is after the change, and `old` is before it. A row that is `added` has only `new`, and one that is `removed` or `expired`
has only `old`. These are the tests, on any field, also one inside another:

| Test | `filter` | `refine` |
| --- | --- | --- |
| A plain value, `starts_with`, `ends_with` or `not` | Yes | Yes |
| `has_item`: a list or set has this item | Yes | Yes |
| `exists` | For text, numbers and true or false | For anything |
| `changed`: any one of these fields changed | No | Yes |
| `above`, `at_least`, `below`, `at_most` | No | Yes |
| `contains_text` | No | Yes |
| `matches`, with a `*` anywhere, such as `A#*#LOG` | No | Yes |

- **Every field must pass, and any one item in a field's list is enough.** So `country: [NZ, AU]` is for either. A range is one item: `{ above: 10, below: 20 }`.
- **`not` is for a field that is there, with a value of the same type.** `status: [{ not: closed }]` leaves out a row without a `status`.
- **Give each event a `filter` if you can.** Without one the relay runs for every change of that sort, and `rdk apply` warns of it.
- **A reference is the whole value,** and keeps its type. Any other value is fixed, such as `source: shop`. There are no calculations.
- **A field that the row doesn't have is left out.** The relay's log says which event and field, and never what is in a row.
- **An event can arrive twice, and events can arrive in any order.** Each has the same ID each time.
- **`expired` can come late,** as AWS can take days to delete a row whose time is over.
- **An event is at most 1,000,000 bytes.** A larger one is not sent. A note of where it was goes to the queue of unsent events, with an alarm.
- **Rows that are there already give no events** until something changes them. A changed filter takes a minute or so to hold.

rdk makes the relay, its two queues and its alarms with the table, and turns on the table's stream. That does not replace the table. `go run rdk-managed/build/*.go`
builds the relay, and the pipeline does so by itself. A project with no Go code of its own needs no `go.mod` for it.

### When an event can't be sent

If the bus does not take an event, it waits in the queue `<table>-waiting`. The relay tries again after 1, 5, 15 and 60 minutes, and then each hour. After
`keep_trying_minutes` it goes to `<table>-unsent`, which keeps it for 14 days, and an alarm goes off. Once the cause is gone, `rdk-managed/README.md` has the
command that sends them again.

- **The relay must not stand still for a day.** AWS keeps a change in the table's stream for 24 hours, and one that the relay has not read by then gives no event.
  The alarm goes off after 15 minutes.
- **Before you take a table's last event away,** see that both queues are empty. They go with it, and so do the changes that the relay has not read yet.

It costs about US$0.75 a month for each table that sends, mostly for the alarms. A million events of 1 KB cost about US$0.30 for the bus, and a few cents to US$0.20
for the relay.

### Get events in a queue

A queue connects to the same bus, and names the events that it wants. Its connection to its [function](#give-a-function-work-that-can-wait) is beside that one, as it is without events.
This is `rdk/reviews.yaml`:

```yaml
kind: queue
name: reviews
description: Orders that a person should look at
connections:
  events: # where the messages come from
    - events: [order-needs-review]
      filter: # which events this queue gets
        total:
          now: [{ above: 200 }]
  review: # the function that handles them
    - message: { type: OrderToReview }
```

The connection to a bus has these settings:

| Setting | Default | What it is |
| --- | --- | --- |
| `events` | Required | The names of the events that it wants. A table or a step function has to send each of them to the bus |
| `filter` | All of them | Tests on the fields of the event, as `reshape` wrote it, so without `new` or `old`. AWS does them |
| `retry_policy` | The default policy's | How long AWS keeps trying to put an event in the queue |
| `alarm_policy` | The default policy's | When the [alarms](#know-when-something-goes-wrong) go off. All of a queue's entries for buses share one |

**The connection to the function has a `retry_policy` and an `alarm_policy` too,** and they are others: how often a message that failed is tried again, and when too many fail.
Those are entries of a `policy/queue`, and the ones here are of a `policy/event-bus`. `rdk apply` refuses a setting that is in the wrong connection.

The tests are a plain value, `starts_with`, `ends_with`, `not`, `exists`, `has_item`, `above`, `at_least`, `below` and `at_most`. As for a table, every field must
pass, and any one item in a field's list is enough. A field inside another is written the same way, as `total` is above.

- **`rdk apply` refuses** an event that nothing sends, a field that the event does not have, a test that can never pass, such as `above` on a fixed text, and
  a filter that is over 4,096 bytes for AWS.
- **One filter is for all the events of its entry,** so each of them needs all its fields. Give an event with other fields an entry of its own. An event can be in only
  one entry of a queue, and a queue can have 10 entries. Add a new entry at the end: AWS sees the others as changed when their places change.
- **A list in the event passes if any item does,** also for a plain value. If two fields are tested inside the items of a list, one item has to pass both.
- **`not` passes a value of any other type too,** and needs the field to be there. `exists` does not see an empty list, or a field that only has others in it.
- **AWS compares numbers up to 9,007,199,254,740,992.** A larger number, or one with more than about 16 digits, passes no number test. Test it in the
  table's `refine`, which compares all digits. Send an ID as a text.
- **A queue gets events from the time that it connects,** and not older ones. With a new table, bus and queue, the table sends its first event only once the queue is ready.
- **A filter can change 24 times in 24 hours,** which is AWS's limit.

The function gets the message as from any queue, and `m.Body` is your type with the event's fields. In `handlers/review/`, this is `order_to_review_type.go`:

```go
package review

type OrderToReview struct {
	OrderID string `json:"orderId"`
	Country string `json:"country"`
	Total   struct {
		Now float64 `json:"now"`
		Was float64 `json:"was"`
	} `json:"total"`
}
```

Four more values say where the message came from, as here in `reviews_queue.go`:

```go
package review

import (
	"context"
	"log/slog"

	"github.com/acme/notes/rdk-managed/queue"
)

func (h *Handler) Reviews(ctx context.Context, m queue.Message[OrderToReview]) error {
	slog.InfoContext(ctx, "to review", "event", m.Event, "change", m.Change, "id", m.EventID, "happened", m.HappenedAt)
	return nil
}
```

| Value | What it is |
| --- | --- |
| `m.Event` | The event's name, for a queue that takes several |
| `m.Change` | `added`, `changed`, `removed` or `expired`, and `sent` for an event that a step function sent |
| `m.EventID` | The same each time that this event arrives, so that your code can spot a repeat. `m.ID` is not |
| `m.HappenedAt` | When the row changed, or the step began that sent the event |

All four are empty in a message that was sent to the queue in another way, such as by a function. rdk does not compare your type with the event's `reshape`, so
change them together. A queue without a function can connect too, and then only holds the events.

**If an event can't reach the queue,** AWS tries for `keep_trying_minutes`. Then a record of it goes to the queue `<queue>-undelivered`, for 14 days, and an alarm goes
off. The record has the event's ID and not what is in it. The event itself is still on the bus, and `rdk-managed/README.md` has the commands that send it again. A
second alarm goes off if AWS cannot write the record. If your function fails on a message, that is as for [any queue](#when-a-message-fails).

It costs US$0.20 a month for the two alarms, and US$0.10 more for each entry after the first.

**When you run Terraform yourself:** AWS makes and deletes one subscriber of a bus at a time. For a change that takes one away and makes or changes another, run
`terraform apply -parallelism=1`. The pipeline does so by itself.

### Use events in a step function

An event can start a job, and a step can send one. Both are connections to the bus. `rdk/check-order.yaml` starts a job for each event that the table above sends, and says when the check is done:

```yaml
kind: stepfunction
name: check-order
description: Checks an order that changed
steps: workflows/check-order.yaml
connections:
  events:
    - events: [order-needs-review] # starts a job
      filter: { country: [NZ] }
    - event: order-checked # the steps send this one
```

**An entry with `events` starts jobs.** It has the settings of a [queue's](#get-events-in-a-queue), with the same filters and limits. There is one job for each event, and its input is this:

```json
{ "event": "order-needs-review", "change": "changed", "id": "…", "time": "2027-01-01T00:00:00Z", "data": { "orderId": "…", "country": "NZ" } }
```

`data` is what is in the event. The rest is what a queue's function has as `m.Event`, `m.Change`, `m.EventID` and `m.HappenedAt`.

**An entry with `event` is for one that the steps send.** No other entry for the bus can send an event of that name, of this definition or another. What listens gets it as it gets one of a table's. This is `workflows/check-order.yaml`:

```yaml
StartAt: SayDone
States:
  SayDone:
    Type: Task
    x-rdk-connection: events
    x-rdk-event: order-checked
    Resource: arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents
    Arguments:
      orderId: "{% $states.input.data.orderId %}"
    End: true
```

- **Write only what is in the event.** rdk fills in the bus, the event's name, and the time and ID beside it. `x-rdk-event` can be left out if the definition has one such entry for the bus. The step has to be in JSONata.
- **The step fails if the bus does not take the event,** and is tried again like any other. AWS itself calls that a success, so rdk adds a test to the step's `Output`. A `Catch` or `Retry` of your own sees it as `States.QueryEvaluationError`.
- **The ID is the same for each try of a step,** so what listens can spot a repeat. AWS doesn't promise that for a redrive. rdk makes it from the job, the step, when the step began and the step's input. So in a `Map` whose items can be the same, give each one its number, or two events can have one ID: `ItemSelector: { number: "{% $states.context.Map.Item.Index %}", item: "{% $states.context.Map.Item.Value %}" }`.
- **An event can start two jobs,** in rare cases, and events come in any order. Both jobs get the same `id`. If a second one would do harm, let the first step write the `id` to a table with the condition `attribute_not_exists`, and end the job if that fails.
- **`rdk apply` cannot compare a filter with the fields of an event that a step sends,** as expressions make them.
- **Two step functions can start each other.** Nothing stops them if they never end, so give the events a condition that does.

**An event of more than about 256 KiB can't start a job,** as that is the most that AWS lets a job begin with. Its record says only `REACTIVE_THROTTLING`, and not that it was too large. A queue can get it.

**If an event can't start a job,** it is as for a queue: AWS tries for `keep_trying_minutes`, a record goes to `<step function>-undelivered`, and an alarm goes off. A job that started and then failed is not tried again by the bus.
Its own alarm goes off. An entry with `events` costs what it costs for a queue, and each event that a step sends counts as a step and an event.

### Let other projects listen

Only your own project can listen to your bus, as far as rdk makes things. To let others have some of its events, say so on the bus, as here in `events.yaml`:

```yaml
subscribe_permissions:
  - events: [order-needs-review]
    granted_to_roles:
      - tags: # a project that uses rdk
          rdk:project: [reviews]
          rdk:environment: ["${environment}"]
      - path: [/other-app/] # one that does not
        name: ["other-app-${environment}-*"]
```

This gives the right to subscribe, in the same AWS account and Region. Nothing is sent to anyone until their own project makes a subscriber, which is AWS's name for what takes events from a bus. rdk can't yet make one for a bus of another project.

- **The role is the one that makes the subscriber,** such as the other project's deploy role. AWS checks it then, and not for each event. Your own project needs no entry.
- **A role has to fit everything in one entry of `granted_to_roles`.** Any one entry is enough, and so is any one item of a list. Each entry needs `tags`, `path` or `name`.
- **A `*` works in `path` and `name`, and also stands for a `/`.** IAM can only compare a role's path and name as one text. So `app-prod-*` also fits a role called `other` at the path `/app-prod-team/`. If others can make roles at paths of their own choice in the account, use `tags`, or a name without `*`.
- **`${environment}` is the bus's environment.** A list can also differ by type of environment, such as `name: { default: [app-test], prod: [app-prod] }`.
- **Every deploy role that rdk makes has the tags `rdk:project` and `rdk:environment`.** With only `rdk:environment`, you let in every rdk project of that environment.
- **Each event has to be one that a table or a step function of this project sends to the bus.**

With `subscribe_permissions`, rdk also does this:

- **A policy on the bus refuses every other role from outside,** and a filter that names no event, or one that the role may not have. The roles that AWS IAM Identity Center makes for administrators are let through, and
  `rdk-managed/README.md` says what another administrator does to send events again.
- **The bus's ARN is published** for other projects, by default at `/published/<environment>/<project>/<bus>/arn` in Parameter Store. So no address in a `published-addresses` can have the bus's name.
- **`rdk-managed/events/<bus>.json` has each shared event,** with the names of its fields and its data classification, for the people who write the other project. If the event names a schema in `schemas`, that is there too, as standard JSON Schema 2020-12, with its descriptions: in `$defs`, under its name, with what it refers to. One of [another repository](#use-the-schemas-of-another-repository) has its source's name in front, as in `mailer-index-job`. The schemas of other events stay out, and the file doesn't say who may listen.
- **The bus gets the tag `rdk:shared`.** Without it, no deploy role of rdk's in another project can subscribe to the bus.

`rdk-managed/README.md` has an example in Terraform of a listener that doesn't use rdk.

**An entry that is the same in every environment** would let one role listen to both test and production. `rdk apply` warns of it. To refuse it, or to say nothing, write `findings: { role_in_every_environment: error }`, or `ignore`, in a `policy/event-bus`.

**If your project has data classifications,** each event has that of the bus. An entry can state another with `data_classification` and `classification_reason`, and a lower one also needs `classification_lowered_from`, as on a connection.

**Nobody is cut off by a change here.** If you take out an event or a role, whoever listens already goes on getting events until their subscriber is deleted or its filter changes. You aren't told who listens, and no alarm goes off when you
rename an event that someone uses. The file in `rdk-managed/events` shows such a change in the pull request.

**To stop sharing the bus, take out `subscribe_permissions`.** The policy, the tag and the published ARN go, so no deploy role of another project can subscribe any more. Those who listen already get their events as before. Their deploy roles can still
delete their subscribers, also if the bus has an encryption key. Ask them to before you delete the bus, as AWS refuses that while someone listens. A role that doesn't come from rdk is then held only by its own permissions, as the bus has no policy any more.

**AWS can refuse a change of the policy,** such as if another deployment changes the same bus at that moment. (We haven't seen that in AWS: in our test every change went well, while another role made and deleted subscribers.) The deployment then fails, and the old policy stays in force. Run the job again: the pipeline sees that AWS has another policy than your definition
asks for, and changes it. Terraform by itself doesn't see that.

### Delete an event bus

The deploy role can delete a bus only when its definition allows it:

1. Set `deletion_protection: false` in the definition, and deploy.
2. Remove the definition, and deploy again. All the events that it keeps go with it.

Without the first step the deployment fails, and the bus stays. A new name for a bus takes the same two steps. The plan in the pull request warns of each.

## Describe data once, with a schema

What goes from one thing to another can have a description in one place: a schema, in a file of its own in `schemas/`. rdk makes a Go type from it, which both sides use, and `rdk apply` checks that they name the same one.
You don't need schemas: a Go type of your own, as in `message: { type: IndexJob }`, works as well.

**rdk does not check messages against their schema.** A limit such as `maxLength`, `minimum` or `pattern` only tells people what to expect. Nothing stops a message that breaks it, and nothing refuses one that lacks a required field, whether it
is in a queue, in a step or in live updates. (For [the calls of an API](#give-functions-an-api), rdk does check each request, also against the schemas in `schemas/` that the API's document uses.) So let your code check what it can't trust.

This is `schemas/order-to-review.yaml`:

```yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: An order that a person should look at
type: object
required: [type, orderId]
properties:
  type:
    const: order-needs-review
  orderId:
    type: string
  note: { type: string } # optional
  delivery: # optional too
    $ref: address.yaml
```

And this is `schemas/address.yaml`, which other schemas can use as well:

```yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: Where something is delivered
type: object
required: [country]
properties:
  country: { type: string }
  city: { type: string }
```

- **The format is JSON Schema 2020-12,** in YAML or JSON. rdk takes what it takes in the document of an API, and refuses the rest with a hint. `$schema` is optional, and lets your editor help.
- **The file's name is the schema's name,** in small letters, digits and dashes. Each needs a `description`.
- **`$ref` names another file in `schemas/`,** or a place in the same file, such as `#/$defs/line`. `$id` is refused, as it changes what a `$ref` means.
- **Everything in `schemas/` is a schema.** rdk warns of other files and of directories there, and passes over them.

### Say where a schema is used

| Where | What you write |
| --- | --- |
| A queue's connection to its function | `schemas: [index-job]`, in place of `message` |
| A connection of a function, or of Terraform of your own, that sends to a queue | `schemas: [index-job]` |
| A schedule's connection to a queue | `schemas: [daily-sweep]`, beside `message` |
| An event of a table | `schemas: [order-to-review]`, beside `reshape` |
| A channel of live updates | `message: { schema: changes }` |
| A function that only Terraform of your own calls | `input: { schema: note }` and `output: { schema: answer }` |
| The document of an API | [`$ref: ../schemas/address.yaml`](#use-a-schema-in-an-apis-document), wherever a schema can be |
| A step of a step function | `x-rdk-input-schema: erase-job` and `x-rdk-output-schema: erased`, in place of `x-rdk-input` and `x-rdk-output` |

On a connection it is always a list. A schedule's and a table's event have exactly one. All but an API's document can also name [a schema of another repository](#use-the-schemas-of-another-repository), such as `warehouse/parcel-sent`.

- **What sends has to name a schema that the queue's function takes.** Otherwise `rdk apply` names both. This also holds for an event that reaches the queue over a bus, where the queue's connection to the bus doesn't name the schema again.
- **If only one side names a schema, nothing is compared.** Nothing warns you, unless [a policy asks for it](#find-what-has-no-schema).
- **What `rdk apply` can't see, it can't compare:** what the code of a function sends with AWS's own library, what Terraform of your own sends, and what comes from another project or account.

`rdk apply` also compares the data that a definition itself has:

| Data | What is compared |
| --- | --- |
| The `message` of a schedule | All of it, limits too, with a made-up time in place of `${due_at}` |
| The `reshape` of a table's event | The names of the fields, the required ones, and every value that is written out |

**For a value from a row, such as `${new.orderId}`, rdk knows neither its type nor whether the row has it.** So an event can still lack a required field, or have a number where the schema has a text.

### Say which data is in a schema

If your project [classifies its data](#classify-your-data), a schema can say which of the classifications it has, with `x-rdk-data-classification`. So can each field. Both are optional. This is `schemas/contact.yaml`:

```yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: A person who wrote to us
x-rdk-data-classification: protected
type: object
required: [id, address]
properties:
  id: { type: string, x-rdk-data-classification: internal }
  address: { type: string }
```

In Go they are struct tags, so your code can read them:

```go
type Contact struct {
	_       struct{} `data_classification:"protected"`
	Id      string   `json:"id" data_classification:"internal"`
	Address string   `json:"address" data_classification:"protected"`
}
```

- **The field `_` has the classification of the whole.** It holds nothing, takes no room, and is not in the JSON.
- **A field that says nothing has that of what it is in,** or of the schema that it uses, and its tag says so.
- **Nothing in a schema can be stricter than the schema.** If the schema is `internal`, a field can't be `protected`. If only fields have a classification, the whole has none.
- **`rdk apply` compares both with what the connection carries.** What a schema or a field has must be the same or [be able to become it](#classify-your-data). So a `protected` field can't go to an `internal` queue. This is the finding `not_allowed`.
- **A reason on the connection doesn't excuse it.** The connection then says that the data was removed, and the schema says that it is still there. Use another schema, without those fields.
- **The connection still says its own.** rdk doesn't work it out from the schema, and doesn't look at the data.
- **It works in an API's document too,** in the schemas of requests and answers, and the types have the same tags. rdk takes it out of [the document that others read](#let-others-read-the-document), as it does with what a call says. The copy that the code check `openapi` reads keeps it.
- **A schema that isn't an object,** such as a list, has no struct. The comment of its type says it, and so does the tag of each field that uses it.
- **Write the names of the fields in your Go code,** as in `schemas.Contact{Id: id}`. `schemas.Contact{id, address}` doesn't compile in another package once the schema has a classification. `go vet` refuses it in any case.

### Find what has no schema

By itself, rdk says nothing where no schema is named. A policy can make that a `warning` or an `error`, for the whole project, for one kind, and for one definition, which needs a reason. The narrowest of them counts. In `our-schemas.yaml`:

```yaml
kind: policy/schemas
name: our-schemas
description: Every message has a schema
findings:
  no_schema: error
findings_by_kind:
  stepfunction: { no_schema: warning }
exceptions:
  - resource: importer
    finding: no_schema
    level: ignore
    reason: Another system decides what its files look like
```

- **It is about every place in [the table](#say-where-a-schema-is-used) but an API's document.** Each side of a connection counts by itself, in the definition where the schema would be. If the other side names one, `rdk apply` says which.
- **A type of AWS's doesn't count,** such as `input: { aws: S3Event }`.
- **rdk can't name what it doesn't see,** such as what a step sends to a queue or a bus.
- **An exception that isn't needed any more is an error,** so none is left behind.
- **[Shared policies](#share-policies-between-repositories) can have these levels too,** but no exceptions. For the same scope, your own comes before a shared one.
- **The generated README, `rdk explain our-schemas` and `rdk audit` show what holds.** The audit lists each level and exception that is less strict than the rest of the project, or than a shared policy.

### Use its type in Go

`order-to-review` becomes `schemas.OrderToReview`, in the package `rdk-managed/schemas`:

```go
func (h *Handler) Reviews(ctx context.Context, m queue.Message[schemas.OrderToReview]) error
```

- **An optional field is a pointer,** and `nil` means that it isn't there. From Go 1.26, `new("Nelson")` makes one. An optional list is `nil` by itself. An optional field that can also be `null` has the type `schemas.Optional`. A schema that a connection, an input or an output names can't itself be `null` as a whole.
- **Each `rdk apply` writes the types again,** so don't edit them. After a change to a schema, code that no longer fits it doesn't compile.
- **To move from a type of your own,** name the schema in the definition, and change the type in your handler yourself. Then delete the old one.

Each schema has a function too, which takes the struct and fills in its fixed values, those with `const`:

```go
order, err := schemas.NewOrderToReview(schemas.OrderToReview{
	OrderId:  id,
	Delivery: &schemas.Address{Country: "NZ"},
})
```

- **rdk's own code calls it** when a function [sends to a queue](#send-to-a-queue-from-a-function) or to live updates, and for the result of a step. Call it yourself in a test, and before you send with AWS's own library.
- **It returns an error if a fixed value has another value already.** It changes a copy, and adds no optional object that isn't there. It checks nothing else.
- **A `const` that is `false` or 0 can't be told from one that is not set.** So `false` in a field that is always `true` becomes `true`, with no error. Use a text if that matters.
- **A `default` is not filled in,** except in a request to an API.

**In a schedule's `message` and a table's `reshape`, rdk fills in the required fixed values too.** So the event above needs only `orderId`, and has `type` all the same. You can write `type` there yourself, if it is the same.

### Send to a queue from a function

If a function's connection to a queue names schemas, rdk makes a client with a method for each. This is `rdk/importer.yaml`, whose function sends to the queue `reviews`:

```yaml
kind: lambda
name: importer
description: Reads orders from a file
input: { type: File }
output: { type: Done }
connections:
  reviews: [{ profile: send, schemas: [order-to-review] }]
```

Make the client once, in `New`:

```go
package importer

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/acme/notes/rdk-managed/lambda/importer/send/reviews"
	"github.com/acme/notes/rdk-managed/schemas"
)

type Handler struct{ reviews *reviews.Client }

func New(ctx context.Context) (*Handler, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	client, err := reviews.NewFromConfig(cfg)
	return &Handler{client}, err
}

func (h *Handler) Handle(ctx context.Context, in File) (Done, error) {
	return Done{}, h.reviews.SendOrderToReview(ctx, schemas.OrderToReview{OrderId: "o-1"})
}
```

- **The message goes as the queue's function expects it:** as JSON, with the fixed values, here `type`. Another value in such a field is an error, and nothing is sent. Nothing else is checked.
- **An error means that the message may not have arrived.** It has nothing of the message in it. AWS's library tries again by itself, and a message can arrive twice.
- **Each function has clients of its own,** one for each queue, with only the schemas that its connection names.
- **In a function with [`limits`](#let-each-caller-reach-only-what-is-theirs),** make the client with `reviews.New()`, which takes no `cfg`. It sends with the function's own credentials, as no limit can reach a queue. So AWS doesn't hold what it sends to one caller: take care that the message is about the right one.
- **The client sends one message at a time,** with no attributes and no wait of its own. The queue's [`delay_policy`](#make-messages-wait-first) holds for it as for any other. rdk has no FIFO queues.
- **Without `schemas`, there is no client.** The queue's address is in `REVIEWS_QUEUE_URL` in any case, so you can also send with AWS's own library.
- **If Go can't have the queue's name for a package,** such as `go` or `internal`, the package is in `send/go_queue`, and its name is `goqueue`.

### Several schemas on one queue

A queue's connection to its function can name several schemas. The function then has a method for each. This queue `work` gives its function the methods `WorkIndexJob` and `WorkRemoveJob`:

```yaml
connections:
  indexer:
    - schemas: [index-job, remove-job]
```

- **The schemas need a field that all of them require, with a different `const` in each,** such as `type`. It can be a text, a whole number, or `true` and `false`. rdk finds it by itself, and `rdk apply` refuses schemas that have none.
- **A message that is of none of them fails,** as one that isn't JSON does. It is tried again, and then set aside.
- **With one schema, the method has the queue's name only.** So a second schema gives the first one's method another name. `rdk apply` makes the new files, and you move your code there.

### Use a schema in an API's document

An API can take and give the same things as your queues. In its OpenAPI document, name the file of the schema, as a path from that document. This is a part of `api/openapi.yaml`:

```yaml
components:
  schemas:
    Customer:
      type: object
      description: Someone who orders
      required: [name]
      properties:
        name: { type: string }
        home: { $ref: ../schemas/address.yaml }
```

The Go type of `home` is then `schemas.Address`, the one that a queue has. So a method can pass on what it got, without copying it field by field.

- **It works wherever a schema can be,** in OpenAPI 3.0 and 3.1. The schema's own file stays JSON Schema 2020-12, and can name others. Only whole files of this repository's `schemas/` can be named.
- **Requests are checked against it,** and a `default` in it is filled in. The field is a pointer all the same, as for a queue, and never `nil` in a request.
- **For an answer, fill in the fixed values with `New`,** as for a message. An answer that does not fit is logged, and still sent.
- **[The document that others read](#let-others-read-the-document) has a copy of the schema,** under the name of its Go type: `components.schemas.Address`. `rdk apply` refuses a document that has something else with that name. For OpenAPI 3.0, the copy is written in the words of 3.0.
- **You can give it a name of your own,** with `Home: { $ref: ../schemas/address.yaml }` in `components.schemas`. In Go, `Home` is then another name for `schemas.Address`.
- **The code check `openapi` looks at the schema too,** by the same rules as for the rest of the document. So it needs examples, and in a request limits and `additionalProperties: false`. The check names the schema's file and line. It reads a copy that `rdk apply` makes, so after a change run `rdk apply` first. It tells you if you forgot.
- **One thing is refused:** a field with a `default` in an object with `maxProperties`, as the default could be one field too many.

### Use the schemas of another repository

If a repository on github.com sends you something, or gets something from you, use its schemas in place of a copy by hand. They are in its own `schemas/`. You need a definition for it, here `rdk/warehouse.yaml`:

```yaml
kind: external-schemas
name: warehouse
description: What the warehouse tells us
repository: https://github.com/acme/warehouse
version: v1.2.0
```

1. **Run `rdk fetch`.** It writes copies of the schemas to `rdk-fetched/warehouse/`, with a record of what they are copies of.
2. **Name a schema with the name of the definition first,** wherever [the table](#say-where-a-schema-is-used) lets you name one, but for an API's document. This is a part of a queue:

   ```yaml
   connections:
     parcels:
       - schemas: [warehouse/parcel-sent, parcel-lost]
   ```

3. **Run `rdk apply`,** which makes the Go types from the copies, and never uses the network.
4. Commit all of it.

The types are in a package of their own, `rdk-managed/schemas/warehouse`. Its name is `warehouseschemas`, so the type is `warehouseschemas.ParcelSent`. The names of methods have the source in them: for the queue `tracking`, `TrackingWarehouseParcelSent`.

To take a new version, change `version` and do the same again. `rdk fetch` lists each rule in a schema that was added, changed or removed, such as `properties.weight.type`. It doesn't list a new description, title or example. Code that no longer fits doesn't compile.

- **The other repository needs no setting for this,** only a tag of the form `v1.2.0`. It doesn't have to use rdk, if its files in `schemas/` follow [the same rules](#describe-data-once-with-a-schema). Other files and directories there are passed over. If one schema is wrong, `rdk fetch` writes nothing.
- **A tag should never move.** A schema that changes so that older messages no longer fit should get a new major version. rdk does not check that.
- **Its schemas can name each other with `$ref`,** and nothing else. Yours can't name one of them with `$ref`, and neither can an API's document.
- **If a schema there says [which data it has](#say-which-data-is-in-a-schema), and your project has classifications,** the names have to be yours too. Otherwise `rdk apply` stops. In a project without classifications they change nothing but the tags in Go.
- **Do not edit the copies.** `rdk apply` stops if one was changed, or if `version` was changed without `rdk fetch`.
- **The pipeline looks at the source as it does for [shared policies](#share-policies-between-repositories).** On a pull request it fails if the copies are not what the tag has. Each week it opens an issue if there is a newer version. For a private repository it only warns that it cannot look.
- **The copies are committed,** so in a public repository everyone can read them.

## Let people log in

`rdk/people.yaml` makes a user pool of Amazon Cognito's, with the apps that people log in to:

```yaml
kind: user-pool
name: people
description: Everyone who can use the notes
scopes:
  api: Read and change your own notes
clients:
  cli:
    description: The command
    return_to: [http://localhost:8765/callback]
    log_out_to: [http://localhost:8765/done]
  web:
    description: The web app
    return_to:
      default: [https://test.example.com/callback]
      prod: [https://notes.example.com/callback]
    log_out_to:
      default: [https://test.example.com/]
      prod: [https://notes.example.com/]
```

- **People log in on Cognito's own pages**, with their email address and a passkey, or a password and a code from an
  authenticator app. Only an administrator can add someone. No definition can change this.
- **`scopes` says what a token can be for.** In a token the name has the project's in front, such as `notes/api`. An app
  can ask for all of them, or only for those in its own `scopes`. A call of an API
  [asks for one](#let-people-in-with-a-login-token).
- **`return_to` and `log_out_to` are where the pages may send people.** Each is one list, or a list for each type of
  environment. An address starts with `https://`, or is on the person's own computer, such as `http://localhost:8765/callback`.
- **No app that people use has a secret.** The app logs in with a code and PKCE. The tests after a deployment can have
  [a login of their own](#let-the-tests-log-in).
- **An access token is good for 15 minutes.** A refresh token works once, and gives the app the next one.
- **Rename nothing once people have passkeys.** A passkey belongs to the login address. Without
  [a name of your own](#log-in-at-a-name-of-your-own), that has the names of the
  project, the environment and the pool: `https://notes-prod-people.auth.<region>.amazoncognito.com`. With another name,
  every passkey is useless.
  - **A new name for the pool** is stopped by the pipeline while the pool has deletion protection.
  - **A new name for the project** is refused by `rdk apply`.
  - **A new name for an environment is not stopped.** The new environment starts empty, with a new pool that has no
    people in it. The old environment stays in AWS with its pool, and nothing manages it.

Every pool has that address, also beside a name of its own. Cognito refuses `aws`, `amazon` and `cognito` anywhere in it, and it has at most 63 characters before `.auth`.
All customers of AWS in a Region share these addresses, so the deployment fails if somebody else has yours.

### Log in at a name of your own

People can log in at `login.example.com` in place of Cognito's address. A zone holds the domain. This is `rdk/public.yaml`:

```yaml
kind: dns-zone
name: public
description: Where our names live
```

The pool asks it for a name, in `rdk/people.yaml`:

```yaml
connections:
  public: [{ name: login }]
```

The deployment file says what the zone is in each environment. A new `dns-zone` needs an entry in every one:

```yaml
environments:
  dev:
    region: ap-southeast-2
    dns_zones:
      public: { type: none }
  test:
    region: ap-southeast-2
    dns_zones:
      public: { type: route53, domain: test.example.com }
  prod:
    region: ap-southeast-2
    dns_zones:
      public:
        type: by-role
        domain: example.com
        read_role: arn:aws:iam::111122223333:role/dns-read
        write_role: arn:aws:iam::111122223333:role/dns-write
```

| Type | What it is | What it needs |
| --- | --- | --- |
| `route53` | A public zone of Route 53 in the environment's own account | `domain`. `zone_id` too, if the account has several zones of that name |
| `managed` | A public zone of Route 53 that [`bootstrap.sh` makes](#let-rdk-make-the-zone) in the environment's own account | `domain`, which is the zone's name |
| `by-role` | A zone of Route 53 that is reached through two roles, usually in another account | `domain`, `read_role` and `write_role`. `zone_id` too, if you made the roles yourself |
| `none` | No domain. AWS's own address stays, and `rdk apply` says so each time | Nothing |

- **The full name** is the name, a dot, and the domain: here `login.test.example.com` and `login.example.com`. For one that
  does not fit, add `names: { login: signin.example.com }` to the zone's entry.
- **rdk makes the certificate, the record that proves it, and the address record.** It never changes or deletes the zone, and makes one only for the type `managed`.
- **The name above needs an address record first.** Cognito refuses `login.example.com` until `example.com` has an A record. If
  [a site of the project](#give-the-site-a-name-of-your-own) has that name, from the same `dns-zone`, the deployment makes its record first. Otherwise add one yourself.
- **Choose the name before people have passkeys.** A passkey made at one address does not work at another. Cognito's address goes
  on working beside the new name, for passwords.
- **A record that exists already is never taken over.** The deployment stops. Find out whose it is, as another project may use it, and
  choose another name if so.
- **The plan uses the `read_role`, and a deployment the `write_role`,** so they cannot be the same role. Terraform asks for a session with
  the write role that can change only this environment's names.
- **A name can be used once,** in all environments together. One name can be inside another: production can have `example.com`, and development
  `dev.example.com`, in one zone or in two.
- **To change or remove a name,** change the files and run `rdk apply`. An administrator then runs `bootstrap.sh`, and `dns-roles.sh` too for
  `by-role`, which let the pipeline use the new name, and the old one while it has a record. Deploy, and run them
  again to drop the old name. While the pool has deletion protection the pipeline stops such a change, as people's passkeys go with the name.
- **To remove a zone,** first remove the connections to it, and deploy. Then remove its definition, and its entries in the deployment
  file. The other order fails, as Terraform needs the zone to delete the records in it. The type can become `none` only after the connections are gone too.

### Let rdk make the zone

If an environment's domain has no zone yet, let `bootstrap.sh` make it in that environment's account. In the environment's
`dns_zones`, write `public: { type: managed, domain: test.example.com }`.

1. **An administrator runs `bootstrap.sh`.** It shows the zone, asks, makes it, and prints four name servers.
2. **Someone connects it.** Whoever has the zone of `example.com` adds an NS record there for `test.example.com`, with those servers. If you registered the
   domain itself, set its name servers at the registrar. rdk can't do this step. It usually takes minutes, and can take 48 hours.
3. **Deploy.** Until the zone is connected, a plan warns, and a deployment that would make a certificate stops before it changes anything. `bootstrap.sh` prints
   the servers again each time.

- **Look first for what is in use.** Once the zone is connected, the internet no longer finds records at or below `test.example.com` in the zone above, such as those for email.
- **It costs US$0.50 a month,** and nothing if it is deleted within 12 hours. The whole month is charged at once.
- **Environments share it** if they are in one account and have the same `domain`. Give the names that would be the same full names of their own, with `names`.
- **For a domain inside it, use `route53`:** `{ type: route53, domain: dev.test.example.com }` finds the zone of `test.example.com`, and needs no other NS record.
- **rdk never takes over a zone.** If there is one of that name that it didn't make, `bootstrap.sh` stops. Find out whose it is. To use it on purpose, also from another project, write `route53`.
- **rdk never deletes a zone.** It stays if you take away the definition, choose another domain, or delete its CloudFormation stack. `bootstrap.sh` lists the ones that
  this project no longer uses. Before a person deletes one, the NS record above it has to go, or somebody else may be able to take over the name.
- **Its tags** are `rdk:project` and `rdk:zone-stack`, the stack that made it. It has no `rdk:environment`, as several can share it. `bootstrap.sh` puts these two right if somebody changed them,
  and leaves your own tags alone.

### What each app has to do

**Log out of Cognito's page as soon as the app has its tokens.** The app opens the pool's logout address in the same
browser. The page for adding a passkey reuses a login in the browser. Whoever uses that browser next could add a passkey
of their own, and get in later from anywhere. rdk cannot do this for the app.

The first login is always with the password that the administrator gave. The person then sets up an authenticator app,
and Cognito offers to save a passkey. To add another one later, they log in, the app opens the pool's page for it, and
then logs them out of the page.

A module of yours can have the pool's `issuer`, `login_url`, `client_ids`, `scopes`, `logout_addresses` and
`passkey_addresses`, as it has the outputs of anything else. None of them is secret.

### Give a function what an app needs

A function can tell an app how to log people in, so that nobody copies addresses and IDs into the app. It connects to the pool,
and names the apps. This is `rdk/clients.yaml`, for the function that answers
[the open call of an API](#open-a-route-on-purpose):

```yaml
kind: lambda
name: clients
description: Tells an app how to connect
connections:
  people: [{ apps: [web, cli] }]
```

The function gets these variables, with the values of the environment that it is in:

| Variable | What it is |
| --- | --- |
| `PEOPLE_ISSUER` | Who the pool's tokens are from |
| `PEOPLE_LOGIN_URL` | The address of the login pages, with no slash after it. It is the pool's [own name](#log-in-at-a-name-of-your-own) if it has one |
| `PEOPLE_WEB_CLIENT_ID`, `PEOPLE_CLI_CLIENT_ID` | The ID of each app that you named |
| `PEOPLE_WEB_SCOPES`, `PEOPLE_CLI_SCOPES` | The scopes that the app can ask for, as it sends them at a login: `openid notes/api` |

- **None of this is secret,** and the function may do nothing in the pool: it cannot see people, or change anything.
- **The names begin with the pool's.** A dash in the name of a pool or an app is an underscore.
- **They count towards the 4 KB** that Lambda allows for all variables of a function.
- **A function cannot have a test login.** Only [the tests after a deployment](#let-the-tests-log-in) can, and [those in a browser](#log-in-to-the-site).
- **A module of yours can connect in the same way,** and gets the values in `var.people`, such as `var.people.web_client_id`.

### How long a login lasts

Someone stays logged in for 30 days. That counts from the login, and using the app does not extend it. A policy can give another number by
type of environment, as in `rdk/logins.yaml`:

```yaml
kind: policy/user-pool
name: logins
description: How long a login lasts
defaults:
  login_days: { default: 7, prod: 30 }
```

A pool can also say `login_days` itself.

### Delete a user pool

Every pool has deletion protection. To delete one with all its users:

1. Set `deletion_protection: false` in its definition, and deploy.
2. Remove the definition, and deploy again.

The plan in the pull request warns of both. If you start with the second step, the pipeline stops before it changes
anything. AWS protects only the pool itself, so without that check the apps and the login address would be gone first, and
nobody could log in. A new name for a pool takes the same two steps. The check also covers an `aws_cognito_user_pool`, and
its login address, in Terraform of your own.

### If there is a second pool

A deployment that fails while it makes a pool can leave one behind that rdk does not know of. The next deployment then
stops, and gives the ID of the other pool. Check in the Cognito console that it has no users, delete it, and deploy again.

## Build a web app

A static web app in TypeScript is one definition, such as `rdk/web.yaml`:

```yaml
kind: typescript
name: web
description: The web app
```

`rdk apply` writes a small app that works, with a test, in `typescript/web/`, once. From then on the directory is yours:

| | |
| --- | --- |
| `index.html`, `src/` | The app. It starts at `src/main.ts`, and tests are `*.test.ts` or `*.test.tsx` anywhere in `src/` |
| `public/` | Files that are published as they are |
| `src/service-worker.ts` | If you add it: it becomes `/service-worker.js`, one file whose name stays |
| `package.json`, `pnpm-lock.yaml` | The app's own packages. Commit both |
| `tsconfig.json` | For your editor. The checks use rdk's own settings |

The pipeline checks, tests and builds the app on every pull request. After a merge it builds the app once, and every environment gets
that one build, which the run keeps as the artifact `rdk-typescript`. Until the definition has a `bucket`, that is all. The
project needs an [environment](#start-a-project), as without one there is no pipeline and none of these commands.

On your own computer:

```sh
rdk-managed/pipeline/typescript.sh add web react react-dom   # packages; also remove and update
rdk-managed/pipeline/typescript.sh add web --dev @types/react
rdk-managed/pipeline/typescript.sh install                   # for your editor: node_modules
rdk-managed/pipeline/typescript.sh format                    # corrects the format
rdk-managed/pipeline/typescript.sh test
rdk-managed/pipeline/typescript.sh build                     # into .rdk/typescript/web/
rdk-managed/pipeline/typescript.sh dev web                   # shows it in your browser
```

You need `jq` and `curl`, but no Node or pnpm. `test`, `build` and `dev` also need a program for containers, and it has to be running: Docker Desktop, Colima or
Podman.

rdk brings Vite, Vitest, TypeScript, the linter and the formatter, with their settings, and an upgrade of rdk raises them. An app cannot
list them itself, or change their settings. React needs no settings: add it, and its types.

### Publish it

Name a bucket at the end of `rdk/web.yaml`. The pipeline then puts the app there in each deployment, straight after Terraform:

```yaml
bucket: site-files
keep_old_files_days: 30 # the default
```

To show it to people, put a [CDN](#show-a-buckets-files-as-a-website) in front of that bucket.

- **The bucket is the app's alone.** The pipeline deletes in time whatever else is there. So `rdk apply` refuses a bucket that two apps
  name, that a function or a module of yours may write to, or whose retention removes files by age. And the first deployment stops if there are already files
  in it: somebody may have put them there on purpose, so find out what they are.
- **`index.html` is uploaded last,** and makes the new version live. If an upload before it fails, visitors keep the version that they had.
- **Files of older versions stay for `keep_old_files_days`** (1 to 365) after a newer version replaced them, as a page that is still open can ask
  for them. A later deployment then deletes them. So nothing is deleted while nobody deploys.
- **To go back to an earlier version,** revert its commit in a pull request (`git revert <commit>`), and merge that. The pipeline builds and publishes the app as it was.
- **Browsers keep what is in `assets/` for a year,** as each of those files has a hash in its name. They ask again for every other file, each time they need it. So `public/assets/` is
  refused, and so is `public/.rdk/`, which is where rdk's own marks are in the bucket. Those marks are empty, but the names of old files can be read there.
- **A file whose ending rdk does not know** is published as one to download, with a warning.
- **If the deployment says that old files could not be marked or deleted,** the new version is live. Deploy again.
- **After an apply by hand,** build the app and publish it, with the AWS login of that environment's account:

  ```sh
  rdk-managed/pipeline/typescript.sh build
  rdk-managed/pipeline/publish.sh dev
  ```

If you take `bucket` out of the definition, the app stays in the bucket as it is.

### Settings that differ between environments

An app is built once, for all environments. What differs, such as the address of its API, is in a JSON file that each deployment downloads and publishes beside
the JavaScript. Say where that file is, and which addresses may be in it, at the end of `rdk/web.yaml`:

```yaml
settings_source:
  default: https://core.dev.example.com/web-settings.json
  prod: https://core.example.com/web-settings.json
settings_allowed_addresses:
  default: [https://core.dev.example.com/v1, https://login.dev.example.com]
  prod: [https://core.example.com/v1, https://login.example.com]
```

Each can also be one value for every [type of environment](#settings-of-its-own). Then write
`typescript/web/settings.sample.json`, with every field that the app needs, and invented values. A new app gets an empty one:

```json
{ "api": "https://api.example.com/v1", "login": { "client_id": "abc123", "scopes": ["openid"] } }
```

In `index.html`, marks are filled in as the app is published:

```html
<meta name="settings" content="{{settings_file}}" />
<meta http-equiv="Content-Security-Policy" content="connect-src 'self' {{settings.api}}" />
```

- **`{{settings_file}}`** becomes the address of the settings, such as `/settings.1a2b3c4d5e6f7a8b.json`. The app reads it from there, and gets the file with `fetch`.
- **`{{settings.api}}`** becomes that value: a text, or a list of texts with spaces between. An address becomes its origin, `https://api.example.com`, as a browser's rule with
  the path `/v1` does not allow `/v1/threads`. Other text may have only letters, digits, `.`, `-` and `_`. `ts-lint` refuses a mark that the sample cannot fill in.
- **The settings are checked before anything is changed,** in a pull request too. They need every field of the sample, with the same type, and an address where the sample has one. Every address
  in them has to be https or wss, and one of `settings_allowed_addresses` or below it. So whoever can change that file cannot send your visitors' data elsewhere by an address.
- **An address without its `https://` is not seen as one.** An app that puts one together from parts of the settings has to check it.
- **The file has to be there before the app is deployed.** The download takes no login, follows no redirect, and gives up at 64 KB or after three tries.
- **What changed** is in the summary of the plan in a pull request, and in the deployment's log. If only the settings change, deploy again to publish them.
- **Everyone can read them,** so never put a secret there.

`typescript.sh dev` shows the app with the sample, and follows its changes.

### See it while you work

`typescript.sh dev web` prints an address, which is `http://localhost:5173/` or the next port that is free. The page follows what you change
in `src/`, `public/`, `index.html` and `settings.sample.json`. Ctrl-C stops it and removes all that it made. Run it again in another terminal for another app.

- **After a change of packages, stop it and start it again.** It says so when it sees one.
- **The service worker is not there.** Use `build` to look at that.
- **A link in `src/` leads nowhere,** as the container has only `src/`, `public/`, `index.html`, `settings.sample.json` and the packages.
- **On a Mac** Vite looks for changes twice a second, since a container there is not always told of them.
- **It passes no calls to an API** so far.

### Packages that turn bad

A package can be taken over, and its next version then steals what it finds. So:

- **The code of packages runs only in a container**, for the tests, for the build and for `dev`. There it has no network, no
  tokens, and nothing of your computer but a copy of the app that it cannot change. Scripts that a package wants to run when it is
  installed never run.
- **Only packages of the npm registry are accepted**, each with its hash. An address, git or a directory is refused.
- **A version has to be 7 days old**, as most bad ones are found before that. If you cannot wait, name the version in the definition, and say why:
  `new_packages: [{ package: react@19.2.9, reason: Fixes a security hole }]`.

This does not protect what the app does in a browser: code that you publish runs there with the rights of your page. That is so with `dev` too: a bad package's page in your browser can send out what you type there, and use
cookies that other programs at `localhost` have set. So log in to it only with accounts for tests. Nor does it protect your
editor, which may run a package's code if you give it extensions for that, such as one for Vitest. A hook of
yours that runs a package runs it outside the container.

### The checks of an app

| Check | What it wants |
| --- | --- |
| `ts-lint` | The format, no mistakes that the linter knows, and correct types. A comment that switches a rule off names the rule, and has a reason after `--` |
| `ts-test` | That the tests pass, and that there is one |
| `ts-vuln` | No package with a known vulnerability. It also runs each week. It sends the names and versions of the packages to osv.dev, which is Google's |

A vulnerability in a package that only the development uses is a warning. To accept another for now, add a line to `.osv-accept`, in the root
of the repository: its id, the last day that you accept it, and the reason.

```text
GHSA-29mw-wpgm-hmr9 2027-01-31 we do not use this part of it
```

A package that is known to be malicious cannot be accepted. If the check finds one, take the computers that have run its code outside
the container as no longer safe.

## Test what was deployed

Tests of the code run before a deployment. These run after it, against the API itself, so they also find what is wrong
between the parts: a permission, a route, a setting. `rdk/smoke.yaml` names the calls that they make:

```yaml
kind: deploy-tests
name: smoke
description: Checks that the API answers after each deployment
connections:
  core: [{ calls: [getThread] }]
```

`rdk apply` writes a file with working tests for each call, once, and then that file is yours. This is the start of
`core_get_thread_call_test.go`, in `deploy-tests/smoke/`, after a check of the answer was added:

```go
package smoke_test

import (
	"testing"

	"github.com/acme/notes/rdk-managed/deploy-tests/smoke"
)

func TestCoreGetThreadAnswers(t *testing.T) {
	reply := smoke.Core(t).GetThread(smoke.CoreGetThreadRequest{Id: "a1"})
	reply.Answered()
	var thread struct{ Subject string }
	if reply.JSON(&thread); thread.Subject == "" {
		t.Error("the thread has no subject")
	}
}
```

- **The pipeline runs them after it has deployed each environment.** If they fail in `dev` or `stage`, production is not deployed. In
  production a failure undoes nothing, and marks the run as failed.
- **They wait for up to two minutes** for new permissions, and for a new [name of an API](#give-an-api-a-name-of-its-own), which AWS's servers do not all know at once.
- **The tests that rdk writes** check two things of each call: a signed request reaches the function and does not make it fail, and AWS refuses
  one that is not signed. A call that is not written yet, and answers 501, passes. For [an open call](#open-a-route-on-purpose) there is one
  test: a request that nobody signed gets an answer.
- **The test of a call that can change something is skipped** until you say what it sends.
- **To keep a test out of production,** or out of any other type of environment, ask for the type:
  `if deploytest.EnvironmentType(t) == deploytest.Prod { t.Skip("this test writes") }`. The package is
  `rdk-managed/deploytest`.
- **They may make the calls that you name and no others,** with a role of their own. For a call that takes a login token they need
  [a login](#let-the-tests-log-in). No other branch, repository or job can use it. With
  [`where`](#who-may-make-which-calls), the tests send the one value that is allowed.
- **Another call gets a file of its own,** and your other files stay as they are. If you no longer name a call, `rdk apply` says which
  file to delete. For no tests of a call, leave only the `package` line in its file.
- **For [an API of another project](#call-another-projects-api)** there is one test more, which compares the API's document with your copy.
- **They have 15 minutes for each environment.** The job fails if there are no tests, or if all of them were skipped, but for
  production, where that is allowed.

They run from your own computer too, against what is deployed now, with your own AWS login:

```sh
rdk-managed/pipeline/deploy-tests.sh dev
```

### Let the tests log in

Tests of a call that takes [a login token](#let-people-in-with-a-login-token) need a login, and no person is there. Give the user pool a
test login, in `rdk/people.yaml`:

```yaml
test_logins:
  tester:
    description: The tests after a deployment
    scopes: [api]                   # all of the pool's if left out
```

Then connect the tests to it, in `rdk/smoke.yaml`:

```yaml
connections:
  core: [{ calls: [getThread, listMyThreads] }]
  people: [{ test_login: tester }]
```

The test that rdk writes for the call then logs in: `smoke.Core(t).LoggedInAs(smoke.PeopleTester(t)).ListMyThreads(…)`. Another one expects a
refusal without a login.

- **It logs in as an app, and not as a person.** The function gets it as any login. `Subject` is always the same, so its data can be told apart.
  `LoggedInAt` is when the token was made, so a call that asks for a recent login lets it in.
- **A run within about two minutes of another can take two minutes longer,** as Cognito needs that long to know the new secret.
- **There is none in production** in the default policy. Tests that log in are skipped there, and the others run. A policy can turn it on,
  as in `rdk/test-logins.yaml`:

  ```yaml
  kind: policy/user-pool
  name: test-logins
  description: Tests log in everywhere
  defaults:
    allow_test_logins: { default: true }
  ```

- **No secret that works is kept.** Each run makes one, gets a token with it, and deletes it. The first one, which Cognito makes with the login, is
  replaced straight after the deployment.
- **After an apply by hand,** run `rdk-managed/pipeline/replace-secrets.sh <environment>`, as the pipeline does.
- **Each token costs less than a US cent.** A run needs one for each test login.
- **On your own computer** your AWS login must also be allowed to add, list and delete the secrets of the pool's apps.

## Test all the time

Much breaks when nothing was deployed: a login expires, a quota fills, or a service that you call goes down. These tests run again and again, in every environment, and you get
[a message](#know-when-something-goes-wrong) when they fail. `rdk/all-day.yaml` names the calls that they make:

```yaml
kind: scheduled-tests
name: all-day
description: Checks all the time that the API answers
connections:
  core: [{ calls: [getThread] }]
```

It can also [open a website](#open-a-site-all-the-time). They are Go tests like [those after a deployment](#test-what-was-deployed), with the same connections, [logins](#let-the-tests-log-in) and package. `rdk apply` writes a file for each call, once, to `scheduled-tests/all-day/`.
What differs:

- **A function in AWS runs them, and not the pipeline.** Their output is in the function's log, for 30 days unless [a policy](#logs-and-traces) says otherwise.
- **Those that call an API of the project also test new code,** [in each step of its rollout](#try-new-code-on-a-few-calls-first). If they fail twice there, the deployment fails and callers keep the old code. That is another function, whose runs the alarm does not count. Its log is kept for as long.
- **They run every 5 minutes in production and every hour elsewhere.** With a test login it is every hour everywhere, as each login costs money.
- **The alarm goes off when two runs in a row fail,** and is over when a run passes. If the tests don't run at all, you get a message that says `INSUFFICIENT_DATA`. It can come long after they stopped: with runs every 5 minutes it took about 40 minutes.
- **In a new environment the alarm waits** until there were as many runs as it takes to go off. So the first run may fail, as when a permission or a route is too new, and sends nothing.
- **A test that writes needs more care here.** rdk writes it switched off, and never runs it in production. If you switch it on, make it clear up after itself, as it runs all the time.
- **Nothing waits for new permissions.** If AWS refuses a request, the test fails at once.
- **A run has two minutes,** or eight with a test login. All tests of a definition share them.
- **If production has no test login,** which is so in the default policy, the tests that need one are skipped there, and `rdk apply` says so.
- **Only files in a directory `testdata`** go with the tests to AWS.

A policy says how often they run and when the alarm goes off, under names that you choose, as in `rdk/tests.yaml`:

```yaml
kind: policy/scheduled-tests
name: tests
description: How often tests run, and when a failure is worth a message
schedules:
  relaxed:
    every: { default: 6 hours, prod: 15 minutes }
    every_with_login: { default: 6 hours, prod: 1 hour }
alarms:
  patient:
    failures_in_a_row: { default: 3 }
```

The definition asks for them with `schedule_policy: relaxed` and `alarm_policy: patient`. The least is 5 minutes, and 15 with a login. All failures that the alarm waits for have to fit in a day.

In Sydney, each definition costs about US$0.30 a month in an environment where it runs every 5 minutes, and a login every hour about US$1.70 more.

### Open a site all the time

A connection to a [`cdn`](#show-a-buckets-files-as-a-website) finds a website that nobody can reach, which the CDN's own alarm cannot see. It can be all that a definition has, as in
`rdk/site-up.yaml`, or be beside APIs and logins:

```yaml
kind: scheduled-tests
name: site-up
description: Checks all the time that everyone can open the web app
connections:
  site: [{}]
```

`rdk apply` writes `site_opens_test.go`, once. It asks for the front page over HTTPS, as anybody can, and wants the status 200 and a web page (`text/html`).

- **It fails on any other status,** such as the 403 of a CDN that may not read its bucket, and on an error page, whatever that shows.
- **It follows no redirect.** It has the address that people use: the CDN's own name in the environments that have one, and the `cloudfront.net` address in the others.
- **It is no browser,** so it does not see whether the app works. [Tests in a browser](#test-the-site-in-a-browser) do, after a deployment.
- **If the site has no front page,** ask for a file that it has: `page := siteup.Site(t).Get("/guide.pdf")`, and check `page.Status`.
- **A file without `Cache-Control: no-cache` stays in the CDN's cache,** for a day if it says nothing. Until then the test can see it while the bucket is closed already, as your visitors do.
- **Every 5 minutes is about 8,600 visits a month.** That is under 1% of the 1 million requests of the Free plan. On `pay-as-you-go` they count towards the 10 million free requests, and cost about US$0.01 after those.
  They show in the dashboard's graph of visits too.

**Publish the site in the first deployment.** The first run comes a moment after the site has its address, and fails, as the pipeline publishes [the app](#publish-it) only after Terraform. In production the alarm waits for a second
failure, 5 minutes later, and elsewhere for an hour. That is enough as a rule, but a new login page with a name of its own takes some minutes and can use it up. If nothing is published by then, you get an alarm, and it is over once the site is there.
To avoid it, add the tests after the site is up.

## Test the site in a browser

These tests open your site in a real browser after each deployment, with [Playwright](https://playwright.dev) and Chromium. So they find what only a
browser shows: an empty page, a script that is not there, an API that the page may not call. `rdk/pages.yaml` names the
[CDN](#show-a-buckets-files-as-a-website) that serves the site:

```yaml
kind: browser-tests
name: pages
description: Checks that the site opens after each deployment
connections:
  site: [{}]
```

`rdk apply` writes a first test, `browser-tests/pages/opens.spec.ts`, once, and then that file is yours. It checks that the page answers, shows
some text and throws no error, and that all its scripts and styles load. For a page made only of pictures, change the test. Add more of your
own, there or in other files whose names end in `.spec.ts`:

```ts
import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";

test("a thread opens", async ({ page, environment, problems }) => {
  test.skip(environment.type === "prod", "there are no invented threads in production");
  await page.goto("/threads/a1");
  await expect(page.getByRole("heading")).toHaveText("Hello");
  expect(await problems()).toEqual([]);
});
```

- **The pipeline runs them beside the [tests of the API](#test-what-was-deployed),** after it has deployed each environment. If they fail in `dev` or `stage`,
  production is not deployed. In production a failure undoes nothing, and marks the run as failed.
- **`rdk.ts` has all that `@playwright/test` has,** and three things more. One is for [logging in](#log-in-to-the-site). `environment` has the `name` and the `type` of the environment. `problems()` waits until
  the page is quiet, and lists what went wrong in it. Playwright comes with rdk, and the tests can use no other package.
- **A test that fails is tried once more.** If it then passes, the log has a warning, and the deployment goes on.
- **They run in a container with no network, and no credentials of AWS or GitHub.** A small relay in another container passes connections to two places only: the site, and the
  `settings_allowed_addresses` of [the app](#settings-that-differ-between-environments) that it serves. The log names every other host that was asked for.
  Only the host and the port count, and not the path, as the relay cannot see that.
- **Only text comes out:** what passed, and what was wrong. There are no pictures and no traces in the pipeline, as anyone can read those of a public repository.
- **The tests of a definition have 10 minutes,** and the job has 30 for each environment. The job fails if there are no tests, or if all of them were skipped, but for
  production, where that is allowed.
- **`ts-lint` checks their format and their types,** and `rdk-managed/pipeline/typescript.sh format browser-tests/pages` corrects the format.

They run from your own computer too, with Docker Desktop, Colima or Podman. The first time, it downloads the browser, which is about 1 GB. Your AWS
login is used only to read the address of the site:

```sh
rdk-managed/pipeline/browser-tests.sh dev --screenshots
```

`--screenshots` keeps a picture of each failure in `.rdk/browser-tests/pages/`, which git ignores.

### Log in to the site

Give the user pool [a test login](#let-the-tests-log-in), and connect the tests to it too, as in `rdk/members.yaml`:

```yaml
kind: browser-tests
name: members
description: Checks what the site shows to someone who logs in
connections:
  site: [{}]
  people: [{ test_login: tester }]
```

`rdk apply` then writes a second test, `browser-tests/members/logs-in.spec.ts`. It is skipped until you have said in it which button to press, and what the page
shows to someone who is logged in. A comment at each place says what to change.

A test that logs in asks for `login`. When the app sends the browser to Cognito's login pages, rdk answers in their place, inside the container, and sends it
straight back. From there on all is real: your app's own code gets the token, and calls the real API with it.

```ts
test("my threads are there", async ({ page, login }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("list", { name: "Threads" })).toBeVisible();
});
```

- **The app has to log in with a code and PKCE** (S256), as Cognito asks of an app without a secret. rdk checks what Cognito would. If it refuses something, the log says what.
- **The access token is that of the test login.** It has its scopes, whatever the app asks for, and belongs to an app and not to a person. The API gets the same `Login` as from
  [the other tests](#let-the-tests-log-in).
- **The ID token is made up by rdk.** It looks like Cognito's, so the usual login libraries take it, but its signature proves nothing. It has no name or email address. An app that checks the signature refuses it, and cannot be tested in this way.
- **These are not tested:** Cognito's own pages, passkeys, and whether the app's `return_to` and `log_out_to` are right. Look at those yourself after a change.
- **A test that asks for `login` is skipped where test logins are off,** as in production by default. The others run.
- **The token is in the container for the tests, and good for 15 minutes.** The AWS login that gets it is not in there. rdk takes the token out of all that comes out of the container. Print it nowhere all the
  same. **A picture of `--screenshots` can show it,** if the page does.
- **Give these tests a login of their own.** Tests that share one wait for each other, for minutes.
- **On your own computer** this needs Go, and an AWS login that may also add, list and delete the secrets of the pool's apps.

### Log in with another project's user pool

The site can be in one repository and its login in another. That project makes a test login for your tests, in
the `rdk/people.yaml` of its pool, and says which projects may use it:

```yaml
test_logins:
  web:
    description: The tests of the web app
    scopes: [api]
    used_by_projects: [acme-web]
```

It also [publishes](#let-another-project-find-an-address) the pool, as in `rdk/who-logs-in.yaml`:

```yaml
kind: published-addresses
name: who-logs-in
description: Where other projects find who logs in
addresses:
  login: { target: people }
```

In your project, `rdk/core-people.yaml` says which pool it is:

```yaml
kind: external-user-pool
name: core-people
description: Where the site's people log in
project: acme-core
address: login
```

The tests connect to it as to a pool of your own, as in `rdk/threads-page.yaml`:

```yaml
kind: browser-tests
name: threads-page
description: Checks what the site shows to someone who logs in there
connections:
  site: [{}]
  core-people: [{ test_login: web }]
```

- **`dev` logs in to `dev` of the other project,** and so on. A definition cannot choose another environment.
- **Deploy the other project first.** If it does not publish the login, your plan stops, with the name that it looked for.
- **If it does not name your project,** and does name another, your plan passes and your tests fail: AWS refuses to give them a token, and the log says so.
- **Where the other project has its test logins off,** as in production by default, the tests that log in are skipped.
- **Your tests can then make a token of any test login of that pool.** AWS cannot limit it to one. Nobody gets into a person's login with it.
- **Have a login for each project.** Tests that share one wait for each other, also across projects.
- **Only `browser-tests` can use it.** The tests of an API cannot yet.

## Use an AI model

`rdk/haiku.yaml` describes one model in Amazon Bedrock, and `rdk/rerank.yaml` another, in a Region of
its own:

```yaml
kind: ai-model
name: haiku
description: Writes short summaries
model: au.anthropic.claude-haiku-4-5-20251001-v1:0
```

```yaml
kind: ai-model
name: rerank
description: Puts search results in order
model: cohere.rerank-v3-5:0
region: us-west-2
```

A function that has `haiku: [{}]` under `connections` can use that model and no other. It gets
`HAIKU_PROFILE_ARN` and `HAIKU_REGION`. Make the client of Bedrock for that Region, and give the ARN as the
model's ID.

- **`model` is the ID of a model, or of one of AWS's cross-Region profiles**, which starts with a
  geography, such as `au` or `global`. With a profile, AWS chooses the Region of each call, and `region` is
  only where the call is made. Bedrock's documentation of each model has its IDs and Regions.
- **rdk does not ask AWS about the model.** If it does not exist, or is not in that Region, the
  deployment fails.
- **Some providers want something from the account first**, such as Anthropic's form about what you use its models
  for. rdk does not check. Without it the deployment works, and calls fail with a 404 that says so.
- **AWS counts the cost by the project's tags**, as for all else that rdk makes.
- **Another `model` or `region` makes a new profile**, and then removes the old one. AWS can refuse calls
  for some seconds, and now and then for some minutes, so let the function try again.
- **A function with `limits` can use its models with the credentials of any limit**, and no limit names them. A
  model is the same for every caller, so do not write in `limits` who may use it: check that in the code.

## Keep a secret

A signing key, or the key of another company's API, belongs in no repository. `rdk/push-key.yaml` describes one, and
[a function](#write-a-function), in `rdk/notify.yaml`, lists it in `connections`:

```yaml
kind: secret
name: push-key
description: Signs the notifications to phones
```

```yaml
kind: lambda
name: notify
description: Sends notifications
input: { type: Notification }
output: { type: Receipt }
connections:
  push-key: [{}]
```

The deployment makes an empty secret in AWS Secrets Manager, in each environment. Then an administrator of the account gives it its
value, on their own computer, in a checkout of the repository:

```sh
rdk-managed/pipeline/secret.sh set test push-key
```

It asks for the value, and does not show it. That is for one line. A value of several lines, or a long one, has to come from a pipe:

```sh
rdk-managed/pipeline/secret.sh set test push-key < key.pem
```

- **rdk never has the value.** It is not in the repository, in Terraform's state or a plan, or in a log of the pipeline. The two deploy roles
  cannot read or replace it.
- **Each environment has a value of its own.** Until it has one, the pipeline warns after every deployment, with the command to run.
- **The script uses the AWS login that is active,** which has to be for the environment's account. It drops the line breaks at the end of a value, and
  keeps all else. A value is text of up to 65,536 bytes, without Windows line breaks. Turn anything else into text first, for example with base64.
- **Only a `lambda` can read a secret,** and only the secrets that it connects to. Tests after a deployment, modules of your own and other
  projects cannot.
- **`secret.sh status test push-key`** says whether there is a value, and since when. No command shows one.
- **A secret costs US$0.40 a month in each environment,** and US$0.05 for each 10,000 reads (Sydney, December 2026). A function that is busy
  all month reads it for about US$0.09.

This is for secrets in Secrets Manager only. Those in SSM Parameter Store are something else, which rdk has no kind for yet.

### Read it in a function

rdk makes a package for each function, with one Go function for each secret. This signs messages, and checks signatures, in
`handlers/notify/signature.go`:

```go
package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"

	"github.com/acme/notes/rdk-managed/lambda/notify/secrets"
	"github.com/acme/notes/rdk-managed/secret"
)

// sign uses the current value.
func sign(ctx context.Context, message []byte) ([]byte, error) {
	key, err := secrets.PushKey(ctx)
	if errors.Is(err, secret.ErrNotSet) {
		return nil, errors.New("nobody has set the key in this environment yet")
	}
	if err != nil {
		return nil, err
	}
	return hash(message, key.Current), nil
}

// signed accepts the current value, and the one before it if there is one.
func signed(ctx context.Context, message, signature []byte) (bool, error) {
	key, err := secrets.PushKey(ctx)
	if err != nil {
		return false, err
	}
	return hmac.Equal(signature, hash(message, key.Current)) ||
		key.Previous != nil && hmac.Equal(signature, hash(message, *key.Previous)), nil
}

func hash(message []byte, key secret.Value) []byte {
	h := hmac.New(sha256.New, []byte(key.Reveal()))
	h.Write(message)
	return h.Sum(nil)
}
```

- **Call it each time you need the value,** and do not keep the value yourself. rdk keeps it in memory for five minutes, and never writes it anywhere.
- **Only `Reveal` gives the text.** A value that is printed by mistake, in a log, an error or JSON, shows as `[secret]`. What you do with the text is
  up to you: do not log it.
- **If Secrets Manager does not answer,** the function goes on with the value it has, for up to an hour, and logs a warning. If AWS says no, or the secret
  is deleted, it stops at the end of the five minutes.
- **With [`limits`](#let-each-caller-reach-only-what-is-theirs)** it works in the same way. A secret is the same for every caller, so check in the code who may
  have something signed.
- **In a test of your own,** `secret.NewValue("anything")` makes a value.

A project with a function that reads a secret needs one more Go module, which `rdk apply` names.

### Replace a secret

`set` asks before it replaces a value. In a pipe, add `--replace`. Then:

1. Functions get the new value as `Current`, and the one before it as `Previous`. Sign with `Current`, and accept both, as above.
2. **For five minutes some copies of a function have the new value and others only the old one.** So if one function signs and another checks, a check
   that fails should be tried again some minutes later.
3. When nothing needs the old value any more, end it: `rdk-managed/pipeline/secret.sh end-previous test push-key`. A copy that is running
   can have it for five minutes more.

An old value has no time limit, and there is only one: another `set` ends it. If the new value is wrong, `rdk-managed/pipeline/secret.sh undo test push-key` makes the
old one current again.

**If a secret has leaked,** the old value has to go at once: first replace it where it is used, such as at the other company, then `set`, and `end-previous`.

### Delete a secret

The deploy role can delete a secret only when its definition allows it:

1. Set `deletion_protection: false` in the definition, and deploy.
2. Remove the definition and its connections, and deploy again.

Without the first step the deployment fails, and the secret stays with its value. A new name for a secret takes the same two steps, and the new one is
empty. The plan in the pull request warns of each.

AWS keeps a deleted secret for 30 days, without cost, and until then nothing else can have its name. So a definition that comes back in that time makes the
deployment fail. First find out why it was deleted, and whether its value is still needed. Then an administrator does one of these, with the secret's name in AWS,
such as `notes-test-push-key`:

- **To have it back with its value,** restore it, and then give it to Terraform again. For that, follow "Deploying by hand" in
  `rdk-managed/README.md` as far as `terraform workspace select`, and then import it:

  ```sh
  aws secretsmanager restore-secret --secret-id <name>
  terraform import "-var-file=environments/$env.tfvars.json" "-var-file=$vars" module.push-key.aws_secretsmanager_secret.this <ARN>
  ```

- **To begin with an empty one,** delete it for good. Nobody can undo that:

  ```sh
  aws secretsmanager delete-secret --secret-id <name> --force-delete-without-recovery
  ```

Then run the deployment again.

## Encrypt with a key of your own

AWS encrypts all that rdk stores, with a key of AWS's that costs nothing. Some rules ask for a key that is yours. Then you decide who may use it, CloudTrail
records its use, and to turn it off closes all the data at once. In `mail-key.yaml`:

```yaml
kind: encryption-key
name: mail-key
description: For everything that holds mail
```

Each store says which key it uses. One key can serve any number of them. In `mail-files.yaml`:

```yaml
kind: s3-bucket
name: mail-files
description: What came with the mail
encryption_key: mail-key
```

[A log](#logs-and-traces) can have one too. Name it under `connections`, as in `save-mail.yaml`:

```yaml
kind: lambda
name: save-mail
description: Keeps what came with the mail
input: { type: Mail }
output: { type: Kept }
connections:
  $logs:
    - encryption_key: mail-key
```

| Kind | What the key encrypts | If the store exists already |
| --- | --- | --- |
| `s3-bucket` | Its files | New files use the key. Old files keep what they have, until you [move them](#move-old-files-to-the-key) |
| `dynamodb-table` | Its rows, its stream and its backups, and the queues of what sends its events | AWS changes it in place. Backups keep what they have |
| `queue` | Its messages, those set aside, and the events that could not be delivered | New messages use the key. Old ones keep what they have, for 14 days at most |
| `event-bus` | The events that it keeps | Events from before stay readable |
| Anything with a log, under `$logs` | The lines of its log | New lines use the key, after five minutes at most. Old lines keep what they have, until they expire |

- **What is connected to a store gets the use of its key with that.** It works only through the store, so a function cannot decrypt anything by itself, and gets no
  more files, rows or messages than before.
- **Your own Terraform can use the key** with `{ ref: mail-key.arn }`, and looks after its own permissions.
- **Another project that sends to a queue with a key** needs an `access` entry for the key too, as it has for the queue.
- **Administrators of the account can use the key,** if their own permissions allow it. A key that shuts them out could shut out everyone.
- **Who reads a log needs the use of its key,** in their own permissions: of each key that the lines were written with. A function that writes to the log doesn't need it. Nothing that rdk makes reads logs, so there is no `old_encryption_keys` for them.
- **Terraform's state and all traces keep a key of AWS's.** X-Ray takes another only for a whole account and Region, which several projects can share. What you search for in CloudWatch Logs Insights is kept for a while too, and has a key of AWS's unless the account has another for that. Secrets, vector buckets, user pools and step functions cannot have a key of yours yet. Nor can the bucket of a web app.

**If the store has a key already, and you change or remove `encryption_key`,** put the old one in `old_encryption_keys` in the same change, such as
`old_encryption_keys: [old-mail-key]`. Otherwise nothing that is connected can read what is from before. With an old key it can only read, and never
write. Remove the entry once nothing needs it: [files](#move-old-files-to-the-key) when they are moved, and messages and events that wait after 14 days. An event bus needs nothing: it can change
its key or lose it in one deployment, and AWS says that its old events stay readable.

AWS replaces the material of a key once a year, and everything stays readable. To change that, write a policy, such as `keys.yaml`:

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

`rotate_every_days` is from 90 to 2560, or `never`. One key can choose another with `rotation_policy`.

### What a key costs

| What | Price |
| --- | --- |
| A key | US$1 a month in each environment |
| The same key after its first rotation | US$2 a month |
| After its second rotation, and from then on | US$3 a month |
| A key that waits to be deleted | Nothing |
| Requests | 20,000 a month free, then US$0.03 for each 10,000 |

These are [AWS's prices](https://aws.amazon.com/kms/pricing/), read on 1 January 2027. A bucket asks for the key far less than once for each file, so CloudTrail does not show each
file either. A queue makes the most requests: about 27,000 a month for one sender and one receiver.

### Turn a key off

An administrator can turn a key off in the KMS console, and on again. All that use it are then closed within about two minutes, and a CDN
answers 400 for a file that it does not have in its cache. A deployment leaves the switch as it is, and the deploy roles cannot touch it.

**While the key of an event bus is off, you cannot plan or deploy a project in which something gets events from that bus.** AWS refuses to show who gets them, and the plan ends with `KMS_KEY_DISABLED`. Turn the key on first.

Once the key is on again, all works within some minutes. DynamoDB can go on saying `INACCESSIBLE_ENCRYPTION_CREDENTIALS` of a table for an hour or more, though it reads and writes.

**Do not leave a key off for long.** After 7 days, AWS archives a table that cannot use its key. An event bus delivers nothing, while its events still expire.

**While a key is off, AWS hides the log lines under it, and gives no error.** A search only finds fewer lines, so a log can look quiet when it isn't. In our test this began about 9 minutes after the key was turned off. What has the log goes on working. New lines are kept, and can be read once the key is on again. We tried that for 11 minutes, and not for days.

### Move old files to the key

A bucket that gets a key, or another one, uses it for new files only. To move the old ones too:

1. Name the new key in `encryption_key`. If the bucket had one before, put that in `old_encryption_keys`. Deploy both together.
2. Let an administrator run the script below. It moves every version of every file, without a copy, and AWS charges for each as for a `PUT`.
3. When it says of no file that it was not moved, remove `old_encryption_keys`, and deploy again.

```sh
bucket=<the bucket's name in AWS>
key=$(aws kms describe-key --key-id alias/notes-test-mail-key --query KeyMetadata.Arn --output text)
aws s3api list-object-versions --bucket "$bucket" --query 'Versions[].[VersionId,Key]' --output text |
  while IFS=$'\t' read -r version file; do
    aws s3api update-object-encryption --bucket "$bucket" --key "$file" --version-id "$version" \
      --object-encryption "{\"SSEKMS\": {\"KMSKeyArn\": \"$key\", \"BucketKeyEnabled\": true}}" || echo "not moved: $file" >&2
  done
```

It needs a version of the AWS CLI from 2026 or later. AWS refuses it for a file that is [locked](#lock-new-files-for-some-days), until the lock ends. For a great many files, let S3 Batch Operations do the same.

It cannot give a file one of AWS's keys again. If you remove `encryption_key`, copy each file onto itself instead, and wait until the old versions are gone. Until then the old key has to stay in `old_encryption_keys`.

### Delete a key

1. Wherever `encryption_key` names it, remove that or name another key, and put this one in `old_encryption_keys`. Deploy. A log has no such list, and only needs the first.
2. [Move the old files](#move-old-files-to-the-key) of its buckets. For a queue, and a table that sends events, wait 14 days. A table's backups need the key for as long as you may restore them. For a log, wait until its old lines have expired, which takes its `keep_days`.
3. Take it out of `old_encryption_keys`, set `deletion_protection: false` in the key's definition, and deploy.
4. Remove the definition, and deploy again.

Without `deletion_protection: false` the deployment fails, and the key stays. The plan in the pull request warns of each. AWS then keeps the key for 30 days. Nobody can use it in that time,
and an administrator can still cancel.

**After that, whatever it encrypted is lost for good, backups too.** rdk cannot see what still uses a key, such as an old file. So look in CloudTrail for uses of it in those 30 days.

## Classify your data

You can say which sort of data each thing handles. rdk then sees to it that nothing is left out, and that data
does not go where it may not be: to the wrong thing, to everyone, or to the wrong part of the world. **The goal is to stop people from leaking data by accident. It is not a
guarantee against a determined bad actor.** rdk believes what your definitions say. It does not look at the
data, or at what your code does with it.

First name your classifications, as you like, in a file such as `our-data.yaml`:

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
    description: IDs and counts that identify nobody
    regions: anywhere
    can_become: [protected]
  protected:
    description: Notes, addresses and logins
    regions: [ap-southeast-2]
    encryption: aws-key
    minimum_tls: "1.2"
    maximum_log_retention_days: 30
    maximum_trace_retention_days: 30
```

- **`regions`** lists the AWS Regions where this data may be stored, processed and sent, or is `anywhere`. Each classification needs it.

- **`can_become`** names the classifications that this data may be upgraded to. Upgrades follow on: here public data can
  become protected, through internal. Nothing here can become less than it is. Of two that
  cannot be compared, such as health and payment data, neither names the other.
- **`may_be_public`** lets everyone have it, with no login.
- **`encryption`** is the least where it is kept: `aws-key`, a key of AWS's, which everything that rdk makes has, or `own-key`,
  [a key of your own](#encrypt-with-a-key-of-your-own), which is stronger.
- **`minimum_tls`** is the oldest version of TLS with which it may go anywhere. Write `"1.2"` or `"1.3"`, with the quotes.
- **`maximum_log_retention_days`** is the longest that logs of what handles it are kept. The `keep_days` of [their policy](#logs-and-traces) may not be more.
- **`maximum_trace_retention_days`** is the same for traces. AWS keeps every trace for 30 days, and nobody can change that. So with less than 30
  here, nothing that handles this data may record any.

An upgrade may not loosen any of these. So what internal data can become may not allow more Regions, weaker encryption, older TLS, or longer logs or traces, or have no such
rule where internal data has one.

Then give one to each thing that handles data. It says what that thing is prepared to handle. In
`diary.yaml`:

```yaml
kind: s3-bucket
name: diary
description: What people write each day
data_classification: protected
```

`rdk apply` refuses a definition that handles data and has no `data_classification`, and a name
that no policy has. Buckets, tables, functions, step functions, queues, APIs, websites and everything else that holds
or passes on data has the field, tests and your own Terraform too. A schedule, an alarm or a zone of
names has none, as it handles no data. `rdk explain our-data` lists what has which.

**What rdk makes in AWS gets the tag `rdk:classification`,** so you can find and count it there. The
role of a function has the function's, and so has its log, unless [`$logs` says otherwise](#say-what-goes-from-one-thing-to-another). What handles no data has `rdk:none`,
such as an alarm, and so does what has no classification. In X-Ray,
you find a function's traces with `annotation.rdk_classification = "protected"`. Four sorts of code are in no
trace that says so: a function that gets a table's events, a step function itself, tests that run all the time, and rdk's own functions for
those events and for the numbers of CDNs. The stage of an API and a
single schedule have no tags, and what takes events from a bus to a queue or a step function has only the project's own. Tag your own Terraform yourself: rdk cannot look into it.

Without a policy of this kind, nothing changes, and rdk says nothing.

### Say what goes from one thing to another

rdk takes it that a connection carries what its sender is prepared to handle. For a read, the sender is what is read. So
a function for protected data may not write to an internal bucket: `rdk apply` refuses that, as `not_allowed`. If what
goes there really is internal, say so on the connection. In `count-words.yaml`:

```yaml
kind: lambda
name: count-words
description: Counts the words of each day
data_classification: protected
input: { type: Day }
output: { type: Counted }
connections:
  diary:
    - profile: read-only
  counts:
    - profile: write-only
      data_classification: internal
      classification_lowered_from: protected
      classification_reason: Only the number of words
```

The other two fields are needed where data is lowered, which means that the sender's cannot become it.
`classification_lowered_from` is the sender's, or a list if both ends send and both are lowered. If somebody gives the sender another
classification later, it no longer matches, and that is an error until somebody looks again. The generated README lists
each of these with its reason.

| What goes there | What rdk says |
| --- | --- |
| Is of the receiver's classification | Nothing |
| Can become it, in a bucket, a table or a vector bucket, which keeps it | A warning, `upgraded` |
| Can become it, anywhere else | Nothing |
| Cannot become it | An error, `not_allowed` |
| One end has no classification, and a policy allows that | An error, `not_allowed`, unless the connection says which data goes there, and why |

- **It covers all that one entry of a connection carries,** both ways if it reads and writes. A folder, some rows or an event
  can have an entry of its own, and so its own classification.
- **What carries only an address, a name or a start needs nothing,** such as a schedule, the `apps` of a user pool or a zone of names.
- **A step function sends to the functions of its steps what the job has, and gets their results.** Who starts a job or answers a step sends to it. An `express` job
  can send its result back, so a connection that starts one counts in both directions.
- **For your own Terraform, both directions count,** as rdk cannot know. The values that it gets with `ref` do not count.
- **A test login of `browser-tests` counts as a read** of every API that takes the logins of that pool, and of its
  `live-updates`, as the page shows what they answer. For the pool of another project, rdk cannot see those, so you always have to say.
- **What says something that is so anyway is an error,** so that none is left behind.

**What a function returns** can be of another classification than all else that it handles. Say so once, with the name `$output`:

```yaml
connections:
  $output:
    - data_classification: internal
      classification_lowered_from: protected
      classification_reason: Names and addresses are removed first
```

It is for the result only, and an error where the result goes nowhere, as from a function that only a schedule starts.

**What a function logs, and what is in its traces,** can be of another classification too. Say so under `$logs` and `$traces`, in any definition
that [has them](#logs-and-traces):

```yaml
connections:
  $logs:
    - data_classification: internal
      classification_lowered_from: protected
      classification_reason: Only note IDs and sizes are logged
```

The reason says that somebody checked. rdk does not look at what the code logs. The log's tag, or the traces' `rdk_classification`, then
has that classification, and its rules hold for them. A `log_policy` can go in the same item.

**A call of an API** says it in the OpenAPI document. It counts for the request and the answer:

```yaml
paths:
  /v1/apps/{name}:
    get:
      operationId: getApp
      x-rdk-function: apps
      x-rdk-data-classification: public
      x-rdk-classification-lowered-from: internal
      x-rdk-classification-reason: Only the names of apps, before anyone logs in
      security: [{ anyone: [] }]
```

**A schema, and each of its fields, can say it too,** in [`schemas/`](#say-which-data-is-in-a-schema) and in an API's document. rdk then compares them with what the connection or the call carries.

**What everyone gets has to have `may_be_public: true`.** That is the classification of a `cdn`, and of what goes along a call with
`x-rdk-auth: open`: what the call says, or else both the API's and the function's. Otherwise it is an error, `open_to_everyone`.

### Keep data in its Regions

rdk looks at where each definition has its data, in each environment of each deployment file. If that is outside the `regions` of its
classification, `rdk apply` refuses it, as `outside_regions`.

| What | Where its data is |
| --- | --- |
| Nearly everything | In the environment's Region |
| An `ai-model` | In its `region`. A cross-Region profile of AWS's, such as `au.…`, runs in several, and a `global.` one anywhere |
| A `cdn` | All over the world, so its data needs a classification with `regions: anywhere` |
| `deploy-tests` and `browser-tests` | On GitHub's machines, which can be anywhere, so the same |

**Only AWS knows the Regions of a cross-Region profile,** so Terraform checks them, and not `rdk apply`. A model that is new fails in the
deployment, after its own profile is made and before any function may use it. For a model that is there already, the plan says it.

**Functions and step functions are held to the Regions in AWS too.** If the classification of one lists some, its role is denied every call to AWS in any other. That
also stops a mistake in your code, such as a client for the wrong Region. Two things are let through: the models that it connects to, which
have the check above, and AWS's global services, such as IAM and CloudFront. It does not stop calls to the open internet. Nor does it stop an
AWS service that sends data on by itself, if you set that up outside rdk. The function of `scheduled-tests` is held in the same way.

**Encryption, TLS, logs and traces** are checked in the same way:

- `encryption_too_weak` is for what stores data that needs `own-key`, and names no key with `encryption_key`. A secret, a vector bucket, a user pool and a step function cannot name one yet.
  Terraform's state always has a key of AWS's, and is no finding.
  - **A log counts too.** Name a key [under `$logs`](#encrypt-with-a-key-of-your-own), or say that the log is of a lower classification.
  - **Traces that are recorded are always a finding,** as they cannot have a key of yours. Name a `trace_policy` with `record: false`, or say that the traces are of a lower classification.
- `tls_too_old` is for what accepts a version older than `minimum_tls`. As far as AWS says, everything that rdk makes needs TLS 1.2, but for a `cdn`
  with no domain name of its own, which accepts 1.0. AWS accepts 1.2 everywhere, so with `"1.3"` nearly everything is a finding.
- `logs_kept_too_long` is for a log that is kept for longer than `maximum_log_retention_days`, whichever policy says so. Name a `log_policy`
  with fewer `keep_days`.
- `traces_kept_too_long` is for traces that are recorded, where `maximum_trace_retention_days` is less than AWS's 30. Name a `trace_policy` with `record: false`,
  or say that the traces are of a lower classification.
- AWS keeps what each step of a `standard` job got for 90 days. Nobody checks that.

**A key can be kept to some classifications,** with `allowed_data_classifications: [protected]` in its definition. Anything else that names the key is then an error, and so is what has no
classification. For the key of a log, the classification of the log counts. The list is exact: what can become `protected` is not in it. No level or exception changes that, so add the classification to the list. The key's tag has the
list, with a `+` between the names, or `rdk:any` if there is none.

One definition can have an exception, with a reason. For `outside_regions` it lists the Regions that it accepts, and any other is still an
error. Write `anywhere` for a `cdn` and for tests. In `our-exceptions.yaml`:

```yaml
kind: policy/data-classification
name: our-exceptions
description: What we looked at and accept
exceptions:
  - resource: reranker
    finding: outside_regions
    level: ignore
    accepted_regions: [us-west-2]
    reason: No model of this sort runs in Australia
```

For a function or a step function, the exception also lets its role call AWS in those Regions.

rdk cannot check all of it. The generated README has the list: what comes from the `starters` of a step function, the login pages and the email of a user pool, what a function sends to the
internet, and what your own Terraform and hooks do.

### Begin with a project that exists

You need not classify everything at once. A policy can make a finding, such as `not_classified`, an `error`, a
`warning`, or nothing at all with `ignore`. It can do so for the whole project, for one kind, and for
one definition, which needs a reason. The narrowest of them counts. In `our-levels.yaml`:

```yaml
kind: policy/data-classification
name: our-levels
description: How strict this project is about its data
findings:
  not_classified: warning
findings_by_kind:
  dynamodb-table: { not_classified: error }
exceptions:
  - resource: scratch
    finding: not_classified
    level: ignore
    reason: Only made-up data, for trying things out
```

By itself, only `upgraded` is a warning, and the others are errors. For `not_allowed` and `upgraded`, which are between two
things, the narrowest level of either counts, and the stricter of two for a kind. These two and `open_to_everyone` can have no
exceptions. One would be for each connection that somebody adds later, too: say on the connection
or the call which data goes there. Without a classification at one end, that is needed for each of its connections.

An exception that is no longer needed is an error, so none is left behind. The generated README lists
the exceptions with their reasons, each level that is less strict than rdk's own, and what still has no
classification.

### Share them between repositories

[Shared policies](#share-policies-between-repositories) can have classifications and levels too. Your definitions name a shared
classification like one of your own.

- **A name can be defined only once,** in your policies and all the sources. A second one is an error that names both files.
- **The narrowest level counts, whoever set it.** For the same scope, which is the whole project or the same kind, your
  own comes before a shared one. So a shared level for `cdn` holds even if yours for the whole project says something
  else. To replace it, set yours for `cdn`.
- **Two sources that set the same level are an error,** unless your own policy sets it.
- **In a source, `can_become` can name only classifications of the same source.** Yours can name shared ones.
- **A source cannot have `exceptions`,** as each names one resource. Keep them in a policy of your own.
- **A source with classifications makes everything that handles data need one.** So the first version that has any is
  a big change for each project that takes it. Levels alone do nothing in a project that has no classifications.

The generated README and `rdk explain` say which are shared, and which shared levels yours are in place of.
`rdk explain house-rules` lists all from that source.

### What changes in AWS

The first deployment after you add classifications changes the tags of everything, once, and the code
of every function. Nothing is made again. The plan can show the policies and trust of a few roles as "known after
apply", as it also does when a classification changes: those of a queue that gets events, of a table that sends some,
of a schedule and of the numbers of CDNs. They name something whose tags change, and come out as they were. Each function and step function whose classification lists Regions gets one more policy in its role.

## Know when something goes wrong

rdk makes alarms for every function, API, queue, schedule, step function, CDN, `live-updates`, `scheduled-tests` and table that sends events by itself, in every environment. Each one goes to one SNS topic, and the text
of each has names and numbers only.

| What | Goes off when |
| --- | --- |
| A function | It crashes, runs out of time, or returns an error to AWS, once in 5 minutes. Only calls to `live` count |
| An API | It gives one answer in the 500s in 5 minutes |
| A queue with a function | A message is set aside, one has waited 15 minutes and is not handled, or the queue [is stopped](#stop-and-start-a-queue) |
| A schedule | AWS cannot start something once in 5 minutes |
| A step function | A job fails after every try, or runs out of time, once in 5 minutes. One that someone stops does not count |
| A CDN | It gives 5 answers in the 500s within 5 minutes |
| Live updates | AWS answers 5 requests to send with an error of its own in 5 minutes |
| A table that sends events | An event was not sent, events have waited 15 minutes for the bus, the relay is 15 minutes behind, or it crashes |
| A queue or a step function that gets events | An event did not reach it, or AWS could not even leave a record of one |
| Tests that [run all the time](#test-all-the-time) | Two runs in a row fail, or they no longer run |

- **You get one message when an alarm goes off, and one when it is over,** and nothing in between. So a second message that is set aside
  sends nothing new, until that queue is empty again. A new alarm also sends one that says OK, which can take longer for the one
  about set-aside messages.
- **An error that your code returns behind an API or a queue is no error of the function to AWS,** as rdk's code catches it. The API's alarm
  is about that, or the queue's. A message that fails and works on a later try sends nothing, but a crash does.
- **A call that you have not written yet answers 501,** which counts for the API's alarm. So [the tests after a deployment](#test-what-was-deployed)
  set it off, until you write the call.
- **The alarm of a CDN goes on for about 15 minutes after the last failure,** as CloudFront's numbers come late. They are only in `us-east-1`, so a function of
  rdk's own reads them. If you get a message that says `INSUFFICIENT_DATA`, that function does not answer, and nothing watches the CDN: look in the function's log.
- **For tests that run all the time, `INSUFFICIENT_DATA` means that they no longer run,** so nobody knows if all is well.
- **A website that nobody can reach sets off no alarm of its CDN,** as it has no visits. [Tests that open it all the time](#open-a-site-all-the-time) see it. Nor do answers in the 400s, which the [dashboard](#see-how-it-is-doing) shows.
- **An alarm cannot be left out,** but its limit can be raised. Only the one for a stopped queue has no limit to set: it goes off when nothing has asked for messages for
  10 minutes, or for longer if the function's `timeout_seconds` is over 300.

### Get the alarms

They go to an SNS topic of yours, which you name in the deployment file for each environment:

```yaml
environments:
  dev:
    region: ap-southeast-2
    alarm_topic: arn:aws:sns:ap-southeast-2:111111111111:on-call
```

`rdk apply` stops if an environment has alarms and no topic, as nobody would get them. If that is what you want,
[make them silent](#change-when-they-go-off). To say it once for several environments or repositories, [use a policy](#say-where-alarms-go-once).

- It has to be in the environment's Region. It can be in another account, and many projects can use it.
- Its own policy has to let CloudWatch in the environment's account publish to it.
- If it is encrypted, it needs a key of your own that CloudWatch may use. AWS's default key for SNS does not work with alarms.

If you have none, an administrator of the account makes one, once for each Region:

```sh
region=<the environment's region>
name=on-call
identity=$(aws sts get-caller-identity --query Arn --output text)
partition=$(cut -d: -f2 <<<"$identity")
account=$(cut -d: -f5 <<<"$identity")
attributes=$(jq -n --arg account "$account" --arg topic "arn:$partition:sns:$region:$account:$name" '{Policy: ({Version: "2012-10-17",
  Statement: [{Sid: "AlarmsOfThisAccount", Effect: "Allow", Principal: {Service: "cloudwatch.amazonaws.com"}, Action: "sns:Publish",
    Resource: $topic, Condition: {StringEquals: {"aws:SourceAccount": $account}}}]} | tostring)}')
aws sns create-topic --region "$region" --name "$name" --attributes "$attributes" --query TopicArn --output text
```

The last line shows its ARN. **Nobody gets the alarms until someone subscribes.** `rdk-managed/bootstrap/<account name>/README.md` says how, under
"Who gets the alarms": by email, or in another way. Use its commands and not the link in AWS's email, and nobody who is sent an alarm can end your
subscription. Until someone does, the pipeline warns.

### Say where alarms go once

A `policy/alarms` can name the topic instead. Then no environment needs an `alarm_topic`, and if the policy is
[shared](#share-policies-between-repositories), no repository does. This is `rdk/alarms.yaml` in the shared repository:

```yaml
kind: policy/alarms
name: alarms
description: Where all our alarms go
places:
  on-call:
    topic: { default: on-call, dev: dev-alarms }
    account: { default: "111111111111" }
defaults:
  place: { default: on-call }
```

- **`topic` is the name of an SNS topic, and not its ARN.** It is always in the environment's own Region, as CloudWatch can only send to a topic there. So
  if you have environments in two Regions, make a topic of that name in each.
- **`account` is for a topic in another account.** Without it, the topic is in the environment's own, and the policy has no account number. Each of the two
  needs a value for every type of environment that you have. For a central account for `prod` only, define two places.
- **rdk does not make the topic.** What [Get the alarms](#get-the-alarms) says of its policy, its key and who subscribes holds here too.

For each environment, the first of these holds: its `alarm_topic` in the deployment file, the default place in a policy of the repository's own, the
default place in a shared one. `rdk explain <a function, or anything else with alarms>` says where its alarms go, which file says so, and which shared place that is in place of.

To change the place for everyone, change the shared policy and push a new tag. Each repository goes to the new topic when it
takes that version and deploys. Until an administrator has run `bootstrap.sh` there again, the pipeline cannot check that someone is subscribed to it. It says so, and
warns that the bootstrap is out of date, and the deployment goes on.

### Change when they go off

The limits are in a policy, under a name that you choose, as in `rdk/slow-queues.yaml`:

```yaml
kind: policy/queue
name: slow-queues
description: Work that is in no hurry
alarms:
  relaxed:
    set_aside: { default: 1 }
    oldest_minutes: { default: 60, prod: 30 }
```

A queue asks for it with `alarm_policy: relaxed` in its connection to the function. A schedule asks for one of a `policy/schedule`
with an `alarm_policy` of its own. In a `policy/schedule`, `policy/lambda`, `policy/http-api`, `policy/cdn` or `policy/live-updates` the limit is `errors`, how many in 5
minutes. In a `policy/stepfunction` it is `failed`, and the step function has the `alarm_policy`. For a table that sends events it is a `policy/event-bus`, with `unsent`, `waiting_minutes`, `behind_minutes` and `relay_errors`, and for
a queue or a step function that gets events, `undelivered` and `unrecorded`. The connection asks for it. For tests that run all the time it is a [`policy/scheduled-tests`](#test-all-the-time). `defaults: { alarm: { default: relaxed } }` in the policy is for all that do not ask.

`oldest_minutes` has to be longer than an ordinary message takes when it fails twice and then works, or `rdk apply` refuses it. With the
default waits, that is so for the default 15 minutes until a function's `timeout_seconds` is 180. From there, give the queue a higher
`oldest_minutes`. A queue's [delay](#make-messages-wait-first) does not count, as SQS begins with a message's age when the delay is over.

To make the alarms of some environments silent, use `rdk/quiet.yaml`. They still show in AWS:

```yaml
kind: policy/alarms
name: quiet
description: Development sends no alarms
send: { default: true, dev: false }
```

### Alarms of your own

An alarm of your own watches what a function logs. `rdk/spending.yaml` has two:

```yaml
kind: alarms
name: spending
description: Says when the AI costs more than planned
logs:
  ai-month:
    description: AI spending so far this month, in US$
    function: indexer
    message: monthly AI spending
    field: cost_usd
    highest_over: { default: 5, prod: 20 }
    within: day
  ai-refused:
    description: The AI refused many requests
    function: indexer
    message: model refused
    count_over: 50
    within: hour
```

The first watches a line that the code logs as `slog.InfoContext(ctx, "monthly AI spending", "cost_usd", total)`. Each alarm has one
of these:

- **`count_over`**: more such lines than this.
- **`total_over`**: the numbers in the `field` add up to more than this.
- **`highest_over`**: the highest number in the `field` is more than this.

`within` is `hour` or `day`: always the last 60 minutes or 24 hours, not a calendar day. AWS cannot look back a month. For that, let
the code keep the total and log it, as above.

The alarm is over once the hour or the day has passed and the function has logged something else since. While the function logs nothing
at all, AWS keeps to the last number that it has, so the alarm stays on for longer.

`message` is the whole message of the line. **rdk cannot check that your code logs it.** So have the function log the line once, and look
for its number in the CloudWatch console, under **All metrics**, in a namespace that starts with `rdk/`. A line below the log's
[`lowest_level`](#logs-and-traces) is never there, and the alarm then stays quiet.

In Sydney, an alarm costs US$0.10 a month, and one of your own up to US$0.30 more for its number. That of a CDN is under US$1 with its function.
The alarms for a stopped queue, for a step function and for tests that run all the time look at two numbers, so each costs US$0.20 a month in each environment.

## See how it is doing

A dashboard is one page in the CloudWatch console. `rdk/health.yaml` makes one in every environment:

```yaml
kind: dashboard
name: health
description: Whether the project is well
```

It has all the project's alarms, those that are on first, and graphs of the last 24 hours. Each graph has one line for each thing, called by the name in
its definition:

| For | Graphs |
| --- | --- |
| CDNs | Visits, answers in the 500s and in the 400s, both in percent |
| APIs | Calls, answers in the 500s, the time to answer |
| Functions | Runs, failures, runs refused as too many were going, the time taken |
| Schedules | Starts that AWS tried, and those that failed |
| Tests that run all the time | Runs, and those that failed |
| Step functions | Jobs started, failed and out of time, and the time that they took |
| Queues | Messages that wait, and those that are delayed, the age of the oldest, messages that were set aside |
| Tables | Reads and writes, and those refused for lack of capacity. For one that sends events, its relay is with the functions, and its unsent events with the queues |

- **There is nothing to keep up to date.** What you add to the project is on the page after the same deployment.
- **To open it,** see "Dashboard" in `rdk-managed/README.md`, which has its name in each environment.
- **Do not change it in the console,** as the next deployment undoes that. Save a copy under another name there.
- **A dashboard that exists already is never taken over.** If AWS has one with that name, the deployment stops. Find out whose it is, as another project
  or a person may use it, and choose another name if so.
- **It has names and numbers only,** and nothing of what your code logs. Whoever may see CloudWatch in the account can see it.
- **Live updates have their alarm there,** and no graph.
- **It does not show** buckets, user pools, AI models or modules of your own.
- **A project can have one.** `rdk apply` refuses a second, and one in a project that has nothing to show.

AWS charges US$3 a month for each dashboard, by the hour, so for each environment. The first three in an AWS organisation are free if each has at most
50 metrics. About 8 functions, 4 queues, an API and a table are just more than that.

## Let another project find an address

Projects in one AWS account can tell each other where their entry points are. Nobody has to copy a URL, or an ARN
that has the account number in it. In the project that has the entry point, here called `mail-core`, `rdk/raw-email.yaml` is a
module that you write, in `terraform/raw-email/`, and `rdk/entry-points.yaml` publishes two of its outputs:

```yaml
kind: terraform
name: raw-email
description: Gives one email as it arrived
outputs:
  endpoint_url: { description: Where to ask for an email }
  function_arn: { description: The function that answers }
```

```yaml
kind: published-addresses
name: entry-points
description: Where other projects find the emails
addresses:
  raw-email:
    target: raw-email
    values:
      url: endpoint_url
      arn: function_arn
```

In a project that wants them, `rdk/mail-service.yaml` says what to read. The project can be in another repository:

```yaml
kind: external-addresses
name: mail-service
description: Where the emails are
project: mail-core
addresses:
  raw-email: [url, arn]
```

A function that has `mail-service: [{}]` under `connections` gets `MAIL_SERVICE_RAW_EMAIL_URL` and
`MAIL_SERVICE_RAW_EMAIL_ARN`. A module of your own gets `var.mail_service.raw_email_url` and
`var.mail_service.raw_email_arn`.

- **`dev` reads what `dev` published**, and `prod` what `prod` did. A definition cannot choose another environment.
- **An address is empty until the other project has published it.** The plan and the deployment warn, with the
  exact name that they looked for, and go on. So the two projects can be deployed in any order, and the code must
  handle an empty value. A misspelt name looks the same as one that is not published yet.
- **A new or changed address arrives at the reader's own next deployment.** So keep an old address working until
  every reader has been deployed again. One that is no longer published becomes empty.
- **It only says where something is.** Whoever is to call it still needs to be allowed to. To call an `http-api`, use
  [an `external-api`](#call-another-projects-api).
- **Never publish a secret.** The addresses are plain text in SSM Parameter Store. Every rdk project in the account
  can read those of its environments, and so can any branch of its repository. rdk cannot see what a module's output holds, so only
  you can check that it is an address.
- **Only an entry point can be published.** That is an `http-api`, a `queue`, a `user-pool`, a `cdn`, a `live-updates` or a module of your own. A bucket,
  a table, a function, a secret and an AI model belong to their own project.
- **An API, a queue, a user pool, a CDN and a `live-updates` need only `target`**, and have no `values` to choose. An API publishes `url` (at its [own name](#give-an-api-a-name-of-its-own) if it has one) and
  `arn`, which is how the ARN of each of its calls starts. A queue publishes its `url` and `arn`: a rule of EventBridge's needs the ARN. A
  pool publishes `issuer`, `login-url` (at the pool's [own name](#log-in-at-a-name-of-your-own) if it has one), and `<client>-client-id` for each of its clients, such as `web-client-id`. For a test
  login with `used_by_projects` it also publishes `<login>-test-login`, which is all that [the other project's tests](#log-in-with-another-projects-user-pool) need, or `off`. A CDN publishes `url`, and a
  `live-updates` publishes `url`, `host` and `channels`.
- **One definition has all that is read from one project**, and one address is in one definition. What a
  `published-addresses` is called does not matter to others, so an address can move to another file, and nothing changes in AWS.

Both projects ask rdk's naming policy where the addresses are, so **both need the same policy**. If they differ, the
address looks as if it is not published, and the warning shows the name that the reader looked for. rdk's
own policy has them at `/published/<environment>/<project>/<address>/<value>`. So no project can be called `published`.

**A repository without rdk can publish too**, in Terraform of its own that runs with its own permissions. The
name has to be exactly what the policy gives, and the type `String`. A value has at most 512 characters:

```hcl
resource "aws_ssm_parameter" "raw_email_url" {
  name  = "/published/dev/mail-core/raw-email/url"
  type  = "String"
  value = aws_lambda_function_url.raw_email.function_url
}
```

## Call another project's API

A function, a module of your own or [the tests after a deployment](#test-what-was-deployed) can call an `http-api` of another
project in the same AWS account. That project publishes the API's address, as `letters` with `target: letters`:
[as above](#let-another-project-find-an-address). In yours, `rdk/mailer.yaml` says which API it is:

```yaml
kind: external-api
name: mailer
description: Sends letters
project: acme-mailer
address: letters
openapi: https://github.com/acme/acme-mailer/blob/main/rdk-managed/openapi/letters.json
```

`openapi` is where the API's document is: the file that rdk writes in the other repository, or the API's own `/openapi.json`, or
any other `https` address. **Run `rdk fetch`.** It writes a copy to `rdk-fetched/mailer/openapi.json`, which you commit and do not
edit. `rdk apply` uses that copy, and never the network. Then a function names the calls that it makes, as for
[an API of your own](#who-may-make-which-calls), in `rdk/invite.yaml`:

```yaml
kind: lambda
name: invite
description: Asks somebody to join
input: { type: Invitation }
output: { type: Sent }
connections:
  mailer: [{ calls: [sendLetter], where: { type: invitation } }]
```

It gets the address in `MAILER_URL`, and signs each request with its own role. This is `handler.go`, for a call that is
`POST /v1/letters/{type}`:

```go
package invite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/acme/notes/rdk-managed/lambdaruntime" // your module's path, from go.mod
)

// The compiler checks this line against the types in the rdk definition.
var _ lambdaruntime.Handler[Invitation, Sent] = (*Handler)(nil)

// Handler sends invitations.
type Handler struct {
	url    string
	cfg    aws.Config
	client http.Client
}

// New runs once per cold start.
func New(ctx context.Context) (*Handler, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load the AWS configuration: %w", err)
	}
	return &Handler{url: os.Getenv("MAILER_URL"), cfg: cfg, client: http.Client{Timeout: 5 * time.Second}}, nil
}

// Handle sends one invitation.
func (h *Handler) Handle(ctx context.Context, in Invitation) (Sent, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return Sent{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/v1/letters/invitation", bytes.NewReader(body))
	if err != nil {
		return Sent{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	credentials, err := h.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return Sent{}, fmt.Errorf("get the role's credentials: %w", err)
	}
	hash := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(hash[:]), "execute-api", h.cfg.Region, time.Now()); err != nil {
		return Sent{}, fmt.Errorf("sign the request: %w", err)
	}
	reply, err := h.client.Do(request)
	if err != nil {
		return Sent{}, fmt.Errorf("send the letter: %w", err)
	}
	defer func() { _ = reply.Body.Close() }()
	if reply.StatusCode != http.StatusOK {
		return Sent{}, fmt.Errorf("send the letter: the status is %d", reply.StatusCode)
	}
	return Sent{}, nil
}
```

- **The API's owner decides who can call what,** with `security` in the document. You can name a call that takes a signed request.
  `rdk apply` refuses one for a login token, for anybody, or for a check that rdk does not know, and says which it is.
- **`dev` calls `dev`,** and `prod` calls `prod`. A definition cannot choose another environment.
- **The API has to be there first, in every environment that you have.** If its project has not published it, the plan fails with the
  names that it looked for, and changes nothing. It also fails if what is published is not one API in this account and Region. That is
  not as with `external-addresses`, which goes on with an empty value. If two projects call each other, first deploy one of
  them without its connection.
- **The addresses of the document can differ,** by type of environment:
  `openapi: { default: <address>, prod: <address> }`. A call that you name has to be the same in all of them. If you name a call that only
  one has, `rdk apply` stops.
- **A file on github.com is read with `gh`,** if it is installed and has a login, so a private repository works for whoever can read it. The
  name of the branch in the address cannot have a `/` in it.

### When the other API changes

`rdk fetch` gets every copy again, and `rdk fetch mailer` only one. It checks each document first, writes nothing if one is wrong, says what
changed, and deletes copies that no definition wants. Then run `rdk apply`, and commit both.

You do not have to remember it. rdk compares the copy with the document as it is now, by what they say and not by their versions:

| When | With what | If a call that you name has changed or gone | If anything else has changed |
| --- | --- | --- | --- |
| On each pull request | The address in the definition | The check fails | A warning |
| After each deployment, if a `deploy-tests` connects to the API | That environment's own `/openapi.json` | A test fails, and after `dev` or `stage` production is not deployed | A line in the test's log |

`rdk fetch --check` is the first of these on your own computer. The pipeline has no login of yours, so it cannot read a file in a
private repository. It then warns that it did not check. An address that does not answer is a warning too.

## List what is less safe

rdk's own defaults are the safe ones, and a project can depart from many of them. `rdk audit` lists where yours does:

```sh
rdk audit
```

```text
2 things are less safe than rdk's own defaults.

Protection turned off
  photos: account_local is false, and rdk's default is true, in dev and prod
    rdk/photos.yaml
    no reason given

Accepted findings
  GO-2026-1234, until 2026-12-31
    .govulncheck-accept:3
    reason: there is no release with the fix yet
```

- **What is in the list:** protection that is turned off, tables without backups, keys that never rotate, alarms that send nothing, test logins
  in production, API calls that need no login, events that roles of any project or in every environment may have, permissions that you wrote yourself, exceptions and lowered levels of your data classifications and of [`policy/schemas`](#find-what-has-no-schema), packages that are
  used before they are 7 days old, findings that you accept, your own settings files and comments that switch off a rule of a
  check, production without reviewers, and a rollout that gives new code every call at once or that a run bypasses.
- **A bypass is not always wrong.** The list has the reason, where there is one.
- **A number is never in the list,** such as how long logs are kept, as rdk can't say which is less safe. Nor is the lowest level of a log, or that
  no traces are recorded. The full report marks each one that differs, and lists the log and the traces of each definition among its connections.
- **At the end is what rdk can't see,** such as what your own Terraform creates.

It only reads. It uses the same values as `rdk apply`, and stops at the same mistakes.

`rdk audit --log-format=jsonl` gives a full report for a script, on one line: every definition, with each setting in each environment and where it is
from, the connections, permissions, environments and documents, and the list above. This shows each setting that differs from rdk's default:

```sh
rdk audit --log-format=jsonl | jq '.audit_report.definitions[] | {name, differs: [.settings[] | select(.differs)]}'
```

No secret's value and no code is in it. It does have your account numbers and a list of weak points, so take care who gets it. The command sends nothing. The pipeline can, if you ask it to, as below.

### Let a system of yours refuse a deployment

The pipeline can send the full report to an address of your organisation's. The system there, a receiver, decides what matters, and can refuse a
deployment before anything changes. rdk makes no receiver: [Write a receiver](#write-a-receiver) says what one has to do. This is `rdk/audit.yaml`, here or in a
[shared policy repository](#share-policies-between-repositories):

```yaml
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

- **`address` is an `https://` address,** in small letters, with no user, `?` or `#`.
- **`wait_seconds` is how long the pipeline waits for a decision,** with every try counted: 10 to 900. The job runs all that time, for each environment.
- **`when_unanswered` is `stop` or `continue`.** It counts when no decision comes, as when the receiver is down. With `continue` there is only a warning.
- **The last two can be left out.** The values above are rdk's own defaults.
- **A policy of the repository's own comes before a shared one,** for each setting and type of environment by itself. `rdk explain audit`, with the name of the policy
  or of the `external-policies`, says what holds and which file says so.
- **Without a place, nothing is sent.** An environment whose type has no place is not asked about.

| When it asks | If the receiver refuses |
| --- | --- |
| On a pull request, in the plan job of each environment | The plan is still shown, and the job fails |
| Before a deployment, for production after the approval, and before the job has AWS credentials | The deployment stops, and nothing has changed |
| After the deployment, to say that it succeeded, failed or was cancelled | It can't. The pipeline only warns if the report does not arrive |

The receiver's messages are on the run, and all of them are in its summary. In a public repository, so are they.

- **Pull requests from forks and from Dependabot are not asked about,** as they have no plan job. Their deployment is.
- **This needs a released version of rdk.** A development build makes no report, which counts as no answer.
- **With `stop`, a receiver that is down holds up production.** The way out is to change the policy, through a pull request.
- **It doesn't stop somebody determined.** Whoever can merge can also take out the policy, so the receiver has to notice a project that is silent. `rdk audit`
  lists `when_unanswered: continue` for production, and a place that is not the shared one.

### Write a receiver

It is a web service with two sorts of request, both with GitHub's token in `Authorization: Bearer …`:

```text
POST /rdk                     the report, as JSON
  202 Accepted
  Location: /rdk/results/8f2c
  Retry-After: 10

GET /rdk/results/8f2c         after 10 seconds
  202 Accepted                still deciding
  Retry-After: 60

GET /rdk/results/8f2c         after 60 more seconds
  200 OK                      go
  or 403 Forbidden            stop
```

1. **Check the token first, on every request.** It is a JWT, and a new one each time.
   - Its signature (RS256), with [GitHub's keys](https://token.actions.githubusercontent.com/.well-known/jwks), and that it has not expired.
   - Its issuer, `iss`: `https://token.actions.githubusercontent.com`.
   - Its audience, `aud`: the `address` in the policy, exactly as it is there. So a token that was made for something else is no good.
   - Its `repository_id`, which never changes, is who is asking. Take the repository from there, and never from the report. Check that it is one of yours.
2. **Answer `202` to a report,** with the address of the result in `Location`. It may be relative, and has to be on the same scheme, host and port. A decision
   here counts for nothing, so a `403` is only an error.
3. **The same report can come twice,** if an answer got lost. It then has the same `report.id`, so answer with the same `Location`.
4. **Give the result only to the repository that submitted the report,** by `repository_id` again.
5. **After a deployment** (`report.moment` is `after_deployment`), `deployment.result` is `succeeded`, `failed` or `cancelled`. A `202` is all that rdk needs.

`Retry-After` is how many seconds to wait, and it can differ each time. rdk doesn't read the form with a date. Without it, rdk asks after 2, 5 and 10 seconds, and then every
20. If it is longer than what is left of `wait_seconds`, rdk gives up at once. Each request gets 30 seconds.

A `200` and a `403` have the same body, of at most 1 MiB:

```json
{
  "audit_format": 1,
  "report": { "id": "…" },
  "reference": "AUD-1234",
  "messages": [
    { "level": "error", "text": "Production tables need deletion protection", "resource": "orders", "file": "rdk/orders.yaml" },
    { "level": "warning", "text": "From March, logs must be kept for 90 days" },
    { "level": "notice", "text": "The last review of this project was in May" }
  ]
}
```

- **`audit_format` and `report.id` have to be there, or it is no decision.** Best copy the whole `report` of the request. So a web page or the `403` of a firewall is never taken for one.
- **The status decides, and never a level.** An `error` with a `200` goes on, and a `403` without messages stops.
- **A bypass of the rollout is in `bypasses`** as `rollout-bypassed`, with `started_by`, `run` and `reason`, and no `file`.
- **The rest is optional.** `reference` is your own name for the result, which people can quote. With a `file` of the repository, GitHub shows the message there.
- **rdk shows plain text only:** one line of up to 1,000 characters for each message, and 50 messages, the errors first. It says how many it left out.

Of other answers, rdk tries again after a `408`, `425`, `429` or `5xx`, and if there is no answer. All others count as unanswered at once, and it never follows a redirect.

**Only a report of a deployment is a record.** A pull request can change its own pipeline, and with it what it sends, so its report is only a question. The token can't be changed: one
for a deployment has `ref` `refs/heads/main`, and the `event_name` `push`, or `workflow_dispatch` if somebody [started it by hand](#try-new-code-on-a-few-calls-first). Refuse a report that says `before_deployment` or `after_deployment` with another token.

**Keep the reports safe,** and let few people read them: they list weak points, account numbers and who approved. The report says where the code is (`source`), and
the receiver needs a login of its own to read a private repository.

## Approve production

An environment of type `prod` waits for one of the `reviewers` in your deployment file.

1. Read the plan for it before you merge: it is in the pipeline's comment on the pull request.
2. After the merge and the deployment to `dev` and `stage`, open the run on `main`, in the
   repository's **Actions** tab. Choose **Review deployments**, then the environment, then
   **Approve and deploy**.

GitHub knows only the account: any person or program that acts with a reviewer's account, an
AI agent included, can approve.

GitHub has its own list of reviewers, which `rdk-managed/bootstrap/github.sh` sets from the deployment file. The pipeline
refuses to deploy to production if the file lists reviewers and GitHub has none. So each pull request looks first, and its
comment says at the top:

- **if production will be refused,** because GitHub has no such environment or no reviewers for it
- **if GitHub has other people than the file,** and who they are
- **if it could not look.** That is always a warning.

An administrator of the repository runs `github.sh` from the pull request's branch, and then you run its plan again. The first
two are warnings, and you can merge. To have them fail the pull request, say so in a policy, such as `rdk/pull-requests.yaml`:

```yaml
kind: policy/pull-request
name: pull-requests
description: No merge while production has no reviewers
missing_reviewers: { prod: fail }
different_reviewers: { prod: warn }
```

If [`main` is protected](#start-a-project), a pull request that fails for this can't be merged, even if its change is only for
`dev`, until an administrator has corrected GitHub and the plan has run again. Pull requests from forks and Dependabot have no
plan, and so nothing looks. Whatever the policy says, the pipeline still refuses to deploy to production without the reviewers.

## If a deployment fails

The run says what went wrong, and in which definition. What was already made stays, and if it
was `dev` or `stage`, production is not started. Correct it in a new pull request, and merge
that: the deployment carries on from there.

If only [the tests](#test-what-was-deployed) failed, and what they found was not the code, such as a service that was
down, choose **Re-run failed jobs**: that runs the tests again, and then goes on to production.

## Upgrade

1. Read the notes of [each release](https://github.com/jarrod-lowe/rdk/releases) that you pass.
2. On a new branch, install the new version, and apply it:

   ```sh
   go install github.com/jarrod-lowe/rdk@latest
   rdk apply
   ```

   It says which version you come from. If it warns of something, such as a `go get` to run,
   do that now.
3. Read the difference. With `git add -A`, git shows new files too:

   ```sh
   git add -A
   git diff --cached
   ```

4. Commit it, and open a pull request. Read the plan as well: a new version can change
   resources that are deployed.
5. If the pipeline warns that the roles in AWS are behind, an administrator runs
   `bootstrap.sh` **from this branch, shortly before you merge**. Keep the two close together:
   from then until the merge, plans and deployments from the old files may fail, as those
   expect the old roles. If you merge first, the deployment stops before it changes
   anything, until the bootstrap.
6. Merge. Then update every other open pull request from `main`, or its plan may fail too.
7. After the deployment, if there is one, an administrator of the repository runs
   `rdk-managed/bootstrap/github.sh` again, from the new `main`: a new version can add
   settings.

If `main` is protected, a pull request that was opened before an upgrade may wait for the
check `rdk-checks` for ever. Update its branch from `main`.

An older rdk refuses to replace the files of a newer one. If a colleague gets that
message, they need to install the version that it names.

## Go back

Revert the commit of the upgrade, with `git revert <commit>`, and install the version
that you had. If the commit is a merge, git needs `git revert -m 1 <commit>`. If you cannot revert it, install the older version and run
`rdk apply --allow-older`. A version from before the flag existed says `unknown flag`: leave
the flag out, as those versions do not refuse. Then read the difference and the plan, as for
an upgrade. The older version may need its own bootstrap.

That is about rdk itself. To go back with one function, see [its versions](#its-versions).

v0.1.0 has no check called `rdk-checks`. If you go back to it and `main` is protected,
nothing can be merged: first switch off the ruleset `rdk: main`, in the repository's
settings on GitHub, under **Rules**, then **Rulesets**.

The same is needed before you remove the last environment, or stop using rdk: both take
away the workflow that reports the check. An administrator deletes the ruleset, or sets its
enforcement status to **Disabled**, and `main` is then not protected.

## Remove a project

`rdk-managed/bootstrap/<account name>/README.md` has the steps, under "Removing this
repository": the buckets and tables, what is deployed, what the bootstrap made, and what stays on GitHub.

## What to expect of v0.x

rdk is young. Until v1.0.0, a new version may need a bootstrap, or an edit of your
definitions, and it may change resources that are deployed. The notes say so: read
those of [each release](https://github.com/jarrod-lowe/rdk/releases) after the one that you have.

A version that needs a bootstrap or an edit has a higher middle number than the one before:
`v0.3.12` after `v0.2.9`. The last number only says which is newer, and some are left out.

## Licence

Copyright 2026 Jarrod Lowe. rdk itself is under the Apache License 2.0; see
[LICENSE](LICENSE).

**That licence does not extend to your project.** Using rdk places no conditions on your
repository: license it however you like, or not at all. That includes the files that rdk
writes into it, which you may use, change and share freely, with no need to credit rdk or
to include its licence.
