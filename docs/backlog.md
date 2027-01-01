# Backlog

Future features that have been agreed in principle but not designed. Each
entry says why it matters and what it touches; design happens when it is
picked up.

Each entry has an ID, such as B7. An ID never changes and is never used again, even after its entry is gone, and the
order of the entries means nothing. A new entry takes the next free ID, and raises it here: **the next free ID is B58**.

## B1: Requiring account-local buckets by policy

**Why.** Buckets are account-local by default (DD-20), but any definition can opt
out. An organisation can enforce the namespace in AWS with the
`s3:x-amz-bucket-namespace` condition key; `account_local: false` then fails at
apply with `AccessDenied`. A policy (DD-7) could refuse it in `rdk apply`.

**What it touches.** Policies (DD-29, DD-36) exist. What is missing is the rules that no definition may
break: DD-7's mandates. Section 3 of `docs/superpowers/specs/2026-12-27-policies-design.md` has what is decided.

## B2: ISO-partition regions

**Why.** The deployment file's `region` pattern (`^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`)
rejects the ISO partitions' codes (`us-iso-east-1`, `us-isob-east-1`,
`eu-isoe-west-1`). They are out of scope while rdk targets the standard and
GovCloud partitions.

**What it touches.** The pattern in `internal/deployment/schema.go`, and its copy for AI models
(`internal/kind/aimodel`); the partition prefixes in value lengths (`arn:aws-iso:s3:::` and similar), which
several kinds have now; and the lists of partitions in the bootstrap's scripts. Widen all of them
together if and when ISO support is wanted. A code longer than 14 characters
also needs `naming.MaxRegionLength` raised, which shortens every account-local
bucket's room for a name.

## B3: Narrow the GitHub deploy roles to what each repo uses

**Why.** The apply role is held to its own tagged resources (DD-21, DD-22), but has
every Lambda, CloudWatch Logs and S3 action on them, and a list of actions for each other kind, the same
for every repository. rdk knows
which kinds a repo uses, so it could generate roles that allow only the actions
those kinds' modules need.

**Scope, agreed.** Restrict the roles to the services and actions of the kinds a
repository uses. This is separate from raw Terraform (the user's decision, 2026-12-25;
DD-23), which it was once tied to. A raw definition can declare extra permissions now, which had to come
first, so that the escape hatch is never blocked by a role that cannot deploy it.

**What is left to gain.** A service without a kind is refused already (DD-21).
What remains is limiting `lambda:*`, `logs:*` and `s3:*` on resources that carry the
project's names and tags, and leaving out the lists for kinds that a repository does not have. There are more of
those with each new kind. It costs policy size, a provider upgrade can need a new action
and break a deploy, and each first use of a kind would need another bootstrap. The part
most worth having is a repository with no buckets losing `s3:*`.

Reading is done: `ReadOnlyAccess` is gone, and what is stored in the account cannot be read (DD-34). Left there:
the roles read the settings of every service that rdk has a kind for, whichever kinds a repository has. They were four, and are many more now.

**What it touches.** The roles stack's template (bootstrap is CloudFormation),
the permissions boundary in it included, which likewise allows what any kind
could need;
an action list per kind kept beside each kind's module; and re-bootstrap when a
repo starts using a new kind (the pipeline should detect a role that is too narrow and say so,
rather than fail with a raw `AccessDenied`; `RolesVersion` does that only for the
one template every repository shares). Until then a hook in the apply job can
change nothing outside rdk's kinds.

## B5: Resource name prefixes from the naming policy

**Why.** The naming policy decides every name, and the IAM path of roles, but the
permissions in the roles stack are written for the default policy's prefixes:
`<project>-<env>-` for functions, buckets, roles, tables, queues, secrets, alarms and vector buckets, and
`/<project>/<env>/` for log groups. So `rdk apply` refuses a policy whose names do not begin with them
(`internal`), and such a policy cannot be used at all.

**What it touches.** The naming policy (it would answer with a prefix, as it does
with `RolePath`, and rdk would check it the same way: long enough to mean
something, and not overlapping another environment's);
`bootstrap.NamePrefix`; the roles stack (parameters in place of the text, and
`RolesVersion`); the bootstrap check, which must stop an apply when they differ.

## B6: A destroyed Lambda's log group can come back

**Why.** After `terraform destroy` of a recently used Lambda, its log group
reappeared, once, with no retention, so it was kept, and paid for, for ever.
Probably late log delivery while the execution role could still create log
groups; this is unconfirmed. The permissions boundary (DD-22) no longer lets the
role create one. In that change's live test no log group had come back after more
than 30 minutes, which fits but proves nothing, as it was only ever seen once.

**What is left.** Nothing to build. Remove this entry if no log group has come
back after some months of use; if one does, the cause is something else.

## B7: Deployment data: what is left

Separating per-deployment data from the shared definitions is done (DD-19; spec:
`docs/superpowers/specs/2026-12-24-deployment-data-design.md`). Deferred from it:

- **An instance name**, a suffix for role names and state keys, so two copies can
  share one AWS account. Until then `deployment-account-shared` refuses it.
- **Option D**, deployment values that reference GitHub variables, for anyone who
  wants account numbers out of git. It would sit on top of the deployment file.
- **Hosts other than github.com.** GitHub Enterprise Server's OIDC issuer differs
  from the account stack's provider, `gitremote` recognises only github.com and
  `gh` needs the host; `rdk apply` refuses such a file with
  `deployment-host-unsupported`.

## B8: OpenTofu as an option

**Why.** The generated Terraform is valid for OpenTofu too (rdk's CI validates it
with `tofu`), but a repo can only be deployed with Terraform. Someone who prefers
OpenTofu has to give up the provider check: the generated lock file covers only
`registry.terraform.io`, so `tofu init -lockfile=readonly` refuses it, and a
plain `tofu init` rewrites the entry for `registry.opentofu.org` and drops rdk's
hashes.

**What it touches.**

- **The lock file:** OpenTofu's registry serves its own builds of the provider,
  so it needs its own hashes, held beside `awsProviderHashes` and raised with
  them.
- **The pipeline:** its actions install Terraform with `install-terraform.sh`, which
  holds the hash of Terraform's release, and its scripts call `terraform`; so do the
  README's by-hand commands.
- **rdk's CI:** it runs `tofu init` without the lock check today, and would run
  it with the check, as it does for Terraform.

**Open question.** How a repo chooses. One lock file cannot serve both tools:
given an entry for each registry, the read-only init of each (Terraform 1.17.3,
OpenTofu 1.13.13) fails with "Provider dependency changes detected". So it is
likely one choice of tool for the repo, in its definitions, which decides the
lock file, the pipeline and the README together.

## B9: Automatic documentation, with connection diagrams

**Why.** The definitions already say what each resource is for and how they connect.
rdk should turn that into documentation and diagrams that cannot go out of date. DD-11
plans this as its step 6 and asks for a text format such as Mermaid. The user also
intends to add more documentation fields, like `description`, to every kind.

**What it touches.** The connection graph: raw Terraform's design
(`docs/superpowers/specs/2026-12-25-raw-terraform-design.md`, "What this must not
prevent") has each edge record its type, which way data goes and who holds the
permission. The generated README, which lists connections today. Every kind's schema, for the
new fields. They must be optional, so that existing files stay valid; an older rdk
refuses a file that has them (`unknown-field`). Every kind of definition has a `description` already, raw definitions with
their outputs and `access` profiles included. The `config` file has none.

**Open questions.**

- Which fields, on what: definitions, connection entries, `access` profiles, inputs,
  outputs. All are designed as mappings, so there is room. A connection entry shares its
  names with the offer's settings, so each new name must be kept free of those.
- A Lambda's `description` is sent to AWS and may have 256 characters, and a bucket's
  becomes a tag. Longer text needs its own field, or a change to it is a deployment.
- How to show the public and third parties, which have no definition. A kind that
  creates nothing is one way, as `external-api` and `external-user-pool` are for other projects.
- What to draw for a reference with no connection, and for a raw module's inside, which
  rdk cannot see.
- One diagram, or several, once there are many resources.
- How to say a condition in words. `StringEquals aws:RequestedRegion = ap-southeast-2` can be shown
  as it is; a sentence for the common ones would read better.

## B10: `rdk skill`: what an agent needs to know of a kind

**Why.** An AI agent that writes a definition guesses at the fields, or reads rdk's source to find them. It learns of a
mistake only when `rdk apply` refuses the file. "AI friendly" is one of rdk's goals, and DD-13 decided on this command, but
it is not built.

**What it does.** `rdk skill <kind>` prints a guide to that kind, written for an agent in the style of a `SKILL.md`: what the kind is
for, its fields with their defaults and examples, what it can connect to, and which policies affect it. It is made from the
kind's own schema, so it always matches the version of rdk that prints it, and needs no network. The name is provisional.

**What it touches.** A new command, and every kind's schema, which has the text for each field already. That text was written for error
messages, so it has to be read again as a guide. The settings of its policies and connections are in the schema too. Whether all that a kind offers to
others is there has to be checked.
DD-13's other aids that are not built come from the same source: a commented starter file, a reference for people, a list of the
kinds, a JSON Schema for editors, and a check that generates nothing.

**Open questions.**

- Whether the guide is only printed, or also saved where agents look, such as `.claude/skills/`. A saved one is found without
  being asked for, but it is a file outside `rdk-managed/`, which needs a reason (DD-4). DD-13 leans towards a guide in
  `rdk-managed/` and a small file that points to it.
- Whether rdk should also be an MCP server (Model Context Protocol), so that agents ask it directly: `rdk mcp`. DD-13 does not
  consider it. It could give the same guides, and checks too, but each person has to set it up in their agent, and any agent
  that can run a command can use `rdk skill`.
- How an agent learns that the command exists, and which kinds there are.
- What belongs to no single kind, such as connections, environments and policies, and where a guide to those goes.
- Whether a guide says only what the fields mean, or also how to choose, such as when to use a queue. The schema does not
  have that, so someone would have to write it for each kind and keep it right.

## B11: `rdk cost`: what a project will cost

**Why.** A policy can choose something that is paid for every hour, used or not, and nothing in the definitions says so.
An example policy for a DynamoDB table gave `prod` provisioned capacity, at about US$38 a month, and that was found
only because someone worked it out by hand. DD-9 leaves the same gap: every environment has every resource, and some cost
money while idle. A cost should never be a surprise.

**What it does.** A command, `rdk cost`, that works out for each environment:

- **Standing costs:** what is paid each month if nothing is used. The definitions and the policies are enough for these.
- **Volume costs, maybe:** what use adds, such as requests, run time and storage. These need some extra data from the user on
  how much is expected.

**What it touches.** Every kind, which would have to say what it is charged for, with its policies applied, as `rdk explain`
shows them. A source of AWS's prices, by region. `rdk apply` stays offline and does not change; a warning there about one costly
setting, as there is for a provisioned table (`table-provisioned`), is separate.

**Open questions.**

- Where the prices come from. A list inside rdk works offline and goes out of date. AWS's price list needs the network.
- Where the expected volumes are written, and whether they differ by environment.
- What to say of a raw module's inside, which rdk cannot see. It must say "not counted", and not show a total that looks whole.
- Whether to count what a deployment itself costs, such as AWS Config's recorded changes, and the free tier.
- Whether a pull request should show the change in cost.

## B12: A schema for traces, across a repository

**Why.** Every function sends OpenTelemetry traces, but nothing says what a function's own code may put in them. One
function can write `user_id` and another `userId`, and a search over both then misses half. A field that is needed to find a
fault can be left out, and one that should never be there, such as personal data, can be added. Nobody notices until the
trace is needed.

**What it does.** A repository defines once which fields its traces may have and which they must have, and that holds for all
of its functions.

**What it touches.** A new kind of definition, or a policy, for the fields. The code that rdk makes for a function, and
`lambdaruntime`, which starts the tracing. rdk's own fields and those of the OpenTelemetry libraries, which would have to be
permitted without being listed.

**Open questions.**

- Where it is checked: when the code is built, by giving functions typed fields to set, or when they run. A function can
  always call the OpenTelemetry library directly.
- What happens to a field that is not permitted, or a required one that is missing, when a function runs. A fault in a trace
  should probably not fail the request.
- What the required fields belong to: every span, only the first one of a function, or spans of a given name.
- Whether to build on OpenTelemetry's semantic conventions, and its tools for checking a schema, instead of a format of rdk's own.
- Whether the same fields should hold for logs, which already have the trace id.

## B13: A place for a project's own libraries

**Why.** rdk says where a function's code goes (`handlers/`), and where web apps, tests, hooks and custom Terraform go, but not
where to put code that several of them share. So each project makes up a place, or several, and shared code ends up all over
the repository. `handlers/` is the wrong place for it: `rdk apply` takes a directory there without a definition for the code
of a function that was removed, and warns of it (`orphaned-handler`).

**What it does.** rdk names one place for libraries, for each language that it supports, and says so in the README and where
people and agents look for it. A person who adds a library then has nothing to decide but its name.

**What it touches.** The README's list of the directories that are yours, and maybe `rdk init` or `rdk apply`, which could
write the start of a library as they do for a function. For Go, the build and the code checks already take any package of the
project's module, so a library works today wherever it is. What is missing is the rule.

**Open questions.**

- Which directory. For Go, `internal/` is the usual one, and Go itself keeps other repositories from importing it. One name for
  every language, such as `libraries/<language>/`, is easier to explain, but lacks that protection.
- Whether a library that other repositories may import has a place of its own. It cannot be in `internal/`, and may need a
  `go.mod` of its own.
- Where TypeScript apps (`kind: typescript`) share code. Their packages and builds are kept apart, so this may need more than a directory.
- Whether rdk only documents the place, writes the start of a library, or also has a definition for each one, which would give
  it a description.
- Whether `rdk apply` or a check warns of code elsewhere. Some has a good reason to be, such as a command in `cmd/`, and
  projects that exist already have their own layout.

## B14: External policies: what is left

Policies that several repositories share are built (DD-79). What is left:

- The weekly run cannot look for newer versions of a private source: it only warns.
- Sources on other git hosts.

## B15: Where alarms go, as a matter of policy

**Why.** An organisation usually has one place that alarms should go to. If each repository says where for itself, a new one can
get it wrong or leave it out, and a change of place means a change in all of them.

**What it does.** A policy says where alarms go. An organisation sets it once, and every repository that takes its policies follows.

**What it touches.** `alarm_topic` in the deployment file (DD-58), which each repository has to set for itself: rdk makes no topic to fall back on, and `rdk apply` stops
without one if something has alarms that send. A place from a policy would do instead. Several repositories can share such a policy now (DD-79).

**Open questions.**

- Whether a repository may choose another place, or only the organisation may.
- How a policy names the place. It can differ by account and by type of environment, and its address holds an account's number, which
  policies do not have today.

## B16: In-prod testing: tests that run all the time

**Why.** The tests after a deployment (DD-45) run once, when something changed. Much breaks when nothing
was deployed: a login or a certificate expires, a quota fills, or a service that the project calls changes or goes down. With
little traffic nobody notices until a person does.

**What it does.** Tests run again and again against what is deployed, and someone is told when they fail. "In-prod testing" is
the name of the technique. rdk would do it in **every** environment, `dev` and `stage` included, as DD-9 wants. A fault in the
tests themselves then shows before it reaches production.

**What it touches.** DD-45's kind, `deploy-tests`, if the same tests and the same narrow role can serve both. Something in
AWS that runs them on a schedule, as the pipeline runs only when there is a change. An alarm for a
failure, which goes to the environment's topic as the others do (DD-47). Policies, for how often they run in each type of environment.

**It is also what finds a website that nobody can reach.** The alarm of a `cdn` (DD-65) counts answers in the 500s. A site that nobody can reach has no visits to count, and if the
CDN may not read its bucket, that is a 403. So one of these tests should visit the site from outside AWS's own network, or as near to that as it can.

**Open questions.**

- Whether these are the tests after a deploy, run again, or a set of their own. Those are Go tests that a GitHub job runs.
  `browser-tests` (DD-63) opens a site in Chromium, also in a GitHub job, and could be the visit to a site.
- What runs them: a function on a schedule (DD-70), or CloudWatch Synthetics, which charges for each run and calls its tests canaries.
  That is another thing from the canary deployments below.
- Tests that write. They run in production for ever, so what they make must be told apart from real data, kept out of
  its counts, and cleared away.
- How they log in, where an API wants a login. A test login (DD-49) costs a token for each run, and is off in production unless a
  policy says otherwise.
- How many failures in a row raise the alarm. (`policy/alarms` can already say that `dev` tells nobody.)
- What notices that the tests have stopped running. No result must not look like a good one.
- What it costs, as it is paid for in every environment, used or not (`rdk cost`).

## B17: Canary deployments

**Why.** A deployment changes everything for every caller at once. A fault that the tests did not find then reaches everyone,
and the way back is another commit and another deployment.

**What it does.** A change gets a small part of the real use first. If it does well for a while, it gets the rest. If not, all
use goes back to what was there before, with nobody having to act. This is for whatever a deployment changes, and not only
for functions.

**What it touches.** Every kind, each of which would say how it can be changed little by little, or that it cannot. What AWS
offers differs:

- **Functions:** these wait for [versions of functions](#b47-versions-of-functions). Lambda can split calls between two published versions behind an alias. Everything calls the latest code
  today, so all that calls a function would have to call the alias: APIs, queues, schedules and live updates, the permissions for each,
  and raw Terraform that is given a function's ARN.
- **HTTP APIs:** routes, their checks of the caller and their settings change at once. API Gateway's own canary releases are
  for REST APIs only, and rdk makes HTTP APIs. It would take two APIs, or two stages, and something in front that splits the calls.
- **Web sites** (`kind: cdn`): CloudFront can send a share of the visitors to a second, staging distribution.
- **Queues, schedules and events:** nothing splits these by itself, except through the alias of the function that they call.
- **Tables, buckets and user pools:** there is one, and it holds data. It cannot be split, so a change has to suit the old and
  the new code together.
- **Roles and permissions:** both versions of a function have the same role. To try a narrower one on a few calls takes a second function.
- **Raw Terraform:** rdk cannot see inside, so the module's author would have to say how, or that it is not covered.

It also touches the pipeline, which would wait for the result, and Terraform, which must not see the moving split as a change
to undo. An alarm has to say that the change is bad, which in-prod testing needs too.

**Open questions.**

- Whether each resource moves by itself, or a whole deployment does: a second copy of what can be copied, with one split at the
  front. The second keeps an API and its functions in step, and costs more to build.
- Which kinds come first, and how `rdk apply` or the plan says that a change is one that reaches everyone at once.
- What does the moving. AWS CodeDeploy can do it for functions, and goes back when an alarm goes off, but not for the
  other kinds here. The pipeline could do it for all, and would pay for GitHub minutes while it waits.
- How a fault is seen with little traffic. A tenth of a few calls an hour shows nothing. The tests above could supply calls, if
  they can be sent to the new version.
- Whether a person stays with the old or the new from one call to the next. Lambda picks by chance for each call.
- What going back does about data that the new code has written.
- Whether it happens in every environment, as DD-9 suggests, with the share and the wait from a policy. In `dev` a wait slows
  every deployment.
- When the tests after a deploy run: on the new version before it gets any use, or after it has it all.
- What the repository says after going back. `main` then has code that is not what runs, and the next deployment
  must not bring the fault back unseen.

## B18: A firewall (AWS WAF) for whatever is on the internet

**Why.** AWS WAF looks at each request before it reaches the project, and can refuse it by its address, its country, how many came before it, or because it
looks like a known attack. rdk uses it in one place only: a CDN on CloudFront's Free plan has a firewall, with one rule that
blocks an address that asks too often (`requests_per_address`, DD-54). APIs have throttles, which count all callers together, so one busy address can use up an API for
everyone. Login pages, live updates and pay-as-you-go CDNs have no firewall of the project's.

**What it does.** A policy says, by type of environment, what has a firewall and which rules it has: a limit for each address, AWS's ready-made lists of known
attacks and bad addresses, or countries.

**What it touches.** AWS differs by kind (its documents, read 2026-12-31):

- **CDNs:** the Free plan allows five rules, and rdk uses one. Some of AWS's ready-made rules need a paid plan, which the deploy role may not choose.
- **HTTP APIs:** a firewall cannot be put on one, only on the older REST APIs. It takes a CDN in front, which `kind: cdn` cannot do yet
  ([CDNs](#b26-cdns-what-is-left)), and the API must then refuse whoever goes around the CDN. The other way is to make REST APIs instead.
- **User pools:** one firewall for each pool. It covers the login pages and the calls that need no AWS login. It does not see what people type in the login pages.
- **Live updates:** AppSync takes a firewall, which checks a page as it connects and not each message after that.
- **Permissions:** the deploy role may make firewalls for CDNs only (`WebPolicy`), in `us-east-1`. The others are in the project's Region.
- **Cost:** from 1 February 2027, US$7.30 a month for each thing protected, in each environment, and US$0.60 for a million requests. The Free plan
  includes its own.

**Open questions.**

- Whether it is on by default anywhere, as it costs money when idle.
- What comes first. User pools look simplest, and APIs matter most but need the most work.
- How new rules are tried. AWS can count what a rule would refuse without refusing it. Ready-made rules can take a real request for an attack, such as a message
  that contains code.
- What is logged. A log of refused requests helps to find such mistakes, but holds visitors' addresses, so rdk keeps none for CDNs.
- Whether an alarm goes off when much is refused.

## B19: IAM unit tests

**Why.** rdk writes the permissions, and raw Terraform can add its own. Nothing checks in
a user's repository that the result allows what was meant and refuses the rest.

**What it touches.** The pipeline, not `rdk apply`, which stays offline. The
connection graph, from which most expected results can come: each declared access is
allowed, and nothing beyond it. A place for the user's own assertions, above all what must
be refused. The policy that both deploy roles have (DD-34), which would have to
allow the simulator: `ReadOnlyAccess` did, and it is gone. The comparison
of ways to decide is in `docs/superpowers/specs/2026-12-25-raw-terraform-design.md`, "Tests of IAM":
Access Analyzer's custom checks suit "nothing beyond this" and cost $0.0020 each; the policy
simulator suits "this call is allowed", but cannot have an AWS service as the caller; rdk's own evaluator, in its test suite today, is free and offline but is only a model.

**What the Sandbox tests showed (2026-12-25).** The plan and apply roles can call the policy
simulator, as can a read-only administrator profile. It applies a boundary, attached or
supplied, and agreed with AWS wherever both were tried. It does not find a resource's tags, so
a test must supply them, and nearly everything rdk allows depends on tags. A service's call,
such as EventBridge invoking a function, has to be tested in another way.

**Conditions.** `permissions` and `access` are IAM statements that may have any condition. The
simulator must be given a value for each key in one, or it answers "refused" for the wrong
reason. So a test takes the keys from the graph, tries each met, not met and missing, and says
"not tested" where it cannot make a value. rdk's own evaluator knows a few operators only, and
would need them all.

**Open questions.**

- When to run. A plan does not show a policy that names a new resource, so a first deployment
  can be tested only after an apply, in a development environment.
- Whether a failed test stops the pipeline, and what "not known yet" in a plan means.
- What the user's assertions look like. They need names for resources, not ARNs, and no
  expressions (rule 9).
- Which of a raw module's roles a connection is for, if it has several.
- Whether rdk's evaluator should become part of the product, and be checked against
  AWS's answers.

## B20: Raw Terraform's permissions: what is left

`permissions` (DD-23) leaves these out. None is needed for queues, schedules or HTTP APIs. ECS, VPCs, layers and the
rest are not planned here: an author may ask for anything with a reason, and support for a service
comes as a kind. Another Terraform provider in a module (`archive`, `random`) is not planned either.

- **More than 6,144 characters.** A second policy would hold more.
- **Names with a `*` for the region or account** count only for SQS and EventBridge. Another service whose names
  cannot have a colon could join them.
- **Names of actions and keys** are checked by AWS, in the plan job and the bootstrap, and not by
  `rdk apply`. A list inside rdk would find a mistake sooner, and would need updating.
- **What the deploy roles may read** follows from the services that `permissions` name, and cannot be widened or narrowed by
  itself. Contents that something needs, as `aws_s3_object` does, could be opened as a path of parameters is (DD-34).
- **Adding and removing in one pull request** cannot be deployed; it takes two. `bootstrap.sh` could keep the old
  statements while it adds the new ones. It would have to write a template that no commit has, with the denials that the old
  statements needed (stages, mappings), and the checks would have to know that state.
- **An encrypted parameter in a module is found too late.** AWS makes an `aws_ssm_parameter` of type `SecureString`, and then every plan
  stops until someone deletes it by hand (DD-34). `rdk apply` could look for that type in a module's files, and refuse it. A
  type that comes from a variable or an expression would still get through.
- **No advice for a resource that is removed from a module that remains.** Terraform gives no address for that
  refusal either, and the pipeline looks only at modules that are gone. It shows the refusal without advice.
- **A refusal after the tenth error** is not looked at, so it brings no advice about what is left.
- **A rebase merge that drops the permissions in one commit and the definition in a later one**: the command in the
  advice shows the README from between the two, which may not have the steps.
- **Annotations are slow for very long errors**, as the shell reads them line by line.
- **Stages of REST APIs get wrong advice.** When the deploy role is denied one, the pipeline says that rdk denies it
  whatever `permissions` say. A statement with a reason for `/restapis/*/stages` opens it, as for HTTP APIs, whose advice is
  right.
- **`access` refuses `apigateway:PUT` on `/tags/*`**, and says that rdk adds it. That is so for the deploy role only. A function that
  makes a tagged stage of a REST API needs it, and has to ask for `Resource: "*"` with a reason.

## B21: Published addresses: what is left

A project publishes the addresses of its APIs, queues, user pools, CDNs, live updates and own modules, and others read them (DD-43). Not done:

- **A test in AWS of `external-addresses`**, and of the address of a queue or a module. Two projects with two environments each were tested for an API
  (DD-48) and for a test login (DD-63).
- **An `event-bus` as a target.** There is one since DD-64, and it publishes nothing yet. It joins by saying what it can publish (`kind.AddressSource`).
- **Projects in different AWS accounts.** Parameter Store can share only parameters that cost money.
- **Who reads an address** is not known, so nothing warns before one is taken away that another project uses.
- **The pull request's comment does not show the warning** for a missing address. It is in the log of the plan and of the deployment. The plan's JSON has
  the results of its checks, so the comment could list them.

## B22: Roles that someone outside the account may use

**Why.** A raw module can make an IAM role, and the apply role can hold it only to the path, the names and the
boundary. IAM has no condition on who may use a role that is being made. So a merged module can let another AWS account
use one, and with it do whatever the boundary allows: today, read and write the objects in the project's buckets and the rows of its tables, read its
secrets, start its functions, send to its queues, and more with each new kind. The
review of the pull request is what guards this.

**What could be done:** a warning in the plan of a role whose trust names another account, or everyone. The pipeline
already reads the plan as JSON for its comment. It would print the role's address and nothing of the policy, and say so if
the trust is not known yet. It finds mistakes, and does not stop anyone: a branch can change the pipeline too.

## B23: Queues: what is left

`kind: queue` (DD-44) does most of what this section had learned: the visibility timeout, failures one by one, and a second queue for
what keeps failing. Not done:

- **Stop the plan that deletes a protected queue**, as the pipeline does for a user pool (`check-deletions.sh`). Today AWS refuses the
  deletion, but the function is disconnected first (measured).
- **A delay for each sender,** or one of more than 15 minutes, for which AWS suggests EventBridge Scheduler (DD-72). (Pausing, R25, came with DD-73: an administrator uses the switch of AWS.) For events from a table (R20), see [Events](#b45-events-what-is-left).
- **Strict order (FIFO):** batches of at most 10, no window, and the function must stop at the first failure.
- **A KMS key of one's own** ([B51](#b51-encryption-keys-of-the-projects-own)): a sender needs `kms:GenerateDataKey` (older pages of AWS's say `kms:Decrypt` too), a reader
  `kms:Decrypt`. SQS's default encryption needs neither.

For a queue in custom Terraform, or a change to the kind:

- **Batches** over 10 need a window of at least 1 second.
- **To replace or rename a queue without loss:** a second queue beside it, the senders moved over, wait until the first is empty and
  look at its queue for failures, then remove it.
- **The provider** retries a mapping for ten minutes when the role may not read yet (read in its source, not measured).
- **Access taken away too early** fails in silence: receiving stopped after about four minutes, and the mapping still said
  `Enabled` (measured).

## B24: Schedules: what is left

`kind: schedule` (DD-70) starts functions and sends messages to queues. Not done:

- **Event buses as targets** (DD-64).
- **Cron expressions, days 29 to 31, particular months, and times that come once.**
- **Pausing by hand** that a deployment does not undo. `enabled: false` in the definition is the lasting way.
- **An alarm for a schedule that AWS never tried to run.** That belongs with the [tests in production](#b16-in-prod-testing-tests-that-run-all-the-time), which would see that the work was not done.
- **Newer time zones without a new rdk.** rdk's copy is in `internal/kind/schedule/zoneinfo/`, and someone has to renew it when IANA has a release. Nothing reminds them yet.

## B53: Step functions: steps that use other things directly

Part 2 of `kind: stepfunction` (DD-80), whose steps can only call functions now. The design is `docs/superpowers/specs/2027-01-01-stepfunction-design.md`, and
the deploy roles have the permissions already.

- **`x-rdk-connection` in a step,** for a table, a bucket, a queue, a vector bucket, an AI model, an API, another step function and a project's own Terraform.
- **The limit on Regions** that a function's role has (DD-78), for the step function's role too, once its steps can do more than call functions.
- **`extra_permissions`,** for things that rdk does not manage, with `without_tags: <reason>` for those without the project's tags. An administrator approves them with `bootstrap.sh`.
- The live test has to show whether a step takes rdk's kind of address of an AI model, and whether it can write a file only if there is none.

## B54: Step functions: events, and others who start a job

Part 3 of `kind: stepfunction` (DD-80), of the same design. The deploy roles have the permissions already.

- **Event buses,** in both directions: an event starts a job, and a step sends one.
- **`starters`:** an EventBridge rule or a role outside the project that may start a job, each through a role that rdk makes.
- The live test has to show whether an event arrives as itself or in a list, and whether a step can send to a bus of AWS's newer kind.

In none of the parts:

- **A `Map` that runs each item as a job of its own,** for thousands of items. Its role has to read and stop jobs.
- **Functions in steps that are in JSONPath.** rdk hands over the input in JSONata.
- **Stopping the plan that deletes a protected step function,** as the pipeline does for a user pool. The deploy role may not delete it, so the deployment fails.
- **Versions and aliases,** and moving to new steps bit by bit.

## B55: A first deployment with an alarm on the log of a new function can fail once

**Why.** In a live test on 1 January 2027, AWS refused `logs:PutMetricFilter` to the apply role for a log group that the same deployment had made seconds
before. The next run worked, with no change. The likely cause, which is not proven: `ChangeOwn` allows `logs:*` only by the tags `rdk:project` and
`rdk:environment`, and IAM had not seen those of the new group yet. Until this is done, run the job again.

**What it touches.** The `alarms` module, with a wait or another try. Or `ChangeOwn` in `roles.yaml`, by the log group's name. But the inline policies have hardly
any room (B4).

## B56: A function that gets a table's events has no traces

**Why.** In the same test, three events went from a table through a bus and a queue to a function. X-Ray had no trace of it, and Lambda's own report of each call had no
tracing part, as it has for a function that is called directly. So you cannot follow an event, or find those calls by `rdk_classification`. rdk's relay, which sends a table's
events, has Lambda's default tracing mode, `PassThrough`, and nothing before it gives it a trace to pass on. Most likely it says "not sampled" to the bus, and AWS
passes that along. That is not proven.

**What it touches.** `tracing_config` of the relay in the `dynamodb-table` module (`relay.tf`). `Active` costs a little for each trace, and the relay's role then needs X-Ray's
permissions, which the boundary has already. And what the README says about traces.

## B25: Vector buckets: what is left

`kind: vector-bucket` (DD-67) makes the bucket, and functions make the indexes. Not done:

- **Indexes in YAML**, for a project that knows them beforehand. Terraform cannot set the fields for text search yet
  (hashicorp/terraform-provider-aws, issue 51094 and pull request 51465). Most of an index's settings cannot be changed, so a changed
  definition would delete it with its vectors, and that needs protection first.
- **An encryption key of the project's own** ([B51](#b51-encryption-keys-of-the-projects-own)). It has to be chosen when the bucket is made, and the functions, and S3 Vectors itself, need
  to use it.
- **Access logs**, which say who searched and changed what.

## B26: CDNs: what is left

`kind: cdn` (DD-54) serves the files of one bucket. Not done:

- **A second name that redirects (DD-66),** such as `www.example.com` to `example.com`.
- **An HTTPS record in DNS,** which lets a browser use HTTP/3 from its first visit to a site with a name of its own.
- **Filling in a site's address** where an API, a bucket or a login client has to allow it. Today it is written by hand, and a new name has to be added there first.
- **A site that nobody can reach sets no alarm off.** The alarm (DD-65) counts answers in the 500s, and such a site has no visits. See [in-prod testing](#b16-in-prod-testing-tests-that-run-all-the-time).
- **Emptying the cache.** An app that rdk publishes (DD-59) does not need it.
- **More than one bucket, or an API behind the same address.** The Free plan allows five rules for paths.
- **A `path` on a CDN's connection to a bucket** (the user's), such as `docs-files: [{ path: /docs }]`, which goes with more than one bucket. One that says
  no path is at `/`, as today. To decide: whether `/docs/a.html` is the file `a.html` in the bucket, which is suggested, or `docs/a.html`.

## B27: Domain names: what is left

`kind: dns-zone` (DD-55, DD-66) gives a user pool, a CDN or an API a name of its own. Not done:

- **What the live test left out:** a pipeline in GitHub, a login with a passkey, `dns-roles.sh` a second time after a name has gone, and CloudTrail in the
  zone's account.
- **More for the zones that `bootstrap.sh` makes** (`managed`, DD-77). A person sets the NS record above one, and deletes one that nothing uses. An existing zone can't become rdk's own.
- **More for the names of APIs.** They have [a list of their own](#b28-names-for-apis-what-is-left) below.
- **Taking a name off a CDN without a failed deployment.** AWS holds the certificate for longer than the 20 minutes that Terraform's provider waits, so this waits for
  [the provider](https://github.com/hashicorp/terraform-provider-aws/issues/5307).
- **A name out of one environment only.** A zone with records can't become `none`, and to remove a connection removes the name everywhere.
- **Post-quantum encryption for APIs and login pages.** A CDN has it by itself. An HTTP API takes only the policy `TLS_1_2`, as
  [AWS's post-quantum policies are for REST APIs only](https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-custom-domain-tls-version.html). Terraform's provider
  [can't set the security policy of a Cognito domain](https://github.com/hashicorp/terraform-provider-aws/issues/48731). So the one waits for AWS, and the other for the provider.
- **`by-hand`**, where rdk lists the records and waits; a script of the project's; NS and DNSSEC records in a parent zone; and moving a name to another zone.
- **Names in `rdk explain`**, with where each full name came from.

## B28: Names for APIs: what is left

An `http-api` can have a name (DD-69). Not done:

- **A setting that closes AWS's own address**, if somebody needs it. Functions would need the name then.
- **Several APIs behind one name, by path.**

## B29: Alarms: what is left

Alarms (DD-47, DD-58, DD-65) are for queues, functions, APIs, CDNs, schedules, live updates and the events of tables, and for what functions log. Not done:

- **Different places** for urgent and other alarms. An alarm could name where it goes.
- **Reminders** while an alarm stays on. AWS sends one message when it goes off, and nothing until it is over.
- **Default alarms for later kinds**: tests in production, and canary deployments.
- **A generated Go function that writes the line** which an alarm of the user's own looks for. rdk cannot check that the code logs it.

## B30: The dashboard: what is left

`kind: dashboard` (DD-62) shows the alarms, CDNs, APIs, functions, queues, schedules and tables of one project. Not done:

- **Graphs of `live-updates`** (DD-60), such as messages sent and pages that listen. Only their alarm is there.
- **Event buses** (DD-64): how many events come in, and how many are delivered to each queue. What was not delivered is there already, and so are a table's relay and its unsent events.
- **A link to the dashboard in the message of each alarm**, so that whoever gets one is a click from the graphs. The alarms' modules would need the dashboard's name, and
  not its output, as it refers to them.
- **Graphs of the project's own**, such as what AI models cost. `kind: alarms` has such a number already, but for its limit only.
- **One page for several projects**, such as an app and the API behind it. Each project's deployment knows only its own parts.

## B31: The check job's module check: what is left

`check.sh` looks for each module in `terraform/` that the generated Terraform calls. What it
does not do well, all found in review and none urgent:

- **Without `jq`** it says that it cannot read `main.tf.json`, which is misleading.
  GitHub's runners have `jq`.
- **On a development build** it passes an empty `main.tf.json`, a module directory with no
  `.tf` file, and one that is a symbolic link. `rdk apply` refuses the last two, and with a
  released rdk the check job runs that.
- **After a merge conflict** in `main.tf.json` its advice is only to run `rdk apply` and
  commit. If a module is missing too, the conflict must be resolved first, as `rdk apply`
  says.

## B32: The tests that start Terraform: what is left

- **One provider download for each program serves them all**, and is not tried again, so one network failure
  fails every one of those tests. It should retry.
- **The test that replaces a permission fails slowly.** If the ids clash again, the
  provider retries for five minutes before the test says so.

## B33: Protecting main on GitHub: what is left

DD-26 has what is built. Not built:

- **The pipeline does not say when `main` is not protected.** Its token cannot be sure to see it, and a project may not
  want it.
- **Merge queues.** The pipeline would have to run for `merge_group` too, and decide what a plan means there.
- **The number of approvals in a definition.** It is set on GitHub, and `protect.sh` keeps it.

## B34: A pull request does not say that production will be refused

**Why.** The pipeline refuses to deploy to production if its reviewers are not set up in GitHub. One finds out only
after the merge, once `dev` has deployed. The pull request could have said so.

**What it touches.** The plan job or its comment, and the check in `check-reviewers.sh`. To find out: whether the token of
a pull request's run may read the protection rules of an environment. If it cannot tell, it must not say that all is well.

## B35: Upgrades: what is left

**Why.** DD-25 has what a first release needs. These are left out of it.

- **Pinned defaults (DD-7).** A new version can change resources that are deployed, and only the diff and the plan show
  it. Accepted for v0.x, and to be decided again before v1.
- **Changes that replace a resource by another attribute, or by a name made in a module's locals,** are not found by the upgrade test. It could plan the
  new Terraform over a state of the old, as other tests do for permissions.
- **An apply that was killed between its two renames** leaves the manifest in `.rdk/old`, so the next one does not know the
  version that made the files.

## B36: The code checks: what is left

- **Two runs of `code-checks.sh` at the same time on one computer**, as in two projects, can collide if the provider is not in
  the cache yet. Terraform's cache is not safe for two inits that fill it at once. `terraform.sh` could take a lock.
- **betterleaks stays at version 1.** Version 2.0.3 was tried, and it breaks what projects have. It refuses a `.betterleaks.toml`
  with `[[allowlists]]`, or any other setting that is gone. It ignores the entries in `.betterleaksignore`, which name a commit,
  a file, a rule and a line: its own are SHA-256 hashes of the secret, so every accepted finding comes back. It finds a little
  more, and is faster.
  - To raise it: let a project change its two files with one command, and say in the release what to do. Its report has the hash
    and the place of each finding, so the old entries can be translated. A hash of a weak password can be guessed, and it is in
    the repository. `--log-opts`, `--legacy-print`, `--verbose` and `dir` are gone. `git --revision HEAD --include=merges` finds
    the same as now. `--validate=false --analyze=false` has to be there, as `BETTERLEAKS_VALIDATE` sends secrets out, and `-v`
    now does too.
  - Until then, `scripts/update-versions.sh` holds it at version 1 (`stays_at`), and offers newer ones of that.

## B37: Commands that empty the state bucket

**Why.** The steps to remove a repository delete its state files, but the old versions stay for 90 days, and the delete markers stay for
good. When no other project is left, they use the S3 console to empty the bucket. A command has to delete every version and delete
marker, 1,000 at a time, and only those of the project. The README has such a command for a project's own buckets, where all
of it may go. In the state bucket a mistake deletes another project's state.

**What it touches.** A generated script, such as `remove.sh`, that looks, asks and then deletes. It could do the other steps
of the removal too.

## B38: Secrets in Terraform's state

**Why.** Terraform writes what it manages into its state as plain text, secrets included: marking a value as sensitive
only hides it on the screen. Any branch can read the state of its environments, as the plan of a pull request does.
The bucket keeps old versions for 90 days, so a secret stays there after it is taken out. rdk deals with this case by case.
There is no rule for all kinds, and nothing looks for a secret in state.

**Where one can get in today.**

- **A login app with a secret.** The provider reads the secret to manage the app. People's apps have none (DD-42). A test login's
  first one is in state, and the pipeline replaces it straight after the apply (DD-49).
- **A function's `variables`.** The README says to put no secrets there, and nothing checks (DD-35).
- **Raw Terraform.** A module can make or read any secret: a password, an API key, an encrypted parameter. `rdk apply` warns
  only when its `permissions` name `cognito-idp`.

**What it touches.** `kind: secret` keeps its own value out of state (DD-61). This
entry is for the rest: every other kind's module, raw Terraform, the state bucket and who may read it, and the plan, as a saved one can
hold the same values.

**Open questions.**

- Whether rdk promises that no kind puts a secret that works in state, with a test that holds each new kind to it.
- Whether to use Terraform's ephemeral values and write-only arguments, which are never stored. Write-only arguments need
  Terraform 1.11, and rdk's modules ask for 1.10 or later. Only some resources have them.
- Whether something looks through the plan or the state for secrets, and then warns or stops the deployment. It must not print what it finds.
- Whether a pull request's plan needs all of the state, or its role could read less.
- Whether the bucket should use a KMS key of its own. That adds a second permission to read state, but the plan role would need it too.
  OpenTofu can encrypt state itself, and Terraform cannot.
- What to do once a secret has been in state: replace it first, as the old versions still hold it, and perhaps delete those.

## B39: Tests of what was deployed: what is left

**Why.** `kind: deploy-tests` (DD-45) can call an `http-api` with a role or a test login (DD-49), and another project's API (DD-48). Some things that a project wants to test need more.

**What it touches.**

- **A login for tests whose user pool is in another repository.** In the pool's own repository they have one (DD-49).
- **Types for the answers.** A test reads JSON into a type of its own. The types that rdk makes from the document are in the function's
  package, which has more than a test should import.
- **Other targets,** such as a function without an API, or a bucket.

## B40: Tests in a browser: what is left

**Why.** `kind: browser-tests` (DD-63) opens a deployed site in Chromium. All three parts of its design are built.

- **`deploy-tests` with the login of another project.** They cannot connect to an `external-user-pool` yet. rdk refuses a call with a login token through an `external-api`, for functions and tests alike. To allow it for
  tests, rdk has to know which pool the other API takes and which scopes the login has, and neither is published.
- **A refusal at the plan, and not in the tests, where the other project does not name this one.** The names are in a tag of the pool, which the plan role cannot tie to a name. The published value could have them too.
- **An app that checks the signature of its ID token.** rdk gives it one without, as only Cognito has the key. rdk could make a key, and answer for the pool's list of keys too.
- **What only Cognito's own pages can show:** the pages, passkeys, and whether the return addresses are right. rdk could compare the address that the app asks for with `return_to`, though not Cognito's own copy.
- **`go-vuln` for the program that gets the token.** It is a Go module of its own in `rdk-managed/browser-login/`. A project that has other Go code looks at it too. One without runs no checks of Go, so there only
  rdk's own check, at the same versions, and GitHub's alerts look at it.
- **Tests in a browser on every push,** against a stand-in for the API. They could use the same container.
- **The engines of Safari and Firefox.** The image has them. Each needs its own way through the relay.
- **Other npm packages in the tests,** such as checks for people who use a screen reader. They need a `package.json` and a lock file of the project's own, as an app has.
- **Playwright's types for an editor.** An editor finds the tests' own files, and not `@playwright/test`, as nothing installs it outside the container. `ts-lint` finds what is wrong.
- **A site behind a proxy of a company.** The relay connects by itself, and does not use the computer's proxy.
- **An address with a path.** `settings_allowed_addresses` can have one, and the relay sees only the host and the port. So a test can reach all of that host.
- **Hosts that Chromium asks for by itself.** None was seen in the tests of the design. If one is refused one day, the log names it, though no test asked.

## B41: Web apps in TypeScript: what is left

**Why.** `kind: typescript` (DD-52) checks, tests, builds and publishes (DD-59) an app. These are left out of its first version.

- **Calls to an API from `typescript.sh dev`.** A page at `localhost` cannot call the API of an environment, unless that allows it (CORS). A relay to
  one address that the definition names could pass them on. That gives package code its first way out, so it needs a design.
- **The service worker in `typescript.sh dev`.** Only a build makes it.
- **A list of the files that were built,** for a service worker that puts them in the browser's cache.
- **An app whose settings change gets them only when somebody deploys.** Nothing looks at the address in between.
- **Settings from a place that needs a login,** such as SSM or a private bucket. They come only from an https address that everyone can read (DD-59).
- **Hosts without a scheme in an app's settings.** Where the sample has an address, `evil.example` is refused. In another field it is no address by rdk's rule, and could still end up in one that the app puts together.
- **Other files in the bucket of an app.** It is the app's alone. A list of folders to leave alone could let in files that people upload.
- **Going back without a new build.** It is a revert in a pull request, so it takes as long as any deployment.
- **Dependabot for the app's packages.** Until then a person runs `typescript.sh update`. Dependabot would have to make the lock file just as rdk's pnpm
  does, or the check refuses it.
- **Plugins of Vite or the linter, and more than one page in an app.** Both need settings of the project's own, and a plugin is package code
  that runs in the build.
- **GitHub's setting that keeps a job from its cache** (`cache-mode: none`). The build job uses no cache, but the setting would hold a package to that
  if one got out of the container. zizmor knows the setting, and actionlint 1.7.12 refuses it.
- **Node stays at version 24** in `scripts/update-versions.sh`, until a person raises the major version there.
- **GitHub may warn of rdk's own packages** in a project, as it reads `rdk-managed/typescript/pnpm-lock.yaml`. Only an upgrade of rdk raises
  them.
- **`innerHTML =`** is reported by no linter that was tried.

## B42: Calls to an API of another project: what is left

**Why.** A project can call an API of another project (DD-48), with requests that its own code signs.

**What it touches.**

- **A file in a private repository, and the check in a real pull request,** which the live test did not cover.
- **A login for the check on pull requests,** so that it can read a document in another private repository. The job has no secrets on purpose, as
  it runs what a pull request says.
- **Branch names with a slash** in an address on github.com. The address does not say where the name ends.
- **Schemes of AWS's older kind** (`x-amazon-apigateway-authtype: awsSigv4`). A document with one has to say `type: http` and
  `scheme: aws4-hmac-sha256`.
- **A ready-made client,** which signs its requests, and types for the answers.
- **Calls with a login token,** for a function that acts for a person.
- **Projects in other accounts.** The API itself would have to let them in, or a role there.
- **A list of who may call,** kept by the API's owner. Today any project in the account can give itself a call that takes signed requests, and
  only its own pull request shows it.
- **Different `where` values in one connection.** An `http-api` takes one entry for each target, and so one value for all its calls.
- **Who may open a route.** The deploy role may open any route of its environment's APIs, as AWS shows IAM no path. If that ever changes, hold
  it to `GET /openapi.json` and the calls that the API's document opens (DD-56).

## B43: Warn when a secret is old

**Why.** A `kind: secret` keeps its value until a person sets another (DD-61). Nothing says that one was set years ago, or that a value that was replaced
was never ended, so functions still accept it.

**What it touches.** The pipeline looks at the settings of each secret after a deployment (`check-secrets.sh`), and those have the dates. What is to be decided: from when
a secret is old, whether that is a policy by type of environment, and who is told. A deployment can be months away, so the weekly run is a better place, but it
has no login to AWS today.

## B44: Live updates: what is left

**Why.** `kind: live-updates` (DD-60) tells open pages that something happened. These are left out of its first version.

- **A domain name of the project's own,** in place of AWS's. The address is AWS's own, and changes if the definition gets another name.
- **Sending from another repository.** `published-addresses` publishes where to send, but no other project's boundary allows it. An `external-api`
  is the model: a definition that names the other project's channels, and a client for them.
- **Cutting off a listener.** The check runs once, and AWS has no call that ends somebody's connection. If it gets one, a function could use it when
  someone loses access.
- **Code for the page:** to connect, listen, connect again and catch up. It could be a package for `kind: typescript`.
- **A warning in the plan** when an address goes for good, as for a CDN. Until then the list of changes is what shows it.

## B45: Events: what is left

**Why.** Events from a table (DD-64) were built in three parts: the bus with the permissions, the table's connection, and the queue's. The design is
`docs/superpowers/specs/2026-12-31-events-design.md`.

A trial and the live test in AWS passed on 31 December 2026. The live test did not show these:

- **A row that really expires,** as AWS can take days to delete one.
- **All subscribers deleted without `-parallelism=1`.** If that works, `apply.sh` need not be so slow when a whole project goes (9 minutes for 47 things).
- **The alarms for a relay that is behind, and for one that crashes.**
- **An event of over 1,000,000 bytes,** which leaves a note and an alarm.
- **A table's `filter` for one exact number that is very large or very small.** AWS compares the text of the number there, and rdk writes all its digits. If DynamoDB
  sends an exponent (`1E-100`), the filter never passes. `refine` compares the numbers themselves.
- **The pipeline on GitHub.** The test applied the Terraform by hand.
- **The boundary with `UseOwnTagged`,** which put five statements in one after the test. A test in the repository finds that it allows the same.

Part 2 left these for later:

- **A smaller alarm for the wait.** It needs two metrics of SQS, as the age of the oldest message leaves out one that was tried three times.
- **The relay in the look for vulnerabilities, in a project without Go code of its own.** There no check of Go runs. In any other, `go-vuln` looks at the relay too.
- **Traces of the relay** in X-Ray, as a project's functions have.
- **More events than a function's 4,096 bytes of variables have room for.** `rdk apply` refuses them. The times to try could go in the zip, once for each environment.
- **An alarm for a relay that AWS cannot call at all**, such as after someone took its role away. AWS then gives no numbers.

Part 3 left these:

- **The provider's own resource for a subscriber,** once there is one. It may wait its turn by itself, and then neither the chain nor `-parallelism=1` is needed.
- **A look at the function's type.** `rdk apply` knows what an event has, and could say which field of the Go type it never fills. Or it could write the type, once.
- **More than 10 entries for a queue.** They would need a second alarm.

And these are left out of all three:

- **Queues in other repositories, and in other accounts.** The bus will publish its address for this (`kind.AddressSource`).
- **Functions that send their own events.** The boundary allows it already.
- **Other listeners,** such as a function without a queue.
- **Events in strict order.**
- **A command that sends undelivered events again.** Until then it takes a few commands by hand, which `rdk-managed/README.md` has.

## B46: TypeScript for AppSync

**Why.** The user asked for it (2026-12-30), with the design of live updates (W15, DD-60). There, a Go function decides who may listen to
what. AppSync can run such a check itself, as a small program in JavaScript that reads a table directly. That needs no function, so nothing
has to start first: in a trial, a start took listening from 0.4 to about 1 second. If rdk ever gets a kind for GraphQL, its resolvers
are programs of the same sort.

**What it would be.** The project writes TypeScript. rdk checks it, makes JavaScript of it, and deploys that with the API.

**What it touches.**

- **AppSync runs no TypeScript,** and only [a part of
  JavaScript](https://docs.aws.amazon.com/appsync/latest/eventapi/runtime-reference-overview.html): for example no `async` and no access to the network.
  So a program needs settings and checks of its own. AWS has a plugin for ESLint that finds what is not supported, and rdk uses oxlint.
- **The tools and the box of `kind: typescript`** (DD-52), which already compile code with pinned tools and keep packages from tokens. A check
  for AppSync should need no package but AWS's `@aws-appsync/utils`.
- **Tests.** AWS runs a program for a test with `appsync:EvaluateCode`, which needs an AWS login. The pipeline's test job has none, on purpose, so the tests need
  a stand-in.
- **Whose rows it may read.** A function's `limits` (DD-37) narrow its credentials for each call. AppSync reads the table with one role for every
  caller, so IAM can hold it to a kind of row, such as `LOGIN#`, but not to the caller's own.
- **The definition of live updates,** where such a program would stand in place of `function`. Channels, messages and pages stay as they are.

## B47: Versions of functions

**Why.** Everything calls a function's latest code today. So a deployment changes it for every caller at once, and the code that ran before is
no longer in AWS. Lambda can keep numbered versions, each with its code and settings as they were, and an alias, which is a name that points at one of them.
[Canary deployments](#b17-canary-deployments) of functions need both. The user asked for this entry (2027-01-01).

**What it would give.**

- **Canary deployments:** an alias can split the calls between two versions.
- **Going back fast:** the alias points at the version before, with nothing to build.
- **Long jobs that end with the code they began with.** With Step Functions, a running job keeps its old steps after a deployment, but the functions that
  it calls run the newest code, unless its steps name a version.

**What it touches.**

- **The module of `kind: lambda`,** which would publish a version for each change and make the alias.
- **Everything that calls a function,** which would call the alias: APIs, queues, schedules and live updates, with the permission for each. An alias has an ARN of
  its own, and a permission for the function alone does not cover it.
- **Raw Terraform** that is given a function's ARN.
- **An upgrade of a project that is deployed,** which changes what each caller calls. It should lose no request and no message.
- **Alarms and the dashboard,** which count a function as a whole. A canary has to tell the two versions apart.

**Open questions.**

- Whether every function has versions, or only one whose definition or policy asks.
- How long old versions are kept, and what deletes them. They count towards a limit on code for the whole account.
- What does not go back with the code: a function's role, and the secrets, tables and buckets that it uses, are the same for all versions.
- Who moves the alias. If something other than Terraform does, Terraform must not see that as a change to undo.

## B48: Audit report

**Why.** rdk refuses what is unsafe, and lets a project depart from that where it says so. These bypasses are spread over many files, and each is looked at once, in the
review that lets it in. Nothing shows all of them together, or which are still there a year later. Someone who answers for several
projects has to read each repository. The user asked for this entry (2027-01-01).

**What it does.** Each project sends a report about itself to one place. It serves compliance, and also shows what is deployed and what infrastructure there is:

- **Every bypass**, with its reason, where one is written. This matters most.
- **The deployment:** the commit, the version of rdk, the environment, when it was, and who approved it.
- **The infrastructure:** the definitions, the settings that hold in each environment, as `rdk explain` shows them, and the connections.

**Maybe it can also refuse.** The report goes out at the start of the pipeline, to an endpoint and not only a store. If that answers "don't do that", the
pipeline fails before it changes anything. The decision is then made outside the repository, where nobody who writes the definitions can override it. That could also
be the answer to rules that no definition may break (DD-7's mandates), which [account-local buckets by policy](#b1-requiring-account-local-buckets-by-policy) waits for.

**The bypasses that exist today:**

- **Permissions:** a statement of raw Terraform that is not held to the project's tags (`without_tags`, which has a reason), and the `permissions` and `access` of its
  modules as a whole. Raw Terraform is itself a way around the kinds.
- **Open to anyone:** the calls of an API that need no login (`x-rdk-auth: open`).
- **Protection turned off:** `deletion_protection: false`, in a definition or as a policy's default, and a bucket that is not `account_local`.
- **Checks:** vulnerabilities that are accepted until a day, with a reason (`.govulncheck-accept`, `.osv-accept`), secrets that are accepted (`.betterleaksignore`,
  `.betterleaks.toml`), packages that are used before they are 7 days old (`new_packages`, with a reason), rules that an OpenAPI document leaves out
  (`x-lint-ignore`), and comments and settings files that switch off rules of the other checks.
- **Policies that loosen a default,** such as test logins in production (`allow_test_logins`), or alarms that are not sent.
- **Production without reviewers** in the deployment file.

**What it touches.** Every kind and check, which would say what counts as a bypass, so that a new one cannot be forgotten. A policy that names the place, as in
[where alarms go](#b15-where-alarms-go-as-a-matter-of-policy). An organisation can set the place once and share that
policy with its repositories (DD-79). The deploy roles, which have no permission for such a place today. It is probably in another account.
Exceptions for where data may be (R32 of jmail-core's requirements), once rdk has them.

**Open questions.**

- Where it is made and sent: in the pipeline? `rdk apply` knows the definitions and policies, and stays offline. Only the pipeline knows what was deployed, and has a login to AWS.
- When: after each deployment, or also on a schedule. A project that nobody deploys has accepted vulnerabilities whose day passes.
- What the place is, such as a bucket, or an endpoint if it can refuse, and what the format is. Something has to read reports from many projects and several versions of rdk.
- What happens when the place cannot be reached, or is slow: whether the deployment stops, or goes on with a warning. If it stops, a fault there holds up every project.
- Whether a second report follows at the end. One at the start says what is about to be deployed, and not how it went.
- Whether a pull request asks too, so that a refusal is seen before the merge. Its check job has no login to AWS and no secrets, on purpose. Its plan job has a login that
  can only read.
- What notices a report that is missing. Whoever can change the pipeline can take the step out, so the receiver has to know which projects to expect.
- What a refusal says, and how someone gets an exception.
- What must stay out: secrets, and the text of a finding that could hold one. The report has account numbers, and a list of weak points, so few should read it.
- Whether a project can change or delete a report once it is sent. A compliance report should be safe from that.
- Whether a pull request shows the bypasses that it adds or takes away.
- What happens inside raw Terraform, which rdk cannot see. The report must say so, and not look complete.

## B49: Check data in flight against its classification

**Why.** Data classification, which is being discussed with data residency (R32 of jmail-core's requirements), is to say what class of data goes where. That is only what
people wrote down. Code can send something else, by mistake or after a change, and nothing would notice. The user asked for this entry (2027-01-01).

**What it does.** It looks at data as it is sent, and finds what does not match the classification: a message with a person's address in it, on a connection that
is said to carry none.

**What it waits for.** The classification itself (R32), as there is nothing to compare with before. It may also depend on [shared schemas](#b50-schemas-defined-in-one-place): if each field
has a class, a check has to find only what is not in the schema, or is in the wrong field. Without them it can only guess from what a text looks like.

**What it touches.** The code that rdk makes for functions, which sees each request, answer and message already, and the relay that sends a table's events. Raw Terraform and
calls that a function makes by itself go past both, unless rdk supplies the client for them.

It is there to find accidents. It is no guarantee against somebody who wants to get data out.

**Open questions.**

- Whether it looks at everything, at a sample, or only in the tests after a deployment and at data made for tests. Looking costs time in each call, and money.
- How it knows what data is. A pattern finds an email address, and not a name or what a letter is about. A service or a model finds more, but is then one more place where the data goes.
- What happens on a match: a log line and an alarm, or the data is stopped. A wrong match that stops a real message does harm.
- What a finding says. It must name the connection and the field, and never hold the data itself.
- Whether other ways are enough: a marked value that the tests after a deployment send through, to see where it ends up, or the data protection of CloudWatch Logs,
  which finds patterns in logs only.
- Whether the findings go into the [audit report](#b48-audit-report).

## B50: Schemas defined in one place

**Why.** What goes over a connection is described in several ways today. An API has an OpenAPI document, with schemas that rdk checks each request against. A queue's messages
have a Go type of the project's own, and a schedule's `message` is JSON that rdk cannot check against that type. Live updates name a type for each channel's messages, and a table's events
have named fields. So two sides of a connection can disagree,
and nobody knows until a message fails. The user asked for this entry (2027-01-01).

**What it does.** A project defines its schemas in one place, and a connection says which of them it uses. rdk makes that easy where it can. For a function, it makes the Go types
from the schema and checks what comes in, as it does for an API's calls.

**What it touches.** A new kind of definition, or a directory of schema files. The connections of queues, schedules, event buses, tables' events, live updates and functions, which would name a schema.
The making of Go types and the library that checks requests, which exist for OpenAPI. TypeScript apps, which could have types from the same schemas.
[The check of data in flight](#b49-check-data-in-flight-against-its-classification), which would gain from it.

**Open questions.**

- Which format. JSON Schema is close to what OpenAPI has, so the same tools could serve both.
- Whether an OpenAPI document can refer to a shared schema, so that an API and a queue have the same thing described once.
- Whether naming a schema is optional. The Go types that projects have today must keep working.
- Which changes to a schema are safe while old messages wait in a queue, or while the two sides are deployed at different times, and whether `rdk apply` refuses the others.
- Whether another repository can use a project's schemas, through `rdk fetch` or as [external policies](#b14-external-policies-what-is-left) are shared.
- Whether a field can have a class for data classification, and other marks such as "never in a log". rdk could then work out what a connection carries, and people
  would have less to write.
- Whether the [schema for traces](#b12-a-schema-for-traces-across-a-repository) is one of these, or something of its own.
- What a connection to raw Terraform or to something outside rdk does with a schema, as rdk makes no code there.

## B51: Encryption keys of the project's own

**Why.** Everything that rdk stores is encrypted with a key of AWS's, at no charge. Some rules ask for a KMS key that the project owns: then it decides who may
decrypt, each use of the key is in CloudTrail, and to turn the key off closes all the data at once. No kind can use such a key today. Data classification
(R32 of jmail-core's requirements) is to have a level for this, `own-key`. rdk will refuse that level as not supported yet until this is built. Nothing else
in R32 waits for it. The user agreed to make it an item of its own (2027-01-01).

**What it does.** A project has a key, and its stores use that one in place of AWS's.

**What it touches.**

- **Every kind that stores something:** buckets, tables with their backups, queues, secrets, vector buckets, event buses, user pools and logs, as far as AWS allows it for each.
  Some, such as a vector bucket, take a key only when they are made.
- **The permissions of whoever uses a store.** Each function needs the key too, and so do AWS's services that read or write for it, such as a CDN that serves a bucket.
- **The deploy roles.** They would make and look after the key. They may not decrypt with it, as they may read nothing that is stored (`NeverDecrypt`, DD-34).
- **Protection.** Data whose key is deleted is gone for good, backups included. AWS waits 7 to 30 days before it deletes one.
- **Cost:** US$1 a month for each key, up to US$3 once it has been rotated, and a charge for requests (AWS's prices, read 2027-01-01). It is paid in each environment, used or not.

**Open questions.**

- Whether rdk makes the key, or takes one that someone else looks after, perhaps in another account.
- One key for an environment, or one for each store or each class of data. More keys keep things apart better, and cost more.
- Where it is chosen: in a definition, in a policy by type of environment, or only by the classification.
- What happens to a store that exists already. Old files in a bucket keep the key that they were written with.
- Whether logs, and the bucket for Terraform's state ([secrets in Terraform's state](#b38-secrets-in-terraforms-state)), are included.
- How another project that reads a store, or sends to a queue, gets to use the key.

## B52: Settings for logs and traces

**Why.** rdk makes logs and traces by itself, and no definition stands for them. So there is no place for anything that a project wants to say about them. The one setting
that exists is how long logs are kept (`log_retention_days`), and only for functions and APIs. The numbers of a CDN and the relay of a table's events keep their logs for
30 days, whatever anyone wants. A function's traces are always on, with no setting. The user found this gap (2027-01-01) while data classification was being discussed (R32 of jmail-core's requirements): logs and
traces hold data too, and nothing can say of which class.

**What it does.** Logs and traces get a place of their own for settings, with a default from a policy as everything else has. What would go there:

- **What they may hold:** their data classification, and the statement that somebody checked it.
- **How long they are kept,** for every kind that has logs.
- **How much is recorded:** the least level of a log line, and which share of the calls is traced.
- **Hiding personal data** as logs arrive, which CloudWatch can do.
- **An encryption key** of the project's own ([B51](#b51-encryption-keys-of-the-projects-own)).
- **Where they go,** if a project wants them somewhere other than CloudWatch and X-Ray.

**What it touches.** Every kind that makes a log group or sends traces, and `rdk explain`, the README and the connection graph, which do not show them as places where
data goes. The code that rdk makes for a function, for levels and sampling. The deploy roles, for each new setting in AWS.

**Open questions.**

- What the place is: a block in each definition, such as `logs:` on a function, a kind of its own, or only a policy.
- Whether logs and traces are connections like any other, to a destination with settings of its own, and to one that rdk makes if nothing is said. Their settings and
  classification would then have a place without new fields on every kind.
- Whether one setting holds for a whole project, with exceptions for single resources.
- Whether `log_retention_days` moves there. That would change definitions and policies that exist.
- Whether R32 needs all of this first, or only the place for a classification.
- Whether [the schema for traces](#b12-a-schema-for-traces-across-a-repository) belongs to the same place. It says which fields there may be, and this says how they are kept.
- What to do for logs that rdk cannot set, such as those of raw Terraform.

## B57: A second permissions boundary

**Why.** Every role that rdk's modules make has the same permissions boundary (DD-22), and a role can have only one. So the boundary cannot be divided over several policies, as the deploy roles' permissions were (DD-81). It
has 5,062 of IAM's 6,144 characters, so about 1,082 are left. What a project asks for with `access` (DD-23) uses the same room, so each kind that needs more there leaves less for projects. Encryption keys of the project's own
([B51](#b51-encryption-keys-of-the-projects-own)) would need some of it too.

**What it does.** Roles that are not a function's get a boundary of their own. Those are the roles with which an AWS service does something for a project, such as EventBridge delivering to a queue, its Scheduler
starting a function, AppSync asking one, or a step function calling its steps. Each of the two boundaries then leaves out what only the other's roles need.

**What it touches.**

- **The roles stack:** the second policy, its name from the naming policy, and `KeepRdk`, which has to protect it. `ChangeOwnRoles` asks for the one boundary by name, and would have to take either. `RolesVersion` goes up.
- **Every module that makes such a role,** and what gives the boundary to them.
- **`access`:** whether it goes in the functions' boundary only, or in both, and how `rdk apply` counts the room.
- **The checks that compare:** the test of the boundary against every connection, and the pipeline's check of the deployed boundary.

**Open questions.**

- How much it would free. Most of the boundary is for functions, so this has to be measured first.
- Whether the apply role could then give a role the wrong one of the two. IAM can ask that a role has one of them, and not which kind of role it is, unless the names say so.
- How roles that are deployed already get the other boundary. The apply role may not change the boundary of a role today (`Never`), so they would have to be made again.
