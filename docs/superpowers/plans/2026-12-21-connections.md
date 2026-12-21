# Connections (Lambda reads S3) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `kind: lambda` definition can declare `connections:` to an `s3-bucket`, with settings from the bucket's offer. `rdk apply` turns that into an IAM policy on the Lambda's role and the bucket's name and ARN in the Lambda's environment. The generated README lists every connection.

**Architecture:** Kinds gain two optional capabilities. A target kind implements `kind.Offerer`: an offer (a settings schema plus an effects function). A consumer kind implements `kind.Consumer`: the capabilities it can receive, and how received effects become its module inputs. Parse checks the shape of `connections:` in each file. A new `internal/connect` package then resolves the whole set of definitions into a validated graph: it checks targets, offers, capabilities and settings, computes each entry's effects, and checks key collisions and size limits. Generate merges each consumer's effects into its module call, and Terraform references (`${module.<target>.<output>}`) carry names and ARNs between modules.

**Tech Stack:** Go 1.26, goccy/go-yaml, OpenTofu or Terraform for validation, AWS provider `~> 6.0`.

**Design spec:** `docs/superpowers/specs/2026-12-21-connections-offers-design.md`. **Decision:** DD-6 (revised 2026-12-21).

**Standing rules for implementers:** test first, showing each behavioural failure; no panics in library code; every new diagnostic code goes in `internal/diag/codes.go` (constant and `all`) and `docs/errors.md`; every new field has a description and an example (DD-13); output is deterministic (DD-1); IAM policies are built with `data "aws_iam_policy_document"`, never `jsonencode`; British English in prose.

---

## File Structure

**New:**

- `internal/offer/offer.go`: the leaf types shared by kinds and the resolver: `Offer`, `Capability`, `Effect`, and `Ref` (a reference to a target's declared output). A leaf package, so `kind` can name these types without an import cycle.
- `internal/connect/connect.go`: `Resolve(defs) (Graph, []diag.Diagnostic)`, the graph, and the per-consumer effects.
- `testdata/golden/connections/`: a golden case with a Lambda connected to two buckets.

**Modified:**

- `internal/kind/kind.go`: the optional `Offerer` and `Consumer` interfaces.
- `internal/parse/parse.go`, `validate.go`: the `connections:` shape, and settings validation exported for the resolver.
- `internal/kind/s3bucket/`: the offer, and a `name` output.
- `internal/kind/lambda/`: the capabilities, the `connections` field's documentation, the new module inputs, and the module changes.
- `internal/generate/generate.go`, `tfjson.go`, `static/README.md`: effects merged into module calls, and the connections section of the README.
- `internal/apply/apply.go`: runs the resolver after parse.
- `internal/diag/codes.go`, `docs/errors.md`: the new codes.
- `golden_test.go`: the new golden case in `TestGolden` and `TestTerraformValidate`.
- `docs/design-decisions.md`: DD-11 step 3 progress.

---

## Task 1: The offer types and kind interfaces

**Files:** `internal/offer/offer.go` and its tests, `internal/kind/kind.go`, `internal/kind/kind_test.go`.

- [x] **Step 1: Write the failing tests.**
  - `offer.Offer` holds `Description string` and `Settings []schema.Field`. A test over every registered `Offerer` checks that each setting has a description and an example, and that each setting's name is unique (DD-13).
  - `offer.Capability` is a closed set: `Principal` and `KeyValue`. Unknown values are impossible to construct from outside the package, or rejected by a `Valid()` method.
  - `offer.Effect` is a tagged value with exactly one member set: `IdentityPolicy{Effect, Actions, Resources}` or `KeyValuePair{Key, Value, ValueLength}` (a `Length` in bytes: a minimum and a maximum, each a number or unknown) (not `KeyValue`, which is the capability). Resources and Value are `[]offer.Value`/`offer.Value`, where a `Value` is either a literal string (`offer.Literal`) or a reference built with `offer.RefTo(output, suffix)` (for example `RefTo("arn", "/*")`). Each effect reports the capability it needs through `Needs()` (an identity policy needs `Principal`, a key-value pair needs `KeyValue`).
  - `offer.Offer` has `Requires []Capability`: the capabilities a consumer must have for the offer to mean anything. Other capabilities are optional. `Validate` rejects an invalid or duplicated entry. `offer.Has(caps, c)` is the shared membership test.
  - `kind.Offerer`: `Offer() offer.Offer` and `Effects(target string, targetAttrs, settings map[string]any, consumer []offer.Capability) ([]offer.Effect, error)`. The offer returns only effects the consumer can receive. `kind.Consumer`: `Capabilities() []offer.Capability`, `CheckReceived(attrs map[string]any, effects []offer.Rendered) []schema.FieldError` (the kind checks everything it will receive, once per consumer, and returns errors and warnings; nil means fine), and `ConnectionInputs(effects []offer.Rendered) (map[string]any, error)`. `offer.Rendered` is an effect whose `Ref`s are already rendered to Terraform strings (see Task 3), so `kind` never imports `connect`.
  - A kind implementing neither is unaffected: `s3-bucket` today, `config`.
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.** No behaviour beyond the types and interfaces. Document each type with why it exists.
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(kind): offer, capability and effect types`

---

## Task 2: Parse the shape of `connections:`

**Files:** `internal/parse/parse.go`, `validate.go`, `parse_test.go`, `internal/diag/codes.go`, `docs/errors.md`.

- [x] **Step 1: Write the failing tests**, with fake kinds registered in the test so this task does not depend on Task 4.
  - `connections` is a reserved field name. On a kind that does not implement `kind.Consumer`, its presence gives `connections-not-accepted`, naming the kind.
  - On a consumer kind, `connections` must be a mapping. Each key must be an identifier (the same rule as `name`), and each value must be a non-empty list of mappings. Other shapes give `bad-connections`, naming the path (`connections.photos[0]`).
  - An empty list gives `connection-empty`, with the hint "write `- {}` to take the offer's defaults".
  - More than one entry gives `connection-multiple-entries`, with a hint that several entries per target are planned but not yet supported.
  - Connecting to the definition's own name gives `connection-self`.
  - Parse does **not** validate the settings or look up the target: it cannot see other files. It stores the connections on `Definition` in a typed form (`[]Connection{Target string; Settings map[string]any; Line int}`, sorted by target) rather than leaving them in `Attrs`.
  - Export the settings validation that kind fields already use (for example `parse.ValidateSettings(file, fieldPrefix string, fields []schema.Field, doc map[string]any)`), so the resolver validates an entry exactly as parse validates a field, with field paths such as `connections.photos[0].profile`. Test it directly with a choice field and an unknown key.
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.** Keep parse kind-agnostic beyond the `kind.Consumer` type assertion.
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(parse): the shape of connections`

---

## Task 3: Resolve the connection graph

**Files:** `internal/connect/connect.go` and its tests, `internal/apply/apply.go`, `internal/apply/*_test.go`, `internal/diag/codes.go`, `docs/errors.md`.

- [x] **Step 1: Write the failing tests**, again with fake kinds.
  - `Resolve(defs)` returns a `Graph` and diagnostics, and wraps unexported `resolve(defs, lookup)` that takes the kind lookup as an argument (no package-level seams; tests pass fake kinds). Each diagnostic names the consumer's file and the field path.
  - An unknown target gives `connection-target-unknown`, listing the nearest resource names in the hint.
  - A target whose kind is not an `Offerer` gives `connection-target-no-offer`, naming its kind.
  - A consumer lacking a capability in the offer's `Requires` gives `connection-capability-missing`, naming the capability and both kinds. This is checked before `Effects` is called, and `Effects` receives the consumer's capabilities.
  - Each returned effect is checked with `Valid()` before `Needs()` is read. A returned effect whose `Needs()` the consumer lacks is an rdk bug in the offer, reported as `CodeInternal`.
  - Settings are validated against the offer with the exported parse helper. `ValidateSettings` returns the first problem per entry (use `errors.As` into `*diag.Error`), so the resolver collects one diagnostic per entry across entries. Defaults come from the offer's fields and are applied before `Effects` is called.
  - Each entry's `Ref`s are rendered against the target's module label: `Ref{Output: "arn", Suffix: "/*"}` on target `photos` becomes `${module.photos.arn}/*`. Rendering is the only place that knows the label format.
  - Two connections producing the same key-value key give `connection-key-collision`, naming both targets.
  - The graph exposes, for each resource, its connections out (target, settings with defaults, effects) and in (consumer, settings), sorted by name. The README task reads this.
  - Every collected error is reported in one run, not just the first.
  - `apply.Run` calls `Resolve` after parse and before generation. A broken definition is still reported ahead of connection errors, and connection errors ahead of a missing `go.mod`. Nothing is published when there are connection errors. *(Partly deferred, now done in Task 4 with the real kinds: `apply.Run` calls `Resolve` and returns every diagnostic, but no registered kind is a `Consumer` yet, so the Run-level ordering and nothing-published tests land with Task 4. `connect.Error` and the logger reporting every joined diagnostic are tested now.)*
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.** Effects are sorted (by target, then effect kind, then content) so output is deterministic.
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(connect): resolve definitions into a validated connection graph`

---

## Task 4: The S3 offer and the Lambda as consumer

**Files:** `internal/kind/s3bucket/` (Go, `module/outputs.tf`, tests), `internal/kind/lambda/` (Go, `module/*.tf`, tests).

- [x] **Step 1: Write the failing tests.**
  - **S3 offer:** `Requires` is `Principal`. One setting, `profile`, with choices `read-only`, `write-only` and `read-write`, default `read-write`, and a description and example. `Effects` returns, per the spec's table:
    - `read-only`: `s3:GetObject` on `Ref{arn, "/*"}`, and `s3:ListBucket` on `Ref{arn}`;
    - `write-only`: `s3:PutObject`, `s3:DeleteObject` and `s3:AbortMultipartUpload` on `Ref{arn, "/*"}`;
    - `read-write`: all of the above;
    - for every profile, key-value `<TARGET>_BUCKET_NAME` (`Ref{name}`, exactly the target's name length) and `<TARGET>_BUCKET_ARN` (`Ref{arn}`, between the `arn:aws:s3:::` and `arn:aws-us-gov:s3:::` prefixes plus the name), where `<TARGET>` is the target's name upper-cased with `-` turned into `_`.
  - Key-value pairs are emitted only when the consumer has `KeyValue`; a test passes a consumer with only `Principal` and expects policies and no pairs, and another passes both.
  - Statements use one statement per resource shape, so the output is stable and readable: the object actions in one, `s3:ListBucket` in another.
  - **S3 module:** gains an output `name` (the bucket name). Keep `id` for compatibility within the module.
  - **Lambda consumer:** `Capabilities()` is `Principal` and `KeyValue`; `CheckReceived` checks the whole environment (its own variables, none yet, plus connection values) against 4096 bytes. `ConnectionInputs` returns `policy_statements` (a list of `{ effect, actions, resources }`) and `connection_values` (a map), or neither when there are no effects. A clash with an input `ModuleCall` already sets is an error.
  - **Lambda module:**
    - `variable "policy_statements"` and `variable "connection_values"`, both defaulting to empty, with descriptions.
    - `data "aws_iam_policy_document" "connections"` with a `dynamic "statement"` over `var.policy_statements`, and an `aws_iam_role_policy` attached to the role, created only when there are statements (`count`).
    - An `environment` block, created only when `connection_values` is non-empty (`dynamic`), so a Lambda with no connections has no empty environment block and no perpetual diff.
    - The function `depends_on` the new role policy, so the first invocation already has access.
  - Every `RefTo` output an offer can return exists in the target module's `outputs.tf`.
  - Each `Consumer`'s `Capabilities()` are valid and unique.
  - The S3 offer's setting `Default`s are members of their `Choices`: covered by the registry test `TestRegisteredFieldsAreCoherent` in `internal/parse` (Task 2), so no new test is needed.
  - `TestModuleBuildsPoliciesWithPolicyDocuments` still passes.
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.**
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(kind): s3-bucket offers profiles; lambda receives connections`

---

## Task 5: Generate the wiring

**Files:** `internal/generate/generate.go`, `tfjson.go`, tests, `golden_test.go`, `testdata/golden/connections/`.

- [x] **Step 1: Write the failing tests.**
  - `generate.Build` takes the resolved graph (through `Context`, or an extra argument; pick one and say why). For each consumer, it merges `ConnectionInputs` into the module call. Inputs from the two sources never silently overwrite each other.
  - New golden case `testdata/golden/connections/`: one Lambda `thumbnailer` with `connections: { photos: [ { profile: read-only } ], archive: [ {} ] }`, and two `s3-bucket` definitions `photos` and `archive`. Regenerate with `-update` and read every file: the module call carries `policy_statements` with `${module.photos.arn}/*` and similar, and `connection_values` with `PHOTOS_BUCKET_NAME` and the rest.
  - `TestTerraformValidate` runs over the new case and passes.
  - The Lambda golden case without connections is unchanged apart from the new module inputs' defaults in the vendored module.
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.**
- [x] **Step 4: Run `go test ./...`. It must pass.** `TestGeneratedLambdaCompiles` must still pass.
- [x] **Step 5: Commit.** `feat(generate): wire connection effects into module calls`

---

## Task 6: Check what a consumer receives, including the size of its environment

**Files:** `internal/connect/connect.go`, tests, `internal/diag/codes.go`, `docs/errors.md`.

- [x] **Step 1: Write the failing tests.**
  - The resolver calls the consumer kind's `CheckReceived` once for every consumer, even one with no connections, with its attributes and every rendered effect (key-value pairs marked with their target). The kind returns errors and warnings. A Lambda's environment is capped at 4096 bytes in total, so its own variables (none yet) and connection values share the quota.
  - Each pair declares a `ValueLength` (bytes; min and max each a number or unknown: `Exactly`, `Between`, `AtMost`, `AtLeast`, `UnknownLength`); a literal is exactly its own length. `offer.EnvironmentSize` sums keys and known bounds and lists sources with an unknown maximum.
  - The Lambda reports `environment-too-large` (an error) if the minimum is over (it will exceed) or the known maximum is over (it could exceed, with the range), naming contributions largest first; and `environment-size-unchecked` (a warning, carried through `connect.Split` into `apply.Result.Warnings`) if the minimum fits but a maximum is unknown. Exactly at the limit is accepted.
  - With the real S3 offer, 74 bucket connections with 3-byte names surely fit; the 75th could exceed the limit and the 86th will.
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.**
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(connect): check key-value data against the consumer's limit`

---

## Task 7: Connections in the generated README

**Files:** `internal/generate/generate.go`, `static/README.md`, tests, golden READMEs.

- [x] **Step 1: Write the failing tests.**
  - When any connection exists, the README gains a "Connections" section. For each resource with connections, in name order: connections out (target, settings including defaults, the keys it receives) and connections in (consumer, settings).
  - With no connections, the README is byte-identical to today's, so existing golden cases do not change.
  - The section is Markdown that passes markdownlint (check it once by hand with `npx --yes markdownlint-cli2` on the generated golden file).
- [x] **Step 2: Run them and confirm they fail.**
- [x] **Step 3: Implement.** Generated from the graph, never from definitions directly.
- [x] **Step 4: Run `go test ./...`. It must pass.**
- [x] **Step 5: Commit.** `feat(generate): list connections in the managed README`

---

## Task 8: Documentation

- [x] **Step 1:** In DD-11, note under step 3 that the first slice (connections, with S3's offer and the Lambda as consumer) is delivered, and that naming policy and environments remain.
- [x] **Step 2:** Check `docs/errors.md` has every new code, and that the spec's "Status" says implemented.
- [x] **Step 3:** Run `npx --yes cspell@10 lint` and `npx --yes markdownlint-cli2` on the changed Markdown; add genuine new words to `cspell.json` as single inserted lines.
- [x] **Step 4: Commit.** `docs: record the first connection slice`

---

## Final verification

- [x] **Step 1:** Run `go test -race ./... && gofmt -l . && go vet ./... && go mod tidy -diff`, with tofu or terraform installed and network available.
- [x] **Step 2: Deploy in the sandbox** (account 385898312997, ap-southeast-2; `AWS_PROFILE=sandbox` to create and destroy, `sandbox-ro` to inspect). This also covers the trust policy's move to `aws_iam_policy_document`, which has not been deployed yet.
  1. In a fresh directory: `rdk init --module example.com/demo`; add a Lambda with `connections: { photos: [ { profile: read-only } ] }` and an `s3-bucket` named `photos` (pick a globally unique name, and delete it afterwards).
  2. `rdk apply`; edit the seeded handler to list the bucket named by `PHOTOS_BUCKET_NAME` with the AWS SDK for Go v2, then try to put an object; `go mod tidy`; `go run ./rdk-managed/build`.
  3. `terraform init` and `terraform apply` in `rdk-managed/terraform`.
  4. Invoke: the list succeeds and the put is denied with `AccessDenied`.
  5. Rebuild without changes; `terraform plan` reports no changes.
  6. `terraform destroy`, then confirm with read-only calls that the function, role, log group and bucket are gone. Empty the scratchpad.

  Capture the output for the PR's evidence.

  Done 2026-12-22 in the sandbox (ap-southeast-2): a Lambda `lister` with `read-only` on bucket `rdkfv-201cf5ee` deployed 8 resources (the trust policy built with `aws_iam_policy_document` included). Two invocations returned `{"list":"ok","put":"AccessDenied"}`; the environment held `RDKFV_201CF5EE_BUCKET_NAME` and `_ARN`; the log line carried `request_id` and `trace_id`. A from-scratch rebuild gave the same zip hash and `terraform plan` found no differences. `terraform destroy` removed all 8, confirmed gone; scratchpad emptied.

- [ ] **Step 3:** Push, open the PR using the `pr` skill's template, and wait for CI and for a Codex review naming the head commit.
