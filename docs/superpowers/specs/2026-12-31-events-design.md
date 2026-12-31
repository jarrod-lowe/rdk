# Events from a table: the event-bus kind, and what sends to it and listens to it

**Status:** approved on 31 December 2026 (DD-64). All three parts are built: the bus, its policy and all the permissions, the table's
connection, and the queue's. A trial and the live test in AWS passed on 31 December 2026. It builds on tables (`2026-12-29-dynamodb-table-design.md`), queues
(`2026-12-29-queue-design.md`) and alarms (`2026-12-29-alarm-design.md`, with DD-58). It covers R17 to R20 of jmail-core's requirements. What
building changed is at the end.

A table says which of its rows give events, and a queue says which events it wants. An event bus sits between them. An event carries only what the table's definition puts in it, and one that can't be delivered is set aside with an alarm.

The facts about AWS are from its documentation, read on 30 and 31 December 2026, and from a trial and a live test in AWS on 31 December 2026. What those showed is at the end.

## The definitions

```yaml
kind: event-bus
name: events
description: What happens in the shop
---
kind: dynamodb-table
name: orders
description: Orders and their items
connections:
  events:
    - event: order-needs-review
      on: [changed]
      filter:                    # pick out the changes that could matter
        new:
          discountCode: [{ exists: true }]
          delivery:
            country: [NZ]
          tags: [{ has_item: express }]
      refine:                    # narrow them down with closer tests
        changed: [orderTotal]
        new:
          orderTotal: [{ above: 100 }]
          delivery:
            notes: [{ contains_text: Fragile }]
      reshape:                   # write the event
        orderId: ${new.orderId}
        country: ${new.delivery.country}
        total:
          now: ${new.orderTotal}
          was: ${old.orderTotal}
---
kind: queue
name: reviews
description: Orders that a person should look at
connections:
  events:
    - events: [order-needs-review]
      filter:                    # which events this queue gets
        total:
          now: [{ above: 200 }]
  review:                        # the function (DD-71)
    - message: { type: OrderToReview }
```

This is the form since DD-71. As first approved, `function` and `message` were fields of the queue itself.

The table and the queue both connect to the bus. The bus doesn't list who sends or listens. A bus can have many of each, and one table or queue can have several entries for the same bus.

### The bus

| Field | Default | What it is |
| --- | --- | --- |
| `retention_policy` | The default policy's: 14 days | How long the bus keeps each event, so that it can be sent again |
| `deletion_protection` | `true` | Whether the deploy is refused when it would delete the bus. It works as it does for a queue |

### The table's connection

| Setting | Default | What it is |
| --- | --- | --- |
| `event` | Required | The event's name. Only one entry on a bus can use it |
| `on` | `[added]` | Any of `added`, `changed`, `removed` and `expired` |
| `filter` | Every row | Simple tests, on any fields of the row, keys or not. What they drop costs nothing |
| `refine` | No more tests | Closer tests, on the changes that `filter` lets through |
| `reshape` | Required | What the event looks like. Nothing else leaves the table |
| `retry_policy` | The default policy's | How long to keep trying to reach the bus |
| `alarm_policy` | The default policy's | When the table's alarms go off. All its events share one |

**These settings are all you write.** rdk makes the function that carries them out, and you never edit its code. A row must pass both `filter` and `refine`.

#### The tests

DynamoDB sends two copies of a row: `new` is after the change, and `old` is before it. `added` has only `new`. `removed` and `expired` have only `old`.

| Test | `filter` | `refine` |
| --- | --- | --- |
| A plain value, `starts_with`, `ends_with` or `not` | Yes | Yes |
| `has_item`: a list or set has this item | Yes | Yes |
| `exists` | For text, numbers and true or false | For anything |
| `changed`: any one of these fields changed | No | Yes |
| `above`, `at_least`, `below`, `at_most` | No | Yes |
| `contains_text` | No | Yes |
| `matches`, with a `*` anywhere, such as `A#*#LOG` | No | Yes |

- Every field listed must pass. In a field's list, any one item is enough.
- Fields inside other fields are written the same way, as `delivery` is above.
- Without `changed` in `refine`, `on: [changed]` gives an event for any change to the row.
- `rdk apply` refuses a test in `filter` that belongs in `refine`, and says so. It also refuses `new` or `old` where the event can't have that copy.

#### The event's shape

You write the event as it should look, with references where the values go:

- `${new.field}` and `${old.field}` take a value from either copy, and can go inside a field, as `${new.delivery.country}` does.
- A reference is the whole value and keeps its type. Anything else is a fixed value, such as `source: shop`.
- There are no calculations or conditions. It can't trim the items inside a list, or take part of a key.

- AWS can take a few days to delete an expired row, so `expired` can come late.
- Rows that were there before the connection give no events until something happens to them.
- A field that a row doesn't have is left out of the event. rdk's log says which event, and never what was in it.

#### An example, worked through

An order's total goes up. These are invented data in DynamoDB's format. The old copy is the same, but with `orderTotal` 80.

```json
"NewImage": {
  "PK": { "S": "ORDER#1001" },  "SK": { "S": "SUMMARY" },
  "orderId":      { "S": "1001" },
  "orderTotal":   { "N": "250" },
  "discountCode": { "S": "SUMMER" },
  "delivery": { "M": { "country": { "S": "NZ" },
                       "notes":   { "S": "Fragile: ring the bell" } } },
  "tags": { "L": [ { "S": "gift" }, { "S": "express" } ] }
}
```

With the definition above, the bus gets this:

```json
{ "orderId": "1001", "country": "NZ", "total": { "now": 250, "was": 80 } }
```

DynamoDB wraps each value in its type and sends numbers as text. The relay unwraps them, so a queue's filter can compare numbers.

### The queue's connection

| Setting | Default | What it is |
| --- | --- | --- |
| `events` | Required | The names of the events it wants |
| `filter` | All of them | Tests on any fields that the event carries. All of them must be true |
| `retry_policy` | The default policy's | How long AWS keeps trying to reach the queue |

- It tests the event as `reshape` wrote it, so there is no `new` or `old`. The tests are a plain value, `starts_with`, `ends_with`, `not`, `exists`, `has_item`, `above`, `at_least`, `below` and `at_most`.
- `filter: { events: { name: ["mail-arrived"] } }` looks inside a field. If the field is a list, any item in it can match.
- AWS does these tests, so there is no `matches` or `contains_text`, and the whole filter can have 4,096 bytes.

`rdk apply` refuses an event name that nothing sends, a queue's filter on a field that the event doesn't carry, and a filter that AWS wouldn't take.

## The policy

```yaml
kind: policy/event-bus
name: events
description: How long events are kept, and how long rdk tries
retention:
  two-weeks:
    days: { default: 14 }
retries:
  patient:
    keep_trying_minutes: { default: 1440 }
defaults:
  retention: { default: two-weeks }
  retry: { default: patient }
```

- This is also the default policy.
- `days` is 1 to 365.
- `keep_trying_minutes` is 1 to 1,440, because a day is the most that AWS allows between the bus and a queue. The same limit applies between the table and the bus, so that there is one number to learn.

This is separate from the queue's own `retry_policy`, which is about your function failing on a message that did arrive.

## Your code

The queue's function works as it does now. `m.Body` is your type and has the event's fields. Four new values say where it came from:

| Value | What it is |
| --- | --- |
| `m.Event` | The event's name, for a queue that takes several |
| `m.Change` | `added`, `changed`, `removed` or `expired` |
| `m.EventID` | The same each time that this event arrives, so that your code can spot a repeat |
| `m.HappenedAt` | When the row changed |

**An event can arrive twice, and events can arrive in any order.** That is already true of queues.

## How an event travels

1. The table's stream records the change. AWS keeps it there for 24 hours.
2. A small function that rdk writes, the relay, reads the stream. It checks the change against your definition and writes the event that you described.
3. The relay sends the event to the bus, which stores it.
4. AWS checks each queue's filter, and puts a copy of the event in each queue that matches.
5. Your function handles it.

**The relay could be left out, at a price.** An EventBridge Pipe can filter and trim rows without code. It can't send to this type of bus, but it can send to a classic bus, and a rule there can pass events on to this one. From AWS's documentation, that way differs like this:

|  | The relay | A pipe, a classic bus and a rule |
| --- | --- | --- |
| Events from one table | As many as you like, as the stream is read once | About two, as each event needs a pipe of its own, and AWS advises at most two readers on a stream |
| `changed` | Can be only when a field you name changed | On any change to the row |
| `above`, `below` and `matches` | Work | Don't work, as the values arrive as text. A queue's filter can't compare numbers either |
| After a day of failures | The event itself is set aside | From the stream, only its position is, and the row's change is then gone |
| A million events | About $0.20 or less for the relay | $1.00 for the classic bus, and up to $0.40 for the pipe |
| Code to look after | A small function that rdk writes | None |

The bus's own trimming doesn't help, because it happens after the bus has stored the whole event.

There is one relay for each table that sends events. It is all rdk's: the same Go code in every project, in `rdk-managed`, with your settings beside it as data. `rdk apply` writes both again each time. Nothing but the relay can read the stream.

## Tables with millions of changes

The relay should run only for rows that give events. A change that AWS's filter on the stream drops costs nothing and never reaches the relay.

- AWS does everything in `filter`, before the relay runs. The relay does it again with `refine`, so AWS's filter only saves calls and never decides alone.
- AWS's filter also does `on`, by looking at which of the two copies the row's key is in. It can't tell `expired` from `removed`, so the relay does that.
- `rdk apply` warns when an event has no `filter`, as the relay then runs for every change of that kind.
- AWS takes 5 filters for a table, or 10 on request. A table with more events shares them, which lets more rows reach the relay but changes no result.
- The relay takes many rows in one call, and sends up to 100 events at once. If it falls behind, its alarm goes off.

A billion changes a month that all reach the relay cost roughly $3 when each call has 100 rows, and over $200 when each has one. These are estimates from list prices. In the live test 300 rows at once came in 4 calls, so 75 in each.

## When something fails

| What fails | What happens | Afterwards |
| --- | --- | --- |
| The bus refuses an event | The relay puts the trimmed event in a waiting queue. It tries again after 1, 5, 15 and 60 minutes, then each hour | After `keep_trying_minutes` it goes to `<table>-unsent` for up to 14 days. You send it again with SQS's own redrive |
| The relay itself is broken, or SQS is down too | The events wait in the stream, and AWS keeps calling the relay | They go through once it is fixed. **Any older than 24 hours are lost** |
| A queue can't be reached | AWS keeps trying for `keep_trying_minutes` | A record goes to `<queue>-undelivered`. The event itself is still on the bus, until its retention ends |
| Your function fails on the message | The queue's own retries, as now | `<queue>-set-aside`, as now |

The second row is the one way to lose an event. Its alarm goes off after 15 minutes, which leaves nearly a day to fix it.

**Sending an undelivered event again takes a few commands.** AWS's record has only the event's ID. An administrator makes a temporary subscriber that replays those IDs from the bus, then deletes it. The README will have the steps.

## Alarms

All are automatic and go to `alarm_topic`. Their limits are in `policy/event-bus`.

| For | Alarm |
| --- | --- |
| Each table that sends | An event is in `<table>-unsent` |
| Each table that sends | An event has waited 15 minutes for the bus |
| Each table that sends | The relay is 15 minutes behind the stream |
| Each table that sends | The relay crashed |
| Each queue that listens | A record is in `<queue>-undelivered` |
| Each queue that listens | AWS couldn't write that record |

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 34).

| Role | Gets | Never |
| --- | --- | --- |
| Plan role | Reads the settings of the project's buses and subscribers | Reads events or the stream |
| Apply role | Also makes, changes and deletes them. Deletes a bus only with the tag `rdk:deletable` | Sends or reads events |
| The relay | Reads its own table's stream, sends to the buses that the table connects to, and uses its two queues | Reads the table |
| AWS's delivery role, one for each queue that listens | Sends to that queue and to its `-undelivered` queue | Anything else |

The apply role gets a policy of its own for this, as the shared one is full. The sizes are at the end.

## Limits

- **AWS allows 5 buses in an account and Region.** Each environment uses one for each `event-bus`. AWS raises the limit on request.
- A queue's filter can change 24 times in 24 hours.
- When a queue first connects, it gets events from then on, not older ones.
- When a table's last event connection is removed, its stream goes. Changes that the relay hadn't read yet give no events.

## What it costs

Sydney prices, in US$. SQS's first million requests a month are free across the account, and these figures leave that out.

| What | Cost |
| --- | --- |
| Each table that sends | About $0.75 a month: four alarms, one of them with two metrics, and Lambda checking the waiting queue |
| Each queue that listens | $0.20 a month: two alarms |
| The bus | Nothing when idle |
| A million events of 1 KB, to one queue | About $0.30 for the bus, and a few cents to $0.20 for the relay |

## How it is built

Three pull requests, each on top of the one before. Each stays a draft until the live test has passed and it points at main.

| Pull request | Covers | What works after it |
| --- | --- | --- |
| 1. The bus | R18 | The bus, its policy, and all the permissions, so that you bootstrap once |
| 2. The table's connection | R17, R19 | Rows give events, which the bus keeps |
| 3. The queue's connection | R20 | Queues get the events they asked for |

The Terraform AWS provider that rdk uses can make the bus, but not the subscriber that joins a queue to it. That part goes through AWS's Cloud Control, as user pools already do in part.

## The live test

In the Sandbox account, deployed by hand and not by GitHub Actions. **Up to US$1.00 in all**, mostly AWS Config, and everything is deleted afterwards. It is done, and [passed](#what-the-live-test-showed), for US$0.45.

**First, a trial of about an hour.** It answers what the documentation leaves open. It is done, and the answers are at the end:

- Can Cloud Control make, change and delete a subscriber?
- What happens when a deploy makes several subscribers? AWS says it takes one at a time on each bus.
- Do the permissions work by tag, and is a message in the queue exactly the event?
- Does Lambda's filter on the stream behave as AWS's open-source matcher does? There, the filter for the example above passed 13 test cases.

**Then the full test**, with two environments. It is done too:

- The right row gives one event in the shape defined and no more, for each of the four values of `on`. For `expired` the settings are checked, without waiting for AWS to expire a row.
- Other rows give none, and a queue's filter keeps the others out.
- With the bus refused, events wait, are set aside with an alarm, and arrive after a redrive.
- With the queue refused, the record and alarm appear, and a replay delivers the event.
- One environment can't reach the other's bus, stream or queues.
- The next plan shows no change, and the real apply role can delete everything.

## Left for later

- Queues in other repositories, and in other accounts. The bus will publish its address for this.
- Functions that send their own events.
- Other listeners, such as a function without a queue.
- Events in strict order.
- A command that sends undelivered events again.

## What building part 1 changed

- **`retries` is in the policy already,** and nothing uses it until parts 2 and 3. So a policy that is written now stays right. It is a setting of the
  connections to a bus, which a definition of the bus itself cannot have.
- **The policy has no limits for alarms yet.** The alarms, and their limits, come with parts 2 and 3.
- **The bus does not publish its address,** and no function can connect to it. Its ARN and name are outputs, which a module of the project's own can take.
- **AWS checks a new subscriber on its bus too,** and a change of it. So both have to be the environment's own.
- **What is new is held by its name and by the tags in the request.** What exists is held by its name and its own tags. A bus or a subscriber without tags, whose
  name begins with the environment's, is open to the apply role, as AWS does not show a policy whether such a thing is new.
- **Only `PutRawEvents` sends to such a bus,** so the boundary does not allow `PutEvents`.
- **A stream does not have its table's tags** (AWS's documentation). So the boundary holds the reading of streams to the table's name alone.
- **`dynamodb:ListStreams` cannot be held to a table.** Lambda needs it to read a stream. It shows the names of all streams in the account and Region.
- **The sizes, at the longest names,** of 6,144 characters each: `EventsPolicy` 1,938, `DeployPolicy` 5,975 as before, and the boundary 4,632, where it had 5,011. So a
  project's own `access` has 1,512 left. The boundary has more in it, and is shorter, as what asks for the environment's own tags and nothing else is one statement now. The apply role's inline policies have 9,196 of 10,240, where they had 9,002. `roles.yaml` has 49,847 bytes without a
  project's own permissions, where it had 46,709. It goes through the state bucket (DD-68), where CloudFormation takes 1 MB, so it has room.

### What the trial showed

It ran on 31 December 2026, in Sydney, with roles of its own that had one permission more at a time.

- **Tags hold everything that can be held.** AWS has the tags in the request when a bus or a subscriber is made, and the thing's own tags when it is read, changed,
  deleted or sent to. Without the tags, or with another environment's, each was refused. Only the calls that list them all need `*`, and rdk uses neither.
- **To make a bus or a subscriber also needs `events:TagResource`.** To make or change a subscriber needs `iam:PassRole` for the delivery role.
- **Cloud Control makes, reads, changes and deletes a subscriber** with only these permissions. It needs no list of all subscribers. A filter and the retries change
  in place, and the next plan shows no change.
- **Terraform made four subscribers on one bus** without a conflict, but the first `terraform destroy` of several failed, as AWS takes one change at a time. The
  second worked. Part 3 has to deal with that.
- **A bus takes about 4 seconds to be ready,** and refuses subscribers and events until then. Terraform waits for it.
- **A message in the queue is exactly the event,** byte for byte. The record of an event that could not be delivered does not have the event's data.
- **An event without a value that the message's attributes ask for is set aside.** Parts 2 and 3 have to give each event all of them.
- **A subscriber can deliver only by a role that trusts its name:** the role's trust can ask for the account and for the ARN `subscriber/<name>/*`.
- **AWS refuses a wildcard in a filter,** and takes only exact values for what is beside the event.
- **Lambda's filter on a table's stream does what the example needs,** for rows that are added, changed and removed.

### What the live test had to show of part 1

It showed all of these, but for taking the tag `rdk:deletable` off a bus again.

- That rdk's own roles, which ask for the name and the tags together, can make, change and delete a bus.
- That the apply role can put the tag `rdk:deletable` on a bus and take it off, by the bus's own tags. It is refused when it deletes a bus without that tag, and not with it.
- That a bus or a subscriber that is gone gives "not found" to the plan role, and not "access denied".
- That a function with the boundary can send to its environment's bus and read the stream of its table, by the name alone, and that Lambda's trigger works with it.
- That EventBridge takes a role in the environment's path, with the boundary, and can put events in the queue with it.

## What building part 2 changed

### Choices that the design left open

- **`alarm_policy` is a setting of the connection,** as the limits need a name that a table can ask for. The entries of one table have to name the same one, as it has
  one set of alarms. Its limits are `unsent`, `waiting_minutes`, `behind_minutes` and `relay_errors`.
- **An event has at most 1,000,000 bytes.** A bus and SQS each take 1,048,576, with the metadata or the rest of the message. So each event that can go to the bus can
  also wait for it. A larger one leaves a note in `<table>-unsent`, without data, and so an alarm.
- **Everything that a bus refuses waits,** also what AWS says is not valid. If AWS refuses a whole call for one entry, the relay sends the halves apart until it is alone.
- **A change that the relay cannot read** leaves a note of its place in the stream, and the changes after it go on.
- **`not` passes only for a field that is there, with a value of the same type.** That is what AWS's filter does with the types that DynamoDB writes. A row without the field does not pass.
- **`exists` in `filter`** is for text, numbers and true or false, as AWS looks only at the last level. In `refine` it is for anything.
- **One item of a field's list has one test,** except for a range, such as `{ above: 10, below: 20 }`.
- **More than 5 events share the filters.** Those that go best together are joined with `$or`. If that is too large for AWS, the filter is only by `on`. If one event wants every change,
  there is no filter at all.
- **The id is `<AWS's id of the change>-<event>`,** so it is the same each time. The bus is not asked to drop repeats, as that was not tried.
- **The time in the metadata** is when the stream says that the row changed, which AWS calls approximate.
- **The alarm for events that wait** counts the messages in the queue, seen and unseen, for 15 minutes in a row. SQS's age of the oldest message leaves out one that was received three
  times. So it can go off for several events, one after the other, of which none waited 15 minutes.
- **The two queues always have the tag `rdk:deletable`.** Without it, whoever takes the last event out of a table could not deploy. The plan warns that a queue goes.
- **After a redrive an event has all its time again,** as SQS gives it a new time of sending. The command names both queues, as the relay itself put the message in the second.
- **A project with no Go code of its own needs no `go.mod`.** The pipeline runs the build program by its files, and gets Go by the relay's `go.mod`.

### What part 3 was given

- `connect.EventsOn` gives the events on each bus: the name, who sends it, and the shape, which has the fields that a queue's filter may test.
- A name that two entries send to one bus is refused already.
- The bus's offer has the settings of a table only. A queue needs others on the same bus, and its limits beside those in the policy's `alarms`.

### Sizes, against the limits

| What | Size | Limit |
| --- | --- | --- |
| The relay's zip, for arm64 | 3.2 MB | 50 MB. It is kept small for a fast start |
| One event, in the relay | 1,000,000 bytes | 1,048,576 for one call to the bus, and for one message of SQS |
| The largest filter of the example | 300 characters | 4,096 |
| `roles.yaml`, and the boundary | As after part 1 | Nothing was missing, so `RolesVersion` stays 34 |

### What the live test had to show of part 2

It showed all of these, with two of the four alarms: for events that wait, and for unsent ones.

- That Lambda takes the filters that rdk writes, with `$or` inside one row and at the top, for more than 5 events too, and that the relay gets no more than it should.
- That the trigger can read the stream with the relay's role and the boundary, which know the table by its name only.
- That an event is the one in the example, with numbers as they were, and has all four values beside it.
- That a table which is there gets its stream in place, and that no change is lost between the stream and the trigger.
- With the bus refused, that events wait, that the alarms go off, that they arrive once it is allowed again, and that the redrive works.
- That one apply makes everything and one destroy deletes it, with the real apply role, and that the next plan shows no change.
- How long the relay takes to start, how many rows it gets in a call, and what it costs.

## What building part 3 changed

### Choices that the design left open

- **One subscriber for each entry** of a queue's connection, as each has its own filter. In the usual case that is one for each queue. Its name is `<queue>-<bus>-<entry>`, counted from 0. So a new entry
  goes at the end: if one before others is taken out, the others change in place, and the last subscriber goes.
- **An event may be in only one entry of a queue for a bus.** Two that both let it through would put it in the queue twice.
- **A queue has at most 10 entries,** as one alarm looks at all of its subscribers, and AWS lets an alarm take 10 metrics.
- **One filter is held against every event that the entry names.** Each has to have all the fields, and each test has to be able to pass for each of them. What a reference to the row
  gives has no known type, so only fixed values are held to it.
- **The filter never needs `$or`.** AWS takes `exists: false` in one list with values, so the limit of 1,000 combinations cannot be reached. AWS counts the 4,096 bytes over both filters: of
  the names and of the data.
- **The subscriber picks events by name in the metadata,** and does the rest on the data.
- **AWS's own meaning of a test holds.** `not` passes a value of another type, a plain value looks at each item of a list, and `exists` does not see an empty list or a field with others in it. rdk refuses numbers over 2 to the power of 53 in a filter, as AWS does.
  An event can still have a larger one, or one with more than about 16 digits, and that passes no number test (measured). The table's `refine` compares all digits.
- **`alarm_policy` is a setting of this connection too.** Its limits are `undelivered` and `unrecorded`, beside those for tables. All the entries of one queue have to name the same one.
- **The alarm for events without a record** is on `OnFailureDestinationFailed` in the namespace `AWS/EventsV2`, which AWS documents. Its dimensions are `EventBus` and `Subscriber`,
  each as a name and an id.
- **A queue without a function can connect,** and holds the events.
- **The four values are empty unless all four are there,** so that an attribute of another sender's is never taken for one.
- **The role trusts one more name,** `<queue>-replay`, for the subscriber with which an administrator sends events again. rdk makes no such subscriber.
- **The `-undelivered` queue always has the tag `rdk:deletable`,** as the two queues of a table have.

### One at a time

AWS makes and deletes one subscriber of a bus at a time, and refuses the others meanwhile. A test runs the real Terraform against a stand-in that does the same.

| What changes | What keeps the order |
| --- | --- |
| Subscribers are made | Each depends on the one before it on its bus, by the queue's name and the entry |
| One is deleted, and nothing else of the bus changes | None is needed |
| Several are deleted, or all with their bus | The same chain, backwards, should do. But that was not tried in AWS without `-parallelism=1`, which `apply.sh` adds here too. That is safe, and slow: 537 seconds for 47 things |
| Filters or retries change | None is needed: AWS has this limit for making and deleting only. This is from its documentation |
| A bus changes, and subscribers are made or changed | Each depends on its bus |
| Some are deleted, and others are made or changed, or a bus is | Terraform has no order for that. `apply.sh` reads it in the plan, and applies with `-parallelism=1` |

What is left: somebody who runs Terraform by hand has to add that, or run it again. So does somebody whose own Terraform makes subscribers on the bus.

### No loops

A table's relay waits for the last subscriber on each bus that it sends to. A subscriber needs the bus, the two queues, and the role. None of those needs a function: the queue takes
only the function's timeout, which is a fixed number. So a queue's function may use the table that sends the events. The golden project `queue-events` does.

### A repair of part 2

The pipeline of a project with Go code of its own asks `go mod tidy` about every module, and it refused the relay's `go.sum`: that lacked what the tests of `aws-lambda-go` need. rdk writes
those lines now, and a test holds the whole file to `go mod tidy`.

### Sizes, against the limits

| What | Size | Limit |
| --- | --- | --- |
| The filters of the example, together | 73 bytes | 4,096 |
| `roles.yaml`, and the boundary | As after part 1 | Nothing was missing, so `RolesVersion` stays 34 |

### What the live test had to show of part 3

It showed all of these. Subscribers were deleted only with `-parallelism=1`, as `apply.sh` does.

- That AWS takes the subscriber that rdk writes, made with the real apply role, and that the next plan shows no change.
- That a subscriber can be made in the same apply as its role. If AWS looks at the role at once, it may not know it yet.
- That EventBridge delivers with a role in the environment's path, with the boundary, and with a trust that has several subscribers' names.
- That the worked example goes all the way: the order changes, the function gets it, and the four values are right. And that a message that a function sends to the same queue has none.
- That the filter by name and by data lets through only what it should, and that a queue with two entries gets each event once.
- With a new bus, table and queue in one deployment: that the first event arrives.
- That several subscribers on one bus are made, changed and deleted at the first try: all at once, a changed set (which needs `-parallelism=1`), and with the bus changed in the same apply.
- That a queue that refuses events gives a record without data and the alarm, that the commands in `rdk-managed/README.md` bring the event back, and that the role takes the name
  `<queue>-replay`.
- That with the `-undelivered` queue closed too, `OnFailureDestinationFailed` has a number with those dimensions, and the second alarm goes off.
- That the plan role can read the subscribers, and that one that is gone gives "not found".

**Known gaps.** A filter that is changed takes a minute or so to hold in AWS, and until then the old one can leave out a row that the new one wants. If AWS cannot call the relay at all, the alarm for
one that is behind may have no numbers. The relay is not in the look for vulnerabilities, and has no traces.

## What the live test showed

It passed on 31 December 2026, in Sydney, with two environments of one project, the roles that rdk makes, and the generated Terraform applied by hand, by the rules of `apply.sh`. It found no fault in what rdk does. rdk did not have main's other changes of
that day yet (secrets, domain names, vector buckets), and its `RolesVersion` was 33. The permissions for events allow the same since. But the boundary now has several of its
statements in one (`UseOwnTagged`), and that form has not been in AWS.

- **Everything was made in one deployment at the first try:** 53 things in 120 seconds, with four subscribers on one bus. The next plan was empty, also after each later change.
- **A table that was there got its stream in place,** and from the first change that gave an event to the last, none was missing. Lambda took 5 filters for 7 events.
- **The worked example went all the way,** with the four values beside it. A message that was sent to the queue directly had none of them.
- **It is fast.** From the change of a row to the function took 0.5 to 1.6 seconds. The relay starts in 61 to 74 ms, and half of its calls took 14 ms or less. 300 rows at once came in 4 calls, and none came twice.
- **With the bus refused,** events waited, went to `<table>-unsent` once their time was over, and set off two alarms. What had time left arrived by itself, and the rest after a redrive.
- **AWS can go on refusing for some minutes after a permission is given back.** One event with a time of one minute went straight back to `<table>-unsent`. A redrive 25 minutes later worked.
- **With the queue refused,** the record had nothing of the event in it, both alarms went off, and the README's commands brought the events back.
- **AWS's filter silently fails numbers with too many digits.** `above: 200` let through 250.1234567890123 (16 digits), and not 250.12345678901234 (17), nor one of 38 digits.
- **One environment's roles were refused the other's bus and subscribers.** Neither deploy role could send an event or read the rows in the stream. The apply role was refused a bus with deletion protection.
- **One deployment that took a subscriber away, made one, changed one and changed the bus** worked at the first try, with `-parallelism=1`. What was gone gave "not found" to both roles.
- **The real apply role deleted everything** at the first try: 47 things in 537 seconds, one at a time.

**What it did not show:**

- A row that really expires. Only the settings for that were checked.
- That all subscribers can be deleted without `-parallelism=1`.
- The alarms for a relay that is behind, and for one that crashes. It did neither.
- An event of over 1,000,000 bytes.
- The pipeline on GitHub.
- The boundary as it is since, with `UseOwnTagged`. A test finds that it allows the same.

## Sources

- [Filtering events for a subscriber](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-filtering.html)
- [Retry policies and dead-letter queues](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-retry.html)
- [Publishing events to a Custom Event Bus](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-publish.html)
- [Amazon SQS queue target](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-target-sqs.html)
- [Amazon EventBridge quotas](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-quota.html)
- [AWS::EventsV2::Subscriber](https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-eventsv2-subscriber.html)
- [Amazon EventBridge pricing](https://aws.amazon.com/eventbridge/pricing/)
