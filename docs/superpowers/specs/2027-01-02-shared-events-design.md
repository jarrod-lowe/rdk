# Events to another project's queue

**Status:** approved on 2 January 2027 (DD-91, called R34 in the requirements that it comes from). **Part 1, the bus's side, is built, and its live test in AWS passed** on 2 January 2027 ([what it showed](#what-the-live-test-showed)). [What building it changed](#what-building-part-1-changed) is at the end, and holds where it differs from the rest. It builds on events within one project (DD-64), which were tested in AWS.

A queue can ask for events from another project's bus, in the same AWS account and environment. The bus says which events others may have, and doesn't have to name who they are. The listening project owns everything else: what joins the queue to the bus, its permissions, its failure queue and its alarms. A project without rdk can listen too.

## One event, all the way

A user presses Send. Core records that in its table, and `jmail-email` has to hear about it. These are all the files involved, in the order that the event travels. The event, its fields and the rows are examples.

### In jmail-core

1. What the event looks like, in `schemas/action-requested.yaml`:

```yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: A user asked for something to be done to a message
x-rdk-data-classification: internal
type: object
required: [account, action, type]
properties:
  account: { type: string }
  action: { type: string }
  type: { type: string }
```

2. The table sends it to the bus, in `rdk/main.yaml`:

```yaml
kind: dynamodb-table
name: main
description: Everything core stores as rows, in one table
data_classification: protected
connections:
  events:                              # the bus below
    - event: action-requested
      schemas: [action-requested]      # the schema above
      data_classification: internal    # the table is protected, but this event is not
      classification_lowered_from: protected
      classification_reason: Only IDs, and the name of the action
      filter:
        new:
          eventNames: [{ has_item: action.requested }]
      reshape:
        account: ${new.account}
        action: ${new.action}
        type: ${new.type}
```

3. The bus lets `jmail-email` subscribe to it, in `rdk/events.yaml`:

```yaml
kind: event-bus
name: events
description: What happened in core, by IDs only
data_classification: internal
subscribe_permissions:
  - events: [action-requested]
    granted_to_roles:
      - tags:
          rdk:project: [jmail-email]
          rdk:environment: ["${environment}"]
```

### In jmail-email

4. Where core's bus is, in `rdk/core-events.yaml`:

```yaml
kind: external-event-bus
name: core-events
description: What happens in core
data_classification: internal
bus_arn:
  published_by: { project: jmail-core, bus: events }
events_file: https://github.com/acme/jmail-core/blob/main/rdk-managed/events/events.json
```

5. The queue subscribes to the bus and hands each event to a function, in `rdk/outgoing.yaml`:

```yaml
kind: queue
name: outgoing
description: Messages that a user asked to send
data_classification: internal
connections:
  core-events:                         # in: from core's bus, above
    - events: [action-requested]
      filter: { type: [email] }
  send:                                # out: to the function below
    - schemas: [core-events/action-requested]
```

6. The function, in `rdk/send.yaml`:

```yaml
kind: lambda
name: send
description: Sends the messages that users asked to send
data_classification: protected
```

The rest of this document explains each part.

## Three choices (all approved)

1. **A queue that connects late catches up.** It first gets the matching events that the bus still holds, 14 days of them by default, and then new ones. This is what makes "either project first" lose nothing. For jmail, if `jmail-email` connects a week after `jmail-core` starts sending, it gets a week of requests to send mail, so its code has to decide whether an old one should still go. A policy can choose new events only.
2. **The bus says which roles may have its events, by describing them:** their tags, name or path. There is one way for every project, with rdk or without, and nobody is let in unless an entry fits. Events that aren't shared stay with the bus's own project.
3. **A queue whose bus isn't there yet deploys, with an alarm that stays on until it is connected.** A policy can turn the alarm off.

## What you write

In the project with the bus, on the bus itself:

```yaml
kind: event-bus
name: events
description: What happened in core, by IDs only
data_classification: internal
subscribe_permissions:
  - events: [action-requested]
    granted_to_roles:
      - tags:                                  # an rdk project
          rdk:project: [jmail-email]
          rdk:environment: ["${environment}"]
      - path: [/other-app/]                    # one without rdk
        name: ["other-app-${environment}-*"]
```

- **This grants the right to subscribe. It isn't the subscription.** That is in the other project, on its queue, and nothing is sent until it is there.
- **The role is the one that creates the subscriber,** which is the other project's deploy role. AWS checks it then, and not for each event.
- **A role has to fit everything in one entry of `granted_to_roles`.** Any one entry is enough, and so is any one item of a list.
- **Each entry needs at least one of `tags`, `path` and `name`.** `*` works in `path` and `name`.
- **`${environment}` is the bus's own environment.** A value can also differ by type of environment, as elsewhere in rdk.
- **To let in every rdk project of the environment,** write only the tag `rdk:environment`. Every rdk deploy role already has it, and `rdk:project`.
- rdk turns this into the bus's policy, and lets no other project in. The bus's own project needs no entry.
- rdk publishes the bus's address itself, so `addresses.yaml` doesn't change.
- Each entry can have a `data_classification`.

In the project with the queue:

```yaml
kind: external-event-bus
name: core-events
description: What happens in core
data_classification: internal
bus_arn:
  published_by: { project: jmail-core, bus: events }
events_file: https://github.com/acme/jmail-core/blob/main/rdk-managed/events/events.json
---
kind: queue
name: outgoing
description: Messages that a user asked to send
data_classification: internal
connections:
  core-events:
    - events: [action-requested]
      filter: { type: [email] }
  send:
    - schemas: [core-events/action-requested]
```

`published_by` means that each plan reads the ARN from Parameter Store, by default at `/published/<environment>/jmail-core/events/arn`. The listener's own naming policy gives that path, so both projects need the same one.

**Each source has a key of its own, so others can be added later,** such as `ssm_parameter: /other-team/prod/bus-arn`. That isn't built now.

`action-requested` and its field `type` are examples. Core's bus sends only `message-stored` today.

The queue's connection has the settings it has for a bus of its own project (`events`, `filter`, `retry_policy` and `alarm_policy`), plus `start_policy` for choice 1. Policies come from the queue's project. Your code sees no difference between the two kinds of bus.

## Schemas

This uses schemas as rdk is getting them (B50, DD-89). An event's schema is named once, where the table sends it, and travels with the event to whoever subscribes.

- **The events file carries the schema of each shared event,** complete, in standard JSON Schema. A project without rdk can use it too. Schemas of events that aren't shared stay out of it.
- **The listener gets the Go type from it.** `schemas: [core-events/action-requested]` names the source and the schema, as for schemas of another repository.
- **`rdk apply` compares** the event's schema with what the queue's function takes, and a filter's fields with the schema.
- **A schema stays optional.** An event without one is shared with its field names only, and the listener writes its own type. The policy for schemas can require one, with its finding `no_schema`.
- **Nothing checks the events themselves as they arrive.** That is B58.

## Data classifications

This uses classifications as they are (DD-78). Sharing an event counts as sending data out of the bus, so both sides say what it is.

- **On the bus,** each entry has the bus's classification, unless it states another. Lowering it needs a reason. A schema with a stricter field is an error, as elsewhere.
- **The events file carries it** for each event, and for the fields of its schema.
- **On the listener,** `external-event-bus` has a `data_classification`: what this project is prepared to get. `rdk apply` checks that the event's can become it, and that it can become the queue's.
- **Both projects need the same names,** which a shared policy source gives them. A name that the listener doesn't know is an error. A project without classifications skips all this.
- **rdk can't check a listener without rdk.** It sees the classification in the events file, and the review of `subscribe_permissions` is what decides.

## A project without rdk

It makes its own subscriber (AWS's name for what joins a target to a bus), with any tool, and can send the events to anything that AWS allows. It needs three things:

1. **The bus's ARN,** from Parameter Store, at `/published/<environment>/<project>/<bus>/arn` by default.
2. **A role that fits an entry in `granted_to_roles`.** That is the role that creates the subscriber.
3. **Its own permission** to create a subscriber on that bus, and a filter that names the events it wants. AWS refuses it without such a filter.

The events file in the bus's repository lists the shared events and their fields. What happens when its deliveries fail, and its alarms, are its own to set up. rdk's README will have an example in Terraform.

## Only the events it named, with only the chosen fields

- The bus holds only what `reshape` wrote, as now. Nothing new leaves the table.
- AWS picks events by name and filter before anything reaches the queue.
- `rdk apply` in the bus's project writes `rdk-managed/events/<bus>.json`: each shared event's name, schema and classification, and not who listens. `rdk fetch` copies it into the queue's project, as it does for APIs.
- `rdk apply` then refuses an event that isn't shared, or a filter on a field that the event doesn't have. This matters because a misspelt name would otherwise deliver nothing, silently.
- On each pull request in the queue's project, a changed or removed event that it uses fails the check. Other changes only warn.
- **AWS enforces the sharing too.** rdk writes a policy on the bus that refuses anyone else's subscriber if it asks for an event that isn't shared, names no event, or belongs to someone who isn't allowed. That covers custom Terraform and projects without rdk.
- AWS can't check what a filter says about an event's fields. If only some values may be shared, they need an event of their own.

## Either project first

| Order | What happens |
| --- | --- |
| Bus first | The queue connects at its own first deployment, and catches up |
| Queue first | It deploys without the connection, warns, and its alarm is on. Its next deployment after the bus is published connects it, and it catches up |
| The address disappears later | The queue's deployment stops, so that the connection isn't removed by accident. Until then events keep arriving. Once the connection is out of the queue's definition, a deployment removes it, [also if the bus isn't shared any more](#a-bus-that-stops-being-shared) |
| The bus is to be deleted or replaced | AWS refuses while any queue is connected. Each queue's project has to remove its connection first |
| The queue's project goes | Nothing is needed in the bus's project |

A queue doesn't connect by itself when the bus appears: it needs another deployment. The bus's project only has to have the events file in its repository for the queue's project to be written.

## Nothing is lost

| What fails | Where the events are | Alarm |
| --- | --- | --- |
| The bus can't be reached by its own table | As now, in the bus's project | As now, there |
| The queue isn't connected yet | On the bus, until its retention ends | `not connected`, new |
| AWS can't reach the queue for a day | On the bus, with a record in `<queue>-undelivered` | As now, in the queue's project |
| The function fails | `<queue>-set-aside` | As now |

Retention is the limit. Events are gone if nobody acts on an alarm before the bus's retention ends, and only the bus's project can lengthen it.

Events can arrive twice, as now, with the same `m.EventID`. Renaming the queue, or moving its entries, makes a new connection that catches up again, so it repeats everything the bus still holds.

Adding an event's name to an entry that exists gives that event from then on. A new entry for it catches up.

## Environments don't mix by accident

Unless both projects say otherwise, a queue gets events only from the same environment. Two things see to that:

- **The address.** A project reads what its own environment published.
- **AWS's permissions.** An rdk deploy role may join a queue to another project's bus only if the bus has the tag of the same environment and a new tag, `rdk:shared`, which only the bus's own deploy role sets.
- **A check of `subscribe_permissions`.** A role's entry that is the same in every environment would let one role listen to both test and prod. `rdk apply` points it out, and a policy says whether that warns or stops.

**Crossing environments on purpose** is possible, such as to test with prod's events. All three of these have to allow it:

1. **The bus** allows the listener's other environment too:

```yaml
granted_to_roles:
  - tags:
      rdk:project: [jmail-email]
      rdk:environment: { default: ["${environment}"], prod: [prod, test] }
```

2. **The listener** says which environment's bus each of its own uses:

```yaml
bus_arn:
  published_by: { project: jmail-core, bus: events, environment: { test: prod } }
```

3. **An administrator** runs `bootstrap.sh` for the listener's environment. Its deploy role can't read prod's addresses or join prod's bus until then.

An environment that isn't written keeps to its own. In this example test's queue gets prod's events instead of test's. To get both, it connects to two `external-event-bus` definitions.

## Changes to the deploy roles

- The apply role gets a statement to join another project's shared bus, and may write the policy of its own buses. The plan role may read that policy. There is room: the events policy has 2,929 of 6,144 characters today.
- A bus with an encryption key of its own can be shared too. AWS asks whoever makes, reads or deletes a subscriber for `kms:Decrypt` with that key, and for nothing else. Both deploy roles may do that through EventBridge only, with the key of any bus of their environment. The key needs no tag for it (see [a bus that stops being shared](#a-bus-that-stops-being-shared)).
- `RolesVersion` goes up by one, so each environment needs `bootstrap.sh` again.

## What stays a risk

- **Two projects deploying at the same moment can collide.** AWS adds or removes one connection on a bus at a time. It matters only when both deployments add or remove one. The second then fails with a message that says to run it again. Nothing is lost. The live test didn't see it: three changes of the bus's policy and three deployments went well, while another role made and deleted subscribers 75 times.
- **The bus's project isn't told who listens.** If it renames an event, an rdk project finds out at its next pull request, and no alarm goes off. A project without rdk isn't told at all. The change to the events file shows in the bus's own pull request.
- **Taking an event or a role out of `subscribe_permissions` doesn't cut off who already gets it.** AWS checks only when a subscriber is made or its filter changes.
- **AWS doesn't say that it was the bus's policy.** It refuses with "Access denied." alone, so the reader needs a hint. That the policy holds within one account is seen in the live test.
- **Five at a time.** AWS lets five queues catch up on one bus at once.
- **Five buses.** AWS allows that many in an account and Region, unless asked for more. Sharing a bus adds none.

## Cost

For each queue: US$0.20 a month for the two alarms it already has with a bus of its own, and US$0.10 more only while it isn't connected. AWS's list price for delivery is US$0.05 a GB, counted in steps of 1 KB.

## How it will be built

1. **The bus's side:** `subscribe_permissions`, the published address, the tag, the bus's policy, the events file and the deploy roles.
2. **The queue's side:** `external-event-bus`, the connection, catching up, the new alarm and the checks.

Both stay drafts until one live test has passed. It needs its own approval, with a price: my estimate is up to US$1.00. It would have two projects with two environments each, and would show:

- The right events arrive and no others. Test's roles are refused prod's bus, an event that isn't shared is refused, and so is a role that fits no entry.
- Both orders work, and a late queue catches up.
- With the queue refused, the record and the alarm appear, and the events can be sent again.
- What AWS answers when two deployments collide, and when a bus that is still in use is deleted.
- The real apply roles can delete everything.

## Left out

Other AWS accounts, other Regions, and sending events to another project's bus (backlog entry B61). An entry of `granted_to_roles` could take an `account` later. Until then it means the bus's own.

## Sources

AWS's documentation, read on 2 January 2027: [permissions](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-access-actions.html), [starting position](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-replay.html), [deleting a bus](https://docs.aws.amazon.com/eventbridgev2/latest/APIReference/API_DeleteEventBus.html), [one connection at a time](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-subscribers.html), [encryption](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-encryption.html), [failures](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-retry.html), [limits](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-quota.html) and [prices](https://aws.amazon.com/eventbridge/pricing/). The design for events in one project is [2026-12-31-events-design.md](2026-12-31-events-design.md).

## What building part 1 changed

| Design | Built |
| --- | --- |
| Events that a table sends | A step function's too, as both send to a bus (DD-80) |
| The events file has each event's schema | It does, if the event names one. It always has the names of the fields too, if rdk knows them (below) |
| A schema with a stricter field is an error, and the events file has the fields' classifications | Not yet. Since part 4 of B50, a schema can have `x-rdk-data-classification`, and the events file's `$defs` has it too. Nothing compares it with the entry's classification, or the listener's, yet |
| Nothing about administrators | Those of IAM Identity Center are let through (below) |
| A check of an entry that is the same in every environment | The same. An entry also counts if only one of its values is |
| Nothing about the audit report | It lists entries that are the same in every environment or name no project, and the check switched off |
| `RolesVersion` goes up by one | It is 43, as 42 is kept for other work. The events policy has 3,563 of 6,144 characters |

### The policy

It only denies. In one account a role needs no leave from the bus, so an `Allow` would stop nobody. Everything in it is about `events:CreateSubscriber` and `events:UpdateSubscriber`, and every statement leaves out two kinds of role: those with the tag `rdk:project` of the
bus's own project, and the administrators.

| Statement | Denies |
| --- | --- |
| `NamesNoEvent` | A filter that names no event. `events:Metadata/event` isn't there then, which needs `Null`: `ForAnyValue` is false without a value |
| `NotShared` | A filter that names any event which is in no entry |
| `NotGranted<n>x<m>` | A filter that names any event of group *n*, from a role that fits none of its descriptions |

- **A group is the events that the same roles may have.** So two roles can have different events, and a filter that mixes them is refused.
- **Several statements for a group are the ways to fail.** IAM joins conditions with "and", so one statement can't say "fits neither this nor that" when a description has several parts. A role fails a description by any one of its tags, or by its ARN.
  For two descriptions, each way to fail the first goes with each way to fail the second. What another statement covers is left out.
- **Each of them has its own `NamesNoEvent<k>`,** with exactly the same conditions about the role. The first `NamesNoEvent` refuses the same already, but AWS doesn't take the policy without them (seen in the live test). Statements with the same conditions share one.
- **A negated operator holds where the key is missing,** so a role with no tags is refused.
- **Path and name together give two patterns of the role's ARN:** the name right at the path, and at any path under it. A name without a path gives two as well: right after `role/`, and after any path.
- **AWS takes 20 KB.** `rdk apply` counts, and says so before.
- **The policy is in each environment's variables file,** with `{partition}`, `{account}` and `{bus}` where only the deployment knows. The module fills those in.

**Administrators.** To send events again that weren't delivered, someone makes a subscriber that names no event, which the policy refuses. IAM has no condition for "is an administrator". IAM Identity Center makes its roles at a path that nobody else can use, with the name
of the permission set in them, so those ending in `AdministratorAccess` are let through. Any other administrator takes the policy off and puts it back, and the generated README has the commands.

**A refused change.** AWS can refuse a change of the policy, such as for what is in it. It documents that it also refuses one while another deployment is changing the bus, which the live test didn't see. Terraform then has the new policy in its state all the same, and its next plan changes nothing. So before each apply, the pipeline's `refused-changes.sh`
compares the policy that was asked for with the one that AWS has, both of which are in the plan. If they differ, it sends AWS the whole policy again, in place, and the deployment stops if AWS refuses. If the next deployment changes the policy once more, the refused
change comes first, for some seconds, as Terraform sends only the difference from it. If AWS refuses it again, the deployment goes on, as the new change may be what corrects it, and
the script compares the two once more after Terraform.

### A bus that stops being shared

Without `subscribe_permissions`, the bus loses its policy, the tag `rdk:shared` and its published ARN. Nobody's subscriber goes with that, and the events still arrive.

- **No deploy role of another project can subscribe any more,** as that needs the tag.
- **Each can still read and delete its own subscriber.** At first the bus's key had the tag too, and the roles could use the key only with it. Then the other project could not even plan: reading its subscriber gave `KMS_ACCESS_DENIED`. So it could not take the subscriber
  away, and AWS doesn't delete a bus that has one. Now the roles may decrypt with the key of any bus of their environment, only through EventBridge, and the key has no such tag.
- **What that lets them do is little.** They get no event by it, as subscribing needs the tag on the bus, and its policy.

### The events file

```json
{
  "version": 1,
  "project": "jmail-core",
  "bus": "events",
  "events": {
    "action-requested": {
      "data_classification": "internal",
      "fields": { "account": {}, "action": {}, "recipients": { "items": [{ "fields": { "address": {} } }] } },
      "schema": { "$ref": "#/$defs/action-requested" }
    }
  },
  "$defs": {
    "action-requested": {
      "description": "Someone asked for something to be done with an email",
      "type": "object",
      "required": ["account", "action"],
      "properties": {
        "account": { "type": "string" },
        "action": { "type": "string" },
        "recipients": { "type": "array", "items": { "$ref": "#/$defs/recipient" } }
      }
    },
    "recipient": { "description": "Who gets it", "type": "object", "properties": { "address": { "type": "string" } } }
  }
}
```

- **A field is an object,** empty if it is a value or if rdk doesn't know what is in it. `fields` is what is inside an object, and `items` what is in a list. An event that a step function sends has no `fields`, as expressions make it.
- **The schema is beside `fields`, as `schema`,** which is always only a `$ref` to `$defs` at the top. An event without one has only `fields`.
- **`$defs` has each event's schema by its name,** the name of its file, and once all that it refers to. They are JSON Schema 2020-12, with the properties in the order of the file. So a listener's type in Go keeps its name, also when another event is shared with the same schema.
- **Every `$ref` in the file leads there,** as `#/$defs/recipient`, and to a part of a schema's file as `#/$defs/recipient/$defs/line`.
- **A `$ref` to a place that isn't for a schema is refused,** such as `#/x-parts/line`, if a shared event's schema reaches it (`schema-invalid`). What that part refers to would be missing from the file.
- **A schema that no shared event reaches stays out.**
- **A schema of another repository has its source's name in front,** as `mailer-index-job` for `mailer/index-job`, and so has what it refers to. If that is the name of another schema in the file, `rdk apply` refuses it (`schema-name`).
- **To read it, each schema is made a file again,** with `#/$defs/recipient` as `recipient.json`, and `#/$defs/recipient/$defs/line` in that file as `#/$defs/line`. Then `openapi.ReadSchemas` finds what was there before, which a test shows.

### Where it is

| What | Where |
| --- | --- |
| The field, and reading it | `internal/events/shared.go` |
| The policy, and the checks that need all definitions | `internal/sharedbus` |
| The files of the bus's module that only a project with a shared bus has | `sharing` in `internal/kind/eventbus` |
| The events file, and the README's part | `internal/generate/sharedbuses.go` |
| The schemas for the events file | `internal/openapi/defs.go`, which copies with `bundle.go` |
| Levels of a kind's findings | `internal/settings/findings.go` |

### What the live test showed

In two invented projects of the Sandbox account, on 2 January 2027, with the real deploy roles:

- A `Deny` in the bus's policy holds for a role of the same account, also through the Cloud Control API, with `events:Metadata/event` as the policy has it. AWS's words are only "Access denied.", without the name of a policy.
- AWS takes such a policy only if a filter that names no event is refused under each set of conditions by itself (`NamesNoEvent<k>`). That was wrong at first.
- An administrator of IAM Identity Center can replay, and the README's commands work.
- The apply role can put, change and delete the policy, and nothing is left to change after it, though AWS gives a list of one back as that one. `refused-changes.sh` finds no difference either.
- Another project's apply role can subscribe to the bus by its tags. Of the bus's key, AWS asks that role for `kms:Decrypt` and nothing else, though the documentation names more.
- After the bus stopped being shared, the other project could not plan, because of the key. That was wrong at first too ([above](#a-bus-that-stops-being-shared)). With the change it could plan and delete its subscribers, and then the bus and its key could be deleted.
- AWS refuses to delete a bus that has a subscriber (`ResourceInUseException`).

Not seen in AWS:

- **Two changes of one bus that meet.** The policy changed three times while subscribers were being made and deleted, and nothing was refused. So AWS's words for it are not known.
- **A change of the policy that was refused, and is put right by the next deployment.** Only the tests with an imitation of AWS show that.
- **The bus's key without the tag `rdk:shared`.** In the test the key had it still. No role's permissions look at it any more.
