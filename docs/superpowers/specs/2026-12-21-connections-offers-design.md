# Connections — offers made by the target, taken up by the consumer

**Status:** implemented on branch `pr3-connections` (2026-12-21). Plan: `docs/superpowers/plans/2026-12-21-connections.md`. Revises DD-6 before any connection code exists.

## Problem

DD-11 step 3 starts with "a Lambda reads an S3 bucket". DD-6 describes
connections as types from one global rdk catalogue (`reads`, `writes`,
`triggered-by`, …), each fixing its effects, declared on a side the type names.
Two problems surfaced before any code was written:

- **Connections have no settings.** "Read-only", or "only under `thumbnails/`",
  has nowhere to go. A global type would need its own settings schema, which
  duplicates what each resource kind already knows about itself.
- **The effects depend on both ends.** A Lambda reading a bucket gets a role
  policy and the bucket's name and ARN. A CloudFront distribution reading a
  bucket (later) needs Origin Access Control and a bucket-policy statement, and
  gets no values at all. A global type that fixes its effects cannot express
  that.

## Decisions taken in review

| Question | Decision |
| --- | --- |
| Who defines what a connection means | The **target's kind**. It publishes an **offer**: the settings a consumer may give, with their documentation, and the effects those settings produce. There is no global catalogue of connection types. |
| Which side declares the connection | Always the **consumer**, the resource that uses the target. One rule, so readers always know where to look. |
| The YAML shape | `connections:` maps a target's name to a **list** of entries, each entry being settings from the target's offer. |
| More than one entry per target | Allowed by the shape, rejected at first with a clear error. The list exists so that, for example, read on one prefix and write on another can be added later without a breaking change. (Since done for buckets, with `folder`: DD-36.) |
| Where effects land | On either end. An entry is metadata that the two kinds turn into actions on their own side. |
| What a consumer can receive | Declared by the consumer's kind as **capabilities**. The offer produces effects only through capabilities the consumer has. |
| Values passed to the consumer | A capability named **key-value data**: short string pairs. How a kind delivers them is its own business: a Lambda turns them into environment variables. |
| The first offer | S3 offers `profile: read-only \| write-only \| read-write`, defaulting to `read-write`. |
| Whether `write-only` can delete | Yes: "write" means change, and a writer that cannot delete would be a surprise. A write-but-not-delete profile can be added later if needed. |
| The Lambda environment's 4 KB limit | Checked at generate time against the worst case (below). |
| Seeing what shapes a resource | Until `rdk explain` exists, the generated README lists each resource's connections in and out (below). |
| What a resource name may be | Every resource name (and connection target) is lowercase ASCII letters, digits and dashes, starting with a letter and not ending with a dash: `^[a-z]([a-z0-9-]*[a-z0-9])?$`. Names feed S3, IAM, DNS labels, keys and Go packages, which accept nothing wider, and the rule stops near-duplicates (`photo-store` and `photo_store`) from colliding. Kinds may be stricter. Decided 2026-12-21, replacing the wider Terraform-label rule. |
| What the project name may be | The `config` definition's `name` follows the same rule and is at most 20 characters. Naming policy will compose `<project>-<env>-<name>`; AWS caps function and role names at 64 and a Lambda's own name takes up to 32, so the project, the environment and two dashes share the other 32, and a project of up to 20 leaves 10 for `-<env>-`. `rdk init` seeds a slug of the directory name (accented Latin letters transliterated), cut to 20 and with any trailing dash dropped, and says so when it differs from the directory name. |

## The definition

```yaml
kind: lambda
name: thumbnailer
description: Resizes uploaded images
input: { type: ResizeRequest }
output: { type: ResizeResult }
connections:
  photos:                  # an s3-bucket definition named photos
    - profile: read-only   # settings from s3-bucket's offer
  archive:
    - {}                   # the offer's defaults: read-write
```

Rules, all checked at parse time with diagnostics that name the file and field:

- The target exists, and its kind makes an offer. A kind with no offer cannot be
  a target.
- The consumer's kind has every capability the offer needs. `s3-bucket` has no
  capabilities yet, so `connections:` on a bucket is an error.
- Each entry is valid against the offer's settings schema: the same field
  machinery as a kind's own fields (types, choices, defaults, per-field docs per
  DD-13, registered codes only). Offers have no cross-field `Validate` hook
  yet; it is needed when `profile` and `prefix` can interact.
- A target listed more than once is impossible, since it is a map key. A list
  with more than one entry is `connection-multiple-entries`, with a hint that
  this is planned but not yet supported.
- A resource cannot connect to itself.
- `connections:` is optional and may be empty. An empty list (`photos: []`) is
  an error, since it is probably a mistake; write `- {}` for the defaults.

## Offers and capabilities

```text
target kind                       consumer kind
  Offer                             Capabilities
    Requires  (capabilities)          principal       an IAM principal (role ARN)
    Settings  (schema.Field list)     key-value data  short string pairs
    Effects(settings, consumer)
      → []Effect                    (more later: event source, network, …)
```

An offer declares the capabilities a consumer must have for it to mean anything
(`Requires`; the S3 offer requires a principal). A consumer lacking one is
`connection-capability-missing`. Other capabilities are optional: a consumer
with no key-value data, such as a future CloudFront distribution, simply
receives none. An offer's `Effects` gets the entry's settings and the
consumer's capabilities, and returns only effects that consumer can receive. A
returned effect needing a capability the consumer lacks is an rdk bug. Each effect names which side it lands on and what it is:

| Effect | Lands on | Needs | Becomes |
| --- | --- | --- | --- |
| Identity policy statement | consumer | principal | A statement in the consumer's role policy. |
| Key-value pair | consumer | key-value data | For a Lambda, an environment variable. |
| Resource policy statement | target | principal | A statement in the target's resource policy (bucket policy). Not used by the first offer. |

Later effects (event notifications, invoke permissions) are added the same way,
which is how triggers fit in. **Changed 2026-12-25 (DD-23):** this said that S3 could offer
`{ trigger: object-created }` to the function. A trigger is declared by its source
instead: the Lambda offers `profile: invoke`, and what starts it takes that up. A bucket
that calls one function for two prefixes will first need several entries per target.

### How effects reach Terraform

Computation lives in modules (DD-12). rdk does not write IAM JSON; it passes
structured data as module inputs:

- The consumer's module gets `policy_statements`, a list of
  `{ effect, actions, resources }` objects, and builds the policy with
  `data "aws_iam_policy_document"` (never `jsonencode`).
- The consumer's module gets `connection_values`, a map of key-value data. The
  lambda module merges it into the function's environment.
- ARNs and names cross between modules as Terraform references
  (`${module.photos.arn}`) through the DD-12 output contract, so a target kind
  declares the outputs its offer uses.
- Effects are sorted (by target name, then by effect) so output is deterministic
  (DD-1).

## The S3 offer

| `profile` | Actions on objects (`<arn>/*`) | Actions on the bucket (`<arn>`) |
| --- | --- | --- |
| `read-only` | `s3:GetObject` | `s3:ListBucket` |
| `write-only` | `s3:PutObject`, `s3:DeleteObject`, `s3:AbortMultipartUpload` | none |
| `read-write` (default) | all of the above | `s3:ListBucket` |

Key-value data, for every profile:

| Key | Value |
| --- | --- |
| `<TARGET>_BUCKET_NAME` | the bucket name |
| `<TARGET>_BUCKET_ARN` | the bucket ARN |

`<TARGET>` is the target's name in upper case with `-` turned into `_`
(`photo-store` → `PHOTO_STORE_BUCKET_NAME`). The name rule makes two targets
mapping to the same key impossible today; `connection-key-collision` still
guards it, naming both, in case a future offer builds keys differently.
The consumer's kind also checks each key against its own rules: a Lambda
rejects keys outside its environment-variable grammar or among the names Lambda
reserves, as `connection-bad-key`, naming the target to rename.

Same-account access needs only the identity policy, so this offer adds no
bucket-policy statement.

## Size of key-value data

A Lambda's whole environment is capped at 4 KB, and connection values are only
part of it: variables the definition sets itself (not yet possible) share the
same quota. So the check belongs to the consumer kind, over everything it will
deliver, not to connect over connection pairs. The resolver calls the kind's
`CheckReceived` once for every consumer (even one with no connections, so a
future `environment:` field is checked too) with its attributes and every
rendered effect, and the kind returns errors and warnings.

Each key-value pair declares a `ValueLength`, in bytes, with a minimum and a
maximum that are each a number or explicitly unknown: `Exactly(n)`,
`Between(min, max)`, `AtMost(max)`, `AtLeast(min)` or `UnknownLength()`. A
literal is always exactly its own length. A bucket's name is exactly the
definition's name (until naming policy composes it), and its ARN is between the
`arn:aws:s3:::` and `arn:aws-us-gov:s3:::` prefixes plus the name.
`offer.EnvironmentSize` adds each key's length and the known bounds, and lists
the sources whose maximum is unknown.

The Lambda then reports:

- `environment-too-large` as an error, saying it *will* exceed 4096 bytes if
  even the minimum is over, or *could* exceed it if only the maximum is over
  (giving the range). Contributions are listed by source, largest first.
- `environment-size-unchecked` as a warning, if the minimum fits but some
  maximum is unknown, naming those sources: the limit cannot be fully checked.

Whether the `=` between name and value counts towards Lambda's quota is
undocumented; rdk counts names plus values. Exactly at the limit is accepted.

## When a value is known

A value becomes known to rdk at one of three times, and that decides where it
can go:

- **Generate time**: literals, and every key. Can go anywhere, including
  generated code and the README.
- **Deploy time**: Terraform references to a target's outputs, such as a bucket
  ARN. Only module inputs, environment variables and policies, never generated
  code or the README, because the text does not exist until Terraform has run.
  `Value.KnownAt` reports it.
- **Run time** (future): secrets the function fetches itself; rdk delivers a
  pointer to them, not the value. No value can be built with it yet.

Open design, not built: consumers will declare which times they accept (a
build-time config consumer cannot take a deploy-time value); because keys are
known at generate time, a typed accessor can be generated in Go, such as
`func PhotosBucketName() string { return os.Getenv(...) }`; and sensitivity is
a separate property (never in the README, plan output or plain environment
variables).

## Connections in the generated README

`rdk-managed/README.md` gains a section listing, for each resource with any,
its connections out (target, settings, the values it receives) and in
(consumer, settings). It is generated from the same graph as the effects, sorted
by name, and golden-tested. It answers "what shapes this Lambda's IAM?" until
`rdk explain` exists.

## Changes to existing decisions

- **DD-6** is rewritten. It keeps: connections declared once, inline in a
  resource; normalised into a validated graph that drives IAM, values and
  diagrams; wiring over the DD-12 output contract. It changes: no global typed
  catalogue (offers belong to target kinds); the declaring side is always the
  consumer; connections carry settings; effects depend on the consumer's
  capabilities.
- **DD-12** is unchanged. References still carry a single value; connections
  carry behaviour.
- **The lambda kind** gains the capabilities principal and key-value data, the
  `connections` field, and the `policy_statements` and `connection_values`
  module inputs.
- **The s3-bucket kind** gains its offer and declares the outputs it uses
  (`arn`, `name`).

## Out of scope

- `prefix` and other S3 settings, and several entries per target. (Since done as `folder`: DD-36.)
- A cross-field validation hook for offers (kinds have one); add it with the
  first offer whose settings interact.
- Triggers and other non-IAM effects.
- Per-caller scoping (each user only their own prefix). A static policy on the
  Lambda's role cannot express it; it needs scoped credentials per request or
  checks in user code, and belongs with a future identity resource.
- Targets that rdk does not manage, and connections across environments.
- Overriding the key names of key-value data.
- Setting environment variables on a lambda definition. (Since done, with
  `variables`. This note once said that such a variable would override a
  connection's of the same name. DD-35 decided otherwise: it is an error.)
