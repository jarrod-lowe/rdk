# Schemas in one place

**Status:** approved on 2 January 2027 (DD-89, backlog entry B50). It is built in five parts (see [How it is built](#how-it-is-built)).

A project keeps its schemas in one directory, and a connection names the one it uses. rdk makes the Go types from them, so both sides of a connection share one description. `rdk apply` compares what is written in the definitions. It doesn't check messages as they are sent or received.

Names that start with B are entries of rdk's `docs/backlog.md`.

## A schema

Each schema is a file in `schemas/`, in YAML or JSON. Its name is the file's name.

```yaml
# schemas/index-job.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: An email that waits to be indexed
x-rdk-data-classification: protected # the whole schema
type: object
required: [account, message, sender]
additionalProperties: false
properties:
  account:
    type: string
    maxLength: 64
    x-rdk-data-classification: internal # only this field
  message:
    type: string
    maxLength: 128
    x-rdk-data-classification: internal
  sender:
    $ref: address.yaml # protected, as that schema says
```

- **The format is JSON Schema 2020-12,** with the same keywords that rdk takes in an API's document today. `rdk apply` refuses any other keyword and says what to do instead.
- **A schema can use another** with `$ref` and the name of its file.
- **`$schema`** says which version of JSON Schema it is, so that editors can help. It is optional, but every example of rdk's has it. Only 2020-12 is accepted. `$id` is refused, as it changes what a `$ref` means.
- **A `description` is required,** as on rdk's own definitions.

## Naming a schema

Each connection that carries data can list the schemas of what it carries, in `schemas`. It is always a list, also for one. Both sides have it, and `rdk apply` checks that they agree.

```yaml
kind: lambda
name: api
data_classification: protected
connections:
  work:
    - profile: send
      schemas: [index-job]
```

```yaml
kind: queue
name: work
data_classification: protected
connections:
  worker:
    - schemas: [index-job, remove-job]
```

| Connection | Today | With a schema |
| --- | --- | --- |
| A function sends to a queue | Nothing | `schemas: [index-job]` |
| A schedule sends to a queue | Nothing | `schemas: [daily-sweep]`, beside its `message` |
| A table sends an event to a bus | Nothing | `schemas: [order-to-review]`, on that event |
| Custom Terraform sends to a queue | Nothing | `schemas: [index-job]`, which rdk believes |
| A queue hands messages to its function | `message: { type: IndexJob }` | `schemas: [index-job]`, in place of `message` |

A schedule's message and a table's event have one form, so their list has exactly one schema.

Some data is described in a place that isn't a connection, and has one form only. It names a single schema there, in place of a Go type:

| Place | Today | With a schema |
| --- | --- | --- |
| A live updates channel | `message: { type: Changes }` | `message: { schema: changes }` |
| A step of a step function | `x-rdk-input: EraseJob` | `x-rdk-input-schema: erase-job` |
| The result of a step | `x-rdk-output: Erased` | `x-rdk-output-schema: erased` |
| A function that only custom Terraform calls | `input: { type: Note }` | `input: { schema: note }`, and the same for `output` |

- **Naming one is optional.** `type` keeps working, and a project without schemas gets the same output as before.
- **The two sides have to agree.** A sender's schema has to be one of those that the queue's function takes. Otherwise it is an error that names both.
- **A bus passes on what it gets.** A queue that takes an event from a bus doesn't name the schema again there. The event's schema is compared with that of the queue's function.
- **The rule for `input` and `output` stays.** They are an error on a function that gets them from what connects to it.

### Several schemas on one queue

The function gets a method for each schema, with the right type. To tell the messages apart, the schemas need a field that they all require, with a different fixed value in each:

```yaml
# in schemas/index-job.yaml
properties:
  task:
    const: index
    x-rdk-data-classification: internal
```

```yaml
# in schemas/remove-job.yaml
properties:
  task:
    const: remove
    x-rdk-data-classification: internal
```

- **rdk finds the field by itself,** and `rdk apply` refuses a list of schemas that has none.
- **This works for every sender,** also a schedule or another AWS account, as it is part of the message.
- **A message with any other value fails,** like one that can't be read today. It is retried and then set aside.

### Fixed values, such as an event's type

`const` is JSON Schema's word for a fixed value. Several events on one bus can each have their type in their schema:

```yaml
# schemas/order-to-review.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: An order that a person should look at
x-rdk-data-classification: internal
type: object
required: [type, orderId]
properties:
  type:
    const: order-needs-review
  orderId:
    type: string
```

```yaml
kind: dynamodb-table
name: orders
data_classification: internal
connections:
  events:
    - event: order-needs-review
      on: [changed]
      schemas: [order-to-review]
      reshape:
        orderId: ${new.orderId}
```

In Go, the fixed value is a constant with a type of its own, as for an API today:

```go
// OrderToReview is an order that a person should look at
type OrderToReview struct {
	_       struct{}          `data_classification:"internal"`
	Type    OrderToReviewType `json:"type" data_classification:"internal"`
	OrderId string            `json:"orderId" data_classification:"internal"`
}

type OrderToReviewType string

const (
	OrderToReviewTypeOrderNeedsReview OrderToReviewType = "order-needs-review"
)
```

Go can't give a field a value by itself, so each schema also gets a function that takes the struct and fills in its fixed values:

```go
// NewOrderToReview returns o with its fixed values filled in. It is an error if o has another
// value in one of them.
func NewOrderToReview(o OrderToReview) (OrderToReview, error)
```

```go
order, err := schemas.NewOrderToReview(schemas.OrderToReview{OrderId: id})
```

- **The code that rdk makes calls it too,** when it sends to a queue or a live updates channel, or passes on a step's result. So nobody has to call it there, and all data goes through one place.
- **It is needed for the rest,** such as tests, or code that sends with AWS's own library.
- **Checks can go there later** (B58). It returns an error from the start, so that adding them changes no code that calls it.
- **Every schema has one,** also without a fixed value, for the same reason.

- **rdk fills in a required fixed value,** so nobody writes it twice. It adds it to a table's event, to a schedule's message, and in the send functions.
- **Writing it yourself is allowed,** in `reshape` or a schedule's `message`. Another value is then an error.
- **The name in `event` stays.** AWS carries it beside the event, and queues choose their events by it. It doesn't have to be the same as the fixed value.

### In an API's document

`$ref: ../schemas/address.yaml` works in an OpenAPI document. An API and a queue can then share a schema. When rdk publishes the document, it copies the schema in, so readers still get one complete file. DD-89 has how. It leaves out `x-rdk-data-classification`, as it does for a call.

## Go types

rdk makes a Go type for each schema, in the package `rdk-managed/schemas`. `index-job` becomes `schemas.IndexJob`.

```go
// IndexJob is an email that waits to be indexed
type IndexJob struct {
	_       struct{} `data_classification:"protected"`
	Account string   `json:"account" data_classification:"internal"`
	Message string   `json:"message" data_classification:"internal"`
	Sender  Address  `json:"sender" data_classification:"protected"`
}
```

The function's method then takes that type:

```go
func (h *Handler) Work(ctx context.Context, m queue.Message[schemas.IndexJob]) error
```

- **The types are made in the same way as an API's.** An API that uses a shared schema gets this same type, not a copy.
- **rdk rewrites them on every `rdk apply`,** so nobody edits them. A change to a schema shows up as an error when the code is built.
- **Moving from `type` to `schema` is an edit by hand.** The handler's file belongs to the project, so its author changes the type there and removes the old one.

## Sending to a queue

If a function's connection to a queue names schemas, rdk makes a send function for each one, with the right type. Today it has only the queue's address and AWS's own library.

```go
err := h.work.SendIndexJob(ctx, schemas.IndexJob{Account: a, Message: id})
```

- **It is made like the client for live updates,** so it also works in a function with limits.
- **The address stays in the function's settings,** so code that sends by itself keeps working.
- **It doesn't check the message's limits,** such as `maxLength`. The Go type settles only the fields and their types.

## What `rdk apply` compares

First, the schemas that the two sides of a connection name. Then, what a sender's definition says about the data itself:

| Sender | What is compared with the schema that it names |
| --- | --- |
| A schedule's fixed `message` | All of it, with a made-up time in place of `${due_at}` |
| A table's event | The field names, the required fields and the fixed values |
| A function | Nothing. The Go type does this when the code is built |
| Custom Terraform | Nothing, as rdk can't see what it sends |
| Another AWS account or another project | Nothing. They don't name a schema either |

A mismatch is an error that names the sender, the schema and the field. For a table's event, rdk doesn't know the type of a value that comes from a row, or whether the row has it. The README says so.

## Classification of a schema and its fields

A schema can have a data classification for the whole of it, and a field can have one of its own. Both are optional.

```yaml
# schemas/contact.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: A person who wrote to us
x-rdk-data-classification: protected
type: object
required: [id, address]
properties:
  id:
    type: string
    x-rdk-data-classification: internal
  address:
    type: string
```

In Go, both are struct tags, so code can read them:

```go
type Contact struct {
	_       struct{} `data_classification:"protected"` // the whole schema
	ID      string   `json:"id" data_classification:"internal"`
	Address string   `json:"address" data_classification:"protected"`
}
```

Go has tags only for fields, and none for a struct. A field called `_` takes its place: it holds no data, uses no memory at the start of a struct, and isn't in the JSON.

- **A field without one has the schema's,** and its tag says so. A field that uses another schema has that schema's, unless it states one.
- **Every field's classification has to be the schema's, or be able to become it.** So the schema's is the strictest of them. If only fields have one, there is no tag for the whole.
- **Both are compared with what the connection carries.** If one of them isn't the same and can't become it, that is an error. A queue that is `internal` can't get a message with a `protected` field.
- **A reason on the connection doesn't excuse it.** The connection then says that the data was removed, and the schema says that it is still there.
- **It works in an API's document too,** for requests and answers, with the same tags.
- **The connection still states its own classification.** rdk doesn't work it out from the schema.
- **A schema that isn't an object has no struct,** such as a list. Its classification is then only in the type's comment, and in the tag of each field that uses it.
- **Code names the fields when it makes such a struct.** `schemas.Contact{id, address}` doesn't compile in another package because of the field `_`. `go vet` refuses that form in any case.
- **Some places can't state one:** one choice of a `oneOf` or an `anyOf`, as Go has one field for all of them. In an `allOf`, each part's holds for its own fields.

## A full example

Two schemas use the same address. One of them also has an object inside it, optional fields, and an optional object with optional fields of its own.

```yaml
# schemas/address.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: Where something is delivered
x-rdk-data-classification: protected
type: object
required: [country]
properties:
  country: { type: string }
  city: { type: string } # optional
```

```yaml
# schemas/order-placed.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: A customer placed an order
x-rdk-data-classification: protected
type: object
required: [type, orderId, total]
properties:
  type:
    const: order-placed
    x-rdk-data-classification: internal
  orderId:
    type: string
    x-rdk-data-classification: internal
  note: { type: string } # optional
  total: # an object inside
    type: object
    x-rdk-data-classification: internal # also for what is in it
    required: [now]
    properties:
      now: { type: number }
      discount: { type: number } # optional
  delivery: # an optional object, with an optional field
    type: object
    required: [method, address]
    properties:
      method:
        const: courier
        x-rdk-data-classification: internal
      address: { $ref: address.yaml }
      instructions: { type: string } # optional
  items: # an optional list of objects
    type: array
    x-rdk-data-classification: internal
    items:
      type: object
      required: [sku]
      properties:
        sku: { type: string }
        count: { type: integer } # optional
```

```yaml
# schemas/customer-moved.yaml
$schema: https://json-schema.org/draft/2020-12/schema
description: A customer has a new address
x-rdk-data-classification: protected
type: object
required: [type, customerId, to]
properties:
  type:
    const: customer-moved
    x-rdk-data-classification: internal
  customerId:
    type: string
    x-rdk-data-classification: internal
  to: { $ref: address.yaml }
  from: { $ref: address.yaml } # optional, and the same type
```

The Go types, without the types and constants of the fixed values:

```go
// Address is where something is delivered
type Address struct {
	_       struct{} `data_classification:"protected"`
	Country string   `json:"country" data_classification:"protected"`
	City    *string  `json:"city,omitzero" data_classification:"protected"`
}

// OrderPlaced: A customer placed an order
type OrderPlaced struct {
	_        struct{}               `data_classification:"protected"`
	Type     OrderPlacedType        `json:"type" data_classification:"internal"`
	OrderId  string                 `json:"orderId" data_classification:"internal"`
	Note     *string                `json:"note,omitzero" data_classification:"protected"`
	Total    OrderPlacedTotal       `json:"total" data_classification:"internal"`
	Delivery *OrderPlacedDelivery   `json:"delivery,omitzero" data_classification:"protected"`
	Items    []OrderPlacedItemsItem `json:"items,omitzero" data_classification:"internal"`
}

type OrderPlacedTotal struct {
	_        struct{} `data_classification:"internal"`
	Now      float64  `json:"now" data_classification:"internal"`
	Discount *float64 `json:"discount,omitzero" data_classification:"internal"`
}

type OrderPlacedDelivery struct {
	_            struct{}                  `data_classification:"protected"`
	Method       OrderPlacedDeliveryMethod `json:"method" data_classification:"internal"`
	Address      Address                   `json:"address" data_classification:"protected"`
	Instructions *string                   `json:"instructions,omitzero" data_classification:"protected"`
}

type OrderPlacedItemsItem struct {
	_     struct{} `data_classification:"internal"`
	Sku   string   `json:"sku" data_classification:"internal"`
	Count *int64   `json:"count,omitzero" data_classification:"internal"`
}

// CustomerMoved: A customer has a new address
type CustomerMoved struct {
	_          struct{}          `data_classification:"protected"`
	Type       CustomerMovedType `json:"type" data_classification:"internal"`
	CustomerId string            `json:"customerId" data_classification:"internal"`
	To         Address           `json:"to" data_classification:"protected"`
	From       *Address          `json:"from,omitzero" data_classification:"protected"`
}
```

Using them:

```go
home := schemas.Address{Country: "NZ", City: new("Nelson")}

order, err := schemas.NewOrderPlaced(schemas.OrderPlaced{
	OrderId:  "o-1",
	Total:    schemas.OrderPlacedTotal{Now: 250},
	Delivery: &schemas.OrderPlacedDelivery{Address: home},
})

moved, err := schemas.NewCustomerMoved(schemas.CustomerMoved{CustomerId: "c-1", To: home})
```

- **A schema in a file of its own gives one Go type,** which every schema that uses it shares. An object written inside a schema gets a type named for its place, such as `OrderPlacedTotal`.
- **An optional field is a pointer,** and `nil` means that it isn't there. A list needs no pointer, as it can be `nil` by itself.
- **An optional field that can also be `null`** has a type that tells the two apart, as for an API today.
- **`New` fills in fixed values at every level,** but never adds an optional object that isn't there. Here it sets `delivery.method` only if there is a `delivery`. It changes a copy, and not the caller's own struct.
- **Inside an object, a field without a classification has that of the object.** A field that uses another schema may state a classification only if that schema's can become it.

## Requiring schemas

A policy says how strict the project is. rdk's default policy is `ignore`.

```yaml
kind: policy/schemas
name: our-schemas
description: Every message has a schema
findings:
  no_schema: error
findings_by_kind:
  stepfunction: { no_schema: warning }
```

The finding is for each connection and place under "Naming a schema" that names none. So it also finds a sender without one, where the queue's function has one. A type of AWS's, such as an S3 event, doesn't count. The policy can be shared between repositories, like the others. It can have `exceptions`, each for one definition and with a reason, as a `policy/data-classification` can. What a step sends to a queue or a bus isn't found, as it can't name a schema.

## Schemas of another repository

```yaml
kind: external-schemas
name: mailer
description: What the mailer sends us
repository: https://github.com/acme/mailer
version: v1.2.0
```

- **It works like `external-policies`.** `rdk fetch` copies the other repository's `schemas/` to `rdk-fetched/mailer/`, and the pipeline compares the copies with the tag.
- **A connection names one with its source:** `schemas: [mailer/index-job]`. The Go type is in `rdk-managed/schemas/mailer`, in the package `mailerschemas`, so that it never has the name of another package. An API's document can't name one.
- **The other repository needs no setting for this,** only a tag. In a public repository, everyone can read its schemas anyway.
- **A field's classification has to exist in this project,** if this project has classifications. Otherwise it is an error.

## What it doesn't do

- **It doesn't check messages.** The limits in a schema, such as `maxLength`, hold for an API's requests, as today. For a queue, a step or live updates they only describe the message. The README says this where it introduces schemas, so that nobody relies on them.
- **It doesn't compare a schema with its older version.** Messages that wait during a deployment can be of the old form, as today.
- **It doesn't type how a job of a step function is started.** Its steps have types, but the whole job's input isn't described anywhere today.

| Backlog entry | What it gets |
| --- | --- |
| B58, new: check messages against their schemas | Checks when a message is sent, in the schema's `New` function, and when it is received, what happens to one that fails, and changes that are unsafe while old messages wait |
| B59, new: TypeScript types from schemas | Types for web apps, for the API and for live updates |
| B49, exists: check data in flight against its classification | A note that it can build on B58 and on classified fields |

B58 and B49 differ. B58 asks whether a message has the right form, which is always a clear yes or no. B49 asks whether a field in the right form holds data that it shouldn't, such as an address in a subject line, and can only make a good guess.

## jmail as an example

- **The queue's `Job`** is one Go type that the sender and the receiver share by hand. It would become a schema.
- **The event `Happened`** is a Go type written to match the table's `reshape`. `rdk apply` would compare the two.
- **The envelope and the manifest** exist as files and again in the API's document, with a test that compares them. They could become one file each. They use some keywords that rdk refuses, so jmail-core would first move those rules into its code. That is jmail-core's choice, and not part of this work.

## How it is built

There are five pull requests, in this order. Each is useful alone, and a draft until it is tested.

1. **Schemas, their Go types, and naming them,** with the comparison of schedules and events.
2. **Schemas in an API's document.**
3. **The send function for queues.**
4. **The policy, and the classification of schemas and fields, with their Go tags.**
5. **Schemas of another repository.**

- **Nothing changes in AWS:** no new resources, permissions or bootstrap.
- **One live test** is enough, after part 3: a function sends a message, and the queue's function gets it. It needs the user's approval first, with a price.
- **Tests come first.** One of them shows that a project without schemas gets the same output as before. Another builds and runs the code of the full example: objects inside objects, optional fields, both together, lists of objects, and a schema that two others share.
- **The documents change with each part:** the README, the release notes and `rdk explain`.

## Settled with the approval

These came up while writing, and were approved with the design:

1. Several schemas on one queue are told apart by a field with a fixed value in each.
2. `$id` is refused.
3. A reason on a connection doesn't excuse a classified schema or field.
4. The policy is a kind of its own, `policy/schemas`, and not a setting in each kind's policy.
5. The limits in a queue's schema aren't checked until B58.
6. rdk fills in the fixed values of a schema when it sends.

## Libraries

The user asked for reputable libraries to do as much of the work as practical (2 January 2027). Eleven were compared, most of them on the full example.

- **`santhosh-tekuri/jsonschema` v6, which rdk has already,** follows references between files, checks that each file is a valid 2020-12 schema, and compares fixed data with a schema.
- **The Go types come from the type maker that APIs have** (`internal/openapi/apigen`), extended. go-jsonschema, ogen and quicktype gave wrong or missing types for a `const`, a shared schema or an optional field. oapi-codegen came close
  with an adapter, but it takes keywords that it doesn't follow without a word, so rdk's strict reader would have to stay. Two type makers could also give one schema two types.
- **Copying a schema into an API's document is rdk's own code.** libopenapi does it well, but the result no longer has the file and line that an error has to name.
