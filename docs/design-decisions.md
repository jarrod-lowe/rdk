# Design Decisions

Concrete decisions that refine `GOAL.md` and mitigate faults raised in
`alternatives.md`. ADR-style: each records the decision, why, and the **residual
risk we're still on the hook for** — so mitigating a fault doesn't quietly become
"fault solved, stop thinking about it."

## DD-1 — Generation is strictly deterministic, verified by golden tests

**Decision.** `rdk apply` generation is a pure function of the definition inputs
(plus the pinned rdk version): identical inputs produce byte-identical output. A
test harness runs rdk over a library of definition sets and asserts the produced
tree matches committed golden output exactly. When output legitimately changes,
the workflow is: review the diff, then update the golden files.

**Why.** Directly targets the "delete-and-rewrite the managed dir" hazard
(alternatives.md fault #3). If regeneration is a guaranteed no-op when nothing
changed, a stray `apply` cannot perturb live infrastructure.

**Residual risk / still open.**

- **Determinism is not the same property as address stability**, and address
  stability is the one that actually protects infra. Golden tests over *fixed*
  inputs prove "same input → same output." They do **not** prove "a small input
  change → a small, safe output change." The dangerous case is a Terraform
  *resource address* shifting (a rename, a reorder, a `count` change, or an
  rdk-version change to naming) → Terraform plans a destroy/recreate of a live
  resource. To close this we also need:
  1. resource addresses derived deterministically from stable, user-chosen names
     — never from ordering or positional index;
  2. **evolution/delta golden tests** — take a definition set, apply a delta
     (rename / add / remove), and assert the resulting *diff*, specifically that
     no unintended destroy/recreate appears;
  3. a surfaced `terraform plan` for review before `apply` mutates anything.
- **Go map iteration is randomized.** The generator must sort keys / use ordered
  structures everywhere, or the golden tests themselves will flake. This is the
  concrete first determinism bug to guard against.

**Note (2026-12-24, DD-19).** The definition inputs now include the deployment
files, `rdk/deployments/<host>/<owner>/<repo>.yaml`. The output is still a pure
function of the committed files, and it does not depend on the order the files
are read in (a test generates with the files in every order). One deployment
file adds exactly one generated file, its own JSON, and changes nothing else.

## DD-2 — Thin generated `.tf.json`; Terraform modules do the heavy lifting

**Decision.** rdk emits *thin* Terraform in native JSON syntax — essentially
`module` blocks wiring user-facing inputs to rdk-maintained Terraform modules
written in HCL. The generator never builds an HCL emitter and never encodes rich
resource logic in JSON; all substantive resource logic lives in versioned HCL
modules rdk ships.

**Why.**

- JSON serializes trivially and deterministically from Go structs (supports
  DD-1), and module calls are the *one* thing JSON expresses cleanly —
  scalar/list/map inputs, no complex expressions. The awkward-in-JSON constructs
  (expressions, meta-arguments) stay in HCL where they're ergonomic.
- Heavy logic lives in real, human-readable, independently testable HCL
  (`terraform test` / terratest) rather than machine-generated config.
- **Module version pinning is the natural vehicle for "Improved Defaults"
  (fault #5)** and rdk-version upgrades: pin a module version per resource; new
  resources get the newer module; existing ones stay pinned until deliberately
  migrated.
- Modules give a first-class tool for the DD-1 address-stability residual:
  internal refactors ship `moved {}` blocks, so a module upgrade need not
  destroy/recreate.
- Provides a natural **extension seam** (eases fault #7): power users can be
  handed raw passthrough inputs, or drop their own module alongside, without rdk
  having to model everything.

**Residual risk / still open.**

- **Module distribution + versioning is the key open decision.** Two shapes:
  (a) rdk **vendors pinned module source** into a managed modules dir — fully
  reproducible from the rdk binary version, offline, no registry, but bloats the
  repo; (b) reference a **remote registry/git source by version (+ hash)** —
  small repos, but adds a `terraform init` network dependency and supply-chain
  surface. DD-1's determinism goal and the AI-friendly/offline goal lean toward
  (a); repo size leans toward (b). Pick deliberately.
  **→ Ratified (PR-1):** option (a), vendored — modules are embedded in the rdk
  binary (`go:embed`) and written into the managed dir by apply. Fully hermetic
  and offline; module version ≡ rdk version.
- **Address stability moved *inside* the module.** The DD-1 residual doesn't
  vanish — a module upgrade that renames internal resources still
  destroys/recreates unless the module authors `moved {}` blocks. Convention:
  every module refactor ships `moved` blocks, and evolution/delta golden tests
  cover module version bumps.
- The resource-definition → module-input mapping is another schema surface; keep
  it mechanical and deterministic, and treat a module's changed variable
  interface as a version-migration event (ties back to Improved Defaults).
- Comments still can't live in `.tf.json` (use a Terraform-ignored `//` key if
  annotations are needed), and the encoder must emit deterministic key ordering.

## DD-3 — User code lives behind a seeded, never-regenerated boundary

**Decision.** The managed dir contains the resource entrypoint (e.g. a Lambda's
`main`), which imports a *user-owned* directory. On first creation, rdk seeds
that directory with a stub implementing the required call-in signature (returning
a base/placeholder or error value). After seeding, rdk never rewrites that file —
it belongs to the developer. The seam between generated and hand-written code is
a **directory/import boundary**, not marker-regions inside a shared file.

**Why.** Targets the "managed-vs-editable code boundary is hand-waved" fault
(#6). Managed code is fully owned and overwritten freely; user code is created
once and then untouched. No in-file merging, ever.

**Delivered in PR-2 (Lambda).**

- **Seeding happens under the transaction lock.** A seed is a write, and
  `rdk lock` promises that no apply writes while the repository is held. So
  seeds ride along on the `FileSet` and `Materialize` creates them under
  `.rdk/apply.lock`, after the re-check that precedes anything becoming visible
  and before the publish renames. A file that exists is left alone; a failed
  seed aborts the apply with nothing published, and re-running is safe.
- **The contract is a generic interface, asserted in the user's file.** The
  seeded handler carries `var _ lambdaruntime.Handler[In, Out] = (*Handler)(nil)`.
  If a later rdk changes the required signature, the compile error lands on that
  line in the developer's file, not in managed code.
- **Seeded type files are named `<snake>_type.go`.** Go treats `_test` and
  `_<GOOS>`/`_<GOARCH>` suffixes as build constraints, so a type called
  `MainTest` or `FooWindows` would otherwise seed a file that is test-only or
  never built for Lambda. The fixed suffix means no seeded name can match those
  rules. Whether a type already exists is decided per file, never by parsing
  user Go.
- **Warn-and-leave is the `orphaned-handler` diagnostic.** `rdk apply` warns
  about any `handlers/<dir>/` with no matching definition and leaves it alone.

**Residual risk / still open.**

- ~~Express the call-in contract as a Go interface.~~ **Resolved (PR-2):** the
  `Handler[In, Out]` interface and the `var _` assertion above; the compiler
  enforces the signature and reports it in the user's file.
- ~~Decide what happens to user files when their resource is deleted.~~
  **Resolved (PR-2):** warn-and-leave, implemented as `orphaned-handler`. rdk
  never deletes developer code.
- Signature evolution across rdk versions still needs a migration/messaging
  story (ties into Improved Defaults, fault #5 — a later pass). The assertion
  makes a break visible and local, but nothing yet tells the developer how to
  fix it.

## DD-4 — Reconcile happens before the commit, in the working tree

**Decision.** `rdk apply` regenerates managed files (and any rdk-owned files
outside the managed dir) in the working tree; the developer reviews the ordinary
`git diff` and commits. There is no external "template update" re-applied over
already-committed, diverged user code — so there is no three-way merge.

**Why.** Targets the Copier-style merge-conflict risk. Combined with DD-3 (rdk
never rewrites user files), the only files rdk overwrites are ones it fully owns,
so there is nothing to conflict *with*.

**Residual risk / still open.**

- **rdk-owned files that can't live in the managed dir** (GOAL.md's own open
  question) are the weak spot. If rdk overwrites one the user also edited, that's
  silent edit-loss — visible in `git diff`, but only if the developer looks. The
  robust version: maintain a **manifest of rdk-owned paths + the hash rdk last
  wrote**; on apply, if an owned file's current content ≠ last-written hash,
  *warn* ("you edited rdk-managed file X") instead of clobbering. The same
  manifest answers GOAL.md's "how do we know when to remove outside files":
  remove manifest entries that are no longer produced.
- The flow leans on the developer actually reading the diff. The manifest/hash
  check is what keeps it safe when they don't.
- **→ Resolved by DD-14** (manifest designed; edits are hard errors, not
  warnings; clean stale files are deleted).

## DD-5 — A raw-Terraform definition type is the first-class escape hatch

**Decision.** One definition type lets a developer supply Terraform directly. rdk
creates a user-owned Terraform module directory for it (seeded once with the
skeleton — `variables.tf` / `main.tf` / `outputs.tf`) and generates the thin JSON
`module` call that invokes it with the values specified in the definition. The
module *body* is the developer's; the *call* is rdk-managed.

**Settled 2026-12-25 (DD-23):** the contract is `inputs`, `outputs` and `connections` in
the definition; the AWS provider only, at rdk's version.

**Why.**

- Gives the SAM-style "drop to raw IaC" escape valve the plan was missing
  (fault #7) — but structured as a module call, so it reuses the *same* machinery
  as every other resource (DD-2). Nothing bespoke.
- Unifies the model: **every resource is ultimately a definition → module call.**
  Built-in types are rdk-shipped modules with rich definitions; the raw type is
  the same mechanism with a user-supplied module. The escape hatch validates the
  architecture rather than bolting onto it.
- The user module dir is owned exactly like DD-3 user code (seed-once, never
  rewritten), consistent with the managed/owned boundary already set.

**Residual risk / still open.**

- **The raw module is opaque to rdk.** The definition declares its inputs, outputs and
  connections (DD-23), and rdk creates the permissions it can. What it declares is still
  only the author's claim: a module can add a policy or a permission that no
  definition mentions, so the list of connections is complete only if authors are honest.
- **The escape hatch is where policy guarantees end.** Naming/sizing/OTel
  policies can't be enforced inside an opaque module. The best rdk can do is
  *pass policy-derived values as inputs* (computed name prefix, memory size, otel
  flag) and trust the module to honor them — it cannot guarantee compliance. Name
  this limit explicitly.
- Improved-Defaults version pinning (DD-2) does **not** apply — it's user code,
  not an rdk-shipped module, so upgrade and `moved`-block discipline fall to the
  developer.

## DD-6 — Connections are offers made by the target, taken up by the consumer

**Decision.** Keep GOAL.md's rule (no connection files; a connection is mentioned
in a resource). Revised 2026-12-21, before any connection code existed, from a
global catalogue of typed connections to offers owned by kinds (spec:
`docs/superpowers/specs/2026-12-21-connections-offers-design.md`):

- **The target's kind makes an offer.** An offer is the settings a consumer may
  give, documented field by field like a kind's own fields (DD-13), and the
  effects those settings produce. There is no global catalogue of connection
  types: S3 offers `profile: read-only | add-only | write-only | read-write` and a
  `folder`; another kind offers what makes sense for it.
- **Declared exactly once, always by the consumer**, the resource that uses the
  target. **For a trigger that is its source** (the user's decision, 2026-12-25):
  the schedule, API, bucket or queue that starts the work names the function, as it is
  the one that needs the function's ARN. (A queue does so under `connections` since DD-71, and its own kind says
  what there is to set.) One rule, so readers always know where to look:

  ```yaml
  connections:
    photos:                  # the target's name
      - profile: read-only   # settings from the target's offer
  ```

  Each target maps to a list of entries. A raw module takes several, one for each
  of its `access` profiles, and a bucket does, one for each profile and folder (DD-36).
  Each is an edge of the graph. Any other target takes
  one; the list keeps room for several without a breaking change.
- **An offer may differ by definition.** A kind's offer is the same for all its
  definitions, but a raw module's is the profiles that its own definition declares.
- **Effects land on either end, through the consumer's capabilities.** The
  consumer's kind declares what it can receive: an IAM principal, key-value data
  (short string pairs), and later more. An offer produces effects only through
  capabilities the consumer has: an identity-policy statement on the consumer, a
  key-value pair for the consumer, a resource-policy statement on the target. How
  a kind delivers key-value data is its own business (a Lambda uses environment
  variables), and so is any size limit on it.
- rdk parses every definition into a **normalised, directed connection graph**.
  That graph is the single source of truth for permissions and values on both
  endpoints, and for the connections listed in the generated README (and later
  the diagram and `rdk explain`).
- **Wiring runs over the DD-5 input/output contract.** Effects reach Terraform as
  structured module inputs; names and ARNs cross between modules as Terraform
  references to declared outputs (DD-12). rdk's own statements reach a module as data,
  and it builds the policy with `aws_iam_policy_document`. (A raw module gets a finished
  policy instead if a statement has a condition: DD-36.) What a raw module's `access`
  gives is a finished policy, made with `jsonencode`: it may have any condition, and
  nothing between the definition and IAM should have to know them all.
- **The graph is validated:** the target exists and makes an offer, the
  consumer has the capabilities it needs, settings are valid against the offer,
  no resource connects to itself, and key names do not collide.
- **A domain name is an offer too** (DD-55). A `dns-zone` offers `name`, to a consumer with the capability `domain-name`. Its effect is
  the full name, and a proof that it is ours. This is the one offer whose wiring runs both ways: the consumer's module gives the records to make back to
  the zone's module.

**Why.**

- The kind that owns a resource knows what access to it means. Settings such as
  "read-only" or a prefix need a schema, and the target's kind already has the
  machinery for one; a global type would duplicate it.
- Effects depend on both ends: a Lambda reading a bucket gets a role policy and
  the bucket's name, while a CloudFront distribution reading one needs Origin
  Access Control and a bucket-policy statement. Capabilities on the consumer
  express that without a type per pair.
- A single declaring side, the same for every connection, kills the "which side
  owns it" inconsistency at the root, and a map keyed by target makes duplicate
  edges impossible.
- Connections rdk does not model have an escape hatch already: a
  raw-Terraform resource (DD-5) writes the wiring by hand.

**Residual risk / still open.**

- **Effects on a resource originate elsewhere.** To know everything shaping a
  Lambda's IAM, you must find every connection it declares, and to know who
  reaches a bucket, every connection pointing at it. The generated README lists
  connections in and out (`rdk explain` leaves them to it, DD-31) (ties to #4/#5/#12).
- **Built-in triggers.** Only raw Terraform can start a function (DD-23). A bucket's
  notification, when built in, is declared by the bucket, which takes up the Lambda's
  `invoke` offer. A bucket that calls one function for two prefixes will need several
  entries for one target.
- **The function's file does not say what calls it.** The generated README does.
- **Per-caller scoping** (each end user only their own prefix) cannot be a
  static policy on a consumer's role; it needs scoped credentials per request or
  checks in user code, and belongs with a future identity resource.
- **Environment-specific resources (fault #2).** A connection may name a
  resource absent in some environment; needs a rule when #2 is designed.
- **Provider constraints leak through** (S3 notification overlap rules, size
  limits). Offers and capabilities must validate against them, not just against
  rdk's own rules.
- **External/unmanaged targets** (a pre-existing bucket) are out of scope; a
  "data source" kind could later make offers too.

## DD-7 — Value resolution is one ordered, provenance-carrying pipeline

Addresses the interlocking cluster #4 (precedence matrix), #5 (Improved Defaults),
and the traceability half of #12 (AI-friendly). The core move: make "every value
is traceable to its source" the *implementation strategy*, not a constraint fought
against — the same pipeline that resolves values emits their provenance.

**Decision — a single, totally-ordered precedence stack.** For each setting, on
each (resource, environment), the value resolves through a fixed layer order,
lowest → highest precedence:

1. **Module default** — what the resource's current handler module ships.
2. **Improved-Defaults pin** (rdk-managed) — a legacy value preserved for a
   pre-existing resource so an rdk upgrade doesn't silently change it.
3. **Default-providing policy** — an applied policy's value, resolved for the
   environment's *type* (e.g. sizing `large` → 384 MB stage / 512 MB prod).
4. **Explicit resource-definition setting** — what the developer wrote.
5. **Mandating policy** — "must" policies (e.g. OTel required), resolved by
   env-type; wins over everything. A conflicting explicit value is a **surfaced
   error**, never a silent override.

**What is built (2026-12-27, DD-29 to DD-31)** is less, and in places different:

- The order of layers stays, without pins, and without mandates for now. A size counts as what the definition says
  (layer 4), and not as a policy's default.
- `size_policy` and `memory_mb` together are refused, so no order is needed between them.
- `--trace` is not needed: `rdk explain` (DD-31) says what lost as well, in its JSONL.
- Two policies that define the same size, or give the same default for the same type, are an error. That settles the
  conflict within a layer.
- Mandates won't be built in rdk. A rule that no project may break, such as B1 of the backlog, account-local buckets everywhere, is for the system that gets the audit report, which
  can refuse a deployment (DD-88).
- The example of a mandate, tracing, does not fit rdk today, as tracing is always on.

**Decision — provenance is a first-class output.** The resolver is a function
`resolve(setting, resource, env) → {value, winning_layer, source, losers[]}`.
`source` is concrete (definition file+path, or policy name + env-type branch, or
"module default", or "pin introduced in rdk vX"). A `--trace` mode records the
considered-but-lost layers too. `rdk explain <resource> [--env E]` prints, per
setting, the value and its provenance — and, reusing DD-6's graph, the
connection-injected env vars / IAM with their originating connection. This is the
**one traceability tool demanded by both this cluster and #9**; it also emits JSON
for the AI-friendly goal, and warnings/errors cite provenance.

**Decision — Improved-Defaults pins are tightly bounded (tames #5).** A pin is
minted **only** for a setting whose *winning layer was the module default* at the
moment an upgrade changed that default. Consequences:

- A pin can never conflict with a policy or an explicit value — those would have
  won, so no pin is minted. This collapses most of #5's feared complexity.
- A pin is `(resource, setting, value, rdk-version-introduced)`.
- rdk reconciles pins every apply and **retracts** one when it is redundant
  (current default now equals the pin), superseded (setting became explicit or
  newly policy-governed), or orphaned (resource removed) — per GOAL.md.
- Every apply **warns** about live pins (legacy value, new default, how to
  migrate), keeping old usage visible. Requires recording the last-apply rdk
  version (GOAL.md already calls for this).

**Why.** One total order kills the "which of four layers won?" ambiguity. Binding
pins to "default was winning" bounds the time-varying layer instead of letting it
multiply. And carrying provenance through resolution means #12's traceability is a
byproduct, not an afterthought — so adding layers no longer *reduces*
explainability, because each layer announces itself.

**Residual risk / still open.**

- **Two overlapping "keep the old behavior" mechanisms.** DD-2 pins a whole
  *module version* per resource; this DD pins individual *setting values*. If a
  resource stays on its old module version, its defaults never change, so no
  setting-pin is needed — the mechanisms overlap. **Decide the division
  deliberately** (proposal: module-version pin is the coarse default-preservation
  mechanism; setting-level pins are the exception for when rdk *does* move
  everyone to a new module version but must preserve one specific legacy value).
  Do not build both without settling this.
- **Resolved (2026-12-22): provider naming rules.** The naming policy now
  owns physical names and checks each kind's provider rules in every
  environment (`docs/superpowers/specs/2026-12-22-environments-naming-design.md`).
  It also decides the IAM path of the roles that rdk's Terraform creates (DD-22).
  The original note follows.
- **Provider naming rules are unvalidated until the policy exists.** A
  definition's `name` must be lowercase ASCII letters, digits and dashes,
  starting with a letter and not ending with a dash (it becomes the module
  label verbatim, and feeds many other names), but it is *not* checked against
  the target provider's own naming rules — and today that same name is used as
  the physical resource name. So the single character `a`, or a name over 63
  characters, passes rdk and is rejected by S3 (3 to 63 characters is the
  bucket kind's to enforce). Deliberately not fixed at the kind level: the naming policy
  is what will derive physical names from the logical one, and that is where
  provider rules belong — validating them twice, in two places, with two
  notions of what the name *is*, would be worse than the gap. **When the naming
  policy is built, this must be part of it**: the policy owns the mapping, so
  it owns rejecting a logical name it cannot map. (Raised in review of PR-1.)
- **Intra-layer conflicts, not just inter-layer.** Two applied policies both
  setting `memory` is a conflict *within* layer 3. Need a rule: explicit policy
  priority, or error-on-conflict (leaning error, unless one is a mandate).
  **→ Partly settled by DD-16** (external loses defaults / beats mandates vs
  local); two *local* policies colliding still needs the error-on-conflict call.
- **Mandate vs explicit is a hard error — is that too rigid?** Blocking an
  explicit value that violates a mandate is visible but may frustrate; some
  mandates are boolean (OTel on) while others are ranges (min memory) where
  *clamping* might be friendlier than erroring. Decide per mandate kind.
- **Provenance cost.** Storing full loser-lists for every setting×resource×env is
  verbose; cheaper to recompute with `--trace` on demand rather than persist.
  `rdk explain` re-runs resolution with tracing rather than reading stored data.
- **#12 is only half-addressed.** This nails *value traceability*; the broader
  "helpful output on every error/warning" remains a cross-cutting principle to
  uphold everywhere, not a solved item.
- Keep **type-resolved settings** (policies resolve by env-type) distinct from
  **per-env identity** (account, names, ARNs resolve per specific environment).

## DD-8 — `rdk apply` generates the repo; a generated pipeline deploys

**Decision.** `rdk apply` is **pure, local, offline generation** — it writes
content into the repo (managed dir, module calls, handler stubs) and never
touches cloud or Terraform state. Deployment is the job of a **CI/CD pipeline
that `rdk apply` itself generates**. That pipeline is what runs `terraform
init/plan/apply` per environment, and it owns every stateful concern:

- **state backends** (one isolated backend/state per environment/account);
- **locking** (lock table / native lock);
- **per-environment isolation and fan-out** (the pipeline iterates environments);
- **ordering and gating** driven by environment *type* (e.g. stage auto-applies,
  production requires manual approval);
- **credential assumption** per environment (assume a per-account deploy role /
  OIDC);
- the **plan → review → apply** flow (plan on PR, apply on merge).

**Why.**

- Keeps `rdk apply` deterministic, offline, and testable by golden files (DD-1)
  — no credentials, no state, no network in the generation step.
- It's self-hosting and consistent with the whole philosophy: rdk generates the
  very pipeline that deploys rdk's output, the same way it generates everything
  else.
- **It resolves DD-1's "plan gate before mutation" residual for free** — the gate
  is literally the pipeline's plan-on-PR / apply-on-merge flow, not something
  bolted onto `apply`.
- Env-type already drives policy resolution (DD-7); here it also drives pipeline
  topology (which environments, in what order, with which gates), so the two
  reuse one concept.

**Residual risk / still open.**

- **Bootstrap chicken-and-egg — the genuinely hard part.** The state backend
  (bucket + lock) and the pipeline's deploy role / OIDC trust must exist *before*
  the pipeline can run Terraform, so they can't be created by that same pipeline.
  Needs a one-time bootstrap path (an `rdk init`-adjacent step, run per account
  with elevated credentials) and a decision on how the bootstrap's *own* state is
  held (minimal, then migrate local→remote, or a dedicated management account).
  **→ Resolved by DD-15** (generated bootstrap config + script, run by a human;
  state self-hosted via init-migrate).
- **Credential/trust provisioning is out-of-band.** rdk can generate the role/
  OIDC Terraform and the pipeline's references to it, but *running* that
  provisioning needs elevated access a normal pipeline run won't have — same
  bootstrap problem.
- **The pipeline files live outside the managed dir** (`.github/workflows/…`), so
  they are exactly the "rdk-owned files outside the managed dir" case flagged in
  DD-4 — this makes the DD-4 manifest/hash guard necessary, not optional.
- **CI-platform coupling.** Pipeline generation is a per-platform handler; pick
  one first (GitHub Actions, matching fault #11's wedge) and keep it pluggable.
  The generated pipeline is a large surface and is itself under DD-1 golden tests.
- **Module distribution (DD-2) resurfaces at pipeline runtime.** If modules are
  remote, the pipeline's `terraform init` needs network + registry access; if
  vendored, runs are hermetic. #8 strengthens the lean toward **vendoring**.
- **Naming least-surprise.** `rdk apply` does *not* mean "apply to cloud" (unlike
  `terraform apply`); it applies definitions to the repo. Worth a deliberate
  naming/clarity call so Terraform users aren't surprised.
- Interacts with fault #2: a per-environment fan-out assumes the same resource
  set everywhere; env-specific resources would make the pipeline matrix
  non-uniform. Revisit with #2.

**Realised 2026-12-23** (PR B, branch `pipeline`; spec
`docs/superpowers/specs/2026-12-22-deployment-design.md`, verification
pending). The generated pipeline is a static skeleton,
`.github/workflows/rdk.yml`, byte-identical for every repository: it holds the
triggers, per-job permissions, job graph and concurrency, and calls composite
actions. Everything else is in `rdk-managed/pipeline/` (actions, scripts and
`environments.json`), so adding an environment changes only the managed dir.
Pull requests check, build and plan every environment (a first plan runs
against empty local state, and a plan is advisory, `-lock=false`); a merge
applies the first wave (development and stage) in parallel, then production
after the required reviewers of its GitHub environment approve (`github.sh`
sets them from `reviewers`). Each plan and apply job begins with a read-only
bootstrap check that fails on a missing or foreign bootstrap and only warns
when it is out of date.

**A deployment applies the plan that it checked (2026-12-29, with DD-42).** `apply.sh` makes a plan of its own with the
apply role, saves it, checks it (`check-deletions.sh`), and applies exactly that one. The plan of the pull
request is still only for people to read, but it goes through the same check, and fails where the deployment would. If the
state changes between the two steps, Terraform refuses the saved plan as stale and changes nothing. A saved plan can hold
sensitive values, so it stays on the runner and is deleted at the end.

## DD-9 — Strict uniformity: identical resource graph everywhere; variation is values-only

**Decision.** GOAL.md's rule stands *by choice*: every environment gets the
**identical resource graph** — same resources, same connections, everywhere.
There is **no presence divergence**. Similarity is treated as a high-value
property (staging genuinely tests production, zero structural drift, uniform
DD-8 pipeline fan-out, identical DD-6 connection graph per env), and is worth
paying for.

**One exception (DD-55, the user's, 2026-12-30):** how a zone of domain names is reached may decide which DNS parts are made, and nothing
else may. With `type: none` there is no certificate, no record and no custom domain. A development environment often has no domain, and
nothing can stand in for one. The deployment file says it, and `rdk apply` repeats it each time.

All white-label / per-environment variation flows through **three value-only
channels**, none of which change what resources exist:

1. **Policy** (DD-7) — env-classified settings (sizing, etc.).
2. **Feature flags** — per-environment flag values that gate *behavior*, not
   presence. A flag being off may leave some infrastructure deployed-but-unused
   in that environment; **this cost is accepted on purpose** because uniform-
   but-idle is, in practice, cheaper than managing structurally different envs.
3. **Selectors** — per-environment choice of an asset/config file (strings file,
   CSS-variables file, …). The resource is identical; the *content it's fed*
   differs by environment.

**Why.**

- Preserves the core value proposition (test fidelity, no drift) that presence
  divergence would erode.
- Keeps everything upstream simpler: DD-6's connection graph and DD-8's pipeline
  matrix are uniform across environments — this decision **retires the
  "interacts with #2" residuals** noted in both DD-6 and DD-8.
- All three channels reduce to per-environment *value resolution*, so they reuse
  DD-7's ordered/provenance pipeline conceptually rather than adding a structural
  axis.

**Residual risk / still open.**

- **"Unused infra is cheap" has a tail.** Idle-but-deployed is fine for most
  resources, but some cost real money or carry risk while idle (RDS instances,
  provisioned concurrency, NAT). The pattern for those: feature-flag-off **plus**
  a sizing policy (DD-7) that scales the idle case toward zero per environment.
  Flags gate behavior; policy gates cost. Also note idle resources still present
  a security surface and still have their connections/IAM wired even when unused
  (a minor least-privilege wrinkle).
- **Feature-flag mechanism is a new concept needing its own spec.** Where flags
  are declared (a per-environment values source), whether they're deploy-time
  (baked/injected as config/env vars — simplest, fits the generate-everything
  model) or runtime (a flag store, likely out of scope / itself a resource), and
  how handlers read them.
- **Selector mechanism needs specifying.** How variant asset files are stored and
  chosen, and where the selected content lands — almost certainly the DD-8
  pipeline injects per-env values and builds per-env artifacts. Consequence: the
  *infra* is identical across envs but deployment **artifacts are not byte-
  identical** (branding assets differ) — expected, but worth stating so it isn't
  mistaken for drift.
- **Environment model still needs enough structure to resolve the above.** Each
  environment needs its type (for policy) plus per-environment / per-variant
  key-values so flags and selectors can resolve, and so `wl1-stage` and
  `wl1-prod` can share variant branding without repetition. Minimal proposal:
  **type + labels/values**; the exact shape is the open sub-decision (was Q2).
  **Partly resolved (2026-12-22):** environments are declared as
  `kind: environment` definitions with a closed type (`dev`, `stage`,
  `prod`: DD-28); labels and per-environment values wait for flags and
  selectors, which need them.

## DD-10 — Pipeline escape hatch: generated pipeline calls user-owned hooks

**Decision.** The DD-8 pipeline is opinionated and generated, so — exactly as
DD-5 does for resources — it needs an escape valve. The generated pipeline
defines named **extension points** (e.g. pre-build, post-build, pre-plan,
pre-apply, post-apply, custom validation) and at each one **invokes a user-owned
hook** rather than embedding user logic in the generated file. Concretely: the
pipeline calls out to Make targets / hook scripts (the "make escape") that are
**seeded once and never regenerated** (the DD-3 boundary pattern). Users extend
the pipeline by filling in hooks, never by editing the clobbered generated
pipeline.

**Why.**

- Same ceiling-avoidance as DD-5: without it, anything the pipeline doesn't model
  forces editing generated (and overwritten) files. With it, custom steps live in
  user-owned files.
- Reuses patterns already decided: seed-once/never-touch (DD-3) for the hook
  files, and "generated code calls a stable user interface" (the entrypoint→user
  boundary) for the invocation.

**Residual risk / still open.**

- **Hooks run with deploy credentials** — a hook can do anything in the deploy
  context (blast radius / security). Define the contract: what env/vars/context a
  hook receives, and document that hooks are trusted code.
- **Hooks are opaque to rdk** (like DD-5 raw modules) — rdk can't reason about
  what a hook does, so they sit outside determinism/traceability guarantees
  (they're runtime, like DD-3 handler code — acceptable, but state it).
- The set of extension points is an API surface to get right early; too few and
  users are stuck, too many and the generated pipeline is a maze.

**Realised 2026-12-23** (PR B). Five hooks are seeded once into `hooks/`
(DD-3): `pre-build` and `post-build` (the build job: no environment variables,
no AWS credentials), `pre-plan`, `pre-apply` and `post-apply` (per environment:
`RDK_ENVIRONMENT`, `RDK_ENVIRONMENT_TYPE`, `RDK_ACCOUNT` and `RDK_REGION`, and
the job's role). Each seed is a bash script whose comments state that contract
and which says the hook is trusted code. A missing or empty hook is skipped, so
an empty file turns one off; one that exists but is not executable fails the
job, since a silently skipped step is worse than a loud one. An existing file at
the path is used as the hook; rdk seeds only missing ones.

**Tests of what was deployed have a kind of their own** (DD-45), and not `post-apply`, which keeps its other uses.

## DD-11 — v1 = the "compelling minimum," delivered as a sequenced set of PRs

**Decision.** Resolves the scope cluster (#1, #10, #11). v1 — the first point rdk
is *properly usable* — is deliberately larger than the minimum buildable thing,
because the value only appears when the pieces combine. v1 target:

- **Resources:** Lambda, DynamoDB, S3, CloudFront.
- **Connections** (DD-6) with auto-derived IAM.
- **Environments** (DD-9, strict uniformity) and **pipelines** (DD-8).
- **Policy support** (DD-7).
- **Both escape hatches:** raw Terraform (DD-5) and pipeline hooks (DD-10).
- **Documentation output:** `rdk apply` also writes docs (resource purposes) and
  diagrams (from the DD-6 graph).

**Scope discipline (the #10/#11 half).** v1 is **one definition format** (YAML
`kind:`; OpenAPI/GraphQL deferred), **Go + AWS + GitHub Actions only**, and
**excludes** Improved Defaults (nothing legacy to preserve yet), feature
flags/selectors, extra clouds/CI platforms, and additional resource types. Narrow
is embraced *as the wedge*, not apologized for.

**Sequencing (the #1 half — "too much for one PR").** Build the target across
PRs, each independently valuable and de-risking the next. Proposed order:

1. **Spine:** `rdk init`, YAML schema/parser, deterministic generation to
   `.tf.json` module calls (DD-1/DD-2), managed-dir lifecycle + user-code
   boundary + outside-files manifest (DD-3/DD-4). Module distribution decided
   (lean: vendored).
2. **First resource end-to-end:** Lambda (module + seeded Go handler behind an
   interface) + local single-env `terraform apply` by hand. Proves definition →
   deterministic repo → deployable.
   **Delivered (PR-2).** It decided:
   - The build runs *outside* apply: `go run ./rdk-managed/build`, a generated
     standard-library Go program. Apply stays pure and offline (DD-8); it never
     invokes a compiler.
   - `go.mod` is seeded by `rdk init`, with the module path from `--module` or
     the `origin` remote. Without either, init warns and succeeds; apply reports
     the missing module path only when a Lambda needs one.
   - The build *checks* `go.mod` (`go mod tidy -diff`) and never edits it. It
     also verifies that the runtime's dependency versions, which rdk pins, are
     selected, and prints the exact `go get` if not.
   - Zips are reproducible for the same Go toolchain, so an unchanged source
     means no redeploy. The build environment is pinned (`GOOS`, `GOARCH`,
     `CGO_ENABLED`, `GOARM64`, `GOFIPS140`, `GOWORK`, `-mod=readonly`, and so
     on) so a developer's own Go settings cannot change the binary.
3. **Value spine:** add S3 + one connection type (Lambda reads S3 → graph +
   bilateral IAM/env injection), + a naming-policy sliver (DD-7), + multi-env
   model (type + labels).
   **First slice delivered (PR-3): connections.** DD-6 was revised to offers
   made by the target's kind, taken up by the consumer; S3 offers
   `profile: read-only | write-only | read-write`, and a Lambda receives the
   IAM policy and its bucket names and ARNs as environment variables, with its
   whole environment checked against Lambda's 4 KB quota. Resource and project
   names became lowercase letters, digits and dashes.
   **Second slice delivered: environments and the naming policy.** Environments
   are `kind: environment` definitions (name, type, account, region). Kinds ask
   a naming policy for every physical name, describing its shape and the
   namespace it must be unique in; the default policy builds
   `<project>-<env>-<resource>` (plus the account for globally unique names)
   and checks every name in every environment. One Terraform root takes a
   generated variables file per environment. **Step 3 is complete.**
4. **Deployment:** generated GitHub Actions pipeline (DD-8) + bootstrap path +
   pipeline hooks (DD-10). Now stage→prod with gating works hands-off.
   **Delivered in three PRs** (spec:
   `docs/superpowers/specs/2026-12-22-deployment-design.md`). **PR A (#7),
   bootstrap and remote state:** CloudFormation bootstrap per account (DD-15
   revised), S3 backend per environment, `repository`, `state` and `reviewers`
   settings, executable files in the file layer. **PR B (#8), the pipeline and
   its hooks:** the workflow, composite actions and scripts, the hooks,
   `github.sh`, and the outside-file mechanism of DD-14. **Deployment data
   (#9),** below. Each was verified against a real GitHub repository and the
   sandbox account. **Step 4 is complete.**
   **Deployment data (2026-12-24, DD-19).** What step 4 first kept in the
   definitions (the repository and its ids, account numbers, regions, reviewers
   and the state prefix) moved into per-deployment files,
   `rdk/deployments/<host>/<owner>/<repo>.yaml`, so that a copy of a repository
   can run in its own accounts without editing the definitions. The generated
   pipeline, bootstrap and `github.sh` read one generated JSON file for the
   deployment they run in. Environments' `account` is an account name.
5. **Breadth:** DynamoDB, then CloudFront (last — most complex connections:
   origins, behaviors, OAC to S3), each with its connection types.
6. **Hardening/UX:** full policy precedence + `rdk explain` (DD-7), raw-Terraform
   escape hatch (DD-5), then docs + diagrams output.

**Why.** Each PR ships something demoable; the risky, foundational bets
(determinism, the module-call model, the managed/user boundary) land first and
cheapest; the adoption-compelling magic (auto-IAM + one-command multi-env deploy)
arrives by step 4; the widest-surface items (more resources, docs) come once the
model is proven.

**Residual risk / still open.**

- **v1 is still big** — #1's execution risk is managed by sequencing, not
  eliminated. Hold the line that every PR is independently valuable.
- **Narrowness (#11) remains a real adoption bet** — Go/AWS-only enters below
  Encore/Nitric on reach. Accepted as the wedge; revisit breadth post-v1.
- **CloudFront is the scope-creep risk in the resource set** — distributions,
  cache behaviors, and OAC/Lambda@Edge connections are markedly more complex than
  Lambda/S3/DDB. It is correctly sequenced last; be willing to slip it past v1 if
  it balloons.
- **Docs/diagrams need a deterministic, diff-able renderer** — prefer a text
  format (e.g. Mermaid) so output stays golden-testable (DD-1) and readable in
  review; watch legibility as graphs grow, and note diagrams are only as good as
  the developer-written purpose fields.

## DD-12 — Cross-resource values: structured references, never expressions

**Decision.** Definitions may contain **references** — structured YAML fields
naming another resource's declared output (`{ ref: resource-name.output-name }`)
— anywhere a value is accepted. rdk compiles refs into Terraform interpolation
(`${module.x.output}`) in the generated `.tf.json`; the `${…}` syntax never
appears in a definition file. This is how values cross the escape-hatch boundary
in both directions: an rdk-managed output feeding a raw module's declared input,
and a raw module's declared output feeding a built-in resource's field (e.g. a
hand-built security group attached to a lambda).

Definitions may **not** contain expressions: no interpolation inside strings, no
conditionals, loops, arithmetic, or string composition. Composition (e.g.
building an ARN pattern from a ref) belongs inside a module, which receives the
ref as a plain input. **Computation lives in modules; data flow lives in
definitions.**

**Why.**

- Resolves the tension the escape hatches created with philosophy rule 9 without
  admitting a DSL: a ref *names* a value, an expression *computes* one; only the
  latter breeds Helm-style template hell.
- Already latent in DD-5/DD-6 — raw modules declare I/O contracts precisely so
  values can be wired across the boundary; refs are the value-only sibling of
  connections (a connection additionally carries bilateral effects like IAM).
- Structured (a mapping, not string syntax) means: no interpolation grammar to
  parse; generate-time validation against the DD-6 graph with errors naming the
  offending file/field (rule 11); provenance for `rdk explain` (rule 5); and
  every ref is a graph edge, so diagrams and dependency ordering capture *all*
  coupling — nothing hides inside strings.

**Union handling (resolved).** Reffable fields are a **bounded union**: scalar
`|` single-key mapping `{ ref: resource.output }` — accepted messiness,
deliberately contained:

- **One shape, forever.** Never a third alternative, never nested unions, never
  `{ ref: …, default: … }` growing options. In Go this is a single generic
  `ValueOrRef[T]` with one custom `UnmarshalYAML` dispatching on YAML node kind
  (scalar vs mapping) — written once, reused everywhere; no per-field code.
- **Only schema-marked reffable fields** (ARNs, IDs, names, URLs) get the union
  type; structural fields (`kind:`, `name:`) stay plain. The reffable surface is
  a deliberate, enumerable list.
- Rejected alternatives: **whole-string sentinels** (`"ref://x"`) only avoid
  unions for string fields — a reffable numeric field degenerates to
  `integer|string` anyway — plus they need an escaping rule and hide refs from
  the schema; **YAML tags** (`!ref`) are invisible to JSON Schema, mangled by
  formatters, lost in JSON round-trips, and cost the same node-level Go code.
- The custom unmarshaler hand-writes its errors ("`memory` expects a number or
  `{ref: resource.output}`") — rule 11 done properly. Editor-side JSON-Schema
  `oneOf` errors remain mediocre; rdk's own validation is authoritative, the
  editor schema is a convenience layer.
- **Parser choice pinned:** `goccy/go-yaml` (maintained, node API, source
  positions in errors — rule 11 needs file:line:col), not the effectively
  unmaintained `gopkg.in/yaml.v3`.
- Lists mix literals and refs naturally (`[sg-123, {ref: weird-sg.sg_id}]` is a
  list of the union type), resolving the former list-semantics residual.

**Residual risk / still open.**

- **Refs vs connections need a crisp user-facing rule.** Proposal: use a
  connection when the link should *do* something (IAM, triggers, injected env);
  use a ref when a field just needs a value. Risk: users reach for a ref, get an
  access-denied at runtime because no IAM came with it — diagnostics should
  notice "ref to a resource with no connection" and hint when the target type
  usually needs one. **Settled 2026-12-25 (the user's decision):** a reference with no
  connection is allowed, and is listed as a use whose purpose is not declared.
- Refs to **policy-resolved or environment values** (not just resource outputs)
  will be wanted (e.g. a raw module needing the env's name prefix). Extend the
  ref namespace deliberately (`ref: env.name`, `ref: policy.x`) rather than ad
  hoc.
- **Cycles are left to Terraform (2026-12-25).** This said that rdk must look for them,
  refs included. But two modules may correctly use each other's outputs, since Terraform
  orders single resources, and rdk cannot see inside a raw module to tell that from a real
  cycle. Terraform reports a real one at `validate`.
- **Built for a raw definition's `inputs` first**, as a mapping with exactly one of
  `value` and `ref`, and not as the scalar-or-mapping union above, so that more fields
  can be added to an input. Fields of the built-in kinds do not take a ref yet.

## DD-13 — The blank page is rdk's problem: authoring aids, all projected from one schema source

**New requirement** (not from the fault list): a repo full of definition files
fails if the developer doesn't know what to put in them. rdk actively assists
authoring, for humans and AIs.

**Decision — one source, many projections.** Each resource kind carries a
**rich schema metadata** representation: per-field type, required/optional,
default, description, example(s), reffable flag (DD-12), plus kind-level
purpose, supported connection types (DD-6), and policy-affected settings
(DD-7). Every authoring surface is a **deterministic projection** of that one
source — never hand-written per kind, so they cannot drift:

- **JSON Schema** per kind, generated into `<managed-dir>/schemas/<kind>.json`;
  definition files reference it via a
  `# yaml-language-server: $schema=…` header line for live editor validation.
- **Commented starter** (working name `rdk spec <kind>`): outputs a valid
  skeleton definition — required fields present with TODO placeholders, optional
  fields present but commented out, each with its doc comment and default noted.
  Possibly also `rdk new <kind> <name>`: same content, written to
  `rdk/<name>.yaml` with the name and schema header pre-filled — the strongest
  blank-page killer.
- **AI skill** (`rdk skill <kind>`): SKILL.md-style output so an AI agent can
  write definitions against the real schema instead of hallucinating fields.
- **Human reference** (`rdk readme <kind>`): prose + field table.
- **Discovery** (`rdk kinds` / `rdk describe`): list available kinds, purposes,
  and their connection types — answers "what can I even make?"
- **Check without generating** (`rdk validate` or `apply --check`): full
  validation (schema, refs, graph) with rule-11 errors; cheap because
  generation is already pure (DD-1).
- **Error messages cite the same field docs** — a failed validation quotes the
  field's description and example, closing the loop with rule 11.

All projections are pure functions of the rdk version → golden-testable
(DD-1). Command names are **provisional** throughout.

**Clarification to philosophy rule 3.** `rdk fmt` (and any future explicit
fix-style command) may rewrite user-owned definition files **only when
explicitly invoked on them** — gofmt semantics: the user editing their own file
with a tool. Rule 3's ban is on rewriting user files *as a side effect of
`apply`/regeneration*; `fmt` must never run implicitly as part of apply.

**Why.**

- Single-source projection is the only way N authoring surfaces stay correct —
  and it's rule 7 (one mechanism) applied to documentation.
- This is the most concrete realization of GOAL.md's "AI friendly": schema +
  skill + starter + doc-citing errors means an AI can author a correct
  definition without ever seeing rdk's source.
- Costs land early but small: the *requirement* is that PR-1's schema
  representation carries docs/examples/defaults per field from day one. The
  projection commands are then cheap and can arrive incrementally
  (schema + starter first — highest value; skill/readme/describe later).

**Residual risk / still open.**

- **Where do skill files live?** Printed to stdout, or installed into the repo
  (e.g. `.claude/skills/…` / agent-discovery paths)? In-repo placement makes
  them discoverable to AI tools but creates more rdk-owned-files-outside-the-
  managed-dir (the DD-4 manifest case, again load-bearing). Lean: generate into
  the managed dir + a thin installed pointer, but undecided.
- **The actual cost is editorial, not mechanical**: field descriptions and
  examples must be *good*, per kind, and maintained as schemas evolve. Budget
  for it in every resource-type PR; a kind without complete field docs is an
  unfinished kind (rule 11's "a feature whose failures can't be explained isn't
  finished" extends to: a schema whose fields aren't documented isn't finished).
- **Starter-file policy** needs one call: all optional fields commented out
  (verbose but discoverable) vs a curated "common" subset (cleaner but hides
  options). Lean: all fields, grouped, common ones first.
- **Schema header line in hand-written files**: seeded via starter/`new`; for
  files missing it, `rdk fmt` or a validate-time hint can offer it — never
  auto-inserted by apply (rule 3).
- Command naming to settle once, before v1 ships (spec/new/describe/kinds
  overlap; pick a coherent verb/noun scheme).

## DD-14 — The manifest: ownership accounting for files outside the managed dir

Resolves DD-4's residual (made load-bearing by DD-8 pipelines, DD-10 hooks, and
DD-13 skills).

**Decision — scope.** The managed dir itself needs no accounting: it is deleted
and wholly regenerated every apply, unconditionally. The **manifest** exists
only for rdk-owned files that *cannot* live there (CI workflows, agent-discovery
files). That set is deliberately tiny — under rule 12, an outside file is an
exception requiring justification; everything that can live in the managed dir
must.

**Decision — the manifest file.** rdk's only cross-apply state: a machine-
written file in the managed dir recording (a) the rdk version of last apply
(GOAL.md already requires this for Improved Defaults) and (b) `{path, sha256}`
for each outside file rdk wrote. Apply reads the previous manifest before wiping
the managed dir, then writes the new one. Room is reserved for DD-7 pins to live
here too — **decision deferred** until pins are built (readdress then).
Generation is thereby a pure function of *(definitions, rdk version, previous
manifest)* — the manifest is the single stateful input, in-repo, so everything
stays hermetic and golden-testable (DD-1 evolution tests cover it). Git-history
awareness was rejected: hashes are self-contained and survive rebases/squashes.

**Decision — ownership is binary; no shared files, ever.** A file is wholly
rdk's or wholly the user's. Where both want a say (`.gitignore`), split by
mechanism: rdk's ignore rules live in per-directory `.gitignore` files inside
rdk-owned dirs; the root `.gitignore` is seeded-once user property.

**Decision — rdk claims three fixed paths, and names them here.** Every other
rdk-owned file is an outside file, justified under rule 12 and manifest-tracked
by the algorithm below. A path not in this table and not in the manifest is the
user's, and apply may not write to or delete it.

| Path | Owner | Committed | Notes |
| --- | --- | --- | --- |
| `rdk/` | the user | yes | definitions; rdk reads them, and seeds `config.yaml` once (DD-3) |
| `rdk-managed/` | rdk | yes | deleted and wholly regenerated every apply |
| `.rdk/` | rdk | no | scratch for the materialize swap; carries its own `.gitignore` of `*`, so git never sees it |

**Revised 2026-12-22.** `.rdk/state/` is retired: Terraform state lives in S3,
one state file per environment (DD-15), so `.rdk/` holds only the swap's
scratch. DD-15's bootstrap files are inside the managed dir, so they are not
outside files either. The manifest's outside-file machinery is still unwired:
the first outside file is `.github/workflows/rdk.yml`, and PR B wires it
(deployment spec).

`.rdk/` earns its place by holding no state that is ever *read back*: `new/` is
cleared at the start of every apply, and `old/` is cleared whenever a tree is
about to be renamed onto that name. Neither is ever inspected, parsed, or
promoted — the contents of a previous run can only be deleted, never trusted.
That is what lets rdk clear it without validating it first: it is rdk's working
space, not rdk's memory, and the manifest above remains rdk's only cross-apply
state. (Terraform's state is not here: it is in the S3 backend from bootstrap
(DD-15). Apply only refuses to run while state sits in `rdk-managed/`, where it
would be deleted.) (`old/` is deliberately *not* cleared when the managed dir is absent,
since the name is not needed then and clearing it would destroy the only local
copy of the previous tree after a failed publish. Not reading it and not
needlessly deleting it are different properties; only the first is load-bearing.) It has to be a directory
rather than siblings of `rdk-managed/` because a per-directory `.gitignore`
governs only its own directory: nothing rdk owns could ignore a sibling, and the
root `.gitignore` is the user's.

**Decision — the apply algorithm per outside file.**

| Manifest entry | On disk | Still generated? | Action |
| --- | --- | --- | --- |
| none | absent | yes | write |
| none | **present** | yes | **hard error** — pre-existing file collision; never adopt-and-clobber |
| hash matches disk | — | yes | write unconditionally (rule 13) |
| hash ≠ disk | — | yes | **hard error** — user edited an rdk-owned file; message names the sanctioned door (hook, raw module, definition) |
| hash matches disk | — | no | **delete** — stale, wholly rdk's (answers GOAL.md's removal question) |
| hash ≠ disk | — | no | **hard error** — edited *and* stale; user reverts or deletes, then re-applies |

Edit-detection always wins over removal: silently destroying user edits is
worse than failing (rule 6). Note the contrast with *user-owned* seeded files
(DD-3 handler code): those are never deleted — orphaned with a warning. The
split is pure ownership: ours → freely overwritten/removed; theirs → never
touched.

**Revised 2026-12-23** (outside files built and wired; the workflow is the
first).
Three things the table above does not say.

*Order, and what a crash leaves.* Apply reads the previous manifest first, then
reconciles every outside file (all conflicts reported together, nothing written
if any). Then, under the apply lock: (1) each outside file is written
atomically (a temporary file beside the target, created with its final mode,
then renamed over it); (2) the managed tree is published, its manifest
recording a hash for every outside file; (3) stale outside files are deleted,
and a final manifest replaces the one published in step 2. The manifest
therefore never claims a hash for content that is not on disk (given the directory flushes described below). A crash leaves
one of three states, and the next apply recovers from each: before step 2, the
disk holds new outside content that the old manifest does not describe (see
the next paragraph); between 2 and 3, the published manifest still lists the
files being deleted under `stale_outside_files`, so the next apply finishes the
deletion (an edited one is refused as usual) rather than orphaning a file rdk
owns; after 3, nothing is pending. A deletion whose file no longer has the
content rdk wrote is refused by the Store under the lock, so an edit made
after reconcile is never destroyed.
The writes are guarded the same way: reconcile records each file's state
(absent, or the hash it had), and under the lock, before any file is written
and again immediately before each one, the Store re-reads it. A file edited
since (`outside-file-edited`) or created since (`outside-file-collision`) is
refused, before the managed tree is touched; a file now holding exactly the
content to be written, or one that has vanished, is not a conflict.

*Windows line endings are not an edit* (2026-12-25). Git can check the workflow out with them, `rdk-managed/.gitattributes`
does not cover it, and the root's is the user's. So the file is compared as if it had Git's.

*What the manifest is trusted for.* The manifest is a file in the working tree,
so it is input, not authority: a hand edit, a merge or a malicious pull request
can put any path in it. Apply therefore validates every key of `outside_files`
and `stale_outside_files` before using it: a clean repo-relative path, not under
`rdk-managed/`, `.rdk/` or `.git/`, and one of the paths rdk has ever generated
outside the managed dir (a list kept beside the allow-list, append-only: a path
that leaves the allow-list stays on it so the release that stops generating it
can still delete it). Anything else is `manifest-unreadable` naming the key, and
nothing is written or deleted. So the worst a forged manifest can do is make rdk
delete a file it already generates, and only while its content equals the hash
the manifest gives.

*Durability, and the race it closes.* Each outside-file rename is followed by an
fsync of its directory (and the ancestors, which may have just been created), and
the managed publish by an fsync of the repo root and `.rdk/`, so that after a
power loss a published manifest cannot name content whose rename was lost; the
final manifest and each stale deletion are flushed the same way. Where the
filesystem or OS cannot flush a directory (Windows, or storage that lies about
fsync) this is best effort, as for the lock files. Planning (reading the
manifest, reconciling) happens before the lock, so under the lock Materialize
re-reads the manifest and refuses (`managed-dir-changed`, nothing written) if it
is not the one planned against. A temporary file left beside an outside target by
a crashed write (rdk's own naming only) is removed under the lock the next time
that target is written or removed.

*Content identical to rdk's output is not a conflict.* The table says a
present file with no manifest entry is a collision and that rdk never adopts.
That rule exists so apply never clobbers something the user owns. A file whose
bytes equal what rdk is about to write cannot be clobbered: overwriting it
changes nothing but its mode, which rdk sets. So a file equal to the new
content is written without a conflict, whatever the manifest says. This is
what step 1 followed by a crash looks like (no entry for a new file, a stale
hash for a rewritten one), and without the rule the recovery would be a false
"collision" or "edited" naming a file the user never touched. The residue: if
the generated content changes between the crash and the re-run, the
half-written file equals neither the old hash nor the new content, so it is
reported as an edit; the message gives the way out (revert it with git, or
delete it). Recording the intent in the old manifest instead would need a
second write to the managed dir before any outside file, which this avoids.

*The allow-list.* A repo-root content entry is accepted only if apply has
allowed its path (today `.github/workflows/rdk.yml`, with the hooks (DD-10) as
its sanctioned door); anything else is an internal error. Content and seeds
stay separate namespaces: one path cannot be both. An unreadable or malformed
manifest is a user error naming the file (`manifest-unreadable`), since
guessing would either forget files rdk owns or claim ones it does not.

*Wired in PR B.* The workflow, `.github/workflows/rdk.yml`, is the first
outside file. Its collision, edit and stale-edit errors name the hooks as the
place to put customisation, and the pipeline's `check` job runs `rdk apply` with
the pinned rdk and fails if git then shows changes, so a hand-edited workflow
is caught on a pull request as well as by `rdk apply`.

**Note (2026-12-24, DD-19): the drift check and copies.** The check job's
wording is unchanged: `rdk apply` then `git diff`. What changed is what makes it
pass in a copy. The generated tree is a function of the definitions and the
committed deployment files, and a copy adds its own deployment file and its own
generated JSON (a managed file, so no outside file is involved) and nothing else
differs from upstream's. Upstream's and the copy's definitions are the same, so
the check passes in both, and a merge from upstream conflicts on nothing the copy
edited. The check job also prints a notice, never a failure, for a pull request
that touches a deployment file that is not the running repository's.

**Decision — apply is loud about outside files.** Every apply summarizes
outside-file writes and removals (removing a CI workflow changes deploy
behavior; it must be visible in output, not just in `git diff`).

**Why.** Three-way comparison (manifest hash / disk / newly generated) cleanly
distinguishes "ours-untouched", "ours-edited", "foreign", and "stale" with no
git dependency and no content inspection. Hard errors are safe *because* every
legitimate customization now has a sanctioned door (DD-5, DD-10, DD-13) — the
error message can always point somewhere better.

**Residual risk / still open.**

- **Merge story for the manifest.** Two branches applying different definitions
  both rewrite it → conflict in a machine-written file. Recipe: resolve either
  way, re-run `rdk apply`, commit — the manifest regenerates deterministically.
  A lost entry degrades safely: the orphaned file triggers the collision error
  rather than silent adoption. Document the recipe; consider a
  conflict-friendly format (sorted, one entry per line).
- **Error-recovery UX carries the weight.** Each outside-file type must name its
  customization door in the error text (rule 11) — this is per-file-type
  editorial work, same bar as DD-13 field docs.
- Pins-in-manifest decision deferred (revisit when DD-7 pins are built,
  post-v1).

## DD-15 — Bootstrap is generated, never executed

Resolves DD-8's chicken-and-egg residual: the state backend and deploy
credentials must exist before the pipeline can run Terraform, and can't be
created by that pipeline.

**Revised 2026-12-22**, when it was built (spec:
`docs/superpowers/specs/2026-12-22-deployment-design.md`). Bootstrap is
CloudFormation, not Terraform; it is per account and region, not per
environment; and it lives inside the managed dir. What follows is the current
decision. The original Terraform design is kept at the end of this entry,
marked superseded.

**Decision — rdk generates bootstrap; a person deploys it, by any means.**
`rdk apply` generates CloudFormation templates, a script and a
README under `rdk-managed/bootstrap/<account name>/`. A person with admin
credentials for that account deploys them: with the generated `bootstrap.sh`,
the CloudFormation console, the AWS CLI, or their own stacks and pipelines (the
README documents each, and the contract rdk relies on). **The repo's pipeline
never creates or updates a bootstrap stack**: the apply role is denied changing
the state bucket's policy, and the account stack is shared by every repo in the
account. rdk itself never calls a cloud API; philosophy rule 2 holds absolutely.

**Decision — two kinds of stack.**

- **Account stack**, one per account and region, shared by every repo there and
  named by the prefix (`rdk-terraform-state`), so no repo's naming policy owns
  it. It holds the **state bucket**, in S3's account regional namespace and
  named `<prefix>-<account>-<region>-an` (only that account can create the
  name), and the **GitHub OIDC provider**, created only when the account has
  none (`CreateOIDCProvider`). Both are `DeletionPolicy: Retain`, and the stack
  has termination protection. The bucket is versioned, encrypted,
  public-access-blocked and TLS-only, with noncurrent versions expiring; locking
  is the native S3 lockfile (no DynamoDB table).
- **Roles stack**, one per environment, named by the naming policy (the
  reserved resource name `rdk`, so no definition may take it). It holds a
  read-only **plan role** (trusted for `pull_request`) and a write **apply
  role** (trusted for the GitHub environment), each trusting the configured
  repository only. This keeps PR-triggered code away from write credentials,
  matching DD-8's plan-on-PR / apply-on-merge split.
  rdk assumes a project name is unique within an account (two repos with the
  same project and environment would share the stack and the state path).
  `bootstrap.sh` refuses a roles stack deployed for another `RepositoryId`, and
  `rdk apply` warns when `origin` has no deployment file
  (`deployment-missing-for-origin`; it replaced a warning that `repository`
  differed from `origin`).

**Decision (2026-12-23) — the roles trust GitHub's immutable OIDC subjects
only.** New repositories get `repo:<owner>@<owner id>/<name>@<repo id>:...`
subjects by default (and older ones may opt in), so the trust policies name the
repository by that form, from `github.repository_id` and `github.owner_id` in
the repository's deployment file (rdk init looks them up with `gh api` when it
can; they are required once the file lists an account or an environment, and
`deployment-ids-missing` says how to find them). The older
`repo:<owner>/<name>:...` form is not trusted: a repository still on it must opt
in. A freed and reused name can no longer be trusted by accident; a rename needs
the config updated and the roles stack deployed again, since the names remain in
the subject.

**Revised 2026-12-24 (DD-19): bootstrap by account name, data from the
deployment.** The directories are named by account name (the definitions' name,
not the number), and hold the templates, the script and a README that contain no
deployment data: `account.yaml` and `roles.yaml` are unchanged (the profile pin
holds), and the parameter files are gone. The parameters, account number,
regions, ids and state prefix are in the deployment's JSON,
`rdk-managed/deployments/<host>/<owner>/<repo>.json`. `bootstrap.sh
[<host>/<owner>/<repo>]` selects the one deployment that has its account name
(an argument is required when several do, and an error lists them), checks the
file before it calls AWS (shape, ids, role names, that the parameters are the
deployment's own, and that no other deployment uses the same account number),
writes the parameters to a private temporary directory removed on exit, and
deploys with `file://` as before. The pipeline's bootstrap check compares the
deployed parameters with the JSON's `stack_parameters`. It never reads `origin`
(parsing the remote's forms in bash would duplicate `gitremote`, and its
credentials must never be printed). Two account names with one number are
allowed in a file; the script says so; two deployment files cannot share a
number (`deployment-account-shared`).

**Decision — state profiles.** The bucket's configuration is a named, versioned
profile recorded on the bucket as the tag `rdk:state-profile = <name>@<version>`
(today `standard@1`). Versions only go up; an older rdk accepts a newer bucket
and never downgrades it; a different profile name is an error. The whole
account template is pinned per version (a test fails if the template changes
without a version bump), because the tag is all an older rdk can read of what
was deployed.

**Decision — guardrails, not a wall.** A bucket policy keyed on the
principal's `rdk:project` and `rdk:environment` tags stops one project or
environment writing another's state. The apply role was first
`AdministratorAccess` minus a few denials; since DD-21 it is held to its own
tagged resources, and since DD-22 so are the roles it creates, by a permissions
boundary. That is still not a complete wall between a repo that means harm and
the rest of the account; the READMEs list what is left.

**Decision — location.** Inside the managed dir, regenerated like everything
else. CloudFormation keeps its state in AWS, so nothing local needs protecting
and no outside file is justified (rule 12).

**Decision — failure UX.** Unchanged: the generated pipeline detects the
un-bootstrapped case (assume-role failure) and emits a rule-11 error naming the
environment and pointing at that account's bootstrap README, not a raw AWS
error. A read-only check in every plan and apply job also reports bootstrap
stacks that are out of date, and never updates them; an apply with roles older
than the repository needs stops there (DD-21).

**Residual risk / still open.**

- **Deploy-role breadth.** Tag conditions are DD-21. Narrowing to the actions
  each repo uses is in `backlog.md`.
- **GitHub repo settings are not file-expressible.** Environment protection
  rules / required reviewers (DD-8's prod gate) live in repo settings, not
  files. Decided in the deployment spec: a generated `gh` script a person runs
  (PR B); rdk still never calls the API itself.
- **Bootstrap evolution.** Settled by state profiles (above): a newer rdk's
  account template raises the profile version and a person redeploys; the
  pipeline only reports it.
- Multi-account provisioning tooling (Control Tower, org factories) is out
  of scope: rdk assumes the account exists and credentials reach it.

**Superseded (original, 2026-08): per-environment Terraform bootstrap.**
Kept for the history. For each environment, `rdk apply` would generate a
bootstrap Terraform config, README and runner script, run once per environment
by a human. It would create a state bucket (versioned, encrypted, native
lockfile), one GitHub OIDC provider per account, and a read-only plan role and a
write apply role. The bootstrap's own state would live in the bucket it created
(`init -backend=false`, `apply`, `init -migrate-state`), and its directories
would sit outside the managed dir (DD-14 manifest-tracked), because an
intervening `rdk apply` would have wiped the transient local state mid-dance.
CloudFormation made the dance, the outside files and the per-environment
buckets unnecessary.

## DD-16 — External policy sets: vendored, semver-tagged, never fetched at apply

**Status: built by DD-79, which supersedes parts of this** (2027-01-01). What was deferred past v1, and only
shaped here, is now `kind: external-policies` and `rdk fetch`. What stays: copies in the repository, versions that are
tags, no fetch by `rdk apply`, a check of the copies, and local defaults before shared ones. **Superseded:**
`rdk policy update` (now `rdk fetch`), `rdk/vendor/<set>/` and `rdk/policy.lock` (now `rdk-fetched/<name>/`, with a record in
it), the check of what a version number promises (now a list of what changed), and shared rules that beat the
repository's own (left to an audit report).

**Decision — the model is "policy dependencies," Go-modules style.**
Corporate/shared policy sets live in external git repos and are consumed by
**vendoring, never by fetch-at-apply** (rule 1 kills any live-fetch variant
permanently — same repo must generate the same output on any day, offline).

- `rdk policy update` — explicit invocation, the only moment network exists —
  fetches, vendors into `rdk/vendor/<set>/`, and pins in `rdk/policy.lock`.
- **Versions are explicit semver git tags** (`v2.3.1`) on the policy-set repo.
  The lock records `{tag, sha256}`: **the hash is the authority, the tag is the
  label**. A re-pointed tag → hash mismatch on update → hard error (go-sum-style
  tamper/moved-tag detection).
- `apply` reads the vendored copy and *verifies* it against the lock (hand-edited
  vendor tree → hard error: "run `rdk policy update` or revert"). Vendored files
  are a bounded third ownership category (rule 12): machine-written by an
  explicit command, verified-read-only to apply, never touched by regeneration.
- External policies are **ordinary DD-7 policies with a longer source name** —
  no new precedence layer; provenance cites `set@tag` in `rdk explain`, mandate
  errors, and warnings.
- Semver enables graded update flows: bot auto-PRs patch/minor, humans gate
  major; staleness reported in semver distance by the *pipeline* (which has
  network) — **not by apply, which cannot know a newer tag exists**.
- **Semver honesty checking (cheap, valuable):** policies are pure data, so
  `rdk policy update` can mechanically diff old→new and flag a bump whose
  content exceeds its label (a "patch" that changes an existing value, a
  "minor" that adds a mandate) — warn or refuse.
- Because of rule 9, policy sets carry values, never code — a shared policy set
  is not a code-execution vector into consuming repos; worst case is bad
  values, surfaced by plan/CI on the update PR.

**Decision — intra-layer conflict rule: "corporate sets floors and ceilings;
local fills the middle."** External sets *lose* to local policies for defaults,
*beat* local for mandates. This also settles DD-7's intra-layer residual.

**Decision — enforcement stance.** rdk is never the enforcement arm.
Freshness/compliance teeth live in CI (a generated pipeline step running
`rdk policy update --check`) and org tooling reading the greppable lock files —
not in apply.

**v1 hooks (cheap, do now):** policy resolution carries a source/provenance
field from day one; the DD-7 intra-layer rule is chosen per the above so
retrofitting external sets reshuffles nothing.

**Residual risk / still open.**

- **Semver semantics for policy content need a documented convention**
  (proposal: major = new/tightened mandates or changed existing values; minor =
  additive defaults/new optional policies; patch = metadata only) — the honesty
  checker enforces whatever is chosen.
- Multiple sets: ordering between two external sets (union? explicit priority?
  error on overlap?) — decide when multi-set support lands.
- Policy-set authoring aids (DD-13 projections for `kind: policy-set`) and a
  platform-team preview story ("what would v15 do to repo X?") — the update-PR
  plan output covers consumers; producer-side preview is open.

## DD-17 — rdk targets recent Go (itself and managed projects)

**Decision.** rdk requires a recent Go toolchain and does not support trailing/EOL
versions. `go.mod`'s `go` directive tracks the current toolchain rather than a low
floor. This is a *policy*, not just a build detail: keeping the Go version current
applies both to rdk's own build and — as something rdk actively manages — to the
Go projects it generates.

**Why.** Recent Go brings security fixes, performance, and language features;
letting managed repos drift onto EOL toolchains is exactly the invisible, latent
debt rdk exists to prevent (cf. Improved Defaults, DD-7). Supporting old
toolchains would constrain rdk's own code and dilute the "keep repos current"
value proposition. (Prompted by a reviewer suggesting we lower the floor to match
a stale doc; the fix was to correct the doc, not lower the floor.)

**Residual risk / still open.**

- The advance cadence is unspecified — likely track Go's release cycle (support
  the current and previous minor, drop older on each release). Decide deliberately.
- Enforcing recent Go in *managed* projects (a generated toolchain policy/check)
  is future feature work, not built yet.
- Contributors/CI on trailing Go fail the build by design; state the minimum in
  the repo README when one exists.

## DD-18 — All file handling goes through an injected `internal/repofs`

**Decision.** Components never touch the filesystem directly. A single injected
library, `internal/repofs`, performs the file *actions* rdk needs (materialize a
managed tree atomically, seed a user file once, read within the repo), rooted at
the repo via `os.Root` so confinement and symlink-safety are structural — not
per-call-site guards. Components build an in-memory `FileSet` (`Bytes`, `JSON`)
describing desired output; `repofs` owns directory creation, permissions,
deterministic serialization (DD-1), the atomic staging/swap, and security. An
in-memory fake makes component tests filesystem-free.

**Why.** The escape/symlink/atomicity fixes had accreted at scattered call sites
(securejoin, `O_EXCL`, lexical path checks, hand-rolled swap). Centralizing makes
insecure file access unrepresentable in component code, deletes the
`filepath-securejoin` dependency, and unifies the tf.json/manifest serialization
that DD-1 depends on. Enabled by `os.Root` (DD-17's recent-Go policy paying off).

**Scope.** Folded into PR-1 before merge. Only the actions PR-1 uses are built
(`Materialize`, `Seed`, `ReadFile`, `ReadDir`; `FileSet.Bytes`/`JSON`);
`WriteOutside`/`RemoveOutside`, `YAML`, and template entries are deferred to when
a component needs them (YAGNI).

**Full design:** `docs/superpowers/specs/2026-07-29-repofs-design.md`.

**Residual risk / still open.** Golden churn if `repofs.JSON` doesn't byte-match
the current encoders (manifest `MarshalIndent` vs tf.json `Encoder` trailing
newline) — verify, don't blind-update. Error quality drops slightly where lexical
path validation is removed (acceptable; rdk-generated paths).

## DD-19 — Deployment data lives in committed per-repository files

**Decision (2026-12-24).** An account number is data; an account name is
definition. Everything that says where one deployment of the shared definitions
runs is kept in `rdk/deployments/<host>/<owner>/<repo>.yaml`, one file per
repository: its GitHub ids, its account numbers (by account name), each
environment's region and reviewers, and the state prefix and profile. The
definitions hold account names, environment names and types, and resources.
The path is the repository's identity (host, owner and name in GitHub's exact
capitalisation); only `github.com` is supported so far
(`deployment-host-unsupported`).

**Why.** Someone running their own copy, from their own GitHub account into their
own cloud accounts, had to edit the definitions: every merge from upstream
conflicted, upstream's drift check (DD-14) failed on the edited values, and
upstream's roles refused the copy noisily. Now the copy adds one file and
changes nothing else. Options B (GitHub variables: bypass review, run-time
validation only), C (a separate repository), E (one shared file) and F (the
status quo) were rejected; D (values that reference GitHub variables) may come
later, on top of this.

**Decision — checks.** `rdk apply` validates every file on its own against the
definitions (complete and exact: a number for every account name an environment
uses, an entry for every environment, nothing unused), and across files (an
account number belongs to one deployment), and writes one JSON file for each.
The ids are required once a file lists an account or an environment
(`deployment-ids-missing`), so a freshly seeded file for a project with no
environments is valid. The state prefix's room and a production environment with
no reviewers are checked per deployment. The retired fields give `field-moved`.

**Decision — output.** One JSON file per deployment,
`rdk-managed/deployments/<host>/<owner>/<repo>.json`, is the only generated file
that holds deployment data; everything else (`environments.json`, the backend
file, the bootstrap directories, the provider's account guard, physical names,
which hold the placeholders `{account}` and `{region}`) is data-free. This holds DD-1 (a pure
function of the committed files) and keeps a copy's tree equal to upstream's
apart from its own JSON.

**Decision — selection.** `rdk apply` does not choose. The pipeline selects by
`GITHUB_SERVER_URL`'s host and `GITHUB_REPOSITORY`, exactly, and fails, naming the
path it expected, when there is no file or its ids differ from the run's.
`bootstrap.sh` (DD-15) and `github.sh` (by `gh repo view`) select as described
there; no script parses `origin`. A missing deployment fails rather than skips.

**Decision — what the ids prove.** The ids are public. Checking them stops a copy
of another repository's file and the reuse of a name after a rename or transfer
when the pipeline's setup job and `github.sh` compare them with GitHub's
(`bootstrap.sh` never asks GitHub: it checks only that the ids are well formed
and equal the account stacks' parameters); it does not prove who wrote a file. So `rdk/deployments/` and
`rdk-managed/deployments/` need review (the README suggests a `CODEOWNERS` entry
for both). Another repository's file in a pull request is accepted and inert,
with a notice in the check job.

**Decision — account numbers are visible.** AWS does not treat account IDs as
secret, and they appear in logs and ARNs anyway, so rdk does not hide them in a
public repository; security is the roles' trust conditions, the skipped fork
plans and the bucket policy.

**Spec:** `docs/superpowers/specs/2026-12-24-deployment-data-design.md`.

**Residual risk / still open.**

- An instance name for two copies sharing one account (a suffix for role names
  and state keys) is deferred; until then `deployment-account-shared` refuses it.
- Option D (references to GitHub variables), a region override in the
  definitions, and hosts other than github.com are deferred (see `backlog.md`).
- A file at the repository's own path that points at someone else's accounts is
  caught only by review.

---

## DD-20 — S3 buckets are account-local by default

**Decision (2026-12-24).** An `s3-bucket` is named in S3's account regional
namespace unless its definition says `account_local: false`:
`<project>-<env>-<resource>-<account>-<region>-an`. Only that account can ever
create the name, so no stranger can take it first, or after the bucket is
deleted. `false` gives the global name, `<project>-<env>-<resource>-<account>`.

**Decision — the suffix is AWS's, not the policy's.** The kind declares it
(`naming.Need.Suffix`), the policy is asked for a name that leaves room, and
`rdk apply` appends it with the placeholders `{account}` and `{region}`, which
Terraform fills in (DD-19).

**Decision — the state bucket's name is taken.** It is in the same namespace, so
a bucket whose name would equal it (through `aws.state_prefix`) is a
`name-clash` on the deployment file.

**Decision — one length limit everywhere.** The name is measured with the longest
region code (14 characters), so project, environment and resource have 32
characters in every region, against 50 for a global name. A definition is then
valid in every deployment or in none. The limit can be relaxed later, but not
tightened.

**Decision — no fallback by region.** Bahrain and the UAE lack the namespace, and
the state bucket (DD-15) needs it there, so `rdk apply` refuses them
(`deployment-region-unsupported`). A fallback to a global name would make one
setting mean two things, and would replace live buckets on the day AWS added the
region.

**Decision — changing it replaces the bucket.** Neither name nor namespace can be
changed in place. The module never sets `force_destroy`, so the apply fails if
the old bucket holds any objects, old versions included; an empty one is
replaced. The bucket's public access block has `skip_destroy`, because the live
test showed that such a failure otherwise leaves the bucket without it until the
next successful apply (it was not public even then). A bucket deployed earlier
is protected once an apply has stored that setting. The field's documentation says so, and the pull request's plan comment
warns whenever a bucket is replaced or destroyed. For what a custom module makes, it names the types that are
deleted or replaced, as rdk does not know which of them hold data (DD-23).

**No migration.** The default changed without a pin (DD-7) because nobody had
buckets to keep.

**Spec:** `docs/superpowers/specs/2026-12-24-account-local-buckets-design.md`.

---

## DD-21 — The apply role is held to its own tagged resources

**Amended by DD-34 (2026-12-29):** neither role has `ReadOnlyAccess` any more.

**Decision (2026-12-24).** Everything rdk deploys carries `rdk:project` and
`rdk:environment`, from the generated provider's `default_tags`. The apply role
has `ReadOnlyAccess` and a policy that lets it create Lambda functions, log
groups, buckets and roles only with those tags and under this environment's
names, and change only what already carries them. `AdministratorAccess` is gone,
so a service rdk has no kind for is refused, and hooks in the apply job are no
longer administrators.

**Decision — allow by tag, not deny by tag.** Denials on top of
`AdministratorAccess` would fail open wherever a service has no tag support, and
an explicit denial defeats the provider's retry while new tags spread. Denials
remain only for rdk's own roles, CloudFormation stacks, the OIDC provider, the
state bucket's settings, and removing or falsifying the two tags.

**Decision — buckets have access control by tag on, always.** S3 ignores a
bucket's tags otherwise. Creating, setting up and deleting a bucket happen while
it is off, so those are held to the name. So is tagging one: after a failed
delete the bucket stays with it off, and a new description is then sent as that
one tag, before Terraform turns it on again.

**Decision — roles have a version.** The roles stack's `RolesVersion` output goes
up when older roles cannot deploy the generated Terraform, or must no longer be
used. An apply with older ones stops before Terraform; a plan warns. Any other
difference only warns, as before. This made it 2: the old
roles could deploy this Terraform, but as an administrator, with only a warning
to say so.

**Decision — the plan role writes nothing.** Plans run with `-lock=false`.

**Decision — no path or permissions boundary yet.** The user chose to leave them
for later, so the apply role could still give a role it creates more power than
it has itself. DD-22 has since added both.

**No migration.** Nothing deployed needed keeping.

**Spec:** `docs/superpowers/specs/2026-12-24-apply-role-tags-design.md`.

**Residual risk / still open.**

- Names overlap (`acme` + `dev` and `acme-dev`). Tags tell them apart, except
  for a bucket whose access control by tag is off. S3
  ignores that bucket's tags, whosever they are, so with a name that fits the
  role can tag it as its own, turn the control on, and then do anything to it,
  including deleting its objects.
- An untagged bucket with this environment's name can be adopted. (So could a
  function, log group or role, until DD-22.)
- Both roles read the whole account, other projects' state included. (Until DD-34.)
- The policies are tested against a model of IAM in rdk's suite, which is not
  AWS; the live test is what confirms them.
- Each new kind needs its service added to the roles template and
  `RolesVersion` raised, so every account is bootstrapped again.

---

## DD-22 — Execution roles have an IAM path and a permissions boundary

**Decision (2026-12-24).** Every IAM role that rdk's Terraform creates is in one
IAM path for its environment and carries a permissions boundary, a managed policy
in the roles stack. The apply role can create, change and pass only such roles,
and can change neither the boundary on a role nor the boundary itself. So it can
no longer create a role with more power than the environment needs.

**Decision — the path is the naming policy's (the user's decision).** The policy
decides it as it decides names; `/rdk/<project>/<env>/` is the default policy's
answer. Every kind's module, the roles stack, the scripts and the READMEs take it
from there, and nothing else builds one. The plan and apply roles stay outside
it. Because permissions rest on it, rdk checks what the policy returns: valid,
not `/`, and no environment's path inside another's.

**Decision — it reaches the roles stack as a parameter.** The template stays the
same for every repository. An apply stops before Terraform when the deployed
stack has another path or boundary.

**Decision — the boundary lists actions.** A kind that grants something new must
add it there and raise `RolesVersion`; a test compares it with every
connection. What raw modules declare in `access` (DD-23) goes at its end, in that repository's own
template, with no new version: the stack lists its ids, and an apply stops while one is missing. The
boundary is one policy of 6,144 characters, of which rdk's own part is 2,270 at the longest names, and
`rdk apply` counts it. The boundary leaves out `logs:CreateLogGroup`, so a destroyed Lambda's role
cannot create its log group again.

**Decision — nothing untagged is taken over.** Creating a function, log group or
role asks for both tags on the resource, which AWS fills in from the request for a
new one. An untagged one that something else made is refused. A bucket's tags do
not count until access control by tag is on, so buckets stay as they were.

**Decision — the apply role's policies say each thing once (the user's decision).**
Many more kinds are coming, and IAM takes 10,240 characters. A kind now costs an
action and an ARN in one shared statement, about 80 characters where it was 520;
the denials for the tags name no service, but see only the tags that a service
shows IAM, so each new kind's must be checked (the spec has the steps). rdk takes an IAM path of 128 characters
at most. Denials that nothing needs today are kept, as they are cheap.

**Decision — the apply role has a managed policy too (the user's, 2026-12-30).** With queues (DD-44) its inline
policies were at 9,626 of the 10,240 characters at the longest names, so the next kind had little room. Some of
the statements that one service alone needs are now in `DeployPolicy`, a customer managed policy with 6,144
characters of its own: those of buckets, models, user pools and the deletion of queues.

- **The role may do what it could before, and no more.** Each statement moved as it was. The one other change is
  that `KeepRdk` names the new policy, so the role can neither change it nor detach it.
- **Denials stay inline**, in `guard-rdk`, and so do the statements that most kinds share.
- **The naming policy names it** (`<project>-<environment>-rdk-deploy` by the default), as it names the boundary. The
  plan role does not have it.
- **The inline policies are at 7,224 characters, and the new one at 2,611.** `roles.yaml` is 306 bytes longer. (Since DD-47 they are
  at 7,399 and 3,431, with the 8 of DD-46.)
- **`RolesVersion` stays at 11.** Roles from the older template can deploy the same Terraform, so an apply goes on. The pipeline warns
  until an administrator bootstraps again.
- **Measured in AWS (2026-12-30):** a stack that was already deployed was updated while the apply role was asked every few
  seconds what it may do, and it was never refused. CloudFormation attached `DeployPolicy` and shortened the role in the same
  second. The role then changed, deleted and made again what the moved statements allow, and was refused other projects' things.

**Decision — a second managed policy, for websites (2026-12-30).** What the apply role may do with CloudFront, its
firewalls and its pricing plans is in `WebPolicy` (`<project>-<environment>-rdk-web` by the default), and not in
`DeployPolicy`, whose content stays as it is. It has 2,567 of 6,144 characters at the longest names, and domain names are to
come. `KeepRdk` names it too. This one does raise `RolesVersion`, to 17, as the statements are new (DD-54).

**Decision — a third managed policy, for events (2026-12-31).** What the apply role may do with event buses and their
subscribers is in `EventsPolicy` (`<project>-<environment>-rdk-events` by the default), as `DeployPolicy` has no room left.
It has 1,938 of 6,144 at the longest names. `KeepRdk` names it too. It raises `RolesVersion`, to 34 (DD-64).

**Since DD-81 there are two more:** `SettingsPolicy`, which both roles have, and `ServicesPolicy`. That decision has the sizes now, and where a new kind's statements go.

**Decision — the boundary is deleted before the roles.** It depends on them, so
deleting the stack too early fails while the plan and apply roles still exist.

**No migration (the user's decision).** Every execution role is replaced, and the
new apply role cannot delete the old ones. Nothing deployed needed keeping.

**Spec:** `docs/superpowers/specs/2026-12-25-execution-role-boundary-design.md`.

**Residual risk / still open.**

- **Not a complete wall.** The spec lists every route found. The main ones left:
  a bucket with access control by tag off, with a name that fits, can be taken
  over; and `ReadOnlyAccess` reads secrets kept in state or function settings. (It
  could also take messages from any SQS queue in the account, until DD-24. Since DD-34 that is
  only this environment's own state and functions.)
- rdk cannot see other projects in a shared account. It checks only that the
  policy gives a different project a different path.
- What the boundary allows rests on names and tags, as the apply role does.
- The name prefixes in the permissions are not the naming policy's yet; `rdk
  apply` refuses a policy that does not use them (`backlog.md`).
- The policies were tested in AWS, through the GitHub workflow, and against a model
  of IAM in rdk's suite, all again after the apply role's were shortened;
  [pull request 14](https://github.com/jarrod-lowe/rdk/pull/14) records the
  results.

## DD-23 — Raw Terraform declares what it does to the rest of the project

**Decision (the user's, 2026-12-25).** `kind: terraform` (DD-5) takes part in the model as
any resource does. Its definition says what goes in, what comes out, and what it does to
other resources, and rdk writes everything that follows from that. The seven parts:

1. **Limiting the deploy roles to the kinds a repository uses is separate work** and stays
   in the backlog.
2. **What a module needs beyond the deploy role is declared in its definition**, goes into
   that repository's own roles template, and is approved by an administrator who runs the
   bootstrap. The pipeline cannot grant it.
   It is written as IAM policy statements, `Condition` included. Only `Allow` is taken. rdk adds
   the project's two tags to each, so a condition can narrow it and never loosen it. Seven
   placeholders (`${prefix}` and others) stand for what differs between environments. That is an
   exception to DD-12 and philosophy rule 9, for these statements only.
3. **A permission that cannot be limited to the project's tags is allowed**, with a written
   reason (`without_tags`, the one key that is not IAM's) that the bootstrap shows.
4. **A module may give the environment's own roles to any AWS service** (changed 2026-12-26; they were left out at first).
   The deploy role passes roles only to Lambda in a project without `permissions`.
5. **Only the AWS provider for now**, at the version rdk pins.
6. **A trigger is declared by its source.** The schedule or API names the function, and rdk
   creates the function's permission (DD-6).
7. **A value may be used without a connection**, and is then listed as a use whose purpose
   is not declared (DD-12).

**Why.**

- rdk cannot see inside the module, so what is not declared cannot be documented, drawn or
  tested. Declaring it costs a few lines and saves writing the permission.
- An administrator reading each addition is what keeps the escape hatch from quietly
  becoming a way around DD-21 and DD-22.
- Every mapping in the definition has room for more fields, which the user plans for
  documentation.

**Built so far:** the kind, its inputs and outputs, references, connections to functions and
buckets, and `permissions`. The permissions that rdk writes were tried in AWS, and no hole was
found.

**`access`.** A module declares, in named profiles, what functions and its own
roles may do in AWS when they run: IAM statements as in `permissions`, whose resources can be
the module's outputs, and values to pass. A profile that something connects to gives it a
policy on the real resource. There is one mechanism, and rdk knows no service in it: raw
Terraform is for what rdk has not thought of. A Lambda also tells its role's ARN and name, for
policies that a module writes itself.

- **The statements also go in the environment's boundary (DD-22)**, where an output is `*` and the
  project's two tags hold it. An administrator approves each action once, for **any role that a
  deployment makes**, and it lasts. Another function that connects needs no approval.
- **Taking an entry away stops while a deployed role still has it.** The function's calls would be
  refused, and nothing would report it. No option passes the stop. When something new is asked for
  at the same time, the old statement has to stay declared until the new one is deployed.
- **rdk does not limit an entry to functions by itself.** `lambda:SourceFunctionArn` would, and it
  breaks event source mappings and roles for other services. An author can add it as a condition.
- *Tested live* in the Sandbox, with one environment: a function with a topic and a parameter, made, updated and
  destroyed; a module with a function of its own; a policy that a module attaches by `role_name`; two profiles in one
  function; conditions; and that untagged resources and another environment's are refused, by the boundary alone too. An
  entry stopped the apply until the bootstrap, and taking one away too early was stopped or asked about.
  *Not tested live:* more than one environment or account, a change that both adds and removes, `lambda:SourceFunctionArn`,
  a Bedrock model, repeated rounds, an upgrade of a project without `permissions`, a bootstrap from a branch with an
  older rdk, `--allow-removal`, attached or unreadable managed policies, a role left by a failed destroy, a deployment
  while the last question is open, two profiles that share an id, and another resource with the same statement or a
  rename without a bootstrap. Another project's resources were tried later, in the test of event source mappings below.

**One general rule for what rdk cannot limit (the user's decision, 2026-12-26).** With `without_tags` and a reason, an
author may ask for any action on any resource, wildcards included, and an administrator reads one plain warning and
decides. The warning says what is not limited: other projects' things, code run as another role, credentials, and tags put
on what is not the project's. rdk had lists of actions that start code, give credentials or change tags. They could not be
complete, and an approval that depended on them would promise too much. Only the direct ways to get what nobody approved
stay refused, with a reason too:

- a service that is not written out, `NotAction` and `NotResource`;
- `iam`, but for service-linked roles and instance profiles; `cloudformation`; `sso`, `sso-directory`, `identitystore`;
  and in `permissions`, `sts`. `access` may read the first two.

*Tested live* in the Sandbox (2026-12-26), in one environment and region: an upgrade of a project with `permissions`, which
has to bootstrap once; wildcards with a reason, for a VPC and a layer; a role passed to EventBridge Scheduler, and another
project's role refused; and stages of HTTP APIs, closed for the deploy role and in the boundary, and opened with a reason.
Stages of REST APIs were tested closed the day after, for the deploy role and in the boundary.
*Not tested live:* stages of REST APIs opened with a reason, a stage statement with a `Condition`, passing a role to any other service, and more
than one environment or account.

**Event source mappings are only to the environment's own functions.** IAM checks a mapping's tags and not whose
function it calls, so rdk adds a denial of making and changing one, in the policy and in the boundary. For a change, AWS
holds both the old function and the new one to it. *Tested live* (2026-12-26), in the policy, and in the boundary for a
module's function that makes mappings when it runs. The sources were SQS queues and a DynamoDB stream; Kinesis was *not
tested*. A mapping that calls another project's function already can be deleted, and not repaired.

**Without a reason rdk asks for the project's tags, and does not promise that they are enough.** A statement is shown to
the administrator as one that **may reach past this project**, unless rdk has tried that service and resource type in AWS. Few have been: queues, EventBridge rules and HTTP APIs.

**Spec:** `docs/superpowers/specs/2026-12-25-raw-terraform-design.md`, with what is built
and what is not.

**Residual risk / still open.**

- The declarations are the author's claims; see DD-5.
- Since DD-34, `permissions` also let both deploy roles, and so any branch, make the reading calls of the services that they
  name, but for the ones known to return contents. They can open a path of the project's own SSM parameters, and nothing else that is stored.
- A module can create something in one environment only, which breaks DD-9 where rdk cannot
  see it. If the thing calls a function, the deployment stops: a connection's source must be
  an ARN that names an account, or the service could call the function for anyone.
- Tags on SQS queues, EventBridge rules, event source mappings and HTTP APIs limit the deploy
  role as intended, with two exceptions, both measured. A stage can be added to anyone's HTTP
  API, so that is closed, for the deploy role and in the boundary, unless a definition opens it with a reason (part 3 above). And a
  rule without tags, whose name fits, can be overwritten.

## DD-24 — The deploy roles cannot take messages from queues

**Amended by DD-34 (2026-12-29):** the denial is now one of many, in a policy that both roles have, and
`ReadOnlyAccess` is gone. `RolesVersion` is 4, so the older roles stop an apply.

**Decision (the user's, 2026-12-25).** The plan and apply roles are both refused
`sqs:ReceiveMessage` on every queue, by a denial in the roles template.

**Why.** Both have AWS's `ReadOnlyAccess`, which allows `sqs:Receive*`. That is more than
reading: a message that is received is hidden from its consumer for a while, and may end in the
queue for failures. The plan role is used by pull requests, before anything is merged.

**Why a denial.** It wins over everything that allows the action: `ReadOnlyAccess`, a raw
module's `sqs:*` (DD-23) and a queue's own policy. The apply role cannot remove it, as it cannot
change either role (DD-21). It is in both roles, so a hook in either job is held to it.

**What it does not affect.** Terraform reads a queue's attributes, URL and tags, and never its
messages. Lambda polls a queue with the function's own role.

**`RolesVersion` stays 3.** Raising it stops every apply until the next bootstrap. The older roles
deploy the same Terraform, so a project already deployed goes on deploying, with a warning on each
plan and apply until an administrator runs the bootstrap again. Until then its roles can still
take messages.

**Residual risk / still open.**

- Only receiving is refused. A raw module that is given `sqs:*` on its own queues can still purge
  or delete them. That is part of what the administrator approves.
- `ReadOnlyAccess` is version 193 (2026-12-09), read from a public copy and since confirmed in AWS. In it,
  `sqs:Receive*` matches only `ReceiveMessage`. No other action in it is known to take work from a
  consumer. `ec2messages:GetMessages` may (`backlog.md`).

## DD-25 — Versions, upgrades and going back

**Decision (the user's, 2026-12-26).**

- **A release is a git tag.** `go install …@<version>` builds it, reports it, and is what the pipeline's check job runs.
  There are no built files. A tag that is published stays: Go's proxy keeps it, so a mistake needs the next number.
- **Nobody chooses a version.** *Amended:* it was typed for each release. It is now `v<series>.<number>`. The series, such
  as `0.2`, is in the file `docs/releases/SERIES`. The number is that of the release workflow's run, which GitHub counts. So
  it is known from the start, and a run that is tried again keeps it. Practice runs and failed ones use numbers up, and
  the gaps do no harm.
- **The series is raised in a pull request when an upgrade needs a bootstrap or an edit**, and for v1.0. It must also be
  raised if the workflow's file is ever renamed or replaced, as the runs then count from 1 again. The workflow refuses a
  version that is not higher than every tag, and says so.
- **The notes are a small file for each change, in `docs/releases/v<series>/`**, reviewed in its pull request.
  *Amended:* there was one file for each series, and every pull request conflicted on it. A release has the files added
  since the last tag, those named `upgrade-` first, and then in the order in which `main` got them. git says which, so
  nothing is moved or pushed at a release. GitHub's list of merged pull requests follows. No new file is a warning, and
  stops nothing.
- **A workflow that is started by hand publishes a release** (`.github/workflows/release.yml`; *amended:* there was to be
  none). It checks that the version is new, runs CI's tests on the commit, and publishes the tag and the release in one
  call, so that neither is there without the other. It then installs the version from Go's proxy and upgrades projects of
  the last release to it. Before it publishes, it does the same with the commit, as nothing can be corrected afterwards. It releases the commit that `main`
  was at when it was started, and only if the last release does not have that already. *Amended (2026-12-31):* it stopped if
  anything was merged while it ran. Now that is left for the next release. It still stops if `.github/workflows` has
  changed on `main` since, as GitHub refuses a workflow's token such a release, whatever its permissions. The last release is read from the tags, so nothing has to be
  raised by hand in between. The upgrade test in CI may start from an older one, and then the workflow warns.
- **v0.x promises no more than that.** A version may need a bootstrap or an edit of the definitions.
- **Pinned defaults (DD-7) are not built, and that is accepted for v0.x.** So an upgrade can change what is deployed. The
  diff and the plan show it.
- **`rdk apply` refuses to replace the files of a newer rdk**, before it reads the definitions or writes anything, unless
  it is given `--allow-older`. An older one would quietly undo what the newer fixed, or blame a field that it does not
  know. The usual way back is to revert the commit of the upgrade, which needs no flag.
- **An apply with another version than the last says so in one line**, on stdout, with what to do.

**What is compared.** The version in the manifest, by the rules of semantic versions. A prerelease is before its release.
A commit's pseudo-version is after the release before it, and is ordered by its time, so two branches are compared by when
their commits were made. What cannot be compared never stops an apply: a development build on either side, a version
that is missing or not one, and two commits of the same second. A development build over a release's files says also that the pipeline does not check them. The
check job runs the version that the manifest names, so it sees neither the refusal nor the line.

**A test upgrades every golden project** from the previous rdk, which it installs, in CI. An upgraded project must be the
same as a new one, and the user's files must stay. It fails if:

- a Terraform address goes without a `moved` block (DD-2) to something that exists;
- a name changes in the variables files, or the path of roles;
- an attribute that names a resource, or `for_each`, is written otherwise in a module or a module call;
- the state's key, prefix or bucket changes, or the name of a deploy role or of its stack.

It compares names inside modules as they are written, and does not follow one through a module's locals. Nor does it see
any other attribute whose change replaces a resource. A change made on purpose is accepted by name, with a reason.

*Tested live* in the Sandbox (2026-12-27), with commits as the versions: an upgrade by the README of a project with
`permissions` and `access`, and of one with neither. Nothing deployed changed and no bootstrap was asked for. The check job
compared the files on a runner and stopped stale ones. *Not tested live:* an upgrade that needs a bootstrap, a deployment of an
older version, and more than one environment or account.

*Tested locally* with the first tag, v0.1.0: `@v0.1.0` and `@latest` install it and it reports its version, and a project
of an earlier commit upgrades to it.

**Residual risk / still open.**

- An apply that was killed between its two renames leaves no manifest in place, so the next one compares nothing.
- rdk versions from before this decision do not refuse, and do not know the flag.
- **`rdk-managed/manifest.json` must always be a JSON object with the version as a string in `rdk_version`.** Released
  versions read only that to refuse, whatever else changes in the file, and they cannot be corrected later.

---

## DD-26 — Protecting main on GitHub

**Decision (the user's, 2026-12-26).** Every rdk project gets it, and rdk's own repository uses the same script.

- **`protect.sh` makes a ruleset**, `rdk: main`, found again by its name: only pull requests, one required check, no
  force push and no deletion, for everybody. It is for `main` and not for the default branch, as `main` is what the
  pipeline deploys. `github.sh` runs it last. rdk's `scripts/setup-repo.sh` runs it with CI's check, and with a second
  ruleset that lets nobody move or delete a tag `v*`; making one stays allowed, for the release workflow.
- **No approval is required.** GitHub lets nobody approve their own pull request, so one would lock out a repository with
  a single owner. A project can ask for more in the ruleset, and that is kept, as is the list of who can bypass it.
  Everything else in the ruleset is put right, after it is shown.
- **It asks before it changes anything**, and never changes what it did not make. Afterwards it asks GitHub whether the
  rules are in force on `main`. Its exit code is 0 only if they are.
- **A plan of GitHub's that does not allow one thing does not stop the others.** `github.sh` tries each environment and then
  `main`, ends with a summary, and fails if anything is missing.
- **One new job, `rdk-checks`, is the only required check.** It changes the workflow of every project. The others cannot be
  required as they are: a plan's name has its environment in it, so the list would change with the environments, and a
  name that no longer reports stops every merge. And GitHub counts a skipped job as passed, so after a failed setup job
  the check and build jobs would pass. `rdk-checks` always runs, and passes only if setup, check and build did, and the
  plans did or had no reason to run. The check is accepted only from the GitHub Actions app.
- **A plan that fails stops the merge.** So the accounts have to be bootstrapped before the first pull request, as the README
  has always said. That is every environment, as one plan that fails stops every merge. A plan with roles that are behind only warns, so an upgrade that needs a bootstrap is not stopped.

**The order.** A pull request's run uses the workflow of its own branch, so the first one has the check before `main` does.
The script says so if `main` does not have it yet: until then, other pull requests cannot merge.

**A project that is upgraded and does not run `github.sh`** gets the job and no rule. Nothing else changes.

**From GitHub's documentation, not tried:** what the rules do, that a skipped job counts as passed, and that private
repositories on the Free plan have no rulesets. *Seen:* the id of the GitHub Actions app, on rdk's own checks. *Not known:*
whether GitHub accepts a required check that has never reported in the repository, and the exact words of its refusal on the
Free plan.

One page of the documentation says that a required check "must have completed successfully in the chosen repository during
the past seven days". We read that as a condition for choosing a check in the settings page: the same page says that what
counts for a merge is the latest commit, and the REST API's description of rulesets has no such condition. So a quiet
project is not affected, and a new one is only if the API has the condition too. `errors.md` says what to do then.

**Residual risk / still open.**

- **The check goes when the workflow does**, and then nothing can be merged: when the last environment is removed
  (`rdk apply` warns, `pipeline-removed`), when a project stops using rdk or goes back to v0.1.0 (the README says so), and
  when somebody switches the workflow or Actions off. rdk cannot see the ruleset, so it can only warn.
- That a tag ruleset is in force is not checked, as GitHub has no such question for tags.
- An administrator can switch the ruleset off. That is the way out, too.
- The name `rdk-checks` is now a contract: to rename it stops the merges of every project that is protected.
- Someone who can push a branch can change what `rdk-checks` does there, and merge it. With no approval required, only
  their own review stands in the way.

---

## DD-27 — Refusing to leave everything behind

**Decision (the user's, 2026-12-27): names stay `<project>-<environment>-<resource>`.** There is no naming scheme to
choose. The project's name can hold a company or a team, as in `acme-shop`.

**Decision — `rdk apply` refuses a change that would leave behind everything that is deployed**, before it writes
anything, unless it is given `--allow-renames`. Until now it renamed everything, and said nothing. The pipeline then
stopped, as the roles had new names too, but its message told an administrator to bootstrap, which opened the way. That
message now says when not to.

- **What it notices.** The project's name (`project-renamed`), which is in every name and in the state's path; and an
  environment's account number, region or state prefix (`environment-moved`), which name the state's bucket. In both
  cases Terraform would start with an empty state.
- **What it compares with** is the JSON that the last apply wrote for each deployment, in `rdk-managed/deployments/`.
  Both causes are there, in v0.1.0's files too. It is read only to refuse, never to decide what to generate (rule 13).
- **One flag for both**, as the question is the same: is anything deployed? rdk calls no AWS, so it has to ask.
- **It is apart from `--allow-older`**, which is checked first. Neither implies the other.
- **A file that cannot be read is a warning**, not an error, since a merge conflict there is ordinary and the next apply
  repairs it.

**What it does not notice.**

- A renamed environment or resource. That is the same as removing one and adding another, which is ordinary. If the
  project is renamed at the same time, that is still refused.
- Anything about a deployment whose file was removed.
- A change made while the last output is missing: deleted, or lost by an apply that was killed between its two renames.

---

## DD-28 — The types of environment are `dev`, `stage` and `prod`

**Decision (the user's, 2026-12-27).** They were `development`, `stage` and `production`. Policies will have them as keys,
so they should be short, and like the names in resources. A type is still not a name: `prod-eu` and `prod-us` both have
`type: prod`.

- **The old names are unknown types now**, like any other word, and nothing helps a project to change: none exists yet
  outside rdk's own tests.
- **Nothing deployed changes.** The type is in no name, tag, role or state path, so no bootstrap is needed.
- **A type that is not known never passes for one without approval.** The pipeline's check of the reviewers, and `github.sh`,
  took any type but `production` for one. Now they stop.

---

## DD-29 — Named sizes, in policies

**Decision (the user's, 2026-12-27).** A definition says `size_policy: large`, and a file of `kind: policy/lambda` says what `large`
means in each type of environment. The definition still says nothing about environments (DD-9), but for a function's own
variables (DD-38). The design is `docs/superpowers/specs/2026-12-27-policies-design.md`. (The kind was plain `policy`, with
a level for `lambda`, until DD-36.)

- **A size sets only a function's memory.** A kind marks the settings that a size may set, in its schema (`Sized`).
- **Every project names and defines its own sizes, and none is built in.** So an upgrade of rdk cannot change what `large`
  means.
- **The keys are types of environment, or `default`** for each type that is not listed. They are not the names of environments.
- **A size must have a value for every environment that exists**, even if nothing uses it. rdk's own 128 MB is never put in
  its place, as a "large" function with 128 MB would be wrong with nothing to show it. The same holds for a bucket's named
  retention and storage (DD-36).
- **A value that is the same everywhere stays a plain value in `main.tf.json`.** Only one that differs is in the variables
  files, as `settings`. So a project with no policy gets the same files as before, and a value can move from one form to the
  other with an empty plan. The type of the variable is `any`, as `map(any)` refuses a number and `true` together.
- **One package decides the values** (`internal/settings`), and keeps where each came from, for `rdk explain`.
- **Rules that no definition may break** (DD-7's mandates) wait until a project needs one.

---

## DD-30 — Defaults, in policies

**Decision (the user's, 2026-12-27).** A policy's `defaults` say what a function gets for `memory_mb`, `timeout_seconds` or
`log_retention_days` when its definition says nothing. `log_retention_days` is new. The design is the same as DD-29's.
(Superseded in part by DD-90: how long logs are kept is now `keep_days` in a `policy/logs`, for every kind that has a log.)

- **The first that says something holds:** the definition (its own number, or its size), then a policy's default, then rdk's
  own. A kind marks these settings in its schema with rdk's own value (`RdkDefault`).
- **A type with no value gets rdk's own default.** A size is refused there, and this is not, as nobody asked for anything.
- **Two policies can each give a default for one setting, but not for the same type**, nor both for `default`.
- **Only the numbers of days that CloudWatch Logs accepts** are allowed, so that `rdk apply` refuses the rest and not the
  deployment. There is no value for "for ever".
- **With nothing said, the 30 days are the module's own default** and not in `main.tf.json`, which is then the same as before.
- **The plan in a pull request warns when a log group will keep its logs for a shorter time**, with both numbers, as an edit to a
  policy or to an environment's type can do that to every function. It warns as well when a log group is deleted.
- **`account_local` of a bucket cannot have a default.** It is true already, and changing it replaces the bucket.

---

## DD-31 — `rdk explain`

**Decision (the user's, 2026-12-27).** `rdk explain <resource> [environment]` says what each setting is in each environment, or in
one, and which file says so.

- **The text is a table**, with a column for each environment. If the source differs between them, each is named on a line of its
  own. The owner chose the layout.
- **For a script there is `--log-format=jsonl`, and no option of its own:** one record for each setting in each environment. Only
  there does it say what a value is in place of, as the table has no room for it.
- **It reads the definitions, and nothing else.** It writes nothing, and calls neither AWS nor the network.
- **The values are chosen by the code that `rdk apply` uses** (`internal/settings`), so the two cannot disagree.
- **It explains the settings that a policy can give**, and a bucket's `versions`, which its other times depend on (DD-36). Any
  other value is as the definition says, or is rdk's own default. For a resource with none of these settings, such as a raw
  module, it says that.
- **It fails with the errors of `rdk apply`** if a definition cannot be read, or a size or a default is wrong. It does not check
  names, connections or deployments, which change none of these values.
- **Names, connections and permissions are left to the generated README**, which lists them.
- **With no environments yet, it answers by type of environment.** If a size has no value for a type, the table has
  "none", and says that `rdk apply` will refuse such an environment.

---

## DD-32 — Code checks, and GitHub's own security features

**Decision (the user's, 2026-12-27).** Code that is badly formatted, failing or vulnerable, and secrets, cannot be merged
or deployed. A repository runs only the checks that suit what is in it, so each kind says which it wants. rdk's own
repository runs the same ones. The regular checks for security are GitHub's own wherever those do the job.

- **A kind asks with `CodeChecks()`.** `config` asks for `secrets` and `markdown`; `environment`, which brings the pipeline
  and `hooks/`, for `workflows` and `shell`; `lambda` for `go-test`, `go-lint` and `go-vuln`; `terraform` for `terraform`.
  `s3-bucket` brings no code to check. `rdk apply` writes the list to `rdk-managed/pipeline/checks.json`. Go code and a
  `terraform/` directory also bring their checks with no kind asking (DD-33).
- **A project's own check is the hook `hooks/check`** (DD-10), and runs beside them.
- **They run at the same time**, each in a job of its own, for speed. `code-checks.sh` runs the same ones at the same time
  on a laptop. The plans do not wait for them. `rdk-checks` (DD-26) and both applies do.
- **A check that cannot run has failed.** So has a job that was cancelled, or skipped while the list has something in it.
- **The tools have exact versions, and hashes in `tools.txt`** for Linux and macOS on both processors. Nothing from a
  download with another hash is run. govulncheck is built by Go, whose checksum database vouches for it, and with the Go
  version of the project, as what it says of the standard library depends on that. One on the `PATH` is never used.
- **What rdk generates is checked by rdk**, so `rdk-managed/` is left out, but not of `secrets`, `go-test` and `go-vuln`.
- **A project's own configuration of a tool wins**, under the tool's usual name. The output says which is in use.
- **A vulnerability that the code can reach stops merges and deployments**, though nothing in the code has changed. One
  that has no fix can be accepted in `.govulncheck-accept`, with a reason and a last day, after which it stops them again.

**What GitHub does.** `security.sh`, which `github.sh` runs last, switches on Dependabot's alerts and security updates,
and, for a public repository, secret scanning, push protection, CodeQL and private reports. It shows the list and asks.

- **It states every setting that we rely on**, also those that GitHub has on by default (the user's rule: what the set-up
  does not define has not been set).
- **It buys nothing.** On a private repository, what is not free is named as not available, and does not fail the script.
- **`.github/dependabot.yml` is seeded once**, for Go only. Dependabot must not change what rdk generates: the versions of
  actions, Terraform and the provider come with rdk's releases. DD-33 says how rdk raises them: its own Dependabot sees
  only the actions and the Go modules.
- **What GitHub's features do not see is Go's standard library, and actions that a hash pins**, so `rdk-security.yml` looks
  for vulnerabilities in both each week. It is a
  file of its own, as GitHub switches off a workflow with a schedule in a public repository that is idle for 60 days.

**Dependabot's pull requests and the plan** (from the user's meal-planner). A run that Dependabot starts has no AWS
credentials, so no plan, and does not pass. A person pushes a commit to the branch, which can be empty; the run is then
theirs, and has a plan. A change of only `go.mod` and `go.sum` passed at first, though it deploys the functions again
(DD-33).

**Left out:** checkov (mostly noise here), merging Dependabot's pull requests by themselves (a merge deploys), an
allowed list of actions, OpenSSF Scorecard.

**Residual risk / still open.**

- Someone who can push a branch can change what the checks do there, as with `rdk-checks` (DD-26).
- The versions in `tools.txt` are raised by a script that a person runs (DD-33). A golangci-lint built with an older Go may refuse a newer project.

---

## DD-33 — Who raises a version

**Decision (the user's, 2026-12-28).** What rdk generates changes only through an upgrade of rdk, and a project cannot
override a version in it. A project's `go.mod`, and the workflows that it writes itself, are its own, and Dependabot's there.
Where it is not certain that a test is needed, it runs.

**In rdk.**

- **Dependabot raises the Go modules and the actions**, in one pull request for each, major versions too, after a week. Its
  pull requests pass with nobody's help. Actions are in one group over all the directories, since a test asks that each action
  has one version everywhere.
- **The golden files do not have to have the newest versions.** `TestGolden` leaves out the hash and version of an action, and
  the versions of the Go modules that projects need, and nothing else. In `manifest.json` it first checks each hash against its
  file, and then compares the hash of the file without its versions. The versions have a test of their own: a full hash, an
  exact version in the comment, and one version for each action.
- **The Go versions that projects need come from rdk's own `go.mod`**, which is in the program (`internal/ownmod`). So
  `rdk apply` stays offline, and there is no second list to keep equal.
- **`scripts/update-versions.sh` raises what Dependabot does not see**: the tools in `tools.txt`, Terraform, the AWS provider
  and its hashes, govulncheck and cfn-lint. It compares each download with its publisher's list of checksums, if there is one,
  and HashiCorp's lists with their signature. A person runs it, reads the change, and tests it. It runs no download but one: pnpm, in the
  version that is pinned already, makes the lock file of the packages of DD-52. Those, and the image of Node, are raised here too.
- **Terraform and its provider have to be named**, since HashiCorp's CI was broken into on 5 December 2026 (HCSEC-2026-64). A
  signature from after that day may prove nothing, until HashiCorp says that its key is safe or has another.
- **A workflow asks each week what is behind, and keeps one issue about it** (`versions.yml`). It is the only one of rdk's that
  can write issues. If it cannot find out, it fails, and leaves the issue as it is.

**In a project.**

- **The weekly run keeps one issue, "rdk vX is out"**, with the commands to upgrade, and closes it after the upgrade. Only its
  job can write, and only issues. It warns, and does not fail, if GitHub does not answer. A version that is not a release is
  not compared.
- **The weekly run asks about vulnerable actions**, with zizmor, in rdk and in projects. Dependabot's alerts do not cover an
  action that a hash pins. zizmor asks the action's repository which tag is at the hash, and looks that version up.
  `rdk-security.yml` is now in every project with a pipeline, as each has actions.
- **No run that Dependabot started passes**, also when only `go.mod` and `go.sum` change: the functions are built from
  those, so a merge deploys them again. Its updates come each month, in one pull request, so that this is seldom. A correction
  of a vulnerability still comes at once.
- **The Go checks run when git tracks a `go.mod` outside `rdk-managed/`, and `terraform` when there is a `terraform/`
  directory**, as well as when a kind asks. The pipeline looks at the start of each run, and `code-checks.sh` does the same.
  `rdk apply` does not write this down: the list would be wrong from the commit that adds the first `go.mod` until the next
  apply, and apply would have to ask git, so its result would no longer depend only on the files.

**Left out:** merging by itself; a script that makes the pull request of `update-versions.sh` (it would need more
permissions, and a person has to read the change anyway); overrides in a project.

**Residual risk / still open.**

- That a pull request of Dependabot's passes is not the live test that `CLAUDE.md` asks for when an action of the pipeline
  changes.
- zizmor says nothing of a hash that no tag is at. In rdk, a second audit refuses a hash that is not that of the version in
  its comment. In a project it does not run, as people write `# v4` for a tag that moves.
- zizmor leaves out a job with `if: false`, so nothing is said of an action there until the job is switched on.
- An action in a repository that the job's token cannot read, such as a private one, makes that job fail every week.
- shellcheck, shfmt and zizmor publish no checksums, so their hashes are of the files on the day that the script ran.
- The script does not raise the version of Go in `go.mod`, or OpenTofu's, which CI takes as the newest.
- GitHub stops both weekly runs in a public repository that is idle for 60 days.

## DD-34 — The deploy roles cannot read what is stored

**Decision (the user's, 2026-12-29).** Neither deploy role has AWS's `ReadOnlyAccess`. In its place both have one policy
of rdk's: a short list of what they may read, and a denial of everything that returns what is stored in the account.

**Why.** Any branch can use the plan role, before a review. With `ReadOnlyAccess` it could read every file, table row, log
event and plain parameter in the account, and every project's state.

**Decision — both a list and a denial.** A denial alone is open to each new call of AWS's until rdk names it. A list alone does
not stop a bucket's own policy that lets in the whole account, nor the apply role's `s3:*` on the project's own things.

**Decision — the list is by tag where AWS shows it, and by name.** The roles read the settings of this environment's own
functions, log groups, buckets and roles. "If exists", as a new or deleted thing has no tags to show: then the name
decides, and Terraform gets "not found" and not "access denied". For a role that is gone IAM leaves out the path, so roles are
named without it too, for reads. A new kind adds its reads and its names. An `ai-model`'s profile has no name in its ARN, so
both roles can also read the settings of a profile with neither tag (DD-41).

**Decision — the project's own data is refused too,** as a branch would read it. This environment's state is the one file that is
not. Both roles are also refused calling a function, assuming a role, and decrypting directly or through Parameter Store or
Secrets Manager, as each is a way round. Another service may decrypt for them, or a table could not have a key of its own. So a hook cannot call a function until a project can declare it.

**Decision — a definition's `permissions` let both roles make the `BatchGet*`, `Describe*`, `Get*` and `List*` calls of each service
that they name.** Otherwise a plan of a module's own resources would fail. `iam`, `lambda`, `logs` and `s3` are held to what the
statement names. Those calls return settings, and some return more. So both roles are denied the ones that rdk knows to return
contents or credentials in that service, and the approval says that the rest are open. Of `ssm` they get only what a parameter
needs. Another read, such as `states:ValidateStateMachineDefinition`, goes to both when a statement writes it out in full
and rdk knows that it only reads.

**Decision — every such call is judged in a list.** `internal/bootstrap/testdata/read_actions.txt` has each reading action of the services
that every repository's roles read by a wildcard, and those of any service that return contents. A test fails for one that is
missing, by the list of actions that cfn-lint has. What is in the denial for all is what could be reached without
`permissions`; the rest is denied with the service, which keeps the policy small.

**Decision — a definition can open a path of its own SSM parameters,** for plain values, as the AWS provider always reads a
parameter back. The naming policy says where the environment's own begin (`ParameterPath`), and `rdk apply` refuses
`ssm:GetParameter` on anything else, whatever the reason. An apply stops while the deployed roles have another path.

**Decision — `RolesVersion` is 4** (5 since DD-37, 6 since DD-41, 7 since DD-40, 8 since DD-39, 9 since DD-42, 10 since DD-43, 11 since DD-44, 12 since DD-46, 13 since DD-47, 15 since DD-49, 16 since DD-48, 17 since DD-54, 23 since DD-60, 25 since DD-62, 26 since DD-63, 29 since DD-55, 30 since DD-61, 32 since DD-65, 33 since DD-67, 34 since DD-64, 35 since DD-74, 36 since DD-69, 37 since DD-66, 38 since DD-75, 39 since DD-70, 40 since DD-80, 41 since DD-84, 42 since DD-86, and 43 since DD-91). An apply stops until an administrator bootstraps again; a plan only warns. Until then
an account keeps the old access.

**Not chosen.** AWS's `SecurityAudit` and `ViewOnlyAccess`, which allow too much and too little, and which AWS changes. A list
in rdk of the read calls of every service. A key on a statement for the plan role, which would be forgotten.

**Spec:** `docs/superpowers/specs/2026-12-29-deploy-roles-no-data-design.md`.

**Residual risk / still open.**

- The policies were tried in AWS as well as against rdk's model of IAM. The spec says what was not, such as Kinesis.
- An encrypted parameter that a custom module makes stops every later plan, until someone deletes it by hand.
- The denial is a list, so a service that a definition names can return contents that rdk does not know of. And some calls that
  Terraform needs return a secret: `cognito-idp:DescribeUserPoolClient`, an API's keys (`apigateway:GET`), a VPN's shared key.
- An approved statement that changes a table's rows also returns the old ones, if the caller asks (`ReturnValues`).
- The apply role may read the key `terraform.tfstate` at the top of the state bucket, which `terraform init` asks for. Nobody has it.
- What merged code deploys can still read the project's data. Review guards that.
- A branch still sees the names of all log groups and of the project's own files, the settings and code of its functions, and its
  state. Code on `main` can list the names of all states in the state bucket.

---

## DD-35 — A function's own variables

**Decision (the user's, 2026-12-29).** `variables` in a `kind: lambda` sets environment variables, by exactly the names that the
function reads them by: `PAGE_SIZE: 50`. The code uses `os.Getenv`. rdk generates no type for them, and the handler's
interface is as it was.

- **A value is a string, a whole number, or true or false**, and arrives as text. Terraform's template syntax is refused, as in
  any string (DD-12).
- **A name that a connection of the function also gives is an error**, and there is no way to override it. An older note in the
  design of connections said that the definition's would win. That would leave the function with access to one thing and the name
  of another.
- **Lambda's reserved names are refused, and those that start with `RDK_`**, which are rdk's own. `TZ` is allowed, as Lambda lets
  a function set it. Only a connection cannot give it. Upper and lower case differ, as they do to Lambda.
- **They count towards Lambda's 4096 bytes**, together with what connections give.
- **They are not for secrets.** The values are in the repository, in Terraform's state, and in view of whoever can view the
  function in AWS. The documentation says so. rdk does not guess from a name that a value is secret.
- **A value is one for every environment, or one for each type of environment**: DD-38, which also replaced the variable
  `RDK_CONNECTIONS`, that a function with no others had.

---

## DD-36 — What a bucket keeps, and who may only add to it

**Decision (the user's, 2026-12-29).** Every bucket keeps old versions for 30 days, moves larger files to cheaper storage and
refuses plain HTTP. Policies change how long files are kept, and where. A function can be held to adding files, to one folder,
or both. The design is `docs/superpowers/specs/2026-12-29-bucket-retention-design.md`.

- **Each kind of resource has a kind of policy of its own**, `policy/lambda` and `policy/s3-bucket`, and says which it accepts.
  Plain `policy` is gone, and with it the level for the kind inside it.
- **A policy names each choice, and a bucket picks one by name:** `retention_policy: keep`. The values go by type of environment, with
  the rules for sizes. rdk has no names of its own, so an upgrade cannot change what one means.
- **A field that names what a policy has ends in `_policy`** (the user's), so that a definition shows which those are:
  `retention_policy`, `storage_policy`, and `size_policy`, which was `size`. The policy keeps the short name, as do the module and
  `rdk explain`. A test holds every kind to it.
- **An entry that leaves out a setting means rdk's own value**, and not what a policy's default has. So an entry can be read
  alone. Under a folder it means what the folder is in.
- **A folder can only remove files sooner.** S3 applies the rules of the bucket and of the folder, and the shorter time holds. A
  longer one would do nothing, so `rdk apply` refuses it. That holds for a folder in a folder too.
- **Storage is for the whole bucket**, as S3 can make no exception for a folder.
- **The rules for old versions stay with `versions: false`.** S3 can only pause versions, and those that there are should still go.
- **With nothing said, all of this is the module's own**, and nothing of it is in `main.tf.json`. A test holds the module's
  values and the schema's together.
- **Everything new waits until the bucket's tags count for access**, as the deploy role may change it only then (DD-21). The
  outputs wait for it in turn, so that what writes to a bucket is removed before its versions are paused.
- **`add-only` rests on the header `If-None-Match`.** S3 refuses an upload without it, and one whose name is taken. The calls that
  start an upload in parts, and send the parts, have no such header, and are allowed by another statement
  (`s3:ObjectCreationOperation`).
- **A folder is fixed text**, with no wildcard and nothing that IAM reads as a variable. `mail` is for `mail/` and not for
  `mailbox/`. `s3bucket.Statements` turns a profile and a folder into statements, apart from connections, so that
  something else can fill the folder in when a function runs.
- **A connection's statement can have a condition.** A raw module then gets one finished `policy_json`, and no
  `policy_statements`. A module that was written for the statements would drop the condition in silence, and allow more than the
  connection says. Without the statements that it asks for, Terraform refuses it.
- **The plan in a pull request warns** when files or old versions would be removed sooner, for any bucket, and when versions would
  be paused. It compares the shortest time of all the rules for each folder. `rdk apply` warns when files leave Glacier Instant
  Retrieval before the 90 days that AWS charges for.
- **No profile can remove an old version for good.** That is a later step, as were locked files (DD-74).

---

## DD-37 — What one caller of a function may reach

**Decision (the user's, 2026-12-29).** `limits` in a `kind: lambda` names what one call may do, by who made it:
`folder: "users/${user}"`, with `user: { from: token.sub }`. rdk gets credentials for just that from STS
(`sts:GetScopedCredentials`), and gives the handler one config for each limit. The function's code gets no others.
The design is `docs/superpowers/specs/2026-12-29-limited-credentials-design.md`.

**Why.** A function's role has to reach what all of its callers need. A mistake in the code, such as a forgotten check, then
gives one person another's data. With this, AWS refuses it.

- **A limit is written as the access it narrows is**, with the settings of the target's offer. The target's kind turns both into
  statements, so they cannot differ in what they mean. A setting has to be marked for it (`InLimit`): a bucket's `folder` is, and
  so are the `rows` of a table (DD-40).
- **`connections` stay the most that a function may do.** `rdk apply` refuses a limit that allows more. It compares each statement
  with one of the connection's, so it can refuse one whose access is split over two, and never lets one through.
- **A value comes only from what the caller cannot choose:** a claim of the token that API Gateway checked, the AWS role that signed
  the request, or a field of the project's own input type. A path, a header and a body are refused. A limit has one value or more.
  (Superseded in part by DD-51: a path is allowed for calls that roles sign, and a limit can have no values.)
- **Or from the caller's own rows of a table (`from: rows`)**, for ids that need a lookup, such as the accounts that a person may
  use. rdk's code reads those rows for each call, before the user's code runs, and by a partition key that has one of the values
  above in it. The handler names an id, and gets credentials only if it is in those rows. They are never kept for another call, so
  an id that is taken away is refused from the next call on. An expired row does not count, although DynamoDB can keep it for days.
- **No limit of that function may write those rows**, or the code could add an id to the caller's own. `rdk apply` compares the
  partition keys as patterns, with each `${...}` as `*`, so it can refuse too much and never too little. The connection may
  still write them, as the code does not get the role's credentials.
- **The code for that is a file of its own, which other projects do not get**, as it needs the client of DynamoDB. It is in the
  package that hides the role's credentials, as nothing may hand them out. The role needs nothing new: its connection has to
  allow the query, and `rdk apply` checks that.
- **`${user}` is not an expression.** It names one of the limit's own values, only there, and rdk refuses any other. It is a
  second exception to rule 9 of the philosophy, as no reference can name what is known only when the function runs.
- **A value has to be set apart**, by a character that it cannot have. Beside a wildcard, a letter or a digit, the user `1` could
  reach what is `12`'s. rdk refuses the definition. The function refuses a value with a wildcard, a `$` or a character that
  sets it apart, before the user's code runs.
- **Going back to the role's credentials takes intent.** A launcher takes them out of the environment before any of the user's
  code runs, as Go runs package variables before `main`, and hands them to rdk's own code. A client that is made in the usual
  way has none, and does not fall back to anything.
- **A function without `limits` is as before**, and so are its role and its zip.
- **What is the same for every caller is in every limit, without its name** (the user's, 2026-12-29). So far that is an `ai-model`
  (DD-41), as a model holds nothing of one caller's. Its kind says so (`InLimits`), and the limit's policy then has the kind's
  actions on `*`. That is short, which matters with 2,048 characters, and AWS takes only what the role allows too. To hold that,
  `rdk apply` refuses another connection of the function that gives one of those actions. The rest of the limit is checked as
  before: it must still use a value.
- **The boundary allows the one call, and the role of a function with limits has it.** It can only narrow. `RolesVersion` is 5, as
  a function whose boundary lacks it would refuse every caller.

**Not chosen.** A role for each caller, which IAM has no room for. A role that is assumed with a policy, which needs a second role
and a trust in the first. Checks in the code alone, which is what this guards. Calling a helper to get limited credentials
beside the usual ones, which the next change to the code would forget.

**Residual risk / still open.**

- **The credentials of the role are in the function's process.** Code that means to can find them. This is for mistakes.
- Whoever may invoke the function directly can send it any token, as nothing in the event proves that an API sent it.
- CloudTrail records each policy, with the caller's value in it.
- A policy that a module attaches to the function's role by itself, by its `role_name`, is not one that rdk sees. If it gives leave
  for another model, the limits of a function that uses an `ai-model` let that through.
- A policy takes 2,048 characters at most. `rdk apply` counts it with values of 256 characters.
- **With `from: rows`, a mistake can still open the wrong one of the caller's own accounts.** The code chooses among them.
- A live test of `from: rows` passed on 29 December 2026. It called the function directly, with made-up tokens, and not through an API.

---

## DD-38 — A function's variables by type of environment

**Decision (the user's, 2026-12-29).** A value in a function's `variables` (DD-35) is one value, or a mapping by type of
environment: `PAGE_SIZE: { default: 50, prod: 200 }`. This is the one exception to the rule that a definition says nothing about
environments (DD-9, DD-29).

- **Why an exception.** A policy says what holds for a whole project. A page size, or the address of another system, is one
  function's own, and only its code gives the name a meaning. In a policy it would be far from what it is about. Which resources
  exist is still the same everywhere.
- **It is for nothing else**, but for the addresses of a user pool's apps (DD-42), the limits in `kind: alarms` (DD-47) and the web pages that may use a bucket or an API (DD-57): not for `memory_mb`, `timeout_seconds` or `log_retention_days`, which policies give, and not for
  connections or the inputs of `kind: terraform`, whose module can read the type itself.
- **The keys are `dev`, `stage`, `prod` and `default`**, as in a policy, and not the names of environments. For a name, the error
  says which type it has. Each value follows the rules of DD-35, and may be empty.
- **Every environment that exists must have a value**, by its type or by `default`, or `rdk apply` refuses and writes nothing.
  There is no default of rdk's to fall to. A type that no environment has may be left out.
- **Every function gets `RDK_ENVIRONMENT` and `RDK_ENVIRONMENT_TYPE`**, the environment's name and its type. A function had no way
  to know them, as for a line in a log. They are always there, so a function's variables are never empty, which matters to the AWS
  provider. `RDK_CONNECTIONS` was only there for that, and is gone. A connection whose value would
  have one of the two names is refused.
- **The 4096 bytes are counted for each environment**, with rdk's two. The error names those that are over. Before there are
  environments, each type is counted, with the longest name that an environment can have.
- **A value whose text is the same everywhere stays a plain value in `main.tf.json`.** One that differs is in the variables files,
  under the `settings` of DD-29. Both are text, as that is what the function gets, so 50 and `"50"` are the same.
- **`rdk explain` lists them** as `variables.<NAME>`, and the generated README lists those that differ. rdk's own two and those from
  connections are not settings, and are not there.
- **A policy can also give a setting that is on or off**, as a default or in an entry (DD-29, DD-30, DD-36), and not only a number
  or a word. `false` is a value like any other, and is never taken for none. A table's `deletion_protection` (DD-40) is one.

---

## DD-39 — An HTTP API

**Decision (the user's, 2026-12-29).** `kind: http-api` makes an API Gateway HTTP API from an OpenAPI document of the user's. Each
call goes to the function that the document names, and none can be open to everybody (but for rdk's own `GET /openapi.json`, since DD-48, and a
call that the document opens by name, since DD-56). The design is
`docs/superpowers/specs/2026-12-29-http-api-design.md`.

- **The routes are in the document and nowhere else**, with `x-rdk-function` and `x-rdk-auth` beside OpenAPI's own words. A project
  needs the document anyway, so each call is written once. rdk reads it itself (`internal/openapi`), as each mistake needs a line.
- **No call is open by accident.** `rdk apply` refuses one with no `security`, with `[]` or `{}`, or with a check that it does not
  know. The Go code that makes the Terraform refuses a call whose check it cannot name, and the module any route without `AWS_IAM`, or since
  DD-46 without a login token's check and its scope, or since DD-56 without a place in the list of open calls. So
  a fault in one of them does not open a call.
- **There is always a throttle and a log.** `policy/http-api` changes the numbers, by type of environment. The least is 1, and
  nothing says "no limit".
- **The log has the call as the document writes it**, and never the path, the query or a header as sent, nor the text of an error, which
  can hold the path. Those can be personal.
- **A connection names calls** (`calls: [getThread]`). Its policy allows those routes. As `*` in an ARN also matches a `/`, it denies
  each other call that they reach. rdk finds these by a search through every request that there can be, and not by comparing texts. Where a
  denial would block a named call too, `rdk apply` stops: IAM cannot say it.
- **`*%2F*` is denied to a connected function** that has a call with a variable. AWS decodes the path before it picks
  the route, and in the live test IAM did too: no way to write a path got round a denial. As AWS documents neither, the denial stays.
- **A path in the document has no `*` as text**, as IAM would take it for a wildcard.
- **A function belongs to one API**, and has a timeout of 30 seconds or less, as AWS stops waiting then.
- **What a function takes and returns is the API's to say.** Its definition has no `input` or `output`, and one beside an API is an
  error, as the two could differ. The user writes a method for each call, with types from the document. rdk makes each method's file once,
  and all that is between them and Lambda on every apply: AWS compares no request with the document, so the generated code does.
- **A wrong request gets a 400 that names the field and never the value**, and so does the log. An error or a panic is a 500 that says
  nothing.
- **rdk makes the types itself** (`internal/openapi/apigen`), and leaves the checks to a library for JSON Schema. What it cannot check it
  refuses, as a rule that is skipped looks like one that is kept.
- **A number is a `float64` in Go, also with `format: float`,** and is rounded to one before the check. Rounding afterwards could take it
  over a limit: as a `float32`, `1e-100` became 0, which `exclusiveMinimum: 0` refuses.
- **The user's files stay as they are when the document changes** (DD-3). A call that is gone leaves a method that does not compile, and
  `handler-outdated` says what to do with it. A call that is added gets a file, unless its method is in another file already.
- **`limits` (DD-37) are one more argument to each method.** Only `caller.role` can be a value where roles call (and the path since DD-51), and the token's claims where logins do (DD-46). A caller whom they
  refuse gets a 403 before the request is read.
- **A kind that calls functions says so in one place**, `kind.FunctionCaller`. The function's types, its main, its timeout and its limits
  follow from that, for the kinds that come later.
- **The stage has no tags**, by a second provider without `default_tags`. AWS judges a stage that is made with tags by those
  alone, so the role that could make one could put it on another project's API (DD-23). The apply role is refused it, by a
  condition and not a denial, so that a definition can still ask to open stages.
- **The apply role makes and changes only APIs with both tags.** Their ARNs have an id and no name. The plan role reads
  their settings. `RolesVersion` is 8.
- **The deploy role can make or change a route only with `AWS_IAM`** (and with `JWT` since DD-46). **Superseded by DD-48:** it may also make
  open routes, and only `CUSTOM` still needs an approval. The user's rule is that nobody is insecure by mistake through rdk's
  own kinds, and that Terraform of a project's own is its author's to get right. So this is more than the rule asks for. It is a
  condition on `apigateway:Request/RouteAuthorizationType`, and AWS then refused a new open route, one that says nothing
  of who checks it, and opening one that is there. It is on the permission and not a denial, so a module of the user's can ask for
  an open route in `permissions`, which an administrator approves. `rdk explain` and the README say how.
- **The code check `openapi` runs vacuum**, for what is valid but poor. `rdk apply` has found by then what is wrong. The list of rules was
  short, and DD-50 made it longer.

**Not chosen.** Importing the document into API Gateway, which would hand the document's own `x-amazon-*` words to AWS, an open route
among them. One permission for each route on a function, which would reach Lambda's limit on a function's policy.

**Residual risk / still open.**

- **While a call moves to another function**, requests for it can get a 404 or a 500 for a second or two (seen in the live test).
- **The log needs permissions for the whole account** (measured): to make, change, delete, read and list "log deliveries". AWS has no ARN or
  tag to hold them to. So the apply role has them only when API Gateway asks with its credentials (`aws:CalledVia`), for a stage that the
  role may change.
- **The log's own policy rests on something that AWS does not document.** AWS lets every API of the account write to a log group that takes
  one API's log, and in the live test one project's API wrote lines of its choosing in another's. So the module adds a denial for all
  streams but its own API's, which AWS names `<api-id>_...` (measured). If AWS named them otherwise, the log would get no new lines.
  Nothing would open, and no deployment would fail: a user would notice that the log is quiet while the API answers.
- **The boundary allows a role to call any HTTP API of the account and region.** AWS has no tag to ask for, and the id is not known
  when the roles are made. A connected function's own policy names the API and the calls. Merged Terraform could still make a role that
  calls another project's API, or `prod`'s from `dev` in one account.
- **What the condition does not stop** (since DD-48 it does not stop any open route). AWS lets the role make an API together with an open route ("quick create", measured), which only
  Terraform of the user's own can ask for. And an approved permission for one open route opens every route of every API of that
  environment, as AWS cannot hold it to one. Review guards both.
- **The throttle counts the whole API** (measured), so one busy caller can use it up for all. An open call has one of its own (DD-56).
- **The log's `caller` has the role's session name**, which for a person who signs in through IAM Identity Center can be their email
  address.
- Login tokens came with DD-46, and calls from other websites (CORS) with DD-57. Domain names, calls from other repositories, REST APIs, and calls
  in `limits` are left for later.

---

## DD-40 — Rows in a table

**Decision (the user's, 2026-12-29).** `kind: dynamodb-table` is a table that is charged by use, that AWS refuses to delete, and
that no function can scan. The design is `docs/superpowers/specs/2026-12-29-dynamodb-table-design.md`.

- **Every table has a partition key and a sort key, both text**, `PK` and `SK`, and an attribute that says when a row expires,
  `ttl`. A definition can give other names. Text is enough, as a number can be written as text that sorts.
- **On-demand everywhere, also in `prod`** (the user's). A default that costs money all the time would be a surprise. Only a policy
  makes a table provisioned, and `rdk apply` then warns, with the policy, the environments and the levels, and no prices.
- **`capacity_policy` names what a policy has under `capacity`**, by DD-36's rule for names. A level counts only for one of the two
  modes. So an entry needs `read_units` only for the types of environment where its mode is `provisioned`, and a level that
  counts in no environment that exists is an error (`policy-entry-unused`), as it would do nothing.
- **The ceilings are 12,000 read and 4,000 write units a second.** A new table can sustain that, and runaway code costs less than
  with AWS's own limit alone. `unlimited` takes one away, but not both: AWS then reports
  none, and every plan would show a change that does nothing (seen in the live test). AWS refuses a number over the account's quota,
  so rdk cannot send one instead. `rdk apply` refuses the two together (`table-no-ceiling`).
- **Deletion protection is on by default, in every environment.** So a definition that is removed, or a key that is renamed, fails
  the deployment and keeps the rows. To delete a table takes two deployments. The plan in a pull request warns when a table loses its
  protection, and when one would be deleted or replaced.
- **The profiles are `read-only` and `read-write`, with no way to scan.** They list actions, and have no PartiQL, as one of its
  statements can scan. A connection's resource is the table alone, and no index of it.
- **`rows` holds a connection to partition keys**, whole or with a `*` at the end. AWS's condition for that
  (`ForAllValues:StringLike` on `dynamodb:LeadingKeys`) also holds for a call that has no key at all, so each statement asks for one
  as well (`Null`). `rows` is a list, as each row of one batch must fit one statement.
- **`dynamodbtable.Statements` turns a profile and rows into statements**, for connections and for `limits` (DD-37). In a limit,
  `rows` can hold a value of the caller, as in `A#${account}#*`. A limit that does not name the table lets nothing of it through.
- **The apply role has six actions and not `dynamodb:*`** (seven since DD-75, which turns backups on and off)**:** those that create, change, tag and delete a table. A write can return the row
  that it replaces, and an export, a restore or a table's own policy would open the rows to others. All of that would get round
  DD-34. The plan role reads settings and tags.
- **The boundary allows a role the same eight actions on rows, in this environment's own tables.** It asks for the table's tags to
  be there, and not only for no others to be, as a table has them from the start. `RolesVersion` is 7.
- **The tag `Purpose` has the description, in the letters that DynamoDB takes.** What it refuses becomes a space.

**Not chosen.** `prevent_destroy` in Terraform, which cannot be a variable, and which goes with the definition. A key of the
project's own for the encryption, which costs money and protects from nobody here. Provisioned capacity in `prod` by default.

**Residual risk / still open.**

- **Another name for `expiry` cannot be deployed in one step.** DynamoDB takes no new name while the old one is on, and the AWS
  provider does not turn it off first. An administrator has to, and the deploy roles cannot.
- **Deletion protection and capacity cannot change in one deployment.** AWS takes the first only in a request of its own, and the AWS
  provider sends both in one. The deployment fails and changes neither. rdk does not know what is deployed, so it cannot say so before.
- **Where access control by tag is off for DynamoDB, no table can be made.** It is a setting of each account and region.
- **A live test passed on 29 December 2026**, in two environments, with the real deploy roles. It showed that AWS counts the tags of a
  new table in `CreateTable`, as the apply role needs. Not tested in AWS: that an expired row goes, and turning `expiry` off by hand.
- Streams, indexes and auto scaling are left for later. Backups came with DD-75.

---

## DD-41 — One AI model, and nothing else

**Decision (the user's, 2026-12-29).** `kind: ai-model` is one Bedrock application inference profile, which wraps one model or one
of AWS's cross-Region profiles. A function lists it in `connections`, and can then use that model and no other.

**Why.** A function that uses Bedrock needs leave for something, and the easy answer is every model there is. A profile is also
the only thing of a model's that can have tags, so AWS counts what each model costs by project.

- **The definition says a model and, if it is not the environment's own, a Region.** Not an ARN, which would name an account, and
  no wildcard. A Region is one for all environments, as DD-9 asks. rdk never asks AWS, so a wrong model fails in the deployment.
- **The model's ID says which of the two it is**, as their ARNs differ. AWS has no rule for that. A known geography at the start
  (`apac`, `au`, `ca`, `eu`, `global`, `in`, `jp`, `us`, `us-gov`) is a cross-Region profile, and anything else is a model's
  provider. The number of parts says nothing: `deepseek.v3.2` is a model. The limit of this is a geography that AWS adds later. If
  a known provider follows it, or it has two letters or fewer, rdk refuses the ID (`model-source-unclear`) and does not guess.
  Otherwise it is taken for a model, and AWS refuses the ARN.
- **The module writes the policy**, and the function gets it whole, by the way that a custom module's `access` goes (DD-23). Only AWS
  knows the Regions of a cross-Region profile, and a condition names the profile's ARN. A statement of an offer can say neither.
  So `offer.Document` names the output that has the policy, and says which actions are in it and about how long it is. rdk
  shows the actions, and counts the length towards IAM's limit. It is for this, and not in place of statements, which say more.
- **The policy has two statements:** the profile, and the model in each Region that AWS reports, only for a call through the profile
  (`bedrock:InferenceProfileArn`). So the model itself stays closed.
- **The profile has no description**, as to change one replaces the profile. The definition's is its `Purpose` tag, in the letters
  that Bedrock takes, which are fewer than S3's.
- **Another model or Region makes a new profile before the old one goes.** Both have one name for a while, which AWS allows.
  Calls can still be refused for a time, as the function's policy changes with the profile, and IAM takes a while to use a new
  one. In the live test that was 6 to 7 seconds after a change. After three changes in 4 minutes, some calls were refused for
  about 9 minutes. A policy that has both profiles for a while would need two deployments, so the function has to try again.
- **Tried in AWS on 29 December 2026**, for a model and for an `au.` profile. The condition's key has the ARN of our own profile in
  both cases, which AWS does not document. The models that the profile reports are all that the policy needs: nothing for AWS's
  own profile. A call without the profile, another model, another Region and another environment's profile were all refused. What
  rdk generates was then tried in the same way, with the deploy roles, `limits` and streaming, and with a model in Sydney. A
  Claude model answered through an `au.` profile in the first trial. In the second, AWS wanted Anthropic's form first (a 404),
  which comes after the check of permissions.
- **The apply role cannot give a profile away, or take one over.** AWS shows IAM the tags of the request, for making, tagging and
  untagging, so each try was refused.
- **The apply role makes profiles with the project's tags, and changes only those with them** (`ChangeOwn`). AWS makes up a
  profile's ARN, so no name holds it, as for a function: the tags alone do. To make one, AWS also asks for leave on the model,
  which has no tags to ask for (`ProfileModels`). That makes nothing by itself.
- **The boundary allows a function the project's own profiles, and a model only through a profile of this account's.** A profile
  without both tags is refused. `RolesVersion` is 6, as older roles can neither make a profile nor let a function use one.
- **Neither deploy role may call a model.** Nothing of rdk's lets them. A definition's `permissions` could, so the calls are denied
  when one names `bedrock`, as with the other denials of a service (DD-34).
- **A function with `limits` (DD-37) uses its models with any limit.** No limit names one, as a model is the same for all callers.
- **Where data goes is not part of this.** Nothing refuses `global.`, or asks for a reason. That is a requirement of its own.

**Not chosen.** A list of Regions in the definition, which is a copy of AWS's that goes out of date. Leave for the model in every Region
(`arn:aws:bedrock:*::foundation-model/…`), which is wider than it need be. `access` in a module of the user's, which works, but every
project would write this policy again.

**Residual risk / still open.**

- **A call through a `global.` profile, and an `apac.` one, has not been tried.** For a global one AWS reports two models, one with
  no Region in its ARN and one in the Region of the call.
- **Both deploy roles can read the settings of a profile that has neither tag**, such as one that somebody made by hand: its name,
  its model and its tags. So they can for one that has only one of the tags, with this environment's value.
- AWS can add Regions to a global profile. A profile that was made before keeps its policy until a deployment reads the list again.

---

## DD-42 — Who can log in

**Decision (the user's, 2026-12-29).** `kind: user-pool` is an Amazon Cognito user pool with every security setting fixed, so that
no project can weaken its login by accident. The design is `docs/superpowers/specs/2026-12-29-user-pool-design.md`, with the list of
those settings.

- **A definition says who an app is, and never how a login works:** the scopes, the apps and their addresses, how many days a login
  lasts, and deletion protection. The last two can come from `policy/user-pool`.
- **No app that people use has a secret** (a test login has, DD-49). A command and a web page could not keep one, and any branch can read what Terraform's state holds.
- **`return_to` and `log_out_to` can be by type of environment**, which widens DD-38 to a list in an entry of a map. The keys, the check
  that every environment has a value, and `rdk explain` are the same. The generated README has them with the pool.
- **`log_out_to` is required.** Cognito's page for adding a passkey reuses a browser's login, so each app has to log out of the page
  after every login. rdk cannot make an app do it, but it makes sure that each one can.
- **The pool is made with the Cloud Control API**, by the AWS provider's general resource. The provider's own has no fields for passkeys
  that count as MFA, or for the issuer, and two resources would undo each other. Session tracking is made in the same way. The provider's default tags
  do not reach such a resource, so the module adds them.
- **One name is the pool's and the login address's**, `<project>-<env>-<name>`. It has 63 characters at most, and Cognito refuses
  `aws`, `amazon` and `cognito` anywhere in it. `rdk apply` checks both and says which part to change. Two accounts cannot
  have one address in a Region, so the check for equal names goes over accounts.
- **A pool can also have a login address of its own**, from a `dns-zone` (DD-55, 2026-12-30). Then the passkeys belong to that name, and the published
  addresses use it. Cognito's address stays beside it, and so does the issuer. The limits above still hold for Cognito's address.
- **The pipeline stops a plan that takes away a protected pool or its login address**, before anything changes (`check-deletions.sh`).
  AWS protects the pool alone, and Terraform would first delete the apps and the address. A new name for the pool
  keeps the pool and replaces the address, so it is stopped too. A new name for the project is already refused by
  `rdk apply` (DD-27). The way round is to turn protection off, in a deployment of its own.
- **A new name for an environment is not stopped.** Its state is kept under its name, so the new environment starts empty, with a
  new pool. The old one stays, with its people and passkeys, and nothing manages it. The check has nothing to stop, as the plan only creates. It
  does stop the plan if somebody moves the state to the new name.
- **That check covers any user pool**, also one of a module of the user's. If the plan does not say whether a pool is protected, it
  counts as protected. A login address whose pool is not in the plan is not judged.
- **At most 20 apps for a pool**, as each needs a look for its login pages, and Cognito has 20 for a pool.
- **A second pool of the same name stops the deployment**, with its ID and what to do. A deployment that fails halfway can leave one. The check is on the
  login address, so our own pool is there by then, and the next deployment uses it.
- **A plan warns** when a pool is deleted or replaced, when it loses its protection, and when a login address goes, as every passkey
  goes with that.
- **`rdk apply` warns when a module's `permissions` name `cognito-idp`** (`permission-cognito-secret`). Such a module can make a client with a
  secret, which any branch could then read.

- **The deploy roles hold a pool by its two tags alone**, as its ARN has only an id. Both roles read the settings of a pool that shows
  both tags, and one that shows none is refused, as an app's settings can hold a secret. The apply role makes a pool only with both tags in
  the request. It may do nothing with users, and neither role may read the secret of another service that logs people in.
- **`RolesVersion` is 9**, so an administrator has to bootstrap again. Both roles may use the Cloud Control API on everything, the plan role only
  to read, as AWS has no narrower choice. It uses the permissions of the role that asks, so it should add nothing.
- **A project's own Terraform cannot read another rdk project's pool.** If it names `cognito-idp`, both roles get that service's reads, and the
  tags refuse what is another project's, as for every service (DD-34). A pool with no tags can still be read.

**Not chosen.** Settings for the password, MFA or the token's time, as each would be a way to weaken a login. The provider's own resource for the pool,
until it has the fields.

**Residual risk / still open.**

- **A live test passed on 30 December 2026**, in two environments, with copies of the deploy roles. It showed that Cloud Control uses the
  role's own permissions, that the tags of a new pool count while it is made, and that the list of calls is complete. The pipeline
  in GitHub was not part of it.
- **A type of resource from outside AWS can have a role of its own.** If an administrator activated one in the account, the apply role can use it
  through Cloud Control.
- **`rdk apply` says nothing of a new name for the pool**, as it does not know the old one. The pull request's plan fails. For a new
  name for an environment, nothing speaks of the pool that is left behind. The new environment only needs a bootstrap of its own, as any does.
- **Terraform does not see what somebody changes in the pool by hand.** Its general resource compares the definition with the last
  one that it sent, and not with AWS. The apps, scopes and address are compared.
- **One person can be logged in at most 20 times at once**, over all of the pool's apps. AWS wants a number once sessions are tracked, and
  this is its own default.
- **An app that does not log out of the page** leaves the way in that is described above.

---

## DD-43 — Addresses that projects publish for each other

**Decision (the user's, 2026-12-29).** A project can publish the addresses of its entry points, and any rdk project in the same AWS
account can read those of its environment with the same name. `kind: published-addresses` and `kind: external-addresses` do it,
through SSM Parameter Store. The whole design is in `superpowers/specs/2026-12-29-published-addresses-design.md`.

**Why.** Two repositories that use each other otherwise copy URLs and ARNs by hand, which puts account numbers in definitions and
goes wrong when something is replaced. To read the other's Terraform state instead would show all that is in it.

- **Only addresses can be published.** Each kind says which values a definition of it has for others (`kind.AddressSource`), from what the
  definition says, as one with more in it can have more to publish. The names are apart from the names of the module's outputs, as
  they are a contract. An API has `url` and `arn`, and so has a queue (DD-44). A user pool has `issuer`, `login-url` and `<client>-client-id` for each client, and neither its own ID
  or ARN, which are for managing it, nor its scopes. (Since DD-63 it also has `<login>-test-login` for a test login that other projects may use, with the pool's ID in it.) For a module of the user's, the publishing definition names the outputs, as rdk cannot see what they
  hold. A bucket, a table, a function and a model are refused: they are not entry points for others.
- **One definition holds many addresses**, or a project would have a file for each. Its own name is not part of the address, so an
  address can move to another file. For that, one module call, `rdk_published_addresses`, has what every definition publishes, by
  address and value. It is the only kind without a call for each definition: a move would then be a delete and a create of one parameter, in no order,
  which fails or loses it. Each entry has its definition's name too, for errors and the plan's summary only. No two definitions publish the same one, and no two read the same project.
- **Two kinds and not one**, as they share no field but the name and description.
- **The naming policy decides where they are.** The default is `/published/<env>/<project>/<address>/<value>`. The environment comes
  first, in a path that holds nothing else, because whoever may look in a path sees all that is below it. The policy gives three
  answers: the environment's path (what its projects may read), the project's part (what it may write) and each name. rdk checks them:
  a name is inside its project's path, no environment's path holds another's or the project's own parameters, and another project gets another path. The answers
  cannot depend on the account or region, which rdk does not pass.
- **The reader asks its own policy for the other project's names**, so both need the same one. If they differ, the address looks as if
  it is missing, and the warning has the name that was looked for.
- **No project can be called `published`**, as its own parameters would be where every project reads.
- **What is missing is a warning, and an empty value.** So two projects can be deployed in any order, and removed too. The lookup is
  one of a path, as Terraform stops if it asks for one parameter that is not there. A `check` block names each one
  missing, and a test runs the pipeline's own scripts to see that this reaches the job's log.
- **What is there and cannot be an address stops the deployment:** another type than `String`, or over 512 characters. The message names
  the parameter, and never has its value. The publisher refuses an empty value too, and one of over 512.
- **Both deploy roles may read the environment's path**, one parameter or a whole path at a time, and every other value stays refused, as in
  DD-34. The old values of a published one are refused too. The denial names the path, as an Allow cannot undo one, so it is also in the denial for a
  path that a definition opens. The apply role may write only in the project's own part, and only what has the project's tags, which AWS counts for a
  new parameter as well. Both may list the names and descriptions of all parameters, as Terraform asks for that and AWS cannot narrow it.
  `RolesVersion` is 10.
- **What both roles have for this is in an inline policy of each**, and not in the policy that they share. There it took about half of the
  1,403 characters that were left for what `permissions` add, at the longest names, and projects that fit before would have been refused.
  Now the shared policy is 20 characters shorter than it was. Only a project that opens a path of parameters gets a longer
  one, by one ARN. The two paths may have at most 64 characters, as each is in those policies several times.
- **A repository's `roles.yaml` has no explanations**, as it was about 300 bytes from the 51,200 that CloudFormation takes in the call (until DD-68). They are
  in rdk's own copy, and its first line says where. Who asks for each permission, and why, is still in the template and in
  `permissions.json`, as a person reads that before approving. A test compares the two by what they say.
- **The values are shown in plans.** They are not secret, and a changed address should be seen in a review.
- **A connection gives the addresses only.** Leave to call something is for R16. The size of an address is not known before the deployment,
  so rdk warns if a function's variables may be too large, and does not refuse.

**Not chosen.** Reading the other project's Terraform state, which has far more in it than addresses. An approval for each reader, which would
be work for something that is not secret. `/<project>/<env>/`, where the project's own parameters are: a reader would see those too. One parameter
with all the addresses as JSON, which a repository without rdk could not write a part of. An error for a missing address, which would make
the order of deployments matter, and two projects that use each other could never start. A choice of environment for the reader, which
would let `dev` call `prod`.

**Residual risk / still open.**

- **A false address.** An administrator, or a project with permissions that someone approved, could write one in another project's path.
- **A module's output may hold something that is no address.** The review of the pull request is the only check.
- **A reader has an old address until it is deployed again.**
- **One account only.** Projects in two accounts cannot read each other's.

---

## DD-44 — Work that waits in a queue

**Decision (the user's, 2026-12-29).** `kind: queue` is an SQS queue that gives its messages to a function, one at a time. A message
that keeps failing is set aside alone. The design is `docs/superpowers/specs/2026-12-29-queue-design.md`.

- **The queue names the function**, as an API does. (Since DD-71 it connects to it.) One function can serve several queues, but not a queue and an API. How a kind
  calls a function is now in one place for both kinds (`kind.FunctionCaller`).
- **The numbers for trying again are in a policy** (`policy/queue`), and a queue names a set of waits. A policy always applies: the default
  one waits 1, 5, 15 and 60 minutes. The list also sets the number of tries.
- **rdk's code sets the wait after each failure**, as SQS has only one wait for a queue. After a crash or a timeout it cannot, so the
  message comes back after 6 times the function's timeout.
- **One message in a call by default.** Only then can a crash not affect another message.
- **The method for a new queue returns an error**, so no message is lost before it is written.
- **The log never has what is in a message.** The user's own errors and panics are logged as they are, and the seeded file warns of that.
- **`limits` count for each message** (DD-37), with values from the message. They are as true as whoever sent it.
- **The access for the wait is not in the credentials of a method with limits.** rdk's code uses it apart from those.
- **Senders outside the project are named**, as rules and roles. The queue's policy lets in only those, but a role with broad rights gets in anyway (below).
- **`rdk:deletable` is the protection**, as SQS has none. The apply role can delete a queue only with that tag, which
  `deletion_protection: false` adds. The set-aside queue has the same tag.
- **The pull request's plan warns** when a queue is deleted or replaced, or loses its protection.
- **A project can publish a queue's `url` and `arn`** (DD-43). A rule of EventBridge's needs the ARN.
- **`RolesVersion` is 11.** The apply role may make, change and tag the project's queues, and the triggers of its own functions only. It may not send,
  receive, move or purge messages. The boundary lets functions use the environment's own queues only. The apply role's inline policies are now at 9,626 of
  AWS's 10,240 characters at the longest names, so the next kind has little room there. (Since DD-22's managed policy they are at 7,224.) A
  repository's own `access` has 3,341 characters left in the boundary, where it had 3,727. What both roles may read is at 5,136 of 6,144.
- **Both roles may look for a trigger that is gone** (`ReadGoneMappings`). Terraform does that after it deletes one, and AWS checks it on `*`. Without
  this, no queue with a function could be deleted, and every later plan failed. The live test showed it. One that has another project's or
  environment's tags is refused.

**Not chosen.** Retry numbers in the queue's own definition. SQS's single wait for all tries. A queue that takes `input` from the function's definition,
as two queues of one function have different messages. A check that stops the plan, as for user pools: it is in the backlog.

**Residual risk / still open.**

- **The live test passed on 2026-12-29**, and the design has what it showed. Not tested: the real 14 days, the default waits, and the limit on
  how many run at once under load.
- **AWS cannot limit what a queue's policy says.** Merged Terraform could open a queue to someone else, and the review guards against it.
- **A module of the user's that may delete any queue of the project** can do so without the tag. The bootstrap's README says so.
- **A role with broad rights to SQS can send** without being named, such as an administrator's.
- **If a protected queue's definition is removed**, the deployment fails, and has already disconnected the function.

## DD-45 — Tests of what was deployed

**Decision (the user's, 2026-12-29).** `kind: deploy-tests` is tests in Go that the pipeline runs against each environment after it has
deployed it. Production waits for those of the environments before it. The design is
`docs/superpowers/specs/2026-12-29-deploy-tests-design.md`.

**Why.** Every check before a deployment looks at code. A wrong permission, route or setting shows only in AWS, and until now the first to
see it was a user in production. The hook `post-apply` is no place for such tests: it has the deploy role, which may not
call an API (DD-34).

- **A definition names what the tests may call, by a connection** (DD-6), as a function does. So the role gets the same policy, denials
  included, and the graph shows it. `rdk apply` refuses any other target than an `http-api`, and a definition without a
  connection.
- **The code is split as a function's is** (DD-3). What sends, signs and tries again is in `rdk-managed/deploytest/`, and one method for each
  named call in `rdk-managed/deploy-tests/<name>/`. The tests are the user's, in `deploy-tests/<name>/`, one file for each call, so a call
  that is added gets working tests even if the user has changed all others.
- **The tests that rdk writes ask little:** a signed request gets an answer that is no failure, and an unsigned one is refused (for an open call
  the unsigned one gets the answer, since DD-56). A 501 passes, as
  the call may not be written yet. For a call that can change something the first is written but skipped, as only the user knows
  what is safe to send. rdk goes by the method: `GET` and `HEAD` change nothing.
- **A test can ask for the environment's name and type** (the user's), so that one that writes can keep out of production.
- **The role trusts one job:** this repository by its name and ids, on `main`, in the GitHub environment `rdk-tests-<environment>`. The
  apply role trusts `<environment>`, so neither job can use the other's role. An environment's name has at most 8 characters, so none can be
  `rdk-tests-` and something. The token says the environment and not the branch in its subject, and GitHub makes an environment that is not
  there for any branch, so the role asks for the branch too.
- **The repository comes from the deployment's JSON** (DD-19), in the variables file that has the account already, and from no definition.
- **The deploy job passes on one output of Terraform's,** the roles and the addresses, as an artifact. So the tests' job reads no state. The
  deploy job's own permissions are the same as before.
- **The script gets the credentials itself,** as each definition has a role of its own and they share a job. AWS can take a while to know a new role or
  policy, so both the role and a signed request that AWS itself refuses are tried again for up to two minutes. A
  refusal by the user's code is an answer, and is not.
- **Nothing tested is a failure:** a missing address, no tests, or every test skipped. Only in production may all be skipped.
- **The output of the tests cannot give GitHub commands,** as an API's answer can be in it.
- **`RolesVersion` stays as it is.** The apply role may already make such a role, and the boundary already lets one call the project's APIs.
- **The live test passed on 2026-12-29**, and the design has what it showed. Not tested: that GitHub's token gets the role, and a whole run of
  the pipeline.

**Not chosen.** Tests in the hook `post-apply`, for the reason above. A Lambda function that tests from inside AWS, which is one more
thing to deploy and shows less. A rollback when tests fail: Terraform has none, and to go back is a deployment of its own.

**Residual risk / still open.**

- **Production is tested after it has changed.** The tests say that something is wrong, and do not prevent it.
- **The boundary lets the role call any HTTP API of the account and region** (DD-39). Its own policy names the API and the calls.
- **The tests are the project's own code** and run with `go test`, so merged code can use the role for all that it may do.
- **If the repository is renamed or moved,** the tests' roles change with the next deployment, like the rest, once bootstrap has changed the deploy
  roles.
- A login for tests came with DD-49. Calls to another repository's API, and types for the answers are left for later.

---

## DD-46 — Login tokens on the HTTP API

**Decision (the user's, 2026-12-30).** A call of an `http-api` can ask for a login token of the project's own user pool, with one named
scope. The design is `docs/superpowers/specs/2026-12-30-login-tokens-design.md`.

- **The document says it**, as it does for roles: a security scheme with `x-rdk-auth: token` and `x-rdk-user-pool`, and the scope in
  OpenAPI's own `security`. The issuer, the apps' IDs and the full name of the scope come from the pool's module.
- **Always one scope.** Without one, AWS lets in an ID token, which is for the app and not for an API. With two, AWS lets in a token that
  has either, where OpenAPI means both.
- **What could never work is refused** by `rdk apply`: a pool or a scope that is not there, and a scope that no app may ask for.
- **A function has one kind of caller**, a role or a login. So what says who called has one type in each function, and a mistake between the
  two does not compile. One API can have both kinds of call.
- **The function checks the token's claims again**: an access token, with the call's scope, an issuer and a `sub`. A route that lost its
  check then answers 403. The Go code that makes the Terraform and the module each refuse half a check, too.
- **The identity is `iss` and `sub` together.** The method gets no user name and no email address. `LoggedInAt` comes from `auth_time`, and is
  empty if the token has none that can be read, so that code which asks for a recent login fails closed.
- **A connection cannot name such a call**, and denies nothing about it: no role gets in there, whatever its policy says. That goes for
  `deploy-tests` (DD-45) too, so the pipeline could not test these calls until DD-49 gave it a login for tests.
- **The log gains `sub` and `client`.** Both are IDs that mean nothing outside the pool. It never has a token or the reason for a refusal.
- **Routes change before the authorizer goes** (`create_before_destroy`), as AWS refuses to delete one in use.
- **The deploy role may make routes with `JWT`** without anyone's approval. AWS shows IAM neither the scope nor the issuer of a route, so
  this holds rdk's own APIs by their module, and leaves a project's own Terraform to its author, as DD-39 decided. `RolesVersion` is 12. The apply
  role's inline policies are at 7,232 of 10,240 characters.

**Not chosen.** More than one pool for an API, or more than one scope for a call: nobody needs them yet. Tokens and roles for one function, which would
make every method ask which it has. A Lambda authorizer of rdk's own, which would be one more thing to pay for and to get wrong. A check only in the
function, as anyone could then make it run.

**Residual risk / still open.**

- **The live test in AWS passed** on 2026-12-30, and the design lists what it showed. For about 15 seconds after a call changes between roles and
  logins, AWS answers some requests by the old check and some by the new.
- **A token works until it expires**, up to 15 minutes after a logout or after an administrator takes the person out.
- **Terraform of a project's own can make a route for tokens without a scope**, or for an issuer of its choosing, and no administrator is asked.
- **A new name for a scope locks people out** until the apps ask for the new one.
- **The log says which person made which call.** Whoever may read the log can follow one person by ID.
- Tokens of another repository's pool or of another provider, tokens for scripts and assistants, and a test login are left for later. (The test login came with DD-49.)

---

## DD-47 — Alarms, and where they go

**Changed by DD-58:** rdk makes no topic any more, and each environment names its own. What is said below of `rdk-alarms`, its stack, who may read it and a missing one
is how it was.

**Decision (the user's, 2026-12-30).** rdk makes alarms for every queue with a function, function and API by itself, and `kind: alarms` adds others. All go
to one SNS topic for each environment: `alarm_topic` in the deployment file, or else `rdk-alarms`, which `bootstrap.sh` makes in each account and region where an
environment uses it. The design is `docs/superpowers/specs/2026-12-29-alarm-design.md`.

The alarms:

- **Each alarm is in the module of what it is about**, so it comes and goes with that. A later kind adds its own in the same way
  (`kind.Alarmer`). A module of the user's gets none.
- **An alarm cannot be left out, but its limit can be raised**, by name, with `alarm_policy` (DD-29). `policy/alarms` can stop the messages by type of
  environment, and the alarms stay.
- **`rdk apply` refuses an `oldest_minutes` that an ordinary message would reach.** AWS counts a message's age until its third try, so the limit is held against
  two waits and three runs. With the defaults, a queue's function can have a timeout of 179 seconds.
- **A queue's alarms are over after five good minutes**, as looking at the set-aside queue hides its messages for a moment.
- **With no numbers from AWS, nothing is wrong**, but for set-aside messages. SQS gives none for a queue that nothing touches, and the messages are still
  there, so that alarm stays as it is.
- **An error that the code returns behind an API or a queue does not count as the function's.** The API's alarm and the queue's report it, and a message that
  works on a later try sends nothing.
- **An alarm of the user's own counts lines of one function's log, or takes a number from them.** Its limits are in the definition, by type of environment, which
  widens DD-38: such a limit means something for that alarm only.
- **An alarm sends names and numbers only**, never a line of the log.

The topic (superseded by DD-58, but for the last three points):

- **It has a stack of its own**, `rdk-alarms`, as every project in the account shares it. An account that sends its alarms elsewhere
  has no such stack.
- **CloudWatch may publish to it, for alarms of the same account only**, and nothing may without TLS.
- **It stays when its stack is deleted**, and so do its subscribers. `bootstrap.sh` then imports it into a new stack.
- **rdk never knows who gets the alarms.** An administrator subscribes by hand, so that no address is in a repository. The commands
  confirm with `--authenticate-on-unsubscribe true`, as otherwise anyone who is forwarded an alarm can end the subscription.
- **The pipeline checks it.** (Since DD-58 a missing one is a warning too.) If rdk's own is missing, an apply stops and a plan warns, as for other parts of the bootstrap. No
  confirmed subscriber is a warning. A topic of the user's own that the job cannot read is a notice, as its owner decides who reads it.
- **Each module knows only the topic that it is given**, so an alarm can name another later.

The deploy roles:

- **The apply role may make, change, tag and delete the alarms** whose names begin with `<project>-<environment>-`. To change or delete one
  it also needs both tags, but see below. An alarm's actions may only be SNS topics, so no alarm can stop a server or run a function.
- **Both roles may read** those alarms, their tags, and the attributes of `rdk-alarms` (since DD-58, of the topic that the environment names). This is not in the shared policy for reading:
  that is measured with the longest names, and a repository that is near the limit today would have been refused.
- **`RolesVersion` is 13.** (12 is DD-46.) At the longest names the inline policies are at 7,399 of
  10,240 characters, `DeployPolicy` at 3,431 of 6,144, and the plan role's at 1,572. The policy for reading and the boundary are as
  they were. `roles.yaml` is at 34,347 of 51,200 bytes, without a repository's own statements.

**Not chosen.**

- All alarms in `kind: alarms`: a project would have to know which it needs. An alarm for a queue that nothing handles, as its messages are meant to wait.
- An email address in a definition or the deployment file, or as a parameter of the stack: many have a place of their own for alarms, and the address would be in the
  repository.
- The topic in the stack `rdk-account`, which every account has, also one whose alarms go elsewhere. A topic for each project, as someone would have to subscribe to each.
- Reading alarms on `*`: if AWS needs it, the live test fails and says so, but nothing would show that it was never needed.

**Residual risk / still open.**

- **An alarm on a log can stay on after its hour or day**, while the function logs nothing at all (measured). AWS then keeps to the last number that it has.
- **Not tested in AWS:** a window of a day, a topic in another account, and a set-aside queue that SQS gives no more numbers for. The design says what the live test showed.
- **An alarm that stays on sends nothing new.**
- **The tests after a deployment (DD-45) set off the API's alarm** where a call is not written yet: they let a 501 pass, and AWS counts it with the 500s.
- **rdk cannot check that the code logs the line of an alarm.** A message that is spelled differently is an alarm that never goes off.
- **AWS allows 100 metric filters for a log group**, which rdk does not count.
- **An alarm with a fitting name and no tags can be changed.** AWS does not show the tags of an alarm that is being made, so the role may write
  one whose tags AWS does not show. It cannot delete it.
- **An alarm can go to any SNS topic**, also in another account, if that topic lets it. Merged Terraform decides that, and the review guards it.
- **Any project in the account can send alarms to `rdk-alarms`**, as they share it. (Gone with DD-58.)
- **A subscriber can be gone later.** The check runs only when the pipeline does.

---

## DD-48 — Every API publishes its document, and calls to another project's API

**Decision (the user's, 2026-12-30).** Every `http-api` answers `GET /openapi.json` with its own document, and anyone can read it. A project
calls an API of another project with `kind: external-api`, for which `rdk fetch` keeps a copy of that document. The design is
`docs/superpowers/specs/2026-12-30-external-apis-design.md`.

The document that every API publishes:

- **Anyone can read it.** Whoever writes a client may have no access to AWS at all. So the route has no check, which was the one exception to
  DD-39's rule until DD-56. Nothing in a definition can turn it on, off or into another.
- **It has nothing of rdk's in it.** Every `x-` key goes, so it names no function and no user pool. A key that is a name of the user's, such
  as a header in `properties`, stays. So do descriptions and examples, and the README says to put no secrets there.
- **It is OpenAPI that other tools know.** The security schemes are in OpenAPI's own words, whichever way the document wrote them, and a call that
  takes any method is written once for each, with an `operationId` for each. A name that is there twice after that is refused. AWS's
  `{path+}` stays, as OpenAPI has no form for it. OpenAPI 3.0 allows a scope only for OAuth and OpenID Connect, which need addresses that rdk does
  not know, so there a login token's scope is in the call's description.
- **One function makes it** (`internal/openapi/publish.go`), for the API and for the file `rdk-managed/openapi/<api>.json`, so the two have the
  same bytes. rdk reads it back before it is used.
- **rdk's code answers it before it looks at anything else:** in the function that has the document's first call, before the check of a
  caller, `limits` and any method of the user's. So there is no new function, and it asks AWS for nothing.
- **It has a throttle of its own**, 1 a second and 10 at one moment, as anyone could use up the API's otherwise. In AWS, a flood of the document
  got 429 by that limit, while signed calls to another route were all answered.
- **The deploy role may make open routes, and AWS cannot limit that to a path.** IAM is shown a route's type of check and not its path. So what
  keeps every other route closed is `rdk apply`, which refuses a call without a check, the Go code that makes the Terraform, and the module,
  which has the one open route as a resource of its own and stops the plan for any other. (Since DD-56 the document can open a call by name, and
  the three refuse any that it does not.) For Terraform of a project's own there is only
  the review of the pull request, where DD-39 had an administrator's approval. `CUSTOM` is still refused. `RolesVersion` is 16, and the apply
  role's inline policies are at 7,406 of 10,240 characters.
- **A connection can fix the value of a variable** (`where: { type: email }`). The call is then two routes in the search that finds what to
  deny: one with the text, which is asked for, and one with any value, which is not. Every call that is named must have the variable, as one
  without it would look limited and not be. A value is one part of a path, with only characters that mean themselves in a policy and in
  an address.

Calls to another project's API:

- **`rdk fetch` is the one command that uses the network for a definition,** and `rdk apply` still never does (DD-1). A kind says through an
  interface (`kind.Fetcher`) which files it wants, how one is checked and written, and what differs between two. So a later kind needs no new command.
- **The copies are in `rdk-fetched/`,** as `rdk apply` makes `rdk-managed/` anew each time. Only `rdk fetch` writes or deletes there. It
  writes all or nothing. The same content always gives the same bytes.
- **The document is a stranger's text.** It is read by the reader that checks the project's own documents. Nothing in it names a file. What of it reaches
  Go, Terraform or a message is quoted there, and the README has none of it.
- **The API's owner decides with `security`.** Only a call that takes a signed request can be named, and by one scheme. Each other sort is refused with its own reason.
- **With a document for each type of environment, a policy still fits all of them:** a call that is named has to be the same in each, and
  every other call in any of them counts for the denials.
- **An address that is not published fails the plan.** For `external-addresses` it is a warning (DD-43), as those services depend on each
  other. A client does not work without its server. The checks are on the module's outputs, as it makes nothing.
- **What is published has to be one HTTP API of this account and Region.** The ARN goes into policies, so a `*` in it would be leave for more. The URL's
  id has to be the ARN's if the address is AWS's own. The id is never worked out from the URL.
- **What counts as a change is decided in one place** (`internal/openapi/apidiff`), by content and not by an ETag or a version. The check of
  a pull request runs it, and so do the tests after a deployment, for which rdk copies that very file into the project.
- **Somebody else's server fails nothing.** If a document cannot be read, the check warns.
- **The check has no login, and no permission that the job did not have.** It runs only for a pull request, so that a deployment of what is
  merged does not wait for another project.

**Not chosen.** A signed request for the document, which leaves out who has no access to AWS. A function for it, which would be one more thing to
deploy in each project. The path in a setting, as others could not know where to look. A permission that each project asks for, as
every API has the route.

**Residual risk / still open.**

- **Not tested in AWS:** a deployment through GitHub Actions. The design says what the live test showed.
- **A project's own Terraform can open a route** without an administrator's approval.
- **Anyone who finds an API's address can see which calls it has**, though not make them.
- **A flood of requests for the document can use up the function's concurrency** only as far as its throttle lets it, which AWS does not
  count exactly.
- **Any project in the account can give itself a call** to an API that takes signed requests. Only that project's own pull request shows it.
- **A call that the API adds after the copy was made** may fit a path that is allowed, and is not denied until the next `rdk fetch` and
  deployment. The checks warn about it.
- **A private repository's document is not checked in the pipeline.** The tests after a deployment compare the live one.
- **A pull request can name any `https` address,** which the check then asks for. That job has no secrets, and runs the pull request's own code anyway.
- A ready-made client, typed answers, calls with a login token, projects in other accounts, a list of allowed callers that the API's owner
  keeps, and different `where` values in one connection are left for later.

---

## DD-49 — A login for tests

**Decision (the user's, 2026-12-30).** The tests after a deployment (DD-45) can call an API with a login token. The token is an app's own, by Cognito's
client credentials, and not a made-up person's. Test logins are off in production, and a policy can turn them on. The design is
`docs/superpowers/specs/2026-12-30-test-login-design.md`.

- **`test_logins` in a `user-pool`** are apps that no person can log in to. They are apart from `clients`, in the definition and in the module's outputs, and
  are never published. (Since DD-63 one with `used_by_projects` is, for the tests of those projects.)
- **`allow_test_logins` is on in the default policy, and off for `prod`.** Only a policy can say it, so nobody turns it on in production by writing it in a
  definition. Where it is off the app does not exist, so there is nothing to steal.
- **No secret that works is kept.** Cognito makes a first one, and it is in Terraform's state. So straight after an apply, also a failed one, the pipeline
  gives the app another that nobody sees, and deletes the first. A run of the tests makes one, gets a token and deletes it. A failure to replace the first fails
  the deployment.
- **Only `deploy-tests` can connect to a test login** (`test_login`), and since DD-63 `browser-tests`. They can then name calls that take a login, which `rdk apply` refuses without a test login
  that has the scope. A function still cannot name one.
- **An API takes its pool's test logins without being told**, with the same check of the scope. The function sees the same `Login`.
- **A scope that only a test login may ask for is refused**, as before (`api-scope-no-client`): where test logins are off, nobody could make the call.
- **The tests' code signs its requests to Cognito itself**, so a project needs no more Go modules.
- **`ListUserPoolClientSecrets` is no longer denied to the deploy roles.** It gives IDs and dates, and no value. The plan role is still not allowed it.
- **`RolesVersion` is 15.** The apply role and the boundary may add, list and delete the secrets of apps in the project's own pools. AWS cannot limit that to one app,
  and it gives nobody a person's login, as an app that was made without a secret can get none.

**Not chosen.** A person made up for tests: the role that logs them in could take over anyone's login. Secrets Manager: a secret that works would always exist. A new app for
each run: its ID changes, and the API's check with it.

**Residual risk / still open.**

- **The live test in AWS passed** on 2026-12-30, and the design lists what it showed. Not tested: a whole run of the pipeline in GitHub.
- **For some seconds after the first deployment** a secret that works is in Terraform's state, and for up to 15 minutes if tests log in just then (DD-82). If somebody uses it then, it works for up to about two minutes after
  it is replaced, as Cognito keeps what it knows of an app for that long.
- **A run soon after another takes up to two minutes longer**, for the same reason.
- **A test login counts as a recent login**, as its token says that the login was when it was made.
- **A token works for up to 15 minutes** and cannot be cancelled. It can do what its scopes allow to an app that is nobody's.
- **Merged code can use the test login** for all that its scopes allow, as the tests are the project's own code.
- Tests in a repository without the pool can log in since DD-63 if they are `browser-tests`. `deploy-tests` still cannot.

## DD-50 — What an OpenAPI document has to say

**Decision (the user's, 2026-12-30).** The code check `openapi` (DD-39) also finds what a document leaves out, and what it finds are
errors. Use of rdk showed that the first rules let too much through: a reply that did not say what is in it, a field with no type, and a text
of any length in a request. The one thing that they said of a call without a summary was a warning, which nobody saw. DD-53 has more
rules, of the same day. What it changed is marked here.

- **What a reader needs:** a summary or description of each call, and a description of its body and its parameters. What is in each reply 200,
  201 or 202, a type for each field, and what is in an array. A reply for a refused request, which can be `4XX` or `default`. Tags that are
  defined.
- **The size of a request:** each text has a longest length, each array a largest number of items, and each integer a least and a greatest
  value. rdk's generated code keeps to these (DD-39), so they are real limits and not only words. Replies need none, as the project
  makes them itself. A text with a `format` needs a length too: vacuum's rule asks for it, and some formats have no end.
- **Four rules are rdk's own**, named `rdk-`, where vacuum has none or its own is wrong for this. vacuum's rule for a refused request does not know
  `4XX` or `default`. Its rule for integers is also for replies, and for an integer with an `enum`.
- **A warning is counted in the check's last line**, which is all that is shown of a check that passes beside others. No rule of rdk's
  warns now (DD-53). vacuum itself adds a warning for a schema that contains itself, and a project's own rules can warn.
- **Each rule has a document that breaks it in a test**, with the real vacuum, and a rule without one fails the test. That showed two
  rules that could find nothing, which are gone: `duplicate-paths`, as a file with one path twice is not read at all, and
  `oas3-no-$ref-siblings`, which is empty in this vacuum. `rdk apply` refuses both mistakes.
- **A project's own `.vacuum.yaml` replaces all the rules**, as for every check (DD-32). To accept one finding, `x-lint-ignore` is there.
- **Only the project's own documents are checked.** One that rdk publishes is made from a document that was checked, and is corrected there. A copy of
  another project's document is that project's to correct.

**Not chosen, and superseded by DD-53,** which chose nearly all of this. Rules about examples, contact, licence, servers and descriptions of every component, which ask for much text and find no
mistakes. Rules about names, as `camelCase` is taste, and vacuum's rule for paths refuses `/threads:modify`. The other rules of vacuum's
set for OWASP, which ask for replies such as 429 and 500 in each call, and a pattern for each text. All of them as warnings, which do not change
what anybody does.

**Residual risk / still open.**

- **An integer without limits is not found in the body of a request that contains itself**, as vacuum does not follow it there. Texts and arrays are.
- **vacuum's two rules for the size of a text and an array do not look into an `allOf`** if the schema around it repeats the `type`. Then they
  ask for a limit that is there. To put it right, leave out the `type` that is repeated. rdk's own rules take the limit from the `allOf`.
- **vacuum's rules do not look into `x-amazon-apigateway-any-method`.** rdk's own do, and so does `rdk apply`, for mistakes.
- **A document that passed can fail** after an upgrade of rdk. The release's notes say so.

---

## DD-51 — A limit by what the path names

**Decision (the user's, 2026-12-30).** A value of a function's `limits` (DD-37) can come from a variable of the path, `account: { from: path.acct }`,
for calls that AWS roles sign. A limit can also have no values. The design is a section of
`docs/superpowers/specs/2026-12-29-limited-credentials-design.md`.

**Why.** jmail-core's `ingest` adds mail to any account for a trusted role, so who calls does not say which account a call is for. The path does.
Without this, a bug there could reach every account.

- **It guards against mistakes in the function's code, and not against a caller who names another account.** Whoever may make the call may name any.
  The documentation says so wherever it says how to use it.
- **Never for login tokens.** A person can type any path, so the limit would look like a check of who they are and be none. `rdk apply` refuses it,
  and so does the function for any request without a role's signature or with a token.
- **Only where an `http-api` of the project calls the function,** as rdk then knows the paths and who signs. Terraform of a project's own could put
  anything before it.
- **One whole segment, by the route.** `{acct+}` can hold several, and has the same name in the event, so the function looks at the route.
- **A call without the variable fails only if its code asks for that limit,** with an error that is a 500. It is a fault of the code and not of the
  caller. One function can so have calls with an account and calls without.
- **A limit without values is for a call that comes before the account is known,** such as whose an address is. It can be no wider than the
  connections, and may be as wide.
- **`RolesVersion` stays.** Until a definition uses this, only the code of functions that have `limits` changes, and does the same.

**Not chosen.** Limits for each call of a function: the code asks for a limit by its name already, and an error for a wrong one is enough. An
error at `rdk apply` for a function with calls that lack the variable, as that is the case this is for. A path in the `partition` of `from: rows`, which says
whose rows they are.

**Residual risk / still open.**

- **The account in the path can be wrong,** and nothing here notices.
- **Code that asks for the limit in a call without the variable** is found when it runs, and not by the compiler.

---

## DD-53 — Every rule for OpenAPI documents that can work

**Decision (the user's, 2026-12-30).** The code check `openapi` starts from every rule that vacuum has for OpenAPI 3, each as an error. A rule is
left out only if it cannot work with what rdk or AWS needs, and the user approves each. This amends DD-50, which chose fewer. A project accepts
one finding with `x-lint-ignore` and a reason.

- **Left out of vacuum's `oas` set, as approved:**
  - `path-params` does not know API Gateway's `{path+}`. `rdk apply` checks the same.
  - `oas3-unused-component` does not see what `x-amazon-apigateway-any-method` uses. `rdk-used-component` is there instead.
  - `duplicate-paths` and `oas3-no-$ref-siblings` can find nothing in this vacuum. `rdk apply` refuses both mistakes.
  - `oas2-…` are for Swagger 2, which rdk does not take.
  - `contact-properties` asks for an email address, and many repositories are public. `info-contact` still asks for a contact, and a name or a link
    is enough.
- **From the `owasp` set, what the user asked for:** a limit for each text and array in a request, a pattern for each text, objects in a request that
  take no unknown fields, and a reply 429. A `format`, an `enum` or a `const` does instead of a pattern, as each says what the text can be. Not
  `owasp-rate-limit`, as API Gateway sends no headers about a limit.
- **The replies 401 and 403 are those that AWS sends.** Live tests of rdk showed them. A call that no role signed gets a 403. So does a login token
  without the scope. A missing, old or changed token gets a 401. So each call with `security` has a 403, and one with a login token has a 401 too. vacuum's
  own rule asks for a 401 of every call, which would be false for calls that a role signs. An open call needs neither (DD-56).
- **An unknown field in a request gets a 400** from rdk's code, where the document says `additionalProperties: false`. That is why the rule asks for it.
  `rdk apply` refuses it in an `allOf` of more than one, as each part would refuse the fields of the others. So `rdk-request-closed-allof`
  finds such an object in a request, and asks for one schema with all the fields.
- **Two rules are JavaScript** (three since DD-56, with `rdk-forbidden-reply`), in `config/vacuum-functions`, which vacuum runs itself. vacuum's JSONPath cannot ask whether the security of a call leads to
  a scheme with a login token, nor whether anything uses a component. They get no line numbers, so their messages name the call or the
  component. A project's own `.vacuum.yaml` can use them too.
- **rdk's own examples keep the rules**: the README, the golden projects and the good document of the test.

**Residual risk / still open.**

- **A path such as `/threads:modify` needs an `x-lint-ignore`** for `paths-kebab-case`, though rdk and AWS take it. The rule finds real mistakes in other paths.
- **`no-unnecessary-combinator` refuses an `allOf` of one schema.** OpenAPI 3.0 has no other way to put a description beside a `$ref`, and 3.1 has.
- **A 403 or 401 of AWS's own has a short body that is not in the project's format**, whatever the document says.
- **A new version of vacuum can have new rules.** They are off until somebody adds them, as the list is written out.

---

## DD-54 — A website from a bucket

**Decision (the user's, 2026-12-30).** `kind: cdn` is a CloudFront distribution that serves the files of one bucket to everyone, over HTTPS. The
design is `docs/superpowers/specs/2026-12-30-cdn-design.md`.

- **Both definitions name each other**, `bucket` in the CDN's and `served_by` in the bucket's. One wrong name then stops `rdk apply`, and shows
  nobody a bucket's files.
- **The bucket's module stays the only owner of the bucket's policy.** It lets in that one distribution. The two modules use each other's outputs,
  so the CDN gets one that does not wait for the policy.
- **CloudFront's Free plan is the default**, as a flood then costs nothing there. A policy (`policy/cdn`) can choose pay-as-you-go by type of environment,
  as AWS allows three Free plans in an account.
- **A path whose last part has a dot is a file, and any other can be the start page.** A CloudFront function applies that. CloudFront's own error pages
  would show the start page for a missing script too.
- **The headers and the cache are AWS's own policies**, with nothing to set. The Free plan takes no others.
- **`rdk:deletable` is the protection**, as for queues. The pipeline also stops the plan (`check-deletions.sh`), as Terraform would turn the CDN off before
  AWS refused to delete it.
- **`RolesVersion` is 17**, with the new managed policy `WebPolicy` (DD-22). 15 is the test login's (DD-49).

**Not chosen.** A field of the bucket alone, or of the CDN alone, that opens the bucket. S3's own websites, which have no HTTPS. A firewall on
pay-as-you-go, which costs US$6 or more a month. Logs of visitors.

**Residual risk / still open.**

- **Leaving the Free plan takes a wait of 60 seconds** in the deployment. CloudFront learned after 10 to 13 seconds that a plan had ended, and Terraform
  can't try again. If it ever takes longer, that deployment fails and the next one works.
- **AWS cannot hold origin access controls and plans to a project.** The apply role could end another project's Free plan, and that site would then
  be charged by use.
- **A fourth Free plan in an account fails in the deployment**, and rdk cannot tell before. The bucket's policy waits for the plan, so a new site
  stays closed. The CDN and its firewall exist by then, and are charged by use until the plan is changed or they are deleted. A CDN that was
  already open on pay-as-you-go stays open if its move to the Free plan is refused.
- **A CDN whose creation fails halfway needs a person**, who deletes it in the console. The other parts are made again by the next deployment.
- **The apply role can read any CloudWatch metric in the account** (`cloudwatch:GetMetricData`), as AWS asks for that before it starts a plan. They are
  numbers only.
- *(Superseded by DD-65.)* **There are no alarms.** CloudFront's numbers are in `us-east-1` only, and an environment's alarm topic is in its own Region.

---

## DD-55 — Domain names

**Decision (the user's, 2026-12-30).** `kind: dns-zone` holds a domain for each environment, and what uses it asks it for a name. The design is
`docs/superpowers/specs/2026-12-30-domain-names-design.md`. A user pool is the first that can ask, and an API the second (DD-69).

- **A name is a connection, and a domain is a value of the deployment.** The definition says `login`. The deployment file says what the zone is, in
  `dns_zones`, as a domain belongs to one copy of the project (DD-19).
- **A zone is `route53`, `by-role` or `none`** in each environment. `by-role` names two roles in the deployment file, as nobody can tell their names from an
  account number. They may be in the environment's own account, as one environment can be there while another is not.
- **`none` leaves out the DNS parts**, which is the one exception to DD-9.
- **A name always has a certificate**, in the Region that the using resource needs. The kind that uses the name makes it. The zone's module makes every record.
- **Each zone has a provider of its own.** It uses the zone's role if there is one, and only that zone's module gets it. So nothing else can be made
  with the role by mistake.
- **A session with a role is limited to this environment's names**, and the old ones that it is to delete, as one write role can serve several environments. This stops mistakes. It does not stop someone who
  changes the pipeline's code on purpose. Only separate roles do.
- **The two modules use each other's outputs without a cycle.** The proofs and the addresses are two inputs of the zone's module. The order is the certificate,
  its proof, the custom domain, and its address.
- **No name twice, and none inside another** (superseded in part by DD-66: one may be inside another). The record that proves the outer one is `_x.<name>`, and the permission for it could reach the inner one's.
- **A record that exists already is never taken over.** Terraform creates each record, and does not write over one. The pipeline looks before that, but for the
  record that proves a certificate: its name is not known in the first plan, so Terraform may refuse it only in the deployment.

**Not chosen.** One type with an optional role, as the two need different settings and different people. A certificate as a definition of its own, as nothing here
wants a name without one. Asking AWS for the zone in `rdk apply` (rule 2).

**Residual risk / still open.**

- **Tried in AWS on 30 December 2026,** and the design says what it showed. Not tested: GitHub's pipeline, a login with a passkey, and `dns-roles.sh` run again after a name has gone.
  The test cost about US$0.31.
- **Cognito needs `cloudfront:UpdateDistribution` on a distribution of AWS's own**, which nobody knows before. The role has it for every distribution, but only when Cognito asks
  (`aws:CalledVia`, measured), and never for one with another project's or environment's tags. CloudTrail showed every such call of the test's roles coming by way of
  `cognito-idp.amazonaws.com`, also in a deployment with this narrowed permission.
- **A change of a name needs `bootstrap.sh` twice**, and `dns-roles.sh` for `by-role`: before the deployment, and after it to drop the old name. The session with
  a role gets the old names from the scripts (`leaving`), so that Terraform can delete their records.
- **About 8 names of 30 characters fit in one `by-role` zone**, as AWS takes 2,048 characters for a session's policy. `rdk apply` refuses more, and two
  definitions can have one domain.
- **A definition that goes while its records exist stops the deployment**, as Terraform then has no provider for them. The README says which goes first.
- **`rdk explain` says nothing of names.**
- **Nothing checks roles of the owner's own for a `by-role` zone**, such as whether the one that reads can write.

---

## DD-56 — An API route that is open on purpose, and the user pool's details for a function

**Decision (the user's, 2026-12-30).** The OpenAPI document of an `http-api` can open single, named calls to anyone, each with a limit on
requests of its own. This amends DD-39, where no definition could. The design is `docs/superpowers/specs/2026-12-30-open-route-design.md`.

**Why.** An app needs some things before anyone can log in, such as the address of the login page. Until now that took Terraform of the
project's own, which has no check by rdk, no code from the document, no limit of its own and no place in the README.

- **Only the document says that a call is open** (the user's), with a security scheme that has `x-rdk-auth: open`. A second setting in the definition
  would be one more place to look, and the document has who may make each other call already.
- **An open call cannot come from leaving something out.** `security: []`, `{}` and no `security` are refused as before. An open scheme has to say why in
  its `description`, cannot be for the whole document, and opens no call that takes any path or any method. It has to be `type: http` and
  `scheme: none`, so that it does not look like a check.
- **Four places have to agree:** `rdk apply`, the Go code that makes the Terraform, the module and the code in the function. The module gets the open calls
  in a list of their own, and stops the plan if a route is open and not in the list, or in the list and not open. In the function the zero
  value of a call's check refuses everybody, and only the generated route can say "open".
- **Each open call has a throttle of its own on the stage.** It is the scheme's, or else `open_requests_per_second` and `open_burst` from the
  definition or a policy, or else 5 and 20. A flood of an open call so leaves the others alone, as for the API's document (DD-48).
- **An open call is in the same Terraform resource as the others,** so to open or close one changes its route in place.
- **When an open call is taken out, its route goes first and then its limit.** AWS takes no limit for a route that is not there, but it deletes a route that has one, and
  keeps the limit until Terraform's provider deletes it. A test takes the module through each change, with the real Terraform and provider and a stand-in that does what
  AWS did in the live test.
- **Routes have no `create_before_destroy`.** AWS refuses a route that differs from another only in a variable's name, so with it a new name for a variable of an open
  call failed on every try.
- **A new name for a path's variable takes the call away for some seconds,** as the function has its new code before the new route is there, and answers 404. The
  same happens to `/openapi.json` when another function takes it over.
- **The function says nothing of a caller:** the request has no `Caller`. It is still checked against the document. A function that answers open calls
  answers no others, by the rule of one kind of caller (DD-46), and cannot have `limits`, as nobody was checked.
- **A function cannot connect to an open call,** as there is no leave to give. `deploy-tests` can name one, of an API of this project. Its one test is that a request without a
  signature gets an answer. Such a call needs no permission, so tests that name only open calls have a role without a policy.
- **The README of the project lists each open call,** with the reason and the limit, so the pull request that opens one shows it there too.
- **The published document says it in OpenAPI's own words,** `security: []`, and has no open scheme.
- **`RolesVersion` stays.** The deploy role may make open routes since DD-48.

**Not chosen.** `security: []` as the way to open a call, as it is also what a mistake looks like. A list of open calls in the definition. An
administrator's approval, which AWS cannot hold to one path (DD-48). One throttle for all open calls together, which API Gateway does not have.

**Residual risk / still open.**

- **Tested in AWS on 30 December 2026,** in two environments of one account. The design has the results. Not tested: an open call through GitHub's pipeline.
- **If only the name of a variable in a path changes** (`/a/{id}` to `/a/{name}`), the first deployment can fail, as Terraform puts no order in the old route and the
  new one. The second works, as the old one is gone by then. This is so for every call, and was before. To have no order to get wrong, the module would have to know a route by its
  path without the names, which would replace the routes of every API that is deployed.
- **For a moment after a call is opened it has the API's limit** and not its own, as the stage changes after the route.
- **AWS does not count a throttle exactly,** and an open call can use up the function's concurrency as far as its throttle lets it.
- **Terraform of a project's own can still open any route,** which only a review sees.

**The user pool's details (the user's decision too, 2026-12-30).** A function can connect to a `user-pool` of its own project and name some of its apps, as in
`people: [{ apps: [web] }]`. It gets what such an app needs to log people in, as environment variables.

**Why.** An app has to know the issuer, the login address, its own ID and its scopes, which differ in each environment. Somebody would
otherwise copy them by hand. A function can now tell the app.

- **What it gets:** `PEOPLE_ISSUER` and `PEOPLE_LOGIN_URL`, and for each app `PEOPLE_WEB_CLIENT_ID` and `PEOPLE_WEB_SCOPES`.
- **It gets no permission.** None of the values is secret.
- **The scopes come from the module**, as one text with `openid` first. The app's own setting in Cognito is made from the same list, so the two cannot differ.
- **`apps` is for everything but the tests, and `test_login` for the tests alone.** Each is refused for the other, so a connection has
  exactly one. A function still cannot log in (DD-49). A module of the user's can have `apps` too.
- **An app that the pool does not have is refused**, and the hint lists those there are. An app's name has only small letters, digits and dashes, so no
  two apps give one variable, and none gives the pool's own.
- **The values count towards Lambda's limit on variables.** rdk counts the scopes exactly, with the project's name in each. For the rest it takes
  the most that Cognito allows.
- **An API can call a function that has its own pool's details.** The API needs both, and the pool needs neither, so Terraform has no cycle.

**Residual risk / still open.**

- **Tried in AWS on 30 December 2026,** in two environments of one account: the values are those that Cognito has, a login starts with them, and AWS's own
  simulation refuses the function the pool. Nobody logged in.
- **Many apps in one function may be refused though they would fit**, as an app's ID counts as 128 characters, and those that Cognito makes are 26.

---

## DD-57 — Web pages that may use a bucket or an API

**Decision (the user's, 2026-12-30).** An optional field, `cors_origins`, lists the web pages elsewhere that may use a resource from a browser, by
type of environment. rdk works out the rest of CORS. The design is `docs/superpowers/specs/2026-12-30-cors-origins-design.md`.

For both kinds:

- **It is one list, or a list for each type of environment**, which widens DD-38 to a list that is a field of its own. The keys, the check that every environment
  has a value, and `rdk explain` are the same. An empty list is a value, and means no page.
- **An entry is exactly what a browser sends.** AWS compares letter by letter, so a final slash or a `:443` would never match, and nothing would say so.
  `rdk apply` refuses it with what to write. A `*` is refused, as it would let in pages that nobody listed.
- **`http` is only for `localhost`, `127.0.0.1` and `[::1]`**, and no address of the developer's own computer may reach `prod`, with `https` either. Any
  program on somebody's computer can serve a page there. A list for `prod` is checked with the definition. A single list, or `default`, is checked where the
  environments are known, and refused only if there is one of the type `prod`.
- **What is shared is in `internal/kind/cors`:** the field, its checks, and the 2 hours that browsers remember.
- **No new `RolesVersion`.** The apply role may already do everything to the project's own buckets, and change and delete what is in its own APIs. The plan
  role may read both.

For an `s3-bucket`:

- **A page can upload and read, and not list or delete.** `POST` is not there, so a form cannot upload, and a program of the project's
  own has to start and finish an upload in parts.
- **Any request header passes the browser's check.** A page needs a signed link, and S3 refuses a request that lacks a header that was signed, or has an
  `x-amz-` one that was not.
- **S3's checksums are named one by one** among the headers that a page can read, as S3 takes no wildcard there. A new one of AWS's has to be added.
- **A bucket with no page has no CORS configuration at all**, as S3 takes none without a rule. So one environment can have one resource more than another,
  as with a test login (DD-49). It holds no data, and takes no time to make.

For an `http-api`:

- **AWS answers the browser's check, from what the document says:** the methods of the calls, `authorization`, `content-type` and each header parameter, and each
  header of a reply. No `*`, and never cookies. The module refuses a `*` too.
- **No call is opened.** The check of the caller is worked out for each call of the document first, and all its routes get the same. So the rules of DD-56 hold
  for each route, and an open call can still not be for any method.
- **A call for any method becomes a route for each method but `OPTIONS`.** An `ANY` route takes the browser's check, and AWS refuses that, as it has no login (measured).
  That breaks the exact calls beside it too. It is so wherever the definition has the field, also with an empty list, so that all environments have the same routes.
- **The document stays as it is,** and so do the names in the code, the types and the function's log. rdk's code in the function looks for a call by its own route, and then for
  one with any method at that path. It does so with or without the field, so the generated code does not depend on it.
- **Who may make which calls stays the same.** IAM sees the method of a request and not the route's, so what a connection gives was for each method already. What it gives for `OPTIONS`
  has nothing to reach any more.
- **An `options` call is an error**, as it would take the browser's check. So is a call for any method that has nothing but `OPTIONS` left.
- **Adding the field to a live API, or taking it out, swaps the routes of a call for any method in no set order.** So requests of that call may fail for a moment. Terraform
  could make the new routes first, but only with `create_before_destroy`, and then a path's variable could never get another name, as AWS refuses two routes that
  differ only in that (measured for DD-56). A swap happens once, and a new name can be needed at any time. The user chose this, with a warning, on
  30 December 2026: `plan-summary.sh` names each call whose route goes while another takes its requests, also when it is for a new name. In the live test no request failed in
  four such swaps, with five requests each second, so a gap would be short. It is still possible.

**Tried in AWS on 30 December 2026,** with the deploy roles as they are. In Chromium, a page on a listed address uploaded a file by a signed link and read it back, with
its ETag and checksum. It could also read S3's refusals: a 412 for a second upload, and a 403 for a header that was not signed. Pages on other addresses, and those of the
other environment, could do none of it. S3 can still show the old setting for some seconds after it is deleted.

The same pages called the API, through an exact call and a catch-all, with the same result.

**Not chosen.** Fields for methods, headers or the time, as rdk can work them out. A pattern such as `https://*.example.com`, which S3 would take.

**Residual risk / still open.**

- **CORS controls browsers only.** The signed links protect the files.
- **A page that is taken out of a list** can still send an upload for up to 2 hours, from a browser that remembers and with a link that still works. It cannot
  read the answer.
- **An address must be known before the deployment.** A CDN without a domain name of its own gets its address when it is made, so it can be listed only after that.
- **For a few seconds after a change of the list,** old and new answers to a page can alternate, as API Gateway takes a change in at different moments.
- **An API close to 299 routes** may have old and new ones together for a moment, which AWS may refuse at 300. Then deploy again, or ask AWS for more.
- **AWS's documentation does not say which wins: an exact path for any method, or `{path+}` with one method.** With the field the first is exact in its method too, and
  gets the request. rdk counts both as possible when it works out what a connection may reach.
- **The published document still has `OPTIONS`** for a call with any method (DD-48), as nothing in it depends on the definition. AWS answers that itself now.
- **A call that a role signs** cannot be made from a page unless the document has AWS's `x-amz-` headers as parameters.

---

## DD-58 — Each environment names its own topic for alarms

**Changed by DD-85:** a policy can name the topic too, for the environments whose deployment file does not.

**Decision (the user's, 2026-12-30).** rdk no longer makes the topic `rdk-alarms`. An environment whose alarms send messages has to name an SNS topic, as `alarm_topic` in the
deployment file, and rdk removes the old topic where nothing uses it. This supersedes what DD-47 says of the topic. The alarms stay as they are.

Why: who gets the alarms is the account owner's to decide, and often there is a place for them already. rdk's topic belonged to every project of the account
and to none, so no project could look after it.

- **`rdk apply` stops when a topic is missing**, with `deployment-alarm-topic-missing`, if anything in the project has alarms and `policy/alarms` lets them send for
  that type of environment. It reports every such environment. There are two ways out, and a person has to choose: name a topic, or say that nobody is told.
- **By default alarms still send.** So a new project with a function needs a topic, or a policy, before its first `rdk apply` works.
- **An environment without a topic has an empty `alarm_topic`** in all that is generated, and its alarms have no actions.
- **The old topic can be named like any other.** Its ARN is valid, and rdk then treats it as the user's.
- **rdk's texts have the commands** to make a topic that CloudWatch in the account may publish to, and to subscribe. rdk does not run them.

The old topic, which `bootstrap.sh` looks for in each region that it deploys to:

- **It is removed only after a yes**, and only if it is as rdk made it, no alarm in the account and region sends to it, and this deployment does not name it. The question shows
  how many confirmed subscribers it has, and never who.
- **While alarms use it, it stays**, and the script lists them. They can be another project's, with an older rdk.
- **As rdk made it** means that its policy is the one that rdk gave it, and that its stack, if there, has the output `AlarmsVersion`. Anything else is
  left alone, with a word of advice.
- **Nothing about it stops a bootstrap.** After a no, without a terminal, or when AWS does not answer, it stays and all else goes on.
- **It is looked at again just before it goes**, as the question can be open for long. The stack goes first, and then the topic, which outlives its stack.

The deploy roles and the pipeline:

- **Both roles may read the attributes of the topic that the environment names**, by a parameter of the roles stack, `AlarmTopic`. With none they may read no topic.
- **The pipeline only warns about the topic**, also when it is missing, as it is the user's and all else can be deployed. It shows no account number of a topic.
- **`RolesVersion` stays**, as roles from an older template can deploy the same Terraform. Until an administrator bootstraps again the pipeline warns that they are behind, and
  says in a notice that it could not read a topic of the user's own.

**Not chosen.**

- A topic of rdk's for each project: someone would have to subscribe to each, and it would still be rdk's choice of place.
- A warning instead of an error for a missing topic: alarms that go nowhere look like alarms.
- Alarms that are silent until a topic is named: nobody would notice.
- Removing the old topic without a question, or an option that says yes in a script: its subscribers may be used for something that rdk cannot see.
- `describe-alarms --action-prefix`: AWS does not say that it finds a topic that is only told when an alarm is over, and it would find `rdk-alarms-2` too. So the script reads
  every alarm of the region.

**Residual risk / still open.**

- **Only alarms are looked at.** Something else in the account that publishes to the old topic is not seen. The question says so.
- **An older rdk makes the old topic again** when someone runs that project's `bootstrap.sh`.
- **A topic whose tags name another rdk project or environment cannot be read** by the roles, as for all that they read. The pipeline then says that it could not check.
- **An AWS CLI that does not know alarms on logs (`LogAlarm`)** refuses the call, or leaves them out. In the first case the topic stays.
- **A region that no environment uses any more is not looked at.** The removal steps in the account's README have the commands.

## DD-61 — A secret that only a function reads

**Decision (the user's, 2026-12-30).** `kind: secret` is an empty secret in AWS Secrets Manager. An administrator puts its value in by hand, and only functions that
connect to it can read it. Its spec is `docs/superpowers/specs/2026-12-30-secret-design.md`. Secrets in SSM Parameter Store are another kind, if one is ever made.

Why: a key has to come from somewhere, and each of the easy ways leaves a copy: in the repository, in Terraform's state, in a plan that any branch can make, or in a
variable that everyone who can see the function can see.

- **The value never passes rdk, Terraform or the pipeline.** `rdk-managed/pipeline/secret.sh` hands it to the AWS CLI through a pipe, on an administrator's computer: not as an
  argument, in a file, or on the screen, and also with `bash -x`. The CLI can keep a history of what it sends, so the script points that at `/dev/null`. No command shows a value.
- **The apply role makes a secret and cannot set one.** It has no `PutSecretValue`, `UpdateSecret`, `UpdateSecretVersionStage` or `PutResourcePolicy`, and reading was denied to both roles
  already (DD-34). `UpdateSecret` also changes the description, so that is in the tag `Purpose`, and the secret has none of its own. AWS does not show IAM whether a new secret
  comes with a value, so that much the role could do.
- **It may delete a secret only with the tag `rdk:deletable`,** as with a queue (DD-44), and only with AWS's 30 days to restore it, which IAM can see.
- **A function gets the value from rdk's Go code,** in a package of its own with a function for each secret. The value prints as `[secret]` wherever it ends up by mistake.
- **A read always names the version by its stage,** `AWSCURRENT` or `AWSPREVIOUS`, and the function's policy and the permissions boundary both ask for one of the two. So nothing older can be read,
  and a read that names no stage is refused.
- **The current value and the one before it.** A key cannot change everywhere in one moment. The current one is read first: if a value is set between the two reads, the function
  sees that the two are one version, and reads again. An old value lasts until someone ends it, as only a person knows when nothing uses it.
- **Five minutes in memory, and an hour if AWS does not answer.** Then a function goes on with what it has. It does not when AWS refuses, or when the secret is gone, as that may be on purpose.
- **With `limits`,** rdk's code reads the secret with the role's own credentials, as it does for rows, and does not give those to the user's code. A limit cannot name a secret.
- **A deployment succeeds without a value,** and the pipeline then warns with the command to run. A function has to be there before a person can know that it wants a key.
- **Only a `lambda` connects.** `deploy-tests` runs with what a pull request says, and a custom module would put the value in the state.
- **AWS's own key** (`aws/secretsmanager`) encrypts it, which costs nothing and needs no permission.
- **The permissions of both roles changed, so `RolesVersion` is 30.** The numbers up to 29 are taken. Reading the settings of a secret is in the policy that both roles have, in the statement for the other kinds.
  `DeleteOwnSecrets` is in the apply role's inline policy, as live updates (DD-60) and the dashboard (DD-62) left no room in `DeployPolicy`, and `WebPolicy`'s is for domain names.
  (Since DD-81 there is room, and it is in `DeployPolicy`.)
- **Sizes at the longest names:** the apply role's inline policies have 8,801 of 10,240 characters, where they had 8,200. The plan role's own and `DeployPolicy` are as they were.
  The policy for reading has 5,245 of 6,144, where it had 5,079, so what definitions add to it has 899 left. rdk's own part of the boundary has 4,476 of 6,144, where it had 4,095, so a
  repository's own `access` has 1,668 left. rdk's own `roles.yaml` has 45,415 of 51,200 bytes, where it had 44,045, so 5,785 are left for all that definitions ask for (until DD-68, which made the limit 1 MB).
- **The live test in AWS passed** on 2026-12-30, in two environments, with the real deploy roles, and the design lists what it showed. A new value reached the functions after 131 to 312
  seconds. `undo` moves `AWSPREVIOUS` by itself. No KMS permission is needed. The function's policy and the boundary each hold a read to the two stages, alone too.
  The roles had version 24 then, with `DeleteOwnSecrets` in `DeployPolicy`, and reading the settings in a statement of its own in each role. Both moved afterwards. What they allow, and
  their conditions, are the same, but this was not tried again in AWS.

**Not chosen.**

- Terraform's write-only arguments: the value stays out of the state, but the pipeline has to have it.
- A value in a function's variable: everyone who can see the function sees it.
- Rotation by AWS: it needs a function for each sort of secret, and none of those that are wanted now can be changed by one.
- AWS's caching library for Go: it finds versions by their IDs, which the policies do not allow, serves an old value without an end and without a word when AWS refuses, and knows no
  previous value. AWS's Lambda extension is a second program in each function, with the same questions.
- `kind: secret` for SSM Parameter Store too: it has no previous value to read by name, and other permissions.

**Residual risk / still open.**

- **Who can merge to `main` can write a function that gives a secret away,** and after `Reveal` the text is the code's to look after.
- **A custom module can still make secrets,** and with `secretsmanager` in `permissions` give them values. Those are in the state.
- **Nothing says that a secret is old** (backlog).
- **For five minutes two functions can differ** about which value is current. The README says to try a failed check again.

---

## DD-59 — Publishing a web app to a bucket

**Decision (the user's, 2026-12-30).** A `typescript` definition can name a `bucket`. The pipeline then puts the app there straight after Terraform, with
`publish.sh`, which only lists, uploads and deletes. The design is `docs/superpowers/specs/2026-12-30-publish-design.md`.

**Why.** Someone with the page open still asks for the files of the version that they have. And a deployment that fails halfway should leave the
version that works.

- **Two fields of `typescript`, and no new kind.** This replaces DD-52's plan that another kind publishes. There is one bucket for each app, and nothing to say but how
  long old files stay.
- **`index.html` is uploaded last.** All that it needs is there by then, so that one upload makes the version live.
- **Files with a hash in their names are kept by browsers for a year, and all others are asked for again.** So nothing has to empty the CDN's cache.
- **Old files stay for 30 days,** or `keep_old_files_days`, counted from when a newer version replaced them. A lifecycle rule of S3 counts from the upload, and would
  delete an app that nobody deploys.
- **A mark is an empty object, `.rdk/replaced/<date>/<name>`.** The deploy roles may not read what is stored (DD-34), and S3 counts tags and the
  metadata of an object as that. A list shows the names of the marks, and needs no more.
- **The bucket is the app's alone.** `rdk apply` refuses another app, a connection that can write, and a retention that removes files by age. The first
  deployment stops if there are files that rdk did not put there. Its message says to find out whose they are, and never to delete them.
- **The deployment runs no code of a package.** It uploads what the build made (DD-52).
- **It is a script and not Terraform.** Terraform would delete the old files at once, and in no order that suits visitors.
- **The Content-Types are a list of rdk's own.** A guess differs between computers, and the CDN tells browsers not to guess (`nosniff`).
- **Going back is a revert in a pull request,** like any other change. No other way to publish has to be kept safe.
- **No role changes,** and `RolesVersion` stays as it is.
- **One build, and a settings file for each environment** (the user's, 2026-12-30). `settings_source` is an https address, which can differ by type of environment. The deployment
  downloads it, checks it and publishes it as `settings.<hash>.json`. What was tested in one environment is then what the next one gets.
- **`settings_allowed_addresses` is required with it.** The settings say where the app sends what people type, so whoever can change that file could send it to themselves. The list is in
  the definition, where a pull request shows its changes.
- **An address in the settings has to be plain,** in one strict form, as programs read odd ones in different ways. `rdk apply` and the pipeline have the same rule.
- **The user's `settings.sample.json` says what the app needs.** It is seeded with a new app, and `rdk apply` reports it if it is missing later, as it never adds to a directory of the user's.
- **The download comes before Terraform,** and in the plan of a pull request, so that settings that cannot be used change nothing. What was checked is what is published: there is no second download.
- **Marks are only in `index.html`,** as that is the file that browsers always ask for again, and the one with the rules for the browser.
- **Terraform keeps the last settings,** in a `terraform_data` for each app, only so that a plan can say what changed. The roles may not read those in the bucket.

**Not chosen.** `aws s3 sync`, which gives no order, guesses the Content-Type, and deletes at once. A directory for each version, as a service
worker and links need names that stay. Tags or metadata for the marks, as above. Version rules of S3, as a visitor's page asks for a name and not for a version.

**Residual risk / still open.**

- **The files that keep their names are replaced one after another,** before `index.html`. If the deployment fails between, a new icon or service worker is beside the old
  page until the next one.
- **Nothing is deleted while nobody deploys,** as only a deployment looks.
- **The marks can be read by everyone** through the CDN, with the names and dates of old files. They hold nothing else.
- **A Terraform module of a project's own** that gets the bucket's name as an input, and not by a connection, can write there. rdk cannot see that.
- **A host without a scheme is not seen as an address in the settings,** such as `evil.example`, unless the sample has an address there: then it is refused. It can be filled in for a mark, and an app can put an address together from it.
- **If Terraform is applied and the publishing then fails,** the next plan shows no change of the settings, although the bucket has the former ones. The next deployment publishes them.
- The rest is in the [backlog](backlog.md#b41-web-apps-in-typescript-what-is-left).

---

## DD-60 — Live updates for open pages

**Decision (the user's, 2026-12-30).** `kind: live-updates` is an API of AWS AppSync Events. Functions of the project send to it, and open pages
listen, with a login token. A Go function in the project decides who may listen to what. The design is
`docs/superpowers/specs/2026-12-30-live-updates-design.md`.

- **The check is Go, in an ordinary function** (the user's), and not JavaScript that AppSync runs. So `limits` and everything else of a function work
  there. It costs a start of the function now and then. The other way is in the [backlog](backlog.md#b46-typescript-for-appsync).
- **It fails closed.** The module makes no namespace without the check. Only an explicit `live.Allow` with no error lets someone in, and a crash, a
  timeout or a function that cannot be called refuses. The first version of each method refuses everyone.
- **rdk's code checks what AWS does not:** that it is an access token, with the scope, of this pool, and that the channel is one of the definition,
  with no `*`. AWS takes ID tokens and any scope, so such a token can connect, but hears nothing.
- **Your code never gets the token,** and neither the log nor an error has it, the person or the channel. AppSync's own log is off, as it may have the
  token.
- **Losing access is documented and not solved** (the user's). The check runs once, and AWS ends a connection after 24 hours at most. The README says
  to send IDs and never content, to change the channel's value, and to close the connection at log-out.
- **A function connects to send, or only to know the address.** Sending is in code that rdk writes, as AWS's SDK for Go has none. It tries three
  times in 2.5 seconds, as AWS failed once in 20 in the trial.
- **AWS cannot narrow sending to one channel,** so every limit of a function has it, as with an `ai-model`.
- **One default alarm** (DD-47), for 5 errors of AWS's own in 5 minutes, with its limit in `policy/live-updates`.
- **A project can publish `url`, `host` and `channels`** (DD-43).
- **`RolesVersion` is 23.** The apply role makes and changes the project's APIs by their tags, namespaces by name and tags, and data sources by name
  alone, as those have no tags. It may give AppSync a role in the environment's path. Neither deploy role may listen, send, or make or list an API key.
- **The boundary lets a role call the environment's own functions,** which it did not before: the role with which AppSync asks the function has the
  boundary too. Only a policy of the role's own gives it that. It also lets functions send, held to the namespace's name.
- **Sizes at the longest names:** `DeployPolicy` has 5,368 of 6,144 characters, where it had 3,801. `WebPolicy` keeps its room for domain
  names. The boundary has 3,683, where it had 3,179, so a repository's own `access` has 2,461 left. `roles.yaml` has 44,740 of 51,200 bytes, where
  it had 40,694. The next kind with statements of its own needs a policy of its own, or a template from a bucket.

**Not chosen.** A check in JavaScript that AppSync runs itself (above). A way of rdk's own to end the connection of someone who loses access.

**Residual risk / still open.**

- **A check that has to start takes 3 to 4 seconds** at the default 128 MB, where a running one takes half a second (measured). More memory helps, as for any function.
- **A project's own Terraform can add a namespace or a data source to another project's API,** if it knows its ID (measured). AWS does not check that API's tags then.
- **A project's own Terraform can make a namespace without the check.** Review guards that.
- **A wrong value in the code tells the wrong page.** That is one more reason to send only IDs.
- The rest is in the [backlog](backlog.md#b44-live-updates-what-is-left).

---

## DD-62 — A dashboard of the project

**Decision (the user's, 2026-12-30).** `kind: dashboard` makes one page in the CloudWatch console, in every environment: all the project's alarms, and graphs of its
APIs, functions, queues and tables. The design is `docs/superpowers/specs/2026-12-30-dashboard-design.md`.

- **There is nothing to choose** but a name and a description. rdk knows what the project has and what is worth a look, as for the alarms (DD-47).
- **A project asks for it, and can have one.** It costs money, so it does not come by itself. `rdk apply` refuses a second, and one with nothing to show.
- **Each kind's own module says what belongs on the page**, in an output: the ARNs of its alarms, and its lines for the graphs. The dashboard's module only
  arranges them, and owns the titles and the order. So a later kind adds itself (`kind.Shown`), and no list of alarms can go out of date. A test checks that
  every alarm is there.
- **One graph for each question, with a line for each thing**, and not a graph for each thing. Ten functions are then as easy to look at as one.
- **Each line has its Region**, so that a kind whose numbers are elsewhere, such as CloudFront's, can join.
- **Names and numbers only**, as in the alarms. Nothing on the page shows a log.
- **A count is 0 where AWS has no number**, by an expression. As it was at first, one failure on a quiet day was a dot that nobody would see (measured).
- **A dashboard has no Region**, so its name has to be free in the account.
- **A dashboard that exists already is never taken over.** AWS makes and changes one by the same call, and does not say that there was one, so Terraform would replace it.
  The pipeline asks AWS first (`check-dashboards.sh`), in the plan of a pull request and in the one right before an apply, and stops if there is one that the state does
  not have. Only AWS's answer that there is none counts as free. The message says to find out whose it is, and not to delete it. It can also be left from a deployment
  that stopped before its state was saved. The README's steps for a deployment by hand have the check too.
- **`RolesVersion` is 25.** Both roles may read dashboards with the environment's names, and the apply role may write and delete them. The provider in use gives
  them no tags, so the name holds them. None may be listed. `DeployPolicy` is at 5,824 of 6,144 characters at the longest names, and `roles.yaml` at 41,969 of
  51,200 bytes. The inline policies of the apply role and the policy for reading are as they were.
- **`roles.yaml` is indented less.** With live updates (DD-60) and this, it was 45,523 bytes, and a project with many permissions of its own no longer fitted
  the 51,200. One space for each deep level, and not two, takes off 3,554 bytes and changes nothing of what it says, which a test checks. (Since DD-68 the limit is 1 MB.)

**Not chosen.**

- A dashboard in every project by itself: US$3 a month for each environment that nobody asked for.
- A list of widgets in the definition: that would be CloudWatch's own format in YAML.
- The spine or the dashboard's module working out the names of alarms and metrics: each new alarm would have to be added in two places.
- One page for all environments, or for several projects: they can be in different accounts, and each deployment owns only its own.
- Finding the functions with a search expression: that would show what other projects have too.

**Residual risk / still open.**

- **A live test passed** (30 December 2026). GitHub's pipeline, more than 100 alarms and a line from another Region are not tested.
- **A dashboard that someone makes between the check and the apply is replaced.** That is seconds, or longer if Terraform has much to make first, as the dashboard comes last.
- **The check does not look at Terraform of your own.** A dashboard made there replaces one of the same name.
- **A plan needs the new roles** once a project adds its dashboard, as the check stops if it may not ask.
- **Everyone who may see CloudWatch in the account sees the page**, with the names of the project's parts.
- **The page changes only with a deployment.** What a person changes there stays until then.
- **A graph can have 500 metrics and expressions**, and a count takes two. So 250 functions or 125 tables fit, which rdk does not count.
- A CDN is on the page since DD-65. The rest is in the [backlog](backlog.md#b30-the-dashboard-what-is-left).

---

## DD-65 — An alarm for each CDN, by a function that reads another Region

**Decision (the user's, 2026-12-31).** Every `cdn` gets an alarm by itself, which goes off at 5 or more answers in the 500s within 5 minutes, and a row on the dashboard. The
design is `docs/superpowers/specs/2026-12-31-cdn-alarm-design.md`.

- **It sends to the environment's `alarm_topic`, as the other alarms do.** CloudFront's numbers are only in `us-east-1`, and an alarm sees only its own Region. So the alarm is in the
  environment's Region, and asks a function of rdk's own for the number (CloudWatch's connected data sources). Nobody names a second topic.
- **One function for each environment**, however many CDNs it has, and none without a CDN. A kind says that its module needs such a helper (`kind.HelperUser`), and the
  spine adds each helper once, as `rdk_cdn_numbers`. No definition can have that name.
- **The function is Python, in a zip that rdk has in it**, with the same text beside it to read. A project with a CDN may have no Go code, and this needs no build and no new provider. A test
  compares the two.
- **The number is the highest count of 5 minutes in a row that ended in the last 10**, as CloudFront's numbers come late. So the alarm goes on for about 15 minutes after the last failure.
- **If the function does not answer, that sends a message too**, as nobody watches the CDN then. An error is never a 0.
- **Answers in the 400s are a graph and no alarm**, as anyone can ask for a path that is not there.
- **`RolesVersion` is 32.** The boundary lets a role read any number of the account (`cloudwatch:GetMetricStatistics`), as AWS has no resource for it. No connection grants it, and `access`
  with it needs approval as before. rdk's own part of the boundary is 4,451 of 6,144 characters (was 4,476), and `roles.yaml` 45,390 of 51,200 bytes. The deploy roles have nothing new.

**Not chosen.**

- A second topic in `us-east-1` for each environment: everyone would have to subscribe twice.
- One function for each CDN: they would all be the same.
- Copies of the numbers in the environment's Region: each costs more than the function, which would still have to run.

**Residual risk / still open.**

- **A site that nobody can reach sets nothing off**, as it has no visits. If the CDN may not read its bucket, that is a 403. A `scheduled-tests` that connects to the CDN finds both (DD-82).
- **The first deployment for a CDN that is there already** may fail if AWS does not know the function's policy yet, as it calls the function while it makes the alarm. A second one should work. New CDNs had no such trouble in the live test.
- **One slow answer can send a message** that the function does not answer, and one that all is well a minute later. None came in half an hour of the live test. How often it happens over weeks is not known.
- **Merged Terraform of a project's own can make a role that reads every number of the account.** It shows numbers only, and only of things whose names it knows.

---

## DD-66 — One domain name inside another, and a CDN's own name

**Decision (the user's, 2026-12-31).** A `cdn` can have a name of its own from a `dns-zone`, and one name may be inside another: a site at `example.com` with its logins at
`login.example.com`, or production at `example.com` with development at `dev.example.com`. The design is `docs/superpowers/specs/2026-12-31-cdn-names-design.md`. It has two
parts, names inside each other and the CDN's name. Both are built.

- **The permission to prove a name is held to that name.** DD-55 allowed `_*.<name>`, which reaches the proofs of every name inside it, so it refused such names. The pattern is now an underscore, exactly 32 `?`, a dot
  and the name, as in AWS's own records. The apply role has it, and so do the role that writes to a zone elsewhere and the session with that.
- **A record proves the name that is left without its first label,** and no name above that. Every check that asks whose a record is goes by this.
- **`rdk apply` refuses only the same full name twice,** in all environments together.
- **`RolesVersion` is 37,** as the older roles could change the proofs of a name inside theirs. `DNSRolesVersion` is 2.
- **For the CDN:** a temporary redirect from its old address, a fixed minimum of TLS 1.2, and no change of a live site's name while it has deletion protection.
- **The redirect starts only once the certificate is proved.** A proof can take half an hour, or fail. The site stays as it was until then.
- **The CDN's `url` is its own name, and `domain_name` stays CloudFront's.** People and tests use the first. The second is for a DNS record of the user's own, which has to lead to CloudFront.
- **A login name waits for the A record of the sites in its zone, and for nothing else of them.** The records of sites are resources of their own. In one resource with those of the login pages Terraform would find a
  cycle, as a login name's own record comes after it.
- **The deployment's JSON says which names need an address above them** that this deployment does not make (`need_address_above`). The scripts warn of those alone.

**Not chosen.** The exact name of each record in the role: AWS says it only once the certificate exists. A pair of roles for each name, which is a lot of work for whoever has the zone's account.

**Residual risk / still open.**

- **It isn't a perfect wall.** A `?` of IAM matches a dot too, so a made-up `_<28 characters>.dev.example.com` still fits the pattern of `example.com`. A real proof has 32 characters before its first dot,
  and doesn't fit.
- **AWS promises no length for these records.** Its example has 32 characters. With another length no new certificate could be proved until rdk has another pattern.
- **A deployment that takes the name off a CDN that stays will probably fail at its end,** and has to be run again later. ACM held the certificate for 45 minutes, both times that it was measured, and Terraform's provider gives up after 20, a limit
  that can't be set. The plan warns of it, and the error is explained.
- **A changed name is a gap of some minutes.** The old records go first, so that no record leads to a CDN that has let go of the name. If the new certificate is not proved, the old name stays gone until the next deployment.
- **A zone cannot become `none` while it has records,** whatever the protection says (`check-records.sh`, since DD-55). The connection goes first, and it goes in every environment.
- **Less room.** About 8 names of 30 characters fit in one `by-role` zone, by rdk's count, where 12 did. About 8 fit in an environment's own zones, where 11 did.
- **Nothing says that `dns-roles.sh` has yet to run again** after the upgrade. The older roles work, and the session's own policy is narrow already.

---

## DD-63 — Tests of a site in a browser

**Decision (the user's, 2026-12-30).** A new kind, `browser-tests`, connects to one `cdn`. After each deployment the pipeline opens that site in a real browser, and runs the project's own
Playwright tests, in TypeScript. If they fail in development or stage, production is not deployed. The design is
`docs/superpowers/specs/2026-12-30-browser-tests-design.md`. It has three parts, and all are built.

**Why.** The tests of an API (DD-45) pass while the page is empty. Only a browser finds a script that is missing, an exception, or a rule of the browser (CORS, CSP) that is wrong.

- **TypeScript with Playwright** (the user's). It drives a real Chromium, and the app is in the same language.
- **The tests run in the box of DD-52, with a browser in it.** Playwright is npm code, and so is what a project could add one day. The container has no network, no credentials of AWS or GitHub, and nothing of the computer but
  the tests and Playwright, which it cannot change.
- **The way out is a relay in a second container,** the only one with a network. A socket in a small volume in memory joins the two, as in `typescript.sh dev`. The relay passes a connection only if its host and port are on the list, and
  names each that it refuses in the log.
- **The list is the site, and the `settings_allowed_addresses` of its app,** for the type of the environment. A definition has said by then where the app may send what people type, so there is no second list to keep right. A site with
  other files, and an app without settings, get the site alone.
- **The first test fails if the page asks for another address.** That is a fault in the app, or in the list.
- **Nothing answers in the place of a server.** In a trial, answers from Playwright itself approved every cross-site check, which hid a mistake in the API.
- **Chromium's own sandbox is off.** It needs rights that the container does not have. The container is the wall instead, and it opens only the project's own site.
- **The browser is Microsoft's image, by its hash.** Playwright works only with the browser of its own version. So `scripts/update-versions.sh` raises the package and the image together, and a test holds the two to one version.
- **One more try, with a warning.** A page over the internet fails at times for no fault of its own. A warning says so, and the deployment goes on.
- **Text only comes out.** A trace always holds the tokens that the page used, and anyone can download it from a public repository. So there are no traces, reports or pictures in the pipeline. On a laptop `--screenshots` keeps pictures.
- **Without a login the kind makes nothing in AWS.** With one it makes a role, by the module of `deploy-tests`: the same trust, and leave for the secrets of the pool's test logins alone (DD-49).
- **For a login of the project's own pool the roles stay as they are.** The boundary has had that leave since DD-49.

**Logging in** (the user's: the tests do not open Cognito's own pages).

- **A definition may name one test login of a pool in the project.** It gets that login's real token, so the API and its check are as in real use.
- **rdk stands in for the login pages, inside the container.** The browser's connections to the login's host end there, at a program of rdk's that answers as Cognito does for a login with a code and PKCE, for new tokens, for revoking
  one and for logging out. It answers other sites' scripts (CORS) only where Cognito does. The app's own code runs unchanged. The relay passes nothing to that host, whatever the app may use.
- **Not Playwright's own way to answer a request,** as that approves every cross-site check.
- **The browser trusts the stand-in by the hash of its key,** which is made in the container for each run. Nothing else gets that trust, and nothing outside knows the key.
- **The ID token is made up, and its signature proves nothing.** Nobody but Cognito can make a real one, and a test login gets no ID token at all. The header is as Cognito's (RS256 and a `kid`), and the signature is random. At first the header said `alg: none`, with no signature, which login libraries refuse (corrected on 31 December 2026). They need not check the signature of a token that came straight from the login's own address (OpenID Connect Core 3.1.3.7). An app that does check it refuses the token, and there is no JWKS endpoint to change that. A test logs in with such a library, oauth4webapi.
- **npm code is never within reach of a token of AWS or GitHub.** The script gets the credentials outside the container, in a process of their own that ends before the tests begin. They are in no file that the container sees and in no
  variable of the command that starts it. The access token goes in by a variable whose value is in no argument.
- **DD-49's own code gets the token,** in a small Go program. It is a module of its own in the project, so that a project without Go code gets no `go.mod`, and the job sets up Go only if there is one.
- **The token is taken out of all text that leaves the container,** and GitHub masks it as well. It is asked for last, just before the tests, as it is good for 15 minutes. The tests have 10.
- **Both jobs have GitHub's token for AWS, and the GitHub environment, also where no test logs in.** A job says that before it runs. The script takes the token out of the variables of all that it starts.

**Another project's login** (the third part).

- **The project with the pool says who may use a test login,** in its `used_by_projects`. All those names become one tag on the pool, `rdk:test-logins-for`, and the permissions boundary of the other project's roles looks for its own name in it. So
  leave needs a change in both projects. The environment has to have the same name.
- **The names have a slash on both sides,** as `/acme-admin/acme-web/`, so none matches a part of another.
- **Where test logins are off there is no tag,** and so nobody else gets in.
- **What the tests need is published** (DD-43), as one value for each such login: the pool's ID, the app's ID and the address of the login pages, or `off`. None is secret. Other test logins are still not published.
- **A new kind, `external-user-pool`,** reads it. A missing login stops the plan, unlike a missing address, as the role needs the pool's ARN. The module builds that with this account and Region, whatever the other project says.
- **A list that nothing publishes is refused,** and not only warned about: both definitions are in one repository, and without the second the first does nothing.
- **`RolesVersion` is 26,** for every repository, whether or not it uses this, as they share one template. The boundary's own part is 412 characters longer.
- **Not for `deploy-tests` yet.** rdk refuses a call with a login token through an `external-api`, and opening that needs more than this.

**Not chosen.** The real login pages, with a person made up for tests: DD-49 says why. A certificate from `openssl`: the one on macOS differs, and a key made outside would have to go in. Go with a driver for browsers: the user chose TypeScript. A network of Docker's that leads only to some hosts: Docker and Podman have none that goes by name. The runner's own Chrome, which changes when GitHub likes.

**Residual risk / still open.**

- **The relay cannot see a path,** so an allowed address with a path allows all of its host here.
- **A bad version of Playwright could say that tests passed,** as it says itself how they ended. It is rdk's package, with a hash and at least 7 days old.
- **A fault in Docker or Linux** can let code out of a container, as in DD-52. In the pipeline it would find a runner that can use the tests' role: that can get tokens of the test login, and no more.
- **Code in the container has the access token,** and could print it in a form that nothing recognises. It is then good for the rest of 15 minutes, for what the test login may do, and by default not in production.
- **A live test in AWS passed** on 31 December 2026, and the design lists what it showed. Not tested: a run in GitHub, and what no test of this kind can show: Cognito's own pages, passkeys, the return addresses, and an app that checks the
  signature of its ID token.
- **A picture that `--screenshots` keeps can show the token,** if the page does. That is on a laptop only.
- **A project that a pool names can use all its test logins,** and not only the one that names it. AWS cannot limit the leave to one app.
- **Any role of the named project could be given that leave** by its own Terraform, and not only the role of its tests. The review of its pull requests is the check.
- **Any project in the account can read the pool's ID and the app's ID** of a shared login. Neither lets anyone in.
- **One account only,** as with all that is published.
- The rest is in the [backlog](backlog.md#b40-tests-in-a-browser-what-is-left).

---

## DD-64 — Events from a table, by an event bus

**Decision (the user's, 2026-12-31).** A table says which of its rows give events, and what is in them. A queue says which events it wants. An event bus
of Amazon EventBridge is between them, and keeps each event for some days. The design is
`docs/superpowers/specs/2026-12-31-events-design.md`. It is built in three parts. The first is `kind: event-bus`,
`kind: policy/event-bus`, and the permissions for all three. The second is the table's connection, and the third the queue's.

- **The bus is a definition of its own,** and does not list who sends or listens. Tables and queues connect to it, and since part 3 of DD-80 step functions do, at either end.
- **A function of rdk's reads the table's stream**, the relay, and not a Pipe. It can compare the old row with the new one, and numbers. It sets aside the
  event itself, and not only its place in the stream. The design compares the two.
- **Nobody writes code to choose or shape an event.** The definition says it, and rdk's function carries it out.
- **How long a bus keeps events is in a policy** (`retention_policy`, 14 days by default), as for a bucket. How long to try to deliver one is in the
  same policy (`retries`, a day by default), as it is about the bus. A table and a queue ask for it by name.
- **The apply role can delete a bus only with the tag `rdk:deletable`,** as for a queue (DD-44). EventBridge has no protection of its own.
- **All the permissions come at once,** so that people bootstrap once. `RolesVersion` is 34.
- **The apply role gets `EventsPolicy`** (DD-22). It makes and changes buses and subscribers with the project's names and tags. The name and the tags
  in the request hold what is new, and the name and its own tags what exists (measured). It can neither send an event nor read one, and cannot let another account in. It may give EventBridge a role in the environment's path.
- **The plan role reads the settings** of the same buses and subscribers. No setting shows an event.
- **The boundary lets a role read the streams of the environment's tables, and send to its buses.** Only a policy of the role's own gives it either, and
  only the relay's has one.
- **The boundary has 4,632 of 6,144 characters** at the longest names, where it had 5,011, so a repository's own `access` has 1,512 left, where it had 1,133. With events it would have been 5,395, which
  left too little. So what asks for the environment's own tags and nothing else is one statement now, `UseOwnTagged`: tables, queues, buses, functions, models and login tests. The actions that have no resource
  to name share one too. That allows the same, as an action of one service matches no ARN of another. A test holds it to one kind of ARN for each service, and compares it with a statement for each.
- **`roles.yaml` has 49,847 bytes,** where it had 46,709, and CloudFormation takes 1 MB (DD-68).
- **The relay is one Go module in `rdk-managed/`,** the same in every project, with each table's settings beside it as data. So a project without Go code needs
  no `go.mod`, and one with some gets no new requirement. The build program makes one zip for each table.
- **The relay does every test again.** Several filters of one trigger are joined by "or", and AWS does not say which of them let a row in. So AWS's filter
  only saves calls. One table of cases holds the two to the same answers, and AWS's own matcher agreed with each.
- **What a bus refuses waits, whatever the reason.** AWS's answer that an event is not valid may be about rdk or a permission too, and to wait loses nothing.
- **Nothing of a row is in a log, an error or an alarm.** A change that the relay cannot read leaves a note of its place in the stream only.

- **A queue has a subscriber for each entry of its connection,** and one role for them all. The role trusts only subscribers with this queue's names, and may only send to
  the queue and to its `-undelivered` queue. Cloud Control makes the subscribers, as the Terraform provider cannot.
- **The queue gets the event itself as the message.** What is beside it (its name, the change, the ID and the time) comes as attributes of the message.
- **Subscribers of one bus are a chain in the root module,** as AWS makes and deletes one at a time (measured). A chain cannot order what is deleted beside what is made or changed,
  so then `apply.sh` has Terraform do one thing at a time. It does so too when several only go, which is safe and slow.
- **A table's relay is made, and changed, after the subscribers of its buses,** so that a queue gets the first event. This makes no loop, as a subscriber needs neither a function nor a table.
- **`rdk apply` holds a queue's filter against the `reshape` of each event that it names.** It refuses what can never pass, and an event in two entries of one queue.

**Not chosen.** Trying again when AWS refuses a second subscriber: a saved plan can be applied only once, and the provider does not try again. A Pipe with a classic bus and a rule (above). A bus that lists its senders and listeners, as then each new one changes the bus.

**Residual risk / still open.**

- **A trial and the live test in AWS passed** (31 December 2026). The live test had two environments and the roles that rdk makes, from the row to the function, with a bus and a queue that
  refused events. An event took 0.5 to 1.6 seconds. Not tested: a row that really expires, all subscribers deleted without `-parallelism=1`, the alarms for a relay that is behind or crashes, events
  over 1,000,000 bytes, and the pipeline on GitHub. The design has the rest.
- **AWS's filter silently fails numbers with more than about 16 digits** (measured). A queue's `above` then never passes. The table's `refine` compares all digits.
- **The apply role can take a bus or a subscriber that has no tags,** if its name begins with this environment's. AWS does not show a policy whether such a thing
  is new.
- **A stream does not have its table's tags,** so only the name holds the reading of it. The stream of a project whose name begins with this
  environment's is open to a role whose own policy allows it.
- **Merged code could read the events of a bus,** by a subscriber that puts them in a queue of the project, older ones too. Review guards that, as for all other data.
- **A change that the relay has not read after 24 hours is lost.** AWS keeps it no longer. An alarm goes off after 15 minutes. If AWS cannot call the
  relay at all, it may give no numbers, and then no alarm goes off.
- **rdk does not compare the type in the function's code with the event.** If they do not agree, the message fails, and is set aside.
- **Whoever runs Terraform by hand** has to add `-parallelism=1` for a change that takes subscribers away beside others, or run it again.
- **AWS allows 5 buses in an account and Region,** and rdk does not count them. The sixth fails in the deployment. AWS raises the limit on request.
- The rest is in the [backlog](backlog.md#b45-events-what-is-left).

## DD-70 — Schedules

**Decision (the user's, 2026-12-31).** `kind: schedule` starts something at set times, with Amazon EventBridge Scheduler. It connects to queues, which get a
message, and to functions, which get a run. The design is `docs/superpowers/specs/2026-12-31-schedule-design.md`.

```yaml
kind: schedule
name: daily-sweep
description: Finds anything that was missed
time: "03:30"
time_zone: Pacific/Auckland
connections:
  jobs:
    - message: { task: daily-sweep, due: "${due_at}" }
```

- **What starts is under `connections`,** as for a queue's function (DD-71). A schedule can have several, and each is a schedule of its own in AWS, so that
  one which fails does not hold up the others.
- **A schedule may start a function directly, and `rdk apply` warns of it.** A run that fails three times is then lost. rdk puts no queue in between by itself:
  whoever wants one adds it.
- **The queue makes the offer, and it depends on who connects** (`kind.ManyOffers`, as for an event bus). To a function it offers `profile: send` and values. To a schedule, which can only send
  one message (`offer.SendsMessage`), it offers `message`. So a function cannot set a `message`, and a schedule cannot choose a profile.
- **No cron in a definition.** `time` with days, or `every`. `every` has to divide an hour or a day, and becomes a cron expression in UTC and not a rate. A
  rate counts from when the schedule was made, which is another time in each environment.
- **A time that the clocks skip is refused.** AWS would not run it on that day, and says so nowhere. rdk looks at each day of the schedule in the ten years from 2027. The years are written in the
  code, so that the same definition gets the same answer tomorrow (DD-1).
- **rdk has its own copy of the time zones** (IANA's 2026c, 408 KB). Go's `time.LoadLocation` takes the computer's copy first, and even `time/tzdata` is only its last resort. Two computers could
  then disagree. So rdk reads the file itself.
- **A time zone is the name of a place, or `UTC`.** An offset and a name such as `EST` have no summer time.
- **`${due_at}` is all that a message can have filled in.** A text that looks like one of AWS's own keywords is refused, as AWS would replace it.
- **AWS keeps trying for 24 hours if the reason can pass. It drops a run at once if the role may not start it** (measured). One alarm for each definition counts what it could not start (`policy/schedule`, DD-47). Only a group of schedules has numbers and tags, so each definition
  has one group.
- **One role for each definition.** It can start those functions and send to those queues, and nothing else. Only the definition's own group can use it.
- **An error or a panic goes to Lambda as an error,** and rdk's code does not catch it as it does for a queue. Else AWS would not try again, and the function's alarm would not go off.
- **`EventsPolicy` has the permissions** (DD-64), and `RolesVersion` is 39. The policy has 3,238 of 6,144 characters at the longest names,
  where it had 2,252. The apply role's own policies have 9,568 of 10,240, where they had 9,542, and the plan role's 4,683, where they had 4,408. `roles.yaml` has 52,458 bytes without a
  repository's own statements, where it had 50,883, and CloudFormation takes 1 MB (DD-68). The boundary did not change: it allowed a role to start functions and send to queues already.

**Not chosen.** EventBridge's older scheduled rules, which know no time zones. A queue that rdk makes by itself between a schedule and a function. `profile: send` with a `message` beside
it, as each consumer could then set half of what is there.

**Residual risk / still open.**

- **The live test in AWS passed** on 2026-12-31, and the design has its results.
- **A schedule has no tags,** only its group. AWS shows the group's tags to the policy (measured), so its name and those tags hold the apply role. New tags take some seconds to count, and until then the name alone does.
- **AWS's copy of the time zones may be another than rdk's,** for some weeks after a country changes its rules. An rdk release brings the newer one.
- **Nothing tells of a schedule that AWS never tried to run.**
- The rest is in the [backlog](backlog.md#b24-schedules-what-is-left).

## DD-71 — A queue connects to its function

**Decision (the user's, 2026-12-31).** A queue names its function under `connections`, as every other use of another resource is named (DD-6). What is
about how the function gets the messages is in that connection: `message`, `retry_policy`, `max_concurrent`, `messages_per_call` and `alarm_policy`.
A schedule is to do the same, so this comes before it.

```yaml
kind: queue
name: index-mail
description: Emails that wait to be indexed
connections:
  indexer:
    - message: { type: IndexJob }
      retry_policy: patient
```

- **The calling kind says what there is to set,** and not the function's (`schema.Kind.CallFields`, `kind.FunctionConnector`). This is the one offer that
  is not the target's. How often to try again is a matter of the queue, its policy has the names for it, and a function would have to know every kind that calls it.
  The connection may have nothing to set at all: `nightly: [{}]` for a schedule.
- **A function still offers itself to modules** (DD-23), with `profile: invoke` and a service. What a connection to a function can say so depends on who connects.
- **The same list can have event buses** (DD-64), beside the function or without one. Each connection has the settings of its own kind of target, and
  `rdk apply` says so of a setting that is in the wrong one. Both have a `retry_policy` and an `alarm_policy`: those for the function are entries of `policy/queue`,
  and those for a bus of `policy/event-bus`.
- **A queue has one function at most,** and `rdk apply` refuses a second: SQS would share the messages out, and not give each to both.
- **`policy/queue` does not change,** `defaults` included. A connection can name an entry of the policy about its own kind, as it could already of the policy
  about its target (DD-64).
- **Nothing that is deployed changes,** nor any Go code. The connection gives the queue no access: the queue's module takes what it needs of the
  function from the function's outputs, as before. rdk's README now lists the connection at both ends.
- **A function can still send to the queue that calls it.** Each connects to the other. That is no loop for Terraform, as the queue itself needs only
  the function's timeout. A test has Terraform look for a loop there.
- **The old fields are refused** (`field-moved`), with the same settings in the new form to copy. There is no compatibility mode.
- **`live-updates` keeps `function`,** and an `http-api` names functions in its document. Neither hands over work: a function is there how the thing itself answers.

**Not chosen.** Settings that the `lambda` kind offers, one set for each kind that calls (above). A connection from the function to the queue, as a trigger
belongs to its source (DD-6). `kind: queue` with both forms, as then there are two places to look.

**Residual risk / still open.**

- **Every definition of a queue with a function has to be edited.** It is refused until then, and what is deployed stays as it is.
- **A definition with a queue is no longer tested in the upgrade from the last release,** as that one cannot read it. The golden projects show that the Terraform is the same.
- **`rdk explain` leaves out a connection with a mistake,** as it does for a table's. `rdk apply` reports it.

---

## DD-72 — A queue can delay its messages

**Decision (the user's, 2026-12-31).** A queue can make each new message wait before its function gets it, for up to 15 minutes. The queue names the delay, and a
policy says how long it is in each type of environment. The design is `docs/superpowers/specs/2026-12-31-queue-delay-design.md`.

```yaml
kind: queue
name: summarise
description: Threads that need a new summary
delay_policy: settle
connections:
  enrich:
    - message: { type: SummaryJob }
```

- **The delay is the queue's, and not a connection's** (the user's). SQS has one for all of a queue's messages, whoever sends them. On a connection it would look as if two
  of them could have two. For two delays, make two queues, which can connect to the same function.
- **It can differ by type of environment** (the user's), so it is in a policy (DD-29): `delays` in `policy/queue`, with `delay_seconds` from 0 to 900.
- **The default policy's delay is 0,** so nothing that is deployed changes.
- **The check of `oldest_minutes` leaves the delay out** (DD-47). The first design counted it. The live test showed that SQS begins with a message's age when its delay is over:
  it said 18 seconds for a message that was sent more than two minutes before. AWS's documentation does not say this.
- **The dashboard has a line for delayed messages** (DD-62), only for a queue with a delay. SQS leaves them out of the number of those that wait.
- **It needs no bootstrap.** The apply role may change a queue's settings already. The change is made in place, and the messages stay.

**Not chosen.** A plain number in the definition, the same in every environment. A delay for each sender, which only a sender's own code can ask SQS for.

**Residual risk / still open.** A changed delay does not count for messages that are in the queue already. A sender's code can give one message a delay of its own, which
SQS then uses in place of the queue's.

---

## DD-73 — A queue that is stopped by hand

**Decision (the user's, 2026-12-31).** An administrator stops a queue with AWS's own switch on the function's trigger, and starts it again in the same way. A
deployment leaves the switch as it is. An alarm and each plan say that the queue is stopped. The design is
`docs/superpowers/specs/2026-12-31-stopped-queue-design.md`.

- **The module makes the trigger switched on, and ignores that setting afterwards** (`ignore_changes`). Its other settings still change.
- **A third default alarm goes off when nothing asks for the queue's messages.** A trigger that works asks in every minute, also of an empty queue. It takes 10 minutes
  in a row, or 5 more than the function's timeout if that is longer, as Lambda may not ask while every copy of the function is busy.
- **It has no limit in a policy,** as rdk works the time out. `policy/alarms` can stop its messages, as for the others.
- **With no numbers from SQS it stays as it is.** A new queue has none yet, and must not set it off.
- **The comment on a pull request names each stopped queue,** also when nothing changes. It warns if the trigger is deleted, or replaced: a new one is switched on.
- **`RolesVersion` stays as it is.** The deploy roles hold alarms by the start of their names.

**Not chosen.** A field in the definition: to stop a queue in a hurry would take a pull request and a deployment. A script of rdk's: the
switch is one step in AWS. A second alarm before SQS deletes the messages that wait: the user's choice was that one is enough.

**Residual risk / still open.**

- **SQS deletes each message 14 days after it was sent,** also from a stopped queue, and nothing warns again.
- **A new trigger starts the queue.** That comes with a new name for the queue, with its connection taken away and put back, or with a trigger that somebody deleted.
- **Someone else who reads the queue hides that it is stopped,** as the alarm counts whoever asks. To poll for messages in the SQS console is enough, while it lasts.
- **A queue that gets a function later may set the alarm off once, for a few minutes.** If it was in use without one, SQS may have reported 0 for the minutes before.
- **Only queues.** The next deployment switches on the triggers of a table's relay.
- **Tested in AWS** on 31 December 2026; the design has the results. Not tested: a queue that gets a function later, and a queue so quiet for hours that SQS stops reporting.

---

## DD-67 — Vector buckets

**Decision (the user's, 2026-12-30).** `kind: vector-bucket` makes an S3 Vectors bucket, for searches by meaning. Terraform makes the bucket, and the project's functions make,
fill, search and delete the indexes in it. The design is `docs/superpowers/specs/2026-12-30-vector-bucket-design.md`.

**Why.** It costs only what is used, with no server that runs all the time. Projects often need an index for each user or model, which only running code knows.

- **There is nothing to choose** but a name and a description. S3's own encryption key is free. There is no `force_destroy`, as it deletes all vectors.
- **Five profiles, and none is the default:** `search`, `fill`, `make-indexes`, `delete-indexes` and `list-indexes`. None is the obvious one, and an entry that lacks it is refused with all five
  in the message.
- **`search` can read vectors.** AWS asks for `GetVectors` when a search has a filter or returns what is stored with a vector.
- **`index` holds a profile to one index, or to those whose names start so,** and works in `limits` (DD-37). It takes no variable of IAM's, and no `*` but at the end. AWS checks `ListIndexes` on
  the bucket, so `rdk apply` refuses `index` with `list-indexes`, and `list-indexes` in a limit.
- **A kind can now refuse a limit's entry** (`kind.LimitEntryChecker`), as the check of a connection did not see those.
- **The apply role gets no action on an index.** IAM's `*` matches a slash, so the pattern for the project's buckets covers the indexes in them too. The four actions that it has are written out, and a test
  tries each that is about an index. So no Terraform of rdk's can delete vectors.
- **The boundary goes by the tags of the bucket,** `s3vectors:VectorBucketTag/<key>`, and not by `aws:ResourceTag`. An index that a function makes has no tags. Functions may not add any: whoever sets tags could pass one
  thing off as another's.
- **Neither deploy role reads a vector** (DD-34), nor the name of an index.
- **`RolesVersion` is 33,** for every repository, as they share one template. At the longest names the boundary's own part is 560 characters longer (5,011 of 6,144), so a repository's own `access` has
  1,133 left. The inline policies of the apply role are 201 longer (9,002 of 10,240). `roles.yaml` is at 46,709 bytes, and CloudFormation takes 1 MB (DD-68).
- **What both roles read of a vector bucket is beside live updates,** in the plan role and in `DeployPolicy` (5,975 of 6,144), and not in `ReadPolicy`. There, one `permissions` statement for a path of plain parameters
  would no longer have fitted. The next kind has no room in `DeployPolicy`. (Since DD-81 it is once, in `SettingsPolicy`, for both roles, and there is room again.)

**Not chosen.** Indexes in YAML: Terraform cannot set the fields for text search yet, and most changes to an index would replace it. OpenSearch Serverless, which is charged while nobody searches. Deletion
protection by a tag, as for a queue: AWS refuses to delete a bucket with an index anyway.

**Residual risk / still open.**

- **AWS does what it documents (live test, 2026-12-31).** The tags in the request count when a bucket is made. `VectorBucketTag` holds for each action of a function: one whose own policy allowed all of
  `s3vectors` was refused another environment's bucket, by the boundary, and could use its own. Two plans were empty after functions made indexes. Deleting a bucket that has an index gives `ConflictException`, and the vectors stay.
- **AWS is slow to learn and to forget a permission.** What was taken from a role still worked now and then for about seven minutes, and what a role in use was given was still refused now and then after
  two and a half. In a first deployment, all worked within 13 seconds.
- **AWS has no backups of vectors.** A function with `delete-indexes` or `fill` can lose them. The README says to keep what they were made from.
- **An empty bucket goes with its definition,** without a second step.
- **Nobody is told of an index that is no longer used.** It costs its storage until a function or a person deletes it.
- No alarms, no graphs on the dashboard, and no connection from `deploy-tests`. What else is left is in the [backlog](backlog.md#b25-vector-buckets-what-is-left).

---

## DD-68 — The roles' template goes through the state bucket, and is read back

**Decision (the user's, 2026-12-30).** `bootstrap.sh` gives CloudFormation each `roles.yaml` from rdk's state bucket, and not in the call itself. Before anything is deployed, it reads back the template that
CloudFormation has, and stops if that is not the one that the person approved. This is always so, and not only for a long template, so that there is one way to test. The commands in the README do the same.

**Why.** CloudFormation takes 51,200 bytes in a call, and 1 MB from a bucket. The largest golden project was at 50,577, and each new kind adds to every project's template. But others may be able to
write to a bucket: someone with wide rights in S3 could replace the file after it was sent, and an administrator would then deploy what that person wrote.

- **No new resource.** The account stack makes the bucket, and is deployed first in each region. `account.yaml` stays in the call: it is small, and makes the bucket.
- **The file is `_rdk/templates/<project>/<stack>.yaml`.** No project can be called `_rdk`. The bucket's policy lets a role with a project's tag write only under
  `<project>/<environment>/`, whatever else the role is allowed. So no pipeline can change what an administrator deploys next. A test holds both. Each run writes the file again, and never uses one that is
  there. So one copy for each stack stays, and older versions go after 90 days.
- **CloudFormation gets the version of the file** (the user's idea), as `?versionId=` in the address, which its user guide describes. The script takes it from the answer to its own upload. Nobody can change a version, so a file
  that somebody puts in its place is not read, and does not stop the bootstrap either. If S3 names no version, or says `null`, versioning is off, and the script stops.
- **The template is read back all the same,** as a second check. It asks CloudFormation itself, and does not rest on the address having been understood.
- **A change set, in calls of our own.** The script makes one, reads its template with `get-template`, compares, and only then executes it. A change set keeps the template that it was made with, so what was
  compared is what is deployed. It is named by the ARN that AWS gave for it.
- **Not `aws cloudformation deploy --no-execute-changeset`.** That gives the ARN only inside a text for people, and says "no changes" in one too. It also picks the file's name by its MD5, and uses a file
  of that name that is already there, unless it gets `--force-upload`. With calls of our own the answers are JSON.
- **They are compared exactly,** but for line ends after the last line. CloudFormation gives characters outside ASCII back as `?`. To let those pass would let a changed one pass too. So rdk writes them in `roles.yaml` as
  YAML's escapes, such as `\u00fc`, which say the same. `permissions.json`, which the approver reads, has them as before.
- **When nothing changes,** CloudFormation makes a change set that failed, and says so. The script then compares the hash of the template that the stack has, its output `TemplateSha256`. Otherwise an
  older template, put in place of this one, would look like a run where all was well.
- **A change set that is not executed is deleted,** also after Ctrl-C. Only one that AWS makes in the moment of the Ctrl-C can stay, and nothing executes it. No stack ever is. A new stack stays, empty, as `REVIEW_IN_PROGRESS`, and the next run uses it, as before.
- **`RolesVersion` and the bucket's profile stay as they are.** `roles.yaml` is the same, byte for byte, unless a definition's text has a character outside ASCII. Then its hash is another one, and the pipeline
  asks for a bootstrap.
- **`rdk apply` refuses a template of over 1,000,000 bytes.** IAM's limits on each policy stay, and are reached long before that.

**Not chosen.** Compact JSON: it would save about 7,900 bytes, but nobody could review it, and it would fill up again. A second stack: it would move policies that live projects use. The bucket only for a long template: two
ways, of which the second is seldom tried. A bucket of its own: one more thing to make, and to remove. Deleting the file after each run: the bucket has versions, so it would stay all the same.

**Residual risk / still open.**

- **The console does not compare.** It sends the file through a bucket of its own, `cf-templates-…`. The README says so.
- **Whoever can delete versions in the bucket can stop a bootstrap,** by deleting this one in the moment before CloudFormation reads it. So can someone who turns versioning off. Nothing wrong is deployed. Such a person can change every project's state too.
- **`dns-roles.sh` still sends its template in the call,** as that is small and the same for every project.
- **The live test in AWS passed** on 2026-12-30, with two environments in one account. CloudFormation gave a template of 45,390 bytes and one of 54,692 back byte for byte, and read the version that was named in the address. A file that was
  overwritten right after it was sent was ignored, and ours deployed. A wrong template that did reach CloudFormation was refused, for a new stack, for one that was there, and when it was the deployed one, and nothing was executed. When nothing
  changes, the change set is `FAILED`, with "The submitted information didn't contain changes. Submit different information to create a change set." IAM's simulator refuses a project's roles the prefix.
- **Not tested:** that CloudFormation gives characters outside ASCII back as `?`. The template has none, so nothing depends on it. An escape does reach IAM as the character.

---

## DD-74 — A bucket can lock its new files

**Decision (the user's, 2026-12-31).** A policy can lock every new file of a bucket for a number of days, with S3 Object Lock. By default no bucket has a lock. The design is
`docs/superpowers/specs/2026-12-31-locked-files-design.md`.

**Why.** Versions bring back a file that was replaced or deleted, but whoever may delete a version can delete all of them. The deploy role could, and so could a script that was wrong.

- **`lock` in a `policy/s3-bucket` has a `mode` and `days`**, by type of environment, and a bucket picks an entry with `lock_policy`, as for retention (DD-36).
- **"Disabled" is a mode, and the default policy** (the user's). So `rdk explain` says it, a bucket can opt out of a project's default, and one type of environment can go without.
- **`days` without a mode that locks is an error**, as is a mode that locks without `days`. Someone who forgot the mode would think that their files are locked. In the schema, `When` can now say `Not` as well as `Is`.
- **The modes are S3's own, and nothing says who may bypass one.** Names for that were tried and dropped (the user's). S3 only sees a permission, and knows no administrators. The bucket's policy could refuse
  the bypass to everyone, but whoever has every permission can change that policy.
- **The deploy role never gets `s3:BypassGovernanceRetention`**, whatever a definition asks for. It had it, with the rest of `s3:*` on the project's buckets. So `RolesVersion` went up.
- **A function cannot bypass a lock either.** The permissions boundary allows it neither that nor to delete a version.
- **The lock is for the whole bucket**, as S3 has no default for a folder. Files that are there already get none.
- **A bucket with a lock and no versions is refused.** S3 cannot do it.
- **rdk warns, and does not refuse, where old versions should go before the lock ends.** S3 keeps them until then. Nothing is lost, but the retention does not say how long they really stay.
- **The plan in a pull request warns** of a new lock, which is permanent, of compliance mode with its days, and of a lock that goes or gets weaker.
- **A bucket in use gets the lock in place**, and what uses the bucket waits for it.

**Not chosen.** A lock in the retention's entries: a folder has those too, and cannot have a lock. Event holds and legal holds, or a lock for one file: nobody has asked for one.

**Residual risk / still open.**

- **The S3 console asks for the bypass by itself.** So in governance mode, someone with every permission can delete locked files there as if there were no lock. Compliance mode stops that.
- **A wrong number of days in compliance mode cannot be put right** for a file that has it.
- **`versions: false` after a lock was removed** is not caught by `rdk apply`, which does not know what was deployed. S3 refuses it, and the deployment fails.
- **Letting one function delete locked files** is a later step. It cannot work in compliance mode.
- **An upload without a checksum is refused** once a bucket has a lock (seen in AWS, with signed links, for a whole file and for a part). So a link that was signed without one stops
  working. rdk signs no links, so all it can do is say so, in the plan and in the README.
- **Tested in AWS on 31 December 2026,** with a lock of one day: adding it to a bucket in use, both modes, the refusals, upload links, and turning it off again. Not tested: a lock of more than two days, a
  file after its lock has ended, and the S3 console.

---

### Fault scorecard (see `alternatives.md`)

| Fault | Status |
| --- | --- |
| #3 Delete-and-rewrite over stateful infra | Mitigated by DD-1/DD-2; residual: address stability (evolution tests + `plan` gate) |
| #6 Managed-vs-editable code boundary | Addressed by DD-3; residual: interface-based contract, orphan handling |
| Copier-style merge conflicts | Closed by DD-3 + DD-4; residual: manifest/hash guard for outside-managed files |
| #7 Extension / escape hatch (the 20%) | Addressed by DD-5 and DD-23; residual: what a module does is its author's claim |
| #9 Connections model / consistency / diagram | Addressed by DD-6; residual: non-local readability (`rdk explain` says nothing of connections), provider-constraint validation |
| #4 Policy precedence matrix | Addressed by DD-7 (single ordered stack); residual: intra-layer policy conflicts |
| #5 Improved Defaults layer | Addressed by DD-7 (pins bounded to "default was winning"), not built, which is accepted for v0.x (DD-25); residual: overlap with DD-2 module-version pinning |
| #12 AI-friendly (traceability) | Half-addressed by DD-7 and DD-31 (`rdk explain`, provenance); residual: broader "helpful output everywhere" is cross-cutting |
| #8 State management | Reframed by DD-8 (apply generates; a generated pipeline deploys + owns state); residual: bootstrap chicken-and-egg |
| #2 Uniformity vs env divergence | Resolved by DD-9 — constraint kept *by design*; variation is values-only (policy/flags/selectors); residual: flag & selector mechanisms, idle-cost tail |
| #1 Scope (five tools at once) | Addressed by DD-11 — v1 = sequenced multi-PR "compelling minimum"; residual: still large, execution risk managed by phasing |
| #10 Multiple definition formats | Addressed by DD-11 — v1 is YAML `kind:` only; OpenAPI/GraphQL deferred |
| #11 Go/AWS-only narrowness | Accepted by DD-11 as the deliberate wedge; residual: adoption reach vs Encore/Nitric |
| — Pipeline escape hatch (new) | Added as DD-10 (generated pipeline calls seeded user hooks) |
| — Cross-resource references (new) | Added as DD-12 (structured refs compile to `${…}`; expressions stay banned) — amends philosophy rule 9 |
| — Authoring assistance (new requirement) | Added as DD-13 (schema/starter/skill/readme all projected from one rich kind schema) — clarifies philosophy rule 3 |
| — Outside-files manifest (DD-4 residual) | Resolved by DD-14 (three-way hash comparison; hard errors; clean stale files deleted) — adds philosophy rule 13 |
| — Bootstrap chicken-and-egg (DD-8 residual) | Resolved by DD-15 (generated CloudFormation stacks + script; plan/apply role split; shared state bucket) |
| — External policy sets (new, deferred) | Shaped as DD-16 (vendored, semver-tagged, hash-locked; never fetched at apply); built by DD-79 |
| — Module distribution (DD-2 residual) | Ratified in PR-1: vendored via `go:embed`; module version ≡ rdk version |
| — Recent-Go policy (new) | DD-17: rdk targets recent Go for itself and managed projects; no old-toolchain support |
| — Deployment data (new) | DD-19: per-repository committed files; one JSON per deployment; everything else data-free; copies add a file and conflict on nothing |
| — Bucket names (new) | DD-20: S3's account regional namespace by default, per-bucket opt-out, one length limit for every region, no fallback |
| — Escalation through created roles (new) | DD-22: an IAM path from the naming policy and a permissions boundary on every role; residual: taking over buckets whose tags do not count, account-wide reads |
| — Upgrades (new) | DD-25: a release is a tag; a workflow started by hand numbers and publishes it; an older rdk refuses a newer one's files; CI upgrades every golden project |
| — An unprotected main (new) | DD-26: a ruleset made by `github.sh`, with one required check that sums up the pipeline |
| — Everything left behind by a new name (new) | DD-27: `rdk apply` refuses a new project name, account, region or state prefix without `--allow-renames` |
| — Names of the types (new) | DD-28: `dev`, `stage` and `prod`; the pipeline stops at any other |
| — A value that differs between environments (new) | DD-29: named sizes in a `kind: policy/lambda`, by type of environment; DD-30: defaults for what a definition leaves out; DD-31: `rdk explain`; DD-36: a kind of policy for each kind, and named retention and storage for buckets; DD-74: and named locks |
| — A function's own values by environment (new) | DD-38: in the definition, by type of environment, and for a function's `variables` only |
| — Injected file handling (new) | DD-18: all FS access via `internal/repofs` (os.Root-rooted, injected, faked); centralizes security/determinism/atomicity |
| — One caller reaching another's data (new) | DD-37: credentials for one call, which AWS narrows to what a function's `limits` say of its caller; DD-51: or of what its path names; residual: a role that names another account, code that means to get round it, and direct invocation |
| — Projects that find each other (new) | DD-43: addresses in SSM Parameter Store, where the naming policy says; missing is a warning; residual: a false address, and what a module's output holds |
| — Work that is lost, or tried for ever (new) | DD-44: each message succeeds or fails alone, and is set aside after its last try; residual: SQS deletes everything after 14 days |
| — A queue that is stopped and forgotten (new) | DD-73: an alarm, and a line in each plan; residual: SQS deletes what has waited for 14 days |
| — An alarm that nobody gets (new) | DD-58: `rdk apply` refuses an environment whose alarms send and that names no topic; DD-47: the pipeline warns while the topic has no confirmed subscriber; residual: nothing looks between two runs; DD-65: a CDN's alarm also tells if the function behind it does not answer |
| — A call that is open by accident (new) | DD-39: `rdk apply`, the generator and the module each refuse one; a connection names the calls it may make; DD-46: a login token always needs one scope; DD-48: one route is open on purpose, for the API's document, and the deploy role may open others; DD-56: the document can open one call by name, with a reason and a limit; residual: Terraform of a project's own can open a route, and the boundary cannot tell one API from another |
| — A function that may use every AI model (new) | DD-41: a profile for one model, and a policy for that alone; residual: global profiles are not tried in AWS |
| — A bucket shown to everyone by accident (new) | DD-54: the CDN and the bucket have to name each other; residual: what is put in the bucket |
| — A domain that only some environments have (new) | DD-55: a zone is `route53`, `by-role` or `none` in each environment, and `none` is said on every apply; residual: a change of a name needs two bootstraps |
| — Something that breaks when nothing was deployed (new) | DD-82: tests that run all the time in every environment, with an alarm when they fail or stop; residual: they run inside AWS, and a site is asked for its front page and not opened in a browser |
| — Nobody sees how the project is doing (new) | DD-62: one page with every alarm, and graphs that follow the definitions; residual: somebody has to look |
| — One person's search that finds another's things (new) | DD-67: `limits` hold a caller to an index of their own, and none may list the indexes; residual: only where the definition has a limit |
| — Rows that a fault deletes (new) | DD-75: every table can be restored to any second of its last 35 days, unless a policy says fewer; residual: an administrator copies rows back by hand |
| — A page that hears what is not for it (new) | DD-60: a check in Go for each channel, which refuses until it is written and whenever it fails; residual: it runs once, so someone who loses access hears more until the connection ends |
| — A page that breaks when a new version comes (new) | DD-59: `index.html` last, and old files stay for 30 days; residual: files that keep their names are replaced one after another |
| — A page that is empty though its API works (new) | DD-63: the pipeline opens the site in a real browser after each deployment; residual: only in Chromium, and without Cognito's own login pages |
| — A web page that may use what it should not (new) | DD-57: each page is listed in full, by type of environment, and none on the developer's own computer in `prod`; residual: CORS holds back browsers only |
| — A login that a project weakens by accident (new) | DD-42: every security setting of a user pool is fixed; residual: each app has to log out of the login page itself |
| — What any branch can read (new) | DD-34: no `ReadOnlyAccess`; a list of settings, and a denial of what is stored; a definition can open its own plain parameters |
| — An API that does not say what it takes and gives (new) | DD-50 and DD-53: the check of its document asks for it, with a limit for each part of a request; residual: vacuum's rules skip calls of any method |
| — A secret with copies in the repository and the state (new) | DD-61: rdk makes it empty, a person sets it, and only connected functions read it; residual: what the code does with it |
| All faults #1–#12 now have a decision | #12 traceability solved; broader AI-friendly output remains cross-cutting |

---

## DD-69 — Names for APIs

**Decision (the user's, 2026-12-30).** An `http-api` can ask a `dns-zone` (DD-55) for one name, such as `api.example.com`. The design is
`docs/superpowers/specs/2026-12-30-api-names-design.md`.

- **AWS's own address stays open** beside the name, and there is no setting for it. Both have the same checks, limits and log, so closing it would protect
  little. It would break functions, other projects until they are deployed again, and pages that have the old address.
- **A function gets AWS's address, and the tests and other projects get the name.** A function that answers an API and also calls it cannot wait for the
  API's name, as Terraform would have a cycle. Tests use the name so that a deployment shows that it works.
- **One name for each API, and the whole host.** With a path before the calls, the document would no longer say where they are.
- **Changing or removing a name warns, and does not stop.** Nothing is lost for good, unlike a login name, which takes people's passkeys with it.
- **`bootstrap.sh` makes the role that API Gateway needs in the account**, `AWSServiceRoleForAPIGateway`, if it is missing and an API has a name there. It shows the
  role and asks. So the pipeline may not make service-linked roles. Nothing deletes it, as every project of the account shares it.
- **The apply role is held to the tags of a name**, as for an API, and not to a list of names. AWS's request that makes one has no name in its ARN.
  For that request AWS shows only the tags in it, and not as the new name's own (measured), so it has a statement of its own (`CreateApiNames`).
- **Nothing needs an A record above the name.** Only Cognito asks for that.
- **The tests after a deployment wait for a new name**, for up to two minutes: while DNS has none, or a server of API Gateway still shows its own certificate (measured). Only then was
  nothing sent, so no other error is tried again.
- **The log says which host was called** (`domainName`), to show who still uses the other address.
- **A name answers over IPv4 and IPv6** (2026-12-31): it is `dualstack`, with an AAAA record beside the A one. A live name changes in place. AWS's own address stays with IPv4, as AWS lets the
  two differ and nobody asked for more there. A login name has only an A record: AWS documents no IPv6 for Cognito's domains.

**Not chosen.** An API mapping with a path. Routing rules, which send requests to REST APIs only. A TLS policy with post-quantum keys, which AWS has for REST
APIs only. The name in functions' variables.

**Residual risk / still open.**

- **The live test in AWS passed** on 2026-12-31, in both types of zone, with the roles as they are here. It found three faults. Two are corrected: the leave to make a name, and the tests' client, whose
  second try was tested here and not in AWS. The third is the next point. The design has the numbers.
- **A deployment that is cancelled while AWS makes a mapping can leave one that Terraform does not know.** The next then fails with `ApiMapping key already exists for this domain name`
  (measured). Taking the name out of the definition and deploying, and then putting it back, puts that right with the pipeline's own role (measured). `docs/errors.md` has it.
- **The old name stops at the start of a deployment that changes it**, and the new one works some minutes later, once its certificate is proved.
- **AWS makes, changes or deletes one name every 30 seconds in an account.** Several in one deployment rely on the provider's retries.

---

## DD-52 — Web apps in TypeScript, and packages in a box

**Decision (the user's, 2026-12-30).** `kind: typescript` is a static web app that the pipeline checks, tests and builds once, from exactly the
packages in its lock file. The code of a package runs only in a container that has no network, no tokens and nothing to change. The
design is `docs/superpowers/specs/2026-12-30-typescript-design.md`.

**Why.** An app of this sort has dozens of packages by people whom nobody here knows, and one that is taken over looks first for tokens. In a pipeline
that deploys, and on the computer of whoever has the AWS login, it would find them.

- **rdk picks the tools, their versions and their settings** (the user's). An app that needs a plugin of Vite or the linter waits for rdk. An app cannot list
  the tools itself, so that there is one version of each, which rdk was tested with.
- **The kind makes nothing in AWS**, and no permission. What publishes the app is another kind's work (superseded by DD-59: the pipeline publishes it, if the definition
  names a bucket).
- **The box is the same on a laptop as in the pipeline**: Docker or Podman (the user's), with the image of Node by its hash. No network, no
  privileges, no variables from outside, a copy of only the app's files that cannot be written to, and limits on memory, processes and the size of a
  file. Only plain files and directories are copied out, once the container has gone.
- **`typescript.sh dev` shows the app while somebody works on it** (the user's), and Vite is in the same box, with no network at all. It answers at a Unix
  socket, in a small volume in memory. A second container has the other end and the only port, on 127.0.0.1. It holds nothing but rdk's relay. So a
  package finds no gateway, no DNS and no address, and old versions of Docker and Podman give the same box. An internal network of Docker's was the first
  plan. Docker closes that fully only from version 28, and Podman differently.
- **pnpm gets the packages, and runs nothing of theirs.** It works in an empty directory with rdk's settings, since a project's own can switch off all
  that follows. `npm ci` does not hold a lock file to the 7 days.
- **The lock file is checked twice.** First its text: only exact versions of the npm registry, with a hash. Then pnpm makes it again from what the registry
  says, and it has to be the same. That finds a package under the name of another, and a hash that was changed.
- **A version has to be 7 days old**, unless the definition names it, with a reason.
- **TypeScript itself, pnpm, oxlint, oxfmt and osv-scanner run outside the box**, as they run no package's code. They are programs with a pinned hash, like the
  other tools (DD-32).
- **oxlint and not Biome.** Biome did not find an unchecked `any` from `JSON.parse`, or `new Function`.
- **`.osv-accept` works as `.govulncheck-accept` does.** A malicious package cannot be accepted, and fails even if only the development uses it. Another vulnerability there
  is a warning, as it is not published.
- **The build is a job of its own**, apart from that of the Go functions, with no AWS access and no cache. Plans and deployments wait for it. It is skipped if
  no definition asks for it, and then, and only then, do they go on without it.
- **The image comes from Docker Hub.** Node's official image is made for there, and a laptop asks for it once for each upgrade.
- **`RolesVersion` stays as it is.**
- **There was no live test in AWS** (the user's), as nothing of this is deployed.

**Not chosen.** npm, for the reason above. Running the tests on the computer itself with a list of what is allowed (Node's permissions, or macOS's
sandbox): neither is meant to hold code that wants out. A container for the pipeline alone: the laptop is where the login is.

**Residual risk / still open.**

- **What the app does in the browser.** A bad package that is published runs in the page. With `dev` that page is in the browser of whoever works on it:
  it can send out what is typed there, and see the cookies of other programs at `localhost`, as a cookie has no port.
- **The editor and the hooks** can run a package's code outside the box.
- **A fault in Docker or Linux** can let code out of a container.
- **oxfmt is not at version 1**, so an upgrade of rdk may format files differently.
- The rest is in the [backlog](backlog.md#b41-web-apps-in-typescript-what-is-left).

---

## DD-75 — Backups of tables

**Decision (the user's, 2026-12-31).** Every `dynamodb-table` has AWS's point-in-time recovery, for 35 days, unless a policy says another number of days or `none`. An administrator restores.
The design is `docs/superpowers/specs/2026-12-31-table-backups-design.md`.

**Why.** Deletion protection keeps a table, and not its rows: a fault in a function can still delete or overwrite those. AWS charges by the size of the table and the same for any number of days, so the default policy has the most.

- **`backup_policy` names what a policy has under `backup`,** by DD-36's rule for names, with one setting, `days`: 1 to 35, or `none`. It can differ by type of environment. There are no words such as `week`.
- **On by default in every environment, `dev` too.** It costs a little for each GB, and nothing for an empty table. This changes tables that are deployed already, which the release note says first.
- **The plan in a pull request warns when backups are turned off or kept for fewer days** (the user's). AWS drops the older history at once. It names every such table, also in Terraform of the project's own, and nothing is refused.
- **Restoring is a list of steps in the README, for an administrator** (the user's). The restored table is a second one, and rows are copied back from it.
- **The apply role gets `dynamodb:UpdateContinuousBackups` and nothing else,** in `EventsPolicy`, as the inline policies are nearly full. It still cannot make, export or restore a copy, and no role reads or writes rows (DD-34). `RolesVersion` is 38.

**Not chosen.** Refusing a change that loses history: the rows stay, and a project may have promised to keep less. A command that restores: rdk never touches the cloud, and the pipeline's roles would need the rows. Copies by a
schedule, which cost more to look after and go back only to the moments when they were made.

**Residual risk / still open.**

- **IAM cannot tell turning backups on from turning them off.** So merged Terraform can turn them off, and only the warning and the review stand before that.
- **AWS keeps the last state of a deleted table for 35 days, even if the policy says fewer.** Only a table whose backups are off when it is deleted leaves nothing. The README says so, for projects that promise to erase data sooner.
- **A project can go on with a restored table only under the old name** (DD-76).
- **The backups are in the same account and Region as the table,** and go with the account.
- **A live test passed on 31 December 2026**, with the real deploy roles: the README's steps brought back rows, and a deleted table. Not tried: a provisioned table, a large one, and a deployment through GitHub.

---

## DD-76 — A restored table takes the old one's name

**Decision (the user's, 2026-12-31).** There is no setting for which copy of a table is in use. If a whole table has to be put back, an administrator replaces it with the good copy under the same name, by steps in the README, and the next
deployment does the rest.

**Why.** Restoring "isn't a function of definition of infrastructure or code" (the user). The definition says that the project has a table, and that is as true after a restore as before it. Terraform knows a table by its name, so it
takes the restored one for the old one, puts its settings back, and connects its events again.

- **Both tables are backed up first,** as AWS cannot rename a table, so the damaged one has to go before the good one can have its name. Its backup is the way back, and stays until somebody deletes it.
- **The administrator turns on two things,** the tags and deletion protection. The apply role goes by the tags, and AWS refuses deletion protection and a stream in one change, which is what Terraform would ask for.
- **Functions are stopped with a limit of 0 on how many run at once.** rdk sets no such limit, so the next deployment takes it away.

**Not chosen.** A setting in the deployment file, with the table in use and those to keep. It worked against a stand-in for DynamoDB, and would keep the old table and avoid the gap. But it puts an operation in the definitions, and every
project would carry it for something that few ever do.

**Residual risk / still open.**

- **The table is gone while AWS restores it,** which is minutes for a few rows and can be hours for a large one.
- **A deployment halfway makes an empty table with the name.** Only the README says to wait. The restore then fails, as the name is taken, and the backups are still there.
- **The table's history starts again.** Before that there are only the backups.
- **Tried in AWS on 31 December 2026,** with the README's commands, on a table of 21 rows that sends events to a bus: to the good copy, and back to the damaged one. The table was gone for some 3.5 minutes each time. The
  deployment changed it in place, connected its events again and started the stopped function, and the next plan was empty. An event sent just after it took more than 40 seconds to arrive. The deployment ran from a computer as an
  administrator. Not tried: rdk's own roles, the pipeline, a large or a provisioned table, and a queue's trigger.

---

## DD-77 — Zones that rdk makes

**Decision (the user's, 2026-12-31).** A `dns-zone` can have the type `managed` in an environment. `bootstrap.sh` then makes the zone, in the environment's account. The design is
`docs/superpowers/specs/2026-12-31-managed-zones-design.md`. It is part 2 of DD-55.

- **An administrator's script makes the zone, and the pipeline never does.** To the roles, the pipeline and Terraform it is the same as `route53`, so no permission is new, and `RolesVersion` stays.
- **Each zone has a CloudFormation stack of its own,** as environments share a zone and it outlives them. The zone stays when its stack goes.
- **Only the stack says that a zone is ours.** It has the domain, the repository's number and the zone's id. The tags say in which Region to look. A zone without a stack of ours is never touched (the user's:
  what exists is investigated, and not deleted).
- **The tags are `rdk:project` and `rdk:zone-stack`, and no `rdk:environment`** (the user asked that they stay right). Any environment's name would be wrong for the others, and would change with each bootstrap.
  Nothing in the tags changes with the definition's name, the state profile or rdk's version. `bootstrap.sh` puts them right if the stack is certain, and otherwise stops.
- **A deployment stops if the zone isn't connected** (the user's), before it changes anything. This holds for `route53` too. Only `none` leaves names out.
- **The servers of the zone above are asked directly,** as resolvers remember for some time that there was no answer.
- **A domain that has name servers already needs a person's yes,** which no option can give (the user's). A new domain has its registrar's, so it can't be an error.
- **rdk never deletes a zone** (the user's). `bootstrap.sh` lists the ones that nothing uses, with what they cost.

**Not chosen.** The zone in a roles stack, which is of one environment. The stack in one fixed Region, which an organization may block. Taking over a zone that exists. AWS's paid guard against deleting records in use, at US$5.00 a month.

**Residual risk / still open.**

- **The live test passed on 2027-01-01**, with the roles as they are here. The design has the results. Not tried: a zone shared by environments in two Regions, and the pipeline on GitHub.
- **A person sets the NS record above.** rdk doing that, and DNSSEC, are in the [backlog](backlog.md#b27-domain-names-what-is-left).
- **If the tags are gone and the stack's Region is no longer one of the project's,** the script can't find the stack, and stops. A person puts `rdk:zone-stack` back.
- **An answer of some of the zone's servers is enough** to count as connected.

---

## DD-78 — Data classifications

**Decision (the user's, 2027-01-01).** A project can name its data classifications in a `policy/data-classification`, and gives one to everything that
handles data, with `data_classification`. `rdk apply` reports data that would go to a classification that it can't become, to everyone, or to a Region
where it may not be. The design is `docs/superpowers/specs/2027-01-01-data-classification-design.md`.

- **The goal is to stop accidents** (the user's): it does not stop a determined bad actor, and the documentation says so. rdk believes what the definitions say.
- **rdk compares the two ends of each connection** (the user's), and does not follow data through functions. So every kind that handles data has the
  one field, and a message can name both files.
- **A classification lists what it `can_become`.** A strict ladder can't say that health and payment data are both sensitive, and neither above the other.
- **A classification changes only on a connection** (the user's), with a reason and what it is lowered from. What a function returns is a connection too, `$output`.
- **There is no exception for a connection:** `not_allowed`, `upgraded` and `open_to_everyone` are accepted where the data goes, with a
  statement that names what it lowers from. A statement that is no longer needed is an error.
- **Between two ends, the narrowest level counts, and the strictest of two that are as narrow,** so that nobody makes a rule for one kind laxer by one for another.
- **A CDN's bucket becomes a connection** (the user's), as nothing would compare the two otherwise.
- **Each kind says in its code where its data is, over which TLS, and with which logs,** for one environment. A missing answer fails rdk's tests, and so does a log group that
  a module makes and the kind doesn't name. `rdk apply` compares that with the classification for every environment of every deployment file.
- **Terraform checks what only AWS knows,** the Regions of a cross-Region model. It reads them from the profile that it makes itself, as the deploy roles may not read AWS's own
  profiles. So a new model is found in the deployment, after its profile is made and before a function may use it, and an existing one in the plan.
- **AWS holds functions and step functions to their Regions as well,** by a denial in its own role of every call where `aws:RequestedRegion` is another. A denial also holds against what a connection or an
  access policy allows, and it takes no room in the permissions boundary. Models are let through, and so are global services, as AWS counts a call to one as a call to us-east-1.
- **Everything that rdk creates is tagged with its classification** (the user's), and with `rdk:none` if it handles no data (the user's). No classification can have that name.
- **Projects without classifications see no difference,** apart from the CDN's bucket.
- **Shared policies (DD-79) can carry classifications and levels, but no exceptions.** The narrowest level holds, and for the same scope the project's own
  comes before a shared one. So nobody undoes a source's rule for one kind by a level for the whole project.

**Not chosen.** A list of allowed Regions for the whole project: it can't tell a public page from private mail. Following data through functions: the
messages would be about a chain, and not two files. OpenAPI's registered `x-data-classification`, which is about single fields and masking.

**Residual risk / still open.**

- **It checks definitions, and not code or data.** A wrong classification is believed, and a function can send to the open internet.
- **A user pool's email and login pages** can leave the Regions, and are only listed in the generated README. So is what custom Terraform and hooks do.
- **The limit on a function is for the calls that it makes itself.** `aws:RequestedRegion` is the Region that is asked, and not where a service then sends data, such as a bucket's replication.
  A function that may take another role by STS isn't held in that one. Only functions and step functions have the limit, and the tests of `scheduled-tests` (DD-82): the roles of tests on GitHub and of rdk's own relay have none.
- **All three parts are built.** Encryption had only one value, so nothing could be found. DD-84 adds `own-key`, and the finding.
- **What a kind or a statement says of its connections is believed.** Each kind says in its code which connections carry data, and rdk's tests fail if one
  doesn't. A value that custom Terraform takes with `ref` counts as an address, and a test login as reading, though a page can send, too.
- **Another project's APIs that take this project's logins** aren't seen. They matter only for what `browser-tests` show.
- **Not tried in AWS yet.**

---

## DD-79 — Policies that several repositories share

**Decision (the user's, 2027-01-01).** A definition of `kind: external-policies` takes the policies of one git repository on github.com, at a tag. `rdk fetch` copies them to `rdk-fetched/<name>/`, and `rdk apply` reads only the copies.
The design is `docs/superpowers/specs/2027-01-01-external-policies-design.md`. It supersedes parts of DD-16.

**Why.** Someone with several repositories had to copy the same sizes, defaults and retention into each, and the copies drifted apart. The parts were there already: `rdk fetch` keeps copies of other projects' files (DD-48), and every value of a
policy knows where it is from (DD-31).

- **A shared default comes after the repository's own, for each type of environment by itself.** So `{ default: 7 }` in the repository also takes the place of a shared `{ prod: 365 }`. `rdk explain` and the generated README show that.
- **An entry with a name, such as a size, cannot be replaced.** The same name in two places is an error that names both files, as for two policies of one repository. If a repository could change what `large` means, the shared name would mean nothing.
- **Two sources that give a default for the same setting and type are an error,** unless the repository's own policy gives it. There is no order between sources that anyone could guess.
- **A source has only policies in its `rdk/`,** and `config.yaml` and `deployments/`, which are passed over, so `rdk init` and `rdk apply` work in it. It is checked by itself: each entry has a value for every type, and a default names only entries of
  the same source. So it works in every repository or in none.
- **Policies are found by their kind's prefix,** so a later kind of policy can be shared at once.
- **The archive of the tag is a stranger's.** rdk reads it in memory, and takes only the files directly in `rdk/`. It refuses links there, unsafe paths and names, and more than it expects: 32 MiB, 256 MiB unpacked, 100 policies, 256 KiB for each. It runs
  nothing, writes all or nothing, and quotes the archive's text in messages.
- **The record beside the copies** has the repository, the version, the commit and a hash of each file. `rdk apply` stops if the definition names something else, or if a copy was edited.
- **The check of a pull request compares the copies with the tag.** Only it can see that a tag was moved. A source that it cannot read is a warning, as the pipeline has no login of anybody's.
- **What a repository replaced is one function's answer** (`settings.Table.Replaced`), so that the README and a later audit report say the same.
- **No role changes,** and `RolesVersion` stays.
- **The weekly run keeps one issue while a source has a newer version,** with the steps to take it (`policy-versions` in `rdk-security.yml`). Versions are tags, so it reads those and not GitHub's releases, and passes over any that is not
  exactly of the form `v1.2.0`. One issue for all sources is simpler than one for each, and nothing would close that of a definition that was removed or renamed.
- **It warns, and never fails, if GitHub does not answer,** and then does not close the issue. A repository that GitHub does not show it (a 404) is left out instead: a private source is always so, and would keep the issue open for ever.
- **The job, its action and its script are only in a project with such a definition,** so nothing changes in the others.

**Not chosen.** Branches, whose content changes. Rules that a repository cannot override: it can always remove its source, so rdk cannot hold it to them. An order between sources. A lock file for all sources, which would conflict in git.

**Residual risk / still open.**

- **A repository takes a new version only when somebody changes the number.** The weekly run says that there is one, but not for a private source.
- **When the last definition goes, its job goes too, and an open issue stays.** The issue asks for it to be closed by hand. Any other way would put the job in every project.
- **The record can be forged with the copy.** For a private source, the pipeline cannot see that, and only the review of the pull request stands before it.
- **The copies are public in a public repository,** also those of a private source.
- Other git hosts, and sharing anything but policies.

---

## DD-80 — Step functions

**Decision (the user's, 2027-01-01).** `kind: stepfunction` runs a job in steps, with AWS Step Functions. The steps are in a file of the project's, in AWS's own language, as an API's calls are in an OpenAPI document. The design is
`docs/superpowers/specs/2027-01-01-stepfunction-design.md`. It is built in three parts. The first has functions as steps, and functions and schedules that start a job. The second has steps that use other things without a function. The third has events, in both directions, and
what starts a job from outside the project.

- **`x-rdk-function`, `x-rdk-input` and `x-rdk-output` in a step** say which function it calls and with which Go types, as in an API's document. rdk takes them out, and adds the function's ARN, what is sent and the retries.
- **A steps file has the whole language,** but for what needs more permissions than a role has yet. rdk names that, and does not let it through.
- **rdk reads the steps itself, without AWS** (philosophy 2), and names the file and the line. AWS's own check runs in the plan. It runs only if the steps have nothing that is still to be made, so they have each function's ARN made of its name. That
  also lets a function start the jobs whose steps call it, which would else be a loop in Terraform.
- **A step can use anything that the definition connects to, without a function** (`x-rdk-connection`), and the role gets what a function's would. rdk fills in which table or bucket it is. It knows what a step can do with each kind, and refuses the rest.
- **For things that rdk does not manage the author writes the permissions** (`extra_permissions`), and an administrator approves them, as the `access` of a custom Terraform module. rdk does not guard what they allow beyond that. So such a step may wait for the end of a job
  (`.sync`), which a step with a connection may not: it needs a rule of AWS's that the whole account shares. `iam` stays refused.
- **A step never reads a secret,** as AWS keeps what each step got. So `http:invoke` is refused too, whose login is in one.
- **A step without a function is not tried again after an error that cannot get better.** S3 is the exception: its refusal to replace a file has the same name as a busy S3, so that is tried again for a minute or two (found in the live test). Otherwise it has the default policy, and its connection takes no `retry_policy`. Its own `Retry` replaces both.
- **Each step has a method,** and a step that waits gets a `step.Token` as well. The answer comes from a function with the profile `answer`, through a generated package with one Go function for each such step.
- **An event starts one job, and the job's input is the event itself** with its name, change, ID and time, and not the list that AWS's own target for a step function gives. So rdk uses a universal target, which makes the call with an expression.
  The step function shares the rest with a queue that gets events: the connection's settings, the role, the queue of undelivered records, the alarms and the chain of subscribers (DD-64).
- **An event can start a job twice, and rdk does not prevent it.** With the event's ID as the job's name, a repeat after the job ended would be refused, tried for a day, and set off a false alarm. The ID is in the job's input, so an author can guard against it.
- **A step sends an event in the form of a table's relay,** with the change `sent` and an ID that is the same for each try. The author writes only what is in it. One name has one sender on a bus. AWS's call is a success even if the bus refused the event, so rdk tests the answer in the step's `Output`, and the step fails.
- **A subscriber has the step function's ARN made of its name.** What sends to a bus waits for the bus's last subscriber. With the real ARN, a step function that sends to a bus and also listens there would wait for itself (shown with Terraform).
- **`starters` are one role each** for a rule or a role outside the project, which can start that step function only, and with a trust for that one rule or role only. **No administrator approves them** (the user's decision): the review of the definition is what there is, and the README says so.
- **The method's name goes to the function with each call.** A job keeps the steps that it started with, and a deployment can take a step's route away while old jobs still need it. rdk's code then finds the method by its name, for as long as it is there.
- **Every step is tried again unless it says otherwise.** Without that, AWS ends the job at the first error. The waits of a queue are the model: 1, 4, 16 and 60 minutes. A wait for an answer that ran out is not tried again, as that would double the time that the author gave.
- **A step that waits for an answer needs a time limit.** Without one AWS waits for a year.
- **One alarm for each step function,** for jobs that failed or ran out of time. A job that someone stops is in neither number.
- **An express step function logs its errors, without what a step got or gave,** as AWS keeps no history of its jobs. A standard one has no log.
- **A standard step function's role can be used by that step function only. An express one's can be used by any of the same account and Region,** as AWS refuses each step of an express job if the role's trust has the name: what it gives as
  `aws:SourceArn` then has no name in it (measured on 2027-01-01). Whoever makes a step function with that role still needs `iam:PassRole` for it, which a deploy role has for its own environment only.
- **It can be deleted only with the tag `rdk:deletable`,** as AWS has no protection of its own.
- **`EventsPolicy` has the permissions,** and `RolesVersion` is 40. It has 3,852 of 6,144 characters at the longest names, where it had 3,238. The apply role's own policies have 9,591 of 10,240, where they had 9,568, and the plan role's 4,868, where
  they had 4,683. (DD-81 has the sizes since.) They cover all three parts, so that nobody has to bootstrap for the next two. No role can read a job, its history or what it was given.
- **The boundary has 5,062 of 6,144 characters,** where it had 4,632. So 1,082 are left for a repository's own statements (`access`).

**Not chosen.** Steps in the definition, in words of rdk's own: a second language to learn, that would always lack something. Steps in Go, which would be a program that rdk has to run to know the graph. An `http-api` that starts a job directly, as nothing would
check the request, and the reply would have the account's number.

**Residual risk / still open.**

- **The live tests of all three parts passed,** and the design has what they showed. The names of some of AWS's errors are still from its rules for such names, and not from a run. Each was deployed from a machine and not by the pipeline on GitHub, and the alarms had no topic to send to.
- **AWS keeps what each step got and gave for 90 days,** and sends what a job got and gave to the account's default event bus. rdk cannot turn that off, and only says so.
- **AWS cannot limit an answer to one step function.** A function that may answer can answer any step in the account whose token it has. The token is the protection.
- **Neither rdk nor AWS sees what is wrong inside an expression** before a job runs it.
- **A job that waits holds up the deletion of its step function,** and the deployment gives up after 5 minutes (measured). The README says to stop such jobs first.
- What a step cannot do without a function is [B53](backlog.md#b53-step-functions-more-steps-without-a-function) in the backlog, and the rest is [B54](backlog.md#b54-step-functions-what-is-left).
- **Some of part 3 is not tried in AWS:** a starter in another account, and an event that waits for hours. An expression in a subscriber that is wrong shows only when an event comes: the live test found one of rdk's.
- **rdk cannot know what a starter sends,** or of which classification it is (DD-78).

---

## DD-81 — Room in the deploy roles' policies

**Decision (the user's, 2027-01-01).** Two more managed policies hold part of what the deploy roles may do, and the roles may do exactly what they could before. The design is `docs/superpowers/specs/2027-01-01-room-in-role-policies-design.md`. It goes on
from DD-22, which made the first three.

**Why.** The apply role's policies were almost full, so the next kind might not have fitted. And what both roles read of most kinds was written twice, once in each role.

- **`SettingsPolicy` has what both roles read beside `ReadPolicy`, once for both:** the settings of alarms, CDNs, live updates, events, schedules and step functions, and what projects publish for each other. It has the denial of every other
  parameter too. Both roles attach it, which a test checks in place of comparing two copies. What is read of a new kind goes there.
- **`ServicesPolicy` has the statements of HTTP APIs,** which were inline. Only the apply role has it. A new kind's own statements go there, whatever the service.
- **`DeleteOwnSecrets` is in `DeployPolicy`** now that it has room.
- **Each statement moved as it was.** The one other change is that `KeepRdk` names the two policies, so the apply role can neither change them nor detach them. The statements of each role were compared with those of the template before, and that was
  the only difference.
- **The naming policy names them,** `<project>-<environment>-rdk-settings` and `<project>-<environment>-rdk-services` by the default.

| Characters, at the longest names and without a domain name | Before | Now | Limit |
| --- | --- | --- | --- |
| The apply role's inline policies | 9,591 | 7,655 | 10,240 |
| The plan role's inline policies | 4,868 | 1,069 | 10,240 |
| `DeployPolicy` | 5,975 | 5,117 | 6,144 |
| `WebPolicy` | 4,762 | 3,834 | 6,144 |
| `EventsPolicy` | 3,852 | 2,929 | 6,144 |
| `SettingsPolicy` | None | 3,837 | 6,144 |
| `ServicesPolicy` | None | 1,226 | 6,144 |

- **Some statements stay inline:** the apply role's other denials, each role's own use of the state, and the zones of domain names, which hold lists of the deployment's. So does `ReadLiveSources` in the plan role, as the apply role may change
  what the plan role only reads there.
- **`RolesVersion` stays at 40.** Roles from the older template can deploy the same Terraform, so an apply goes on. The pipeline warns until an administrator bootstraps again.

**Not done.** The permissions boundary cannot be split this way, as a role can have only one. It has 1,082 of its 6,144 characters left, and [B57](backlog.md#b57-a-second-permissions-boundary) in the backlog has an idea for more.

**Residual risk / still open.**

- **Both roles are refused some things for a moment during the update** (measured on 2027-01-01). CloudFormation shortened the older policies first, and changed the roles up to 19 seconds later. In that time the roles were refused some
  reading, and the apply role a change of an API. Before the update, half a minute after it began, and at the end, every answer was as it should be. So the release note says to run it while nothing deploys or plans.
- **The descriptions of the two policies can never change,** as with the others (DD-22), so they are broad.

---

## DD-82 — Tests that run all the time

**Decision (the user's, 2027-01-01).** `kind: scheduled-tests` runs Go tests on a schedule in every environment, in a function of its own. It connects to what `deploy-tests` can connect to (DD-45, DD-49), and to a `cdn`. An alarm says
when they fail or stop. The design is `docs/superpowers/specs/2027-01-01-scheduled-tests-design.md`.

```yaml
kind: scheduled-tests
name: health
description: Checks all the time that the API answers
connections:
  core:
    - calls: [getStartup]
```

**Why.** The tests after a deployment run once, when something changed. A login or a certificate that expires, a full quota or a broken service of somebody else's breaks a project that nobody touched, and with little traffic nobody notices.

- **A kind of its own, and not a setting on `deploy-tests`** (the user's). One package makes the code for both, and the tests use the same package, so what a project learnt for one holds for the other.
- **Its function has no versions** (DD-83), as only its own schedule calls it.
- **The pipeline does not run them, and they stop no deployment.** (Since DD-86 it does, in a second function, for those that call an API of the project: they test new code, and can end its rollout.) It still compiles, lints and checks them, as all Go code of the project.
- **`rdk-managed/build` compiles them,** and a small program of rdk's runs them in Lambda. A run passes and fails by the rules of `deploy-tests.sh`.
- **How often, and when it is worth a message, are in a policy** (the user's), `policy/scheduled-tests`. The default policy has every 5 minutes in `prod` and every hour elsewhere, and every hour everywhere for tests that log in, as each login costs
  money. Two failures in a row set the alarm off.
- **The alarm counts runs that passed, and not failures.** So a single failure between good runs is quiet, and it is over with the first good run.
- **Fewer runs than that count as fine,** as in a new environment: `IF(runs < 2, 1, runs - failures)`. One failure never sets it off when the policy says two (the user's: "after N failures in a row").
- **Runs that stop are reported.** The alarm then says `INSUFFICIENT_DATA`, and sends that too. To take missing numbers for a failure would send a false alarm in each new environment.
- **Nothing is tried again:** not by Lambda, not for long by the schedule, and not by the tests when AWS refuses a request. The next run is soon.
- **A schedule by a rate,** unlike `kind: schedule` (DD-70), so that AWS starts the first run at once. Nobody cares at which minute they run.
- **`rdk apply` warns where tests connect to a test login that an environment does not have,** which is production in the default policy. They are skipped there, and nothing would say so.
- **A connection to a `cdn` opens its site** (the user's), alone or beside the others: `site: [{}]`. The test asks for the front page as anybody can, and wants the status 200 and `text/html`. A redirect is a failure, as the tests have the address that
  people use. `deploy-tests` can't have one, as `browser-tests` are for a site after a deployment (DD-63).
- **The capability that a `cdn` asks for is `visits-site`,** which was `opens-site`, "in a browser". What a site gives is the same to both, its address, and how they open it is their own business. So there is one offer, and it claims no browser.
- **A CDN's `url` waits for the DNS record of its own name.** The function gets that address, so the schedule and its first run come after the record. A name that is asked for too early can stay unknown for 15 minutes, by
  [Route 53's default](https://docs.aws.amazon.com/Route53/latest/DeveloperGuide/SOA-NSrecords.html), which would fail the second run in production too. No record waits for `url`, so there is no cycle, and nothing that is deployed changes.
- **The replacement of a test login's first secret waits for a run that logs in.** The first run is during the deployment, and an app has two secrets at most, of which Cognito never deletes the last. So `replace-secrets.sh` (DD-49)
  deletes the first only when its own is there. A secret that stays for 6 minutes belongs to no run. All logins wait together, for 15 minutes at most.
- **It handles data** (DD-78), so it has `data_classification`, and its function, log, roles and schedule group have the tag. What each call and the site give is compared with that. Its test login carries no data, also beside a site, as each call is a connection.
- **No role of a deployment changes,** and `RolesVersion` stays. The function's role can only make the named calls, get the named logins and write its own log. The schedule's can only start the function.
- **The function's role is denied other Regions** where its classification lists some, as that of a function is (DD-78). Unlike the role of tests on GitHub, it is used in the account all the time.
- **Only Lambda can use that role, and only for this function.** AWS does not document that Lambda says for which one it asks. The live test showed that it does: `aws:SourceArn` is the function's ARN, and `aws:SourceAccount` the account.

**Not chosen.** A setting on `deploy-tests`: the two differ in whether they may write, in what a failure stops and in what they cost. CloudWatch Synthetics: about US$15 a month for a run every 5 minutes in Sydney, and the tests would have to be written again.
A GitHub job on a timer: GitHub starts those late or not at all when it is busy.

**Residual risk / still open.**

- **The live test in AWS passed** on 2027-01-01, and so did a second one of the strict trust and the denial of other Regions. Together they cost US$0.76. The design has the results. Not seen: two runs that hold a secret of the same login at the same moment.
- **That Lambda says for which function it asks is measured, and not documented.** If AWS stopped that, the tests could not run, and the alarm would go off or say `INSUFFICIENT_DATA`.
- **Runs that stop are reported late,** as AWS looks again at older numbers for a while: 42 minutes after the last run in the live test, with runs every 5 minutes. If they were failing, a message that says OK can come first, when too few runs are left in the alarm's time.
- **They run in AWS,** in the same account and Region. What breaks between there and a person's computer is not seen.
- **The first runs for a new site fail until the app is published,** which the pipeline does straight after Terraform (DD-59). The first run comes as soon as its function is made, and the second 5 minutes later in production, so Terraform and
  the publishing have about that long. A login page with a name of its own takes 3 to 4 minutes of it. If they take longer, or nobody publishes anything, there is a false alarm, until the site is there. Elsewhere there is an hour.
- **A new name of an API has no such order.** The first runs can come before its record.
- **A site is no browser test.** A page whose scripts fail passes. So does a page that the CDN has in its cache, for as long as it says: rdk publishes `index.html` with `no-cache`, and a file that says nothing stays for a day.
- **A test that writes leaves things behind with each run,** unless it clears up. The first one is skipped until somebody switches it on, and its comment says so.
- The rest is in the [backlog](backlog.md#b16-in-prod-testing-what-is-left).

---

## DD-83 — Versions of functions

**Decision (the user's, 2027-01-01).** Every `kind: lambda` has numbered versions in AWS, and a name, `live`, that points at the newest. All that calls a function calls `live`. No setting turns it on. The design is
`docs/superpowers/specs/2027-01-01-function-versions-design.md`.

**DD-86 changed two things here.** The pipeline moves `live`, and Terraform points another name, `canary`, at the newest version. A function's alarm counts the calls to `live` only.

- **Callers stay on the old version until the new one is complete.** AWS changes a function's settings and its code in two steps, and a call in between could meet one without the other.
- **The output `function_arn` is the address of `live`,** so custom Terraform and the addresses published for other projects get it with no change of their own. `function_name` stays the bare name.
- **A permission has the function and `live` apart.** The provider reads the function back without its alias, so the two in one would replace the permission in every deployment.
- **An upgrade loses no access.** The new permission comes first, and then the API's integration changes. The roles of schedules, live updates and step functions may call both addresses.
- **The permission for the function itself stays beside the one for `live`,** for an API and for a module of the project's own (`profile: invoke`). An API goes on calling the old address for some seconds after its integration has changed (measured
  on 2027-01-01: 15 calls were answered with 500 while the old permission went at once). It is for the same source, so it gives nobody else access. It can go in a later release, once every project has been upgraded.
- **The steps of a step function have `:live` as fixed text,** so AWS still checks them in the plan. The role's policy uses the real alias, and the step function waits for it.
- **A script deletes old versions,** as Terraform never does, and AWS has one limit on all code in an account and Region. `versions_kept` in a `policy/lambda` is how many stay, 10 if nothing says otherwise and at least 2. It is one number for all
  functions, by type of environment.
- **The script never deletes a version that an alias points at, and refuses anything that is not a plain number.** The same AWS command without a number deletes the whole function.
- **The same script publishes before each plan.** If Terraform changes a function and stops before it publishes, it records the change as done, and would leave `live` on the old code for good.
- **Alarms and dashboards count the whole function,** as before. The functions that rdk makes for itself have no versions, and nor has that of `scheduled-tests` (DD-82), which only its own schedule calls.
- **Going back is a commit.** The README has the command that points `live` at an older version in an emergency. The next deployment undoes that.
- **No role changes,** and `RolesVersion` stays.

**Not chosen.** A setting for each function, as nothing is gained without versions. Jobs of a step function that keep the code that they started with, as a job can run for a year and its version would be gone. Going back
automatically, which came with DD-86.

**Residual risk / still open.**

- **The live test in AWS passed on 2027-01-01,** and the design has what it showed. AWS judges a function's versions and `live` by the function's own tags, so the roles hold as they are. Not tried: live updates, and the pipeline on GitHub.
- **AWS can take some seconds to act on a new permission,** so an API may refuse some requests during the first upgrade. None of 654 were refused in the live test, which was one upgrade of one API.
- **If the first upgrade itself stops before a function's first version,** the next deployment may point `live` at `$LATEST`. The one after it puts that right.

---

## DD-84 — Encryption keys of the project's own

**Decision (the user's, 2027-01-01).** `kind: encryption-key` makes a key in AWS KMS, in every environment. A bucket, a table, a queue and an event bus can name one with `encryption_key`. Without that, nothing about them changes.
The design is `docs/superpowers/specs/2027-01-01-encryption-keys-design.md`. This is its part 1.

**Why.** Some rules ask for a key that the project owns: then it decides who may decrypt, CloudTrail records each use, and to turn the key off closes all the data at once.

- **Each store names its key** (the user's). A classification only checks that there is one: `own-key` is stronger than `aws-key`, and a store without a key is then the finding `encryption_too_weak`. Nothing gets a key, and
  its cost, because of a label.
- **Who connects to a store gets the use of its key with that,** for that key only, and only through the store's service (`kms:ViaService`). The narrower credentials of DD-37 name it too. So nobody can decrypt anything by themselves.
  - **A step function gets it in the same way** for the steps that use a store without a function (DD-80), also of the keys before for what reads. The limit on its Regions (DD-78) leaves that alone: a key, its store and the step function are
    in one Region, which the limit always lets through, and AWS says that every call has the key `aws:RequestedRegion`.
- **A store can name the keys that it had before,** in `old_encryption_keys`. SQS and S3 keep a message and a file with the key that it was written with, so whoever is connected could otherwise not read them after a change of the key.
  - **It gives only `kms:Decrypt`, and only to what reads:** functions that read files or rows, the function of a queue, the relay of a table's events, and a CDN in the old key's own policy. What only sends or writes gets nothing, as AWS encrypts with the new key.
  - **A table has the field too.** AWS encrypts its rows with the new key by itself, and needs the old one until it has finished. The events that wait in the relay's queues keep the old one. A backup needs its key when somebody restores it, which an administrator does.
  - **An event bus has none.** AWS puts the bus's own key under the new one, and says that old events then stay readable whatever becomes of the old key.
  - **A person adds and removes the entry,** as rdk sees neither the definition before nor what is left. An old key does not count for `own-key`, and its list of classifications holds.
- **Every key lets EventBridge in for every bus of the project,** whichever key the bus names. To put another key in place of a bus's key, or none, EventBridge has to decrypt with the old one. At first a key's policy named only the buses
  that used it, so Terraform took the bus out first, and AWS refused the change with `KMS_ACCESS_DENIED` (found in the live test). That was a trap: EventBridge then refused to show the bus's subscriber too, so every later plan failed until
  an administrator put the statement back. With the statement in place, the bus left its key at the first try. A field for the old key could be forgotten, and rdk can't see that it is missing.
  - **It opens nothing more.** The statement is for EventBridge only, and for the project's own buses. A bus uses only the key that its definition names, which rdk checks as before.
- **The key's own policy leaves the decision to the account's IAM policies,** as AWS's usual one does. Without that, a mistake could lock everyone out for good. Beside it stand only those that have no role here: CloudFront for one
  distribution, EventBridge for the project's buses, and the `senders` of a queue.
- **That policy is a resource of its own.** It names a CDN, which reads a bucket, which uses the key, and Terraform refuses a circle.
- **The deploy roles cannot use the key directly,** and `NeverDecrypt` (DD-34) is unchanged. DynamoDB and EventBridge ask for some use when a table or a bus is made, which is allowed through those two only. A role manages only keys with the
  tags of its own project and environment.
- **The switch of a key belongs to an administrator,** as that of a queue does (DD-73). A deployment doesn't change it.
  - **With a key off, nothing can be planned or deployed in a project that has an event bus with that key and a subscriber.** AWS then refuses to show the subscriber (found in the live test), and no permission of ours changes that. Turning
    the key on again is enough.
- **`ServicesPolicy` has the apply role's permissions, and `SettingsPolicy` what both roles read** (DD-81), and `RolesVersion` is 41. At the longest names the first has 3,295 of 6,144 characters, where it had 1,226, and the second 4,251, where it
  had 3,837. The boundary has 5,153, where it had 5,062.
- **The plan role may decrypt too, through EventBridge only.** EventBridge shows the settings of a bus's subscriber only to who may use the bus's key, so without this no plan works once a bus has one (found in the live test). Neither role can get events there.
  Its inline policies have 1,386 characters, where they had 1,069.
- **Deletion takes two deployments,** as for a table. The role may delete only a key with the tag `rdk:deletable`, and may ask for no fewer than 30 days of waiting.
- **Keys rotate once a year** unless a policy says otherwise (the user's).
- **A key can be kept to some classifications** (the user's), with `allowed_data_classifications`. The list is exact, and no level or exception changes it, as whoever wrote it can add to it. The key's tag has the list, or `rdk:any`.
- **Each kind says whether it stores data and whether it can take a key,** or rdk's tests fail.
- **`rdk apply` says nothing about the cost** (the user's): a message that is always there teaches people to ignore the others. The README has the prices.
- **The bucket of a web app cannot have a key.** The pipeline puts the app there, and would need the use of the key through S3, which the design does not give it. So `rdk apply` refuses it. What is in the app is for all who can open it anyway.

**Not chosen.** One key for a whole environment, or one that a classification brings: nobody would see what has it. A grant for each function, as a role's policy already says it. A key policy with the roles of all functions, as the
key and the functions would need each other.

**Residual risk / still open.**

- **The live test ran on 1 January 2027,** with the real plan and apply roles, and all its resources are deleted again. Each store got the key, lost it again, and kept all that was in it readable. A role may make a key under a condition on its
  tags. Changing from one key to another in one deployment was not tried, nor a step without a function that uses such a store, nor a key beside a limit on Regions, nor a queue's `senders` from another project, `own-key` in AWS, or a deployment through GitHub.
- **After a key is turned off and on, a table can show `INACCESSIBLE_ENCRYPTION_CREDENTIALS` for a long time,** while it works. In the live test that lasted more than 50 minutes, until the table got another key. rdk waits for no such status.
- **A function's `limits` have little room,** as AWS takes 2,048 characters. One that covers a folder of a bucket and rows of a table comes to some 1,940 with a key for both. An old key adds about 210 for a bucket and 90 for a table, so with a bucket's it may not fit. `rdk apply` counts it, and says to make two limits.
- **Nothing warns of a changed `encryption_key` without `old_encryption_keys`.** Old messages and files are then closed to what is connected, until a deployment adds the entry.
- **An upload in parts that began before the key changed** may fail for what only writes, as it has no use of the old key. It has to begin again.
- **rdk can't see what still uses a key,** such as old files and backups. After the 30 days they are lost.
- **A key that is off for 7 days archives its tables,** and only the documentation says so.
- **Terraform's state keeps AWS's key,** also for data that needs `own-key`. So did logs, until DD-90 gave them a key too.
- Secrets, vector buckets, user pools and step functions are part 2, in the [backlog](backlog.md#b51-encryption-keys-what-is-left).

---

## DD-85 — A policy can say where alarms go

**Decision (the user's, 2027-01-01).** A `policy/alarms` can have `places`, each an SNS topic by its name, and a default that says which one the alarms go to. Several repositories that share
the policy (DD-79) then need no `alarm_topic` of their own. The design is `docs/superpowers/specs/2027-01-01-alarm-places-design.md`.

**Why.** An organisation usually has one place for alarms. When each repository had to name it, a new one could get it wrong or leave it out, and a move was a change in all of them.

- **The first of these holds, for each environment:** `alarm_topic` in the deployment file, a default of the repository's own policies, a shared default. So a repository can choose another place. It
  could always remove the shared source, so rdk cannot hold it to one.
- **A place is a topic's name and, if it is not in the environment's own account, an account number.** The Region and the partition are the environment's, as CloudWatch can send only
  to a topic in the alarm's Region. So one policy is right in every Region.
- **The topic and the account are one entry with a name,** as a size is, and not two defaults. A repository that replaced only the topic would otherwise get its own topic's name in the organisation's account.
- **Both need a value for every type of environment that there is,** as in every entry. An `account` for `prod` only is an error, and does not mean the environment's own account elsewhere.
- **`rdk apply` makes the ARN, once,** before anything is generated (`giveAlarmTopics`). The deployment's JSON, the roles stack, the pipeline and Terraform have it as they had `alarm_topic`, so nothing in them changed.
- **An environment gets its topic by policy before the project has any alarm,** so that the first alarm changes nothing in the bootstrap. Where alarms do not send, it gets none.
- **`rdk explain` reads the deployment files too, for this only.** It shows the place that holds, and a shared one that it is in place of. The generated README has what policies say, and not what
  a deployment file says instead, as it is the same for every deployment.
- **`send` is no longer required** in a `policy/alarms`. One that says nothing is still refused.
- **The roles and `RolesVersion` stay.** They may read the topic that was named at the last bootstrap. After a change, the pipeline says that it could not check for subscribers, and warns that the roles stack is out of date, until an administrator bootstraps again. The alarms go to the new topic all the same (measured).
- **Another policy that names a place,** as an audit report needs, can have `places` and a default of its own in the same way. `policy/audit` does (DD-88).

**Not chosen.**

- An ARN in the policy: it has a Region in it, so it would fail in a repository that deploys to another.
- The name of an account, with its number in each deployment file: each new repository would have something to fill in again. The number is no more public in a policy than in `alarm_topic`.
- An error when a repository names another place than the shared one: it would also stop a team that has a good reason.

**Residual risk / still open.**

- **The copies of a shared policy are committed,** with the account number if there is one.
- **rdk does not check that the topic is there.** The pipeline warns if it is not, where it may look.
- **A topic in a central account has to let CloudWatch in every account send to it.** A new account is something for its owner to add.

---

## DD-86 — New code of a function gets its calls step by step

**Decision (the user's, 2027-01-02).** New code of a function gets no calls at first, then a share, then all. If an alarm of the project goes off on the way, the pipeline gives every call back to the old code. A `policy/rollout`
has the steps, and every environment has a rollout. The design is `docs/superpowers/specs/2027-01-02-canary-deployments-design.md`. All three parts are built: the steps with the alarms, the tests on the new version, and the bypass.

- **`scheduled-tests` that call an API of the project test the new version too,** once for each test run of a step. Each such definition gets a second function from the same build, which calls the stage `canary`. It has a role and a log of its own, so the
  alarm on passed runs isn't fed, and the normal tests can't reach the new version.
  - **A role for each definition starts it,** made with the function. It trusts only this repository's job for that GitHub environment, on `main`, and may only start that one function. The deploy role is still denied every `lambda:Invoke*`. One role for all of
    an environment's tests would be another resource with no definition of its own, and wider.
  - **All tests of the definition run,** also those of a site or of another API. To leave some out would need a choice in the tests, which don't change.
  - **The function waits for AWS like the tests after a deployment do,** up to 2 minutes, as the permission for the new stage can be a minute old. So it has 2 minutes more than the normal one: 4, or 10 with a login.
  - **A failure is run again at once, and the second makes it go back.** While tests run, the pipeline still looks at the alarms every minute. A start that AWS refuses is tried for 2 minutes first, as the role can be new.
  - **What a test says is untrusted:** an API can have written it. It is one line of at most 600 characters, never a command for GitHub, and never markdown.
  - **`rollout-untested` warns** if the project has an API that no such tests call. Without an API there is nothing that they could call, so only the pipeline says it then.
- **The bypass is a run that somebody starts by hand on `main`,** with a tick and a reason (`workflow_dispatch`). `bypass.sh` is the first thing of each run: it refuses another branch, and a bypass with no reason. `canary.sh` then gives the new versions every call
  at once, and looks at no alarm. Production goes on if the tests after a deployment failed, and not if a deployment did.
  - **Without the tick it deploys `main` again,** as a merge does. The workflow's conditions ask for the branch `main`, where they asked for a push. A pull request's branch is never that.
  - **The reason is anybody's text.** It is an environment variable and in no script, and the summary has it escaped. At most 1,000 characters.
  - **It is a bypass in the audit report,** `rollout-bypassed`, with `started_by` and `run`. `rdk audit` adds it from the run's environment variables, as no file says it. So an entry there need not have a `file`. The
    check job makes the report of a run, so what `audit.sh` sends before and after each deployment has it, and the receiver can still refuse.
  - **To run such a run again bypasses again,** as GitHub keeps its inputs. The summary then names both people.
- **Two names.** Terraform points `canary` at the newest version, and no longer moves `live` (`ignore_changes`). `canary.sh` moves `live`, by splitting its calls between two versions. Until the last step the old version
  is the one that `live` names, also at 100%. So whatever dies halfway, the next deployment knows where to put it back.
- **Two stages for each API,** `$default` and `canary`, from one resource, so neither can have a check or a limit that the other lacks. A variable of the stage, `rdk_alias`, says which name it calls.
  - **The pipeline sets that variable before the plan** on a stage that lacks it. Terraform changes the integration before the stage, so calls would fail in between. It finds the APIs in Terraform's state, as the roles may not list them.
  - **Only the stage `canary` may call the name `canary`.**
  - **rdk's code takes `/canary` off the path,** in the package that answers HTTP APIs. Only for that stage.
  - **`rdk apply` refuses a path whose first part is `canary`** (`api-path-canary`). On AWS's own address it would go to the second stage, and functions call each other there, so some calls would fail or reach new code. A warning would
    leave a broken call in place. It is only for the project's own documents. A path that begins with a variable is fine, and can't have the value `canary` on that address.
- **The alarms to look at are named in the environment's variables file.** So no other project's alarm counts, nor one that a module of the project's own makes. Only the state `ALARM` counts. A long wait is cut, with a look every minute.
- **Going back is tried five times,** and if it can't be done the message says so, and not that it was. A cancelled job goes back too: GitHub signals one process only, so each script passes the signal on.
- **The message links to what was merged since the code that runs was made,** and does not list the commits. The checkout has only the last one, and a list would need another permission or a longer checkout.
- **A rollout ends after 45 minutes,** whatever it does. The job gets a new login to AWS before it and after it, as one is for an hour, and has 120 minutes.
- **In the policy a rollout is named by a default only,** as an alarm's place is (DD-85). `careful`, `quick` and `immediate` are always there, and a project's own of the same name takes the place.
- **The rollout shows as three settings of each function** in `rdk explain` and the audit report. `all_at_once` is less safe there (DD-88), in `dev` too, as `quick` looks before it moves. So is a canary with no real calls before all of them,
  `rollout-without-real-calls`, where rdk's own rollout for that type has some. The other shares, the waits and `alarms_already_on` are not marked, as no number is less safe by itself, and `ignore` is the default.
- **A policy is refused** if a share goes down, or if its waits are more than 30 minutes. Less than 5 minutes with real calls is a warning, if an environment has that rollout.
- **`RolesVersion` is 42.** The boundary allows signed calls to a stage named `canary`, of any API in the account, as it can't name one. A function's own policy still does. It has 5,223 characters, where it had 5,153.

**Not chosen.** What the design lists, with the reasons.

**Residual risk / still open.**

- **A live test ran in AWS on 2 January 2027.** The upgrade lost none of 1,603 calls, and AWS accepts a weight of 1.0. At 50%, 99 of 200 API calls, 63 of 120 queue messages and 42 of 70 async calls went to the new version, so queues and async calls follow the split.
  With an alarm at 10%, every call was back 58 seconds after the first error. After a SIGTERM it took less than 5 seconds, and after a real cancel on GitHub 2 seconds. On GitHub the starter role worked too, and a bypass reached production past a failed test. The test also found that AWS refuses
  the apply role `describe-alarms` with composite alarms among the types, so rdk asks for metric alarms only.
- **Alarms count old and new code together,** so a fault of the old code can make a rollout go back.
- **An API's second address is open to whoever may call the first.** It always leads to the newest version, also after a rollout that went back.
- **A test run is one connection that waits for up to 10 minutes.** A network between GitHub and AWS could cut it, which counts as a failure. Nobody has tried it.
- The other kinds are [B60](backlog.md#b60-rollouts-for-things-other-than-functions).

---

## DD-87 — A pull request says that production will be refused

**Decision (the user's, 2027-01-02).** The plan of a pull request asks GitHub who approves each production environment, and its comment says at the top if a deployment would be refused. Whether that is a warning or fails the pull request is a policy's to say.
It also says if GitHub has other people than the deployment file. Before, only the deployment looked, after `dev` and `stage` had been deployed.

- **The same script looks in both places,** `check-reviewers.sh` with `plan` or `apply`. The check before a deployment to production is as it was, and no policy changes it.
- **`policy/pull-request` has `missing_reviewers` and `different_reviewers`,** each `warn` or `fail`. The default policy has `warn` for both: only an administrator can put it right, and a failure also stops changes that are only for `dev`. The values are by type of
  environment, as in every policy, so they can be shared and give way in the same way (DD-79). A value for `dev` or `stage` is refused, as it would do nothing.
- **It is a kind in itself, and about no kind of resource,** as `policy/alarms` is. What it says goes to the pipeline's `environments.json`.
- **It looks before the job signs in to AWS,** so the comment has it even if the plan fails. With `fail`, the plan is still made and shown, and the last step fails the job.
- **If it cannot look, or cannot read the answer, it says that, and never that all is well.** That is always a warning, so that a fault at GitHub does not stop every merge.
- **The names that it shows have only the characters of a name.** With any other, rdk says that it cannot read the answer.
- **The plan job can read more of GitHub: `actions: read`.** With it the job can also read the repository's runs, logs and artifacts, and change none.
  *Measured 2027-01-02, in a private repository:* without it, GitHub refuses a job's token with a 403, which rdk shows as "could not check". With it, a job's token gets the environment, in a pull request too.
- **No role changes,** and `RolesVersion` stays.

**Not chosen.** A job of its own, which would not need the plan job to have the permission: what it found would be in a comment of its own, apart from the plan for production. A check in `rdk apply`, as it asks no network for anything.

**Residual risk / still open.**

- **A team as a reviewer is not tried,** as that needs an organisation. How one looks is from GitHub's description of its API.
- **The last step, which fails the job, is not seen on GitHub.** In the test the plan had failed before it, at the sign-in to AWS.
- **Pull requests from forks and Dependabot have no plan,** so they say nothing of this.
- **GitHub's settings can change after the check.** Only the one before the deployment sees that.
- **The comment stays as it was until the job runs again,** as GitHub starts no run when an environment changes.

---

## DD-88 — An audit report says what a project is, and what in it is less safe

**Decision (the user's, 2027-01-02).** rdk makes a full report of a project, and a system that a policy names can refuse a deployment by it. The design is
`docs/superpowers/specs/2027-01-02-audit-report-design.md`. **Both parts are built:** the report, the marks on
every field and `rdk audit`, and then `policy/audit` and sending the report from the pipeline. **The live test passed on 2027-01-02,** for a development environment in a private repository and a production one in a public repository. An API Gateway JWT authorizer accepted GitHub's token, and the design has what it showed.

**Why.** Each bypass was looked at once, in the review that let it in, and nothing showed all of them together.

- **The report errs to having more** (the user's). Logs that are kept too long can matter as much as logs that are not kept long enough, and rdk doesn't guess what a receiver checks.
  So every setting is in it, also where nobody wrote one, and so are the warnings of `rdk apply`.
- **Each field of a kind says which of its values are less safe than rdk's default, or that none are** (`schema.LessSafe`). A test over all kinds finds a field that says neither. Only three sorts need not: a name, a description, and
  what has fields of its own inside that say it.
- **A bypass is a less safe value that rdk would not have had there by itself.** Test logins outside production are rdk's own default, and no bypass.
- **A number is never one.** It has `differs`, in either direction. The words `never`, `none` and `unlimited` in place of a number can be one: a table without the most that it may cost is in the list, which the design had not named.
- **`rdk audit` is an apply that writes nothing** (`apply.Examine`). So it has the same values, and refuses the same mistakes. It shares its rows with `rdk explain`, which still leaves out what no policy can set.
- **What a policy turns off counts for each definition that gets it,** with the policy's file. Only what holds for the whole project, such as alarms that do not send, is there once.
- **The comments that switch off a rule are a fixed list of forms** in the files that git tracks, or would. In Go they are found by Go's own scanner, so a text that looks like one isn't.
- **Of the secret scanner's files only the file, the line and the rule are in the report.** A line that is no fingerprint has its number only. The text, the reasons too, could have a secret. An address that rdk fetches from
  is without what is after its `?`, which can be a key.
- **In JSONL it is one record,** with the report under `audit_report`. The report's own form has a version, `audit_format`.

Of `policy/audit` and the pipeline:

- **The order is that of `policy/alarms` (DD-85):** the repository's own default, then a shared one, for each setting and type by itself. `policy.Whole` has what the two kinds have in common.
- **Where the reports go is in `environments.json`, and not in a deployment file,** as it is the same for every deployment. Without a place, no file that rdk generates differs: the two scripts and the steps in
  three actions are only there with one. The workflow is the same in every project, and has the permissions that it had.
- **The check job makes the report, once for all environments,** with the rdk that it has just compared the files with. `audit.sh` adds what only the job knows.
- **Nothing but a `200` or a `403` with the right `audit_format` and `report.id` is a decision.** Every other answer, and every fault of the script's own, ends in `when_unanswered`, or stops.
- **The address is held to one plain form,** and the address of the result is put together from that and the path in `Location`. So no trick in a `Location` can send GitHub's token to another host.
- **`Retry-After` counts in seconds only.** Its other form, a date, needs two clocks that agree, and counts as none. One that is longer than the time that is left ends the wait at once, as the job would cost
  minutes for an answer that won't come.
- **The report after a deployment is only sent if the one before let it through.** Where that stopped it, nothing began, and the receiver knows already. What goes wrong between the two, such as roles that are out of date, counts as `failed`.
- **On a pull request, it asks only if the plan worked.** The job has failed otherwise, and the comment with the plan stays as it is if the audit refuses.
- **The mandates of DD-7, and account-local buckets by policy (B1, which was in the backlog), need nothing more in rdk.** A rule that no project may break is for the receiver.

**Not chosen.** A list of bypasses kept by itself, apart from the kinds: a new field would be forgotten. An order of how bad they are: that is for the receiver. A receiver of rdk's own.

**Residual risk / still open.**

- **A receiver that takes long uses up the job's own time.** The plan job has 30 minutes, and `wait_seconds` can be 15 of them.
- **Whoever can merge can take out the policy.** The receiver has to notice a project that is silent.
- **What is left is in the backlog** (B48).
- **A secret that someone typed into a definition is in the report.** The secret scanner is what finds those.
- **The report is only as good as the marks.** The test sees that a field says something, and not that it is right.
- **The deployment file's fields have no marks.** Only production without reviewers is looked for.
- **A tool can have a form of comment that rdk doesn't know.** It is then not in the report.
- **It says nothing of files that git ignores,** nor of what a command in the project's own workflows or hooks does. It names those in `not_seen`.
- **The largest golden project, of 39 files in one environment, makes 65 KB.** Three environments make the settings about three times as large.

---

## DD-89 — Schemas are files in one directory, and connections name them

**Decision (the user's, 2027-01-02).** A project can keep a schema for each thing that it sends in `schemas/`, and a connection names it. The design, with all five parts, is
`docs/superpowers/specs/2027-01-02-schemas-design.md`. **All five parts are built:** reading the schemas, their Go types, naming them, comparing what definitions send, using them in an API's document, the send function for queues, their data classification, the policy for what names none, and the schemas of another repository. What is left is in the backlog (B50).

**Why.** Each side of a connection described the data by itself: in a Go type, in a schedule's `message`, in a table's `reshape`. When they differed, nobody knew until a message failed.

- **JSON Schema 2020-12, read by the strict reader that APIs have** (`internal/openapi`). So a schema and an API's document take the same keywords, and rdk refuses what it doesn't follow. `santhosh-tekuri/jsonschema`, which
  was there already, compares data. No module is new.
- **One type maker makes the types of APIs and of schemas** (`internal/openapi/apigen`, the user's choice). An API's output did not change.
- **Each schema has a `New` function with an error,** also where nothing can fail yet. So checks can go there later (B58), and no call to it has to change.
- **`New` changes a copy at every level,** lists and optional objects too. It adds no optional object. A number or `false` is the same as nothing in Go, so for such a fixed value it can't see that someone wrote `0` or `false` in its place.
- **The package uses nothing but Go's standard library.** An optional field that can be `null` needs a type of its own, so the package has a copy of the API runtime's `Optional`, only if a schema needs it. Sharing one would
  make code that has no API import an API's runtime, or would move a type that projects use. `Optional`, `Some` and `Null` are never the names of a schema, so that a later change to one doesn't rename another.
- **`schemas` on a connection is always a list,** and one that has a single form takes one. The places that aren't a connection name one `schema`.
- **Two sides are compared only if both name a schema.** A `type` can't be compared with one. Finding the side that lacks it is for `policy/schemas`.
- **Several schemas on a queue are told apart by a required field with another `const` in each,** which rdk finds: a text, a whole number, or true or false. Each has a method, named for the queue and the schema. With one schema, the name is the queue's only, as before.
- **rdk fills in required fixed values before the kinds see the definitions** (`withSchemas` in `internal/apply`). So a queue's filter can test them, and the relay and the scheduler send them as if someone had written them.
- **In a `reshape`, a reference to the row passes for any type.** What is written out is compared whole. A field that the schema doesn't name is an error, also where the schema would let more fields in: there it is most likely a slip.
  A reference in place of a fixed value is refused, as it could be anything.
- **A file in `schemas/` that can't be a schema is a warning,** and one that looks like one and is wrong is an error.

**In an API's document** (part 2):

- **rdk copies the schemas into the document before it reads anything else** (`internal/openapi/bundle.go`). So the types, the checks of requests, the published document and the comparison of two versions all see one document without any other file, and none
  had to learn of files. Each copied part knows where it is from, so an error names the schema's own file and line.
- **The copy has the name of its Go type,** in `components.schemas`. Something else with that name is an error, and not renamed: a name that depends on the rest would change in the published document without anyone asking. The document can't name a copy that it
  didn't ask for by its file.
- **The schema files are JSON Schema 2020-12, and a copy in OpenAPI 3.0 is rewritten in the words of 3.0:** `const` as an `enum` of one, `null` as `nullable`, limits that exclude as true or false, `examples` as an `example`, what is beside a `$ref` around it in an `allOf`, and a part
  of a file that it names as a component such as `Parcel.kilos`. 3.0 has no such words, and 2020-12 has none of 3.0's.
- **The API uses the type of the package `schemas` itself.** The two kinds of type differ in one thing: a field with a default is a pointer there, as nothing fills it in for a message. An API fills it in as JSON, before the type is made, so the pointer is never `nil` in
  a request. An `Optional` of either package only reads and writes JSON, so each works inside the other. Refused is only what an API refuses in its own schemas too: a default in an object with `maxProperties`.
- **The code check looks at a copy with the schemas in it,** which `rdk apply` writes to `rdk-managed/pipeline/openapi/`, with the file and line that each of its lines is from. vacuum follows a `$ref` to a file by itself, but then some of the rules of DD-50 and DD-53 find
  nothing there, and it doesn't say so: a missing `additionalProperties: false` at the top of a file, and anything in a file that a file names. `openapi.sh` puts the project's own file and line in each finding, and refuses a copy that is older than what it is made of.
- **A document that uses no file is read, published and checked as before.**

**Sending to a queue** (part 3, `internal/kind/queue/sending.go`):

- **Each function has a client of its own for each queue,** in `rdk-managed/lambda/<function>/send/<queue>/`, with a method for each schema that its connection names. So its code can't send a schema that the connection doesn't say. Live updates have
  one client for all functions, as its channels are the same for each of them.
- **A connection without schemas gets nothing,** not even the client of SQS in `go.mod`. Its output is as before.
- **In a function with limits, the client sends with the function's own credentials,** through `lambdalimits`, as a secret is read there. It can send and do nothing else, and doesn't give the credentials away. The credentials of a limit can't reach a queue. To let them
  would be more in each of their policies, and would narrow nothing: a queue has no part that belongs to one caller.
- **A queue whose name can't be a Go package gets `queue` after it,** and no error. A new name for a queue that is in use would leave its messages behind.
- **An error has AWS's code only,** as its text can quote what was sent.
- **`U+FFFE` and `U+FFFF` are written as escapes.** JSON allows both as they are, and SQS refuses them.
- **Not there:** several messages in one call, message attributes, and a wait for one message. Nobody needs them yet.

**The classification of a schema and its fields** (part 4, `internal/openapi/classified.go`, `internal/openapi/apigen/classified.go` and `internal/classification/schemas.go`):

- **It is the system of DD-78, with the same key, names and findings.** What contradicts is `not_allowed`, at the level that holds for the connection. Inside a schema there is no kind or resource, so there the level of the whole project counts.
- **Each place where something is stated is compared by itself,** and not only the strictest, as of two classifications neither may be able to become the other. The error names the schema's own file and line.
- **A reason doesn't excuse a schema.** So the keys for a reason and for what was lowered are refused in one.
- **What nothing states stays open.** An object that says nothing, and is in nothing that does, has no `_` field, and nothing is compared with it. A list or a map that says nothing has what its items have.
- **In an `allOf`, each part's classification holds for its own fields.** The whole has one only if it is stated beside the `allOf`. In one choice of a `oneOf` or an `anyOf` it is refused, as Go has one field for all of the choices.
- **In Go it is a tag,** and `_ struct{}` at the start of a struct carries that of the whole. JSON, `New`, `==`, map keys and `go vet` are as before, and it takes no memory. One thing differs: a literal without field names no longer compiles in another package, which
  `go vet` refuses anyway. An exported name for that field would be in the JSON and in each project's own names.
- **A type that is no struct has it in its comment,** and each field that uses it has the tag.
- **The struct of a call's request or answer has tags on its fields only.** What the call itself says (`x-rdk-data-classification` of DD-78) is about the call, and stays out of the type.
- **The published document doesn't have it, and the code check's copy does,** as with a call's own key. It is a statement of this project, by names that mean nothing to others.

**The policy for what names no schema** (part 4, `internal/kind/policy/schemas.go` and `internal/classification/rules.go`):

- **`policy/schemas` has the form and the rules of the levels in DD-78:** `findings`, `findings_by_kind`, `exceptions` with a reason, the narrowest wins, the project's own comes before a shared one, and an exception that does nothing is an error. The code is shared.
- **`no_schema` is `ignore` by itself,** so nothing changes for a project that exists.
- **It is judged for the definition where the schema would be written.** Each side of a connection counts by itself, and the message says what the other side names. An exception for a queue is so not one for all that send to it.
- **Passed over are** a type of AWS's, a connection to what can't name a schema, an API's document, and what a step sends to a queue or a bus.
- **The audit counts what is less strict than the rest of the project or than a shared policy.** rdk's own level is the lowest already, so nothing can be below that.

**The schemas of another repository** (part 5, `internal/kind/externalschemas`, `internal/sharedschemas` and `internal/fetch/shared.go`):

- **`external-schemas` works as `external-policies` does (DD-79),** and shares its code: the address and version (`internal/gitsource`), the archive, the record beside the copies, `rdk fetch --check`, and the weekly issue, which is one for both kinds. What differs is in one
  place, `contents` in `internal/fetch/shared.go`.
- **Where schemas come from is an interface,** `schemas.Source`: a name, and a set of files. Nothing after it knows that the files are copies of a git repository. So `external-event-bus` (DD-91) can be a second source.
- **A schema's name is `mailer/index-job`.** A `/` can't be in the name of a definition or of a file, so no name has two meanings.
- **The types are in `rdk-managed/schemas/mailer`, in the package `mailerschemas`.** A package called `mailer` could be the one of a queue or of a module in the same file, and `context` or `queue` would hide what rdk's own code imports. Each import has the name written out.
- **The name of a method has the source in it,** `WorkMailerIndexJob`. Two schemas can otherwise have the same name in two places. Where two still come to one name, and where two sources come to one package, it is an error.
- **Other files in the source's `schemas/` are passed over,** as `rdk apply` does in the source itself, where they are warnings. Shared policies are stricter, as `rdk/` has nothing else. What looks like a schema and is wrong refuses the whole source. A link is always refused.
- **The schemas of each place are read by themselves.** So a `$ref` doesn't cross from one to another, and an API's document can't name one of them. Its published document would otherwise change with another repository's.
- **A name of a classification has to be this project's too,** if it has any. This project's own `can_become` holds for what is inside such a schema.
- **`rdk fetch` lists each rule that changed, and no texts for people.** It doesn't judge whether old messages still fit.
- **What a stranger wrote can't act:** it is at most 500 files of 256 KiB, its text in a message is short and printable, and in Go it is only in comments, quoted texts and names that the type maker checks. Marks that change the direction of text are taken out of the comments of all types.

**Not chosen.**

- A kind of definition for a schema: editors and other tools know a plain JSON Schema file.
- Giving an API a type of its own for a shared schema, and converting. That is the copying by hand that schemas are to end.
- Linting the file of each schema by itself. Whether it needs a limit depends on whether a request or only a reply has it.
- Another library for the Go types. Those that were tried gave wrong types for a `const`, a shared schema or an optional field.
- A definition for each schema of another repository. A new one would need a change in two places.
- Checking each message now. What happens to one that fails, and to old ones that wait during a deployment, has to be designed first (B58).

**Residual risk / still open.**

- **Nothing tells a source who uses its schemas,** and rdk doesn't compare a schema with its last version. So a source can break its users with a new version, which they see when they take it. What is already deployed on both sides can differ.
- **Nothing checks messages.** A required field that is missing comes out empty in Go. The README and the files that rdk makes for a handler say so.
- **A classification in a schema is what somebody wrote.** Nothing looks at the data (B49), and a field that says nothing, in a schema that says nothing, is no finding.
- **rdk believes what a function or Terraform says that it sends.** A function still has the queue's address, and with AWS's own library it can send anything.
- **AWS doesn't hold what a function with limits sends to one caller.** The README says so.
- **A required list that is left `nil` is sent as `null`,** as in an API's answers today. `New` doesn't fill it in.
- **A change to a schema isn't compared with the last version,** and old messages can wait in a queue.
- **A second schema on a queue renames the first one's method.** The old file stays, and the code doesn't compile until someone moves it.
- **An answer of an API with a fixed value that is not filled in is logged, and still sent,** as any answer that doesn't fit.
- **A schema that contains itself gives a warning of vacuum's** in the code check, as in an API's own document. It passes.
- **A step that sends to a queue or a bus names no schema,** as expressions make its data.

---

## DD-90 — Logs and traces are connections, with policies

**Decision (the user's, 2027-01-02).** Everything with a log or with traces has a connection to them, without saying so. A definition names `$logs` or `$traces` under `connections` only to change something. Two kinds of policy say what holds
for the whole project: `policy/logs` (`keep_days` and `lowest_level`) and `policy/traces` (`record`). `log_retention_days` is gone from `lambda`, `http-api` and their policies. A classification can have `maximum_trace_retention_days`. The design is
`docs/superpowers/specs/2027-01-02-logs-and-traces-design.md`.

**Why.** rdk made logs and traces by itself, and no definition stood for them. So there was no place to say which data is in them, and only functions and APIs could say how long logs are kept. Data goes to both as it does along any other connection.

- **They are connections, as `$output` is** (DD-78). So a statement about their data has the three fields that it has everywhere, and the connection graph, `rdk explain` and the README show where that data goes. Each is a list with exactly one entry.
- **A policy about all kinds, as `policy/alarms` is,** and not a default in the policy of each kind. Logs are one thing to whoever pays for them or has to delete them.
- **An entry has a name,** as a size does (DD-29), and the order is that of every setting: the definition's entry, the repository's default, a shared one (DD-79), rdk's own. What an entry leaves out has rdk's own value.
- **The default policy is what rdk did before:** 30 days, from `info` up, and traces recorded.
- **A level where there is none is no error,** as the policy is for all kinds. `$logs` or `$traces` itself, where there is none, is an error that says what has one.
- **rdk's function for the numbers of CDNs follows the default.** It has no definition that could name an entry, and its log has no data of the project's.
- **`record: false` has three parts,** since with AWS's switch off code can still send traces. Lambda starts none (`PassThrough`), rdk's code in the function records none, and the role is denied `xray:Put*`. rdk's code sets
  `OTEL_TRACES_SAMPLER` itself when the function starts, so a definition's own variable of that name changes nothing.
- **The `trace_id` stays in the lines of the log.** It still says which lines are of one call, and finds nothing in X-Ray.
- **Every environment has the same resources** (DD-9). The policy `traces` is in each function's role, and `RDK_LOWEST_LEVEL` and `RDK_RECORD_TRACES` in its variables, whatever they say. So every function has up to 43 bytes fewer for its own variables.
- **rdk's own logger goes by `lowest_level`,** which the function gets as `RDK_LOWEST_LEVEL`. Lambda's `application_log_level` is `DEBUG` with `debug`, and otherwise always `INFO`. It was to have the level itself, but the live test showed that
  from `WARN` up Lambda also drops text that has no level, and so the text with which a Go program crashes. So at `warn` and `error` only what goes through `slog` or `log` is filtered, and what other code writes by itself stays.
- **Lambda's own lines stay at `INFO`,** as they have the times and the memory of each run.
- **A log or traces with a stated classification are checked by that one's rules,** and the rest of the definition by its own: the Regions, `logs_kept_too_long` and `traces_kept_too_long`. An exception is for the definition with both.
- **AWS keeps traces for 30 days, and nobody can change that.** The limit is there all the same (the user's), as somebody who promises less then finds out. Less than 30 is a rule for no traces.
- **A statement about traces that nothing records is no error,** as that can differ by environment.
- **The audit report (DD-88) has both among the connections,** with the entry and the classification, and a lowered one in its list of what is less safe. No value of the three settings is less safe by itself: more that is recorded is more to
  look at after a mistake, and more for somebody to see who should not.
- **A log can have a key of the project's own** (DD-84), with `encryption_key` on `$logs`. It is a field of the connection, and not of a policy, as each store names its key too.
  - **Every key lets CloudWatch Logs in for all the project's log groups,** whichever key they have, as it lets EventBridge in for all buses. A log that leaves a key has old lines under it, which nobody could read otherwise. The statement has the names
    as one pattern, `/<project>/<environment>/*`, which the roles stack holds the apply role to as well. So a log group of the user's own Terraform can have the key too, and no other project's can. AWS holds the statement to that by the ARN of the log
    group, which is in the encryption context.
  - **A log waits for the policy of its key,** as a bus does (`arn_with_policy`), since AWS looks in it when it gives the log the key. The policy names CDNs and the `senders` of queues. Neither waits for a log, or Terraform would refuse a circle.
  - **There is no `old_encryption_keys`,** as nothing that rdk makes reads logs. People do, and need the use of each key.
  - **The function's role gets no use of the key.** CloudWatch Logs encrypts as itself. AWS's page has an example that gives it to whoever writes, and the live test showed that none is needed.
  - **rdk's function for the numbers of CDNs has no key,** and is no finding, as its log has no data of the project's.
- **Logs and traces count for `own-key`,** each by its own classification. `encryption_too_weak` is then for a log with no key, and for traces wherever any are recorded, as X-Ray takes a key only for a whole account and Region. It is the same finding as for
  a store, so one exception is for all three. Each is a line of its own, and says what to do about it.
- **The roles and `RolesVersion` stay.** The apply role may already manage the project's log groups and the policies of its functions' roles. To give a log a key takes `kms:DescribeKey` as well, which both roles have for the project's own keys.

**Not chosen.**

- A block such as `logs:` in each definition: it would need fields of its own for the classification, and the graph would not show it.
- `enabled` on `$traces` itself: a policy's entry can differ by type of environment, and be shared.
- Keeping `log_retention_days` beside the policy: there would be two places for one number.
- A key for logs in `policy/logs`: nobody who reads a definition would see which key its log has, and it is one of DD-84's rules that each names its own.

**Residual risk / still open.**

- **The live test ran on 2 January 2027,** with the real roles. The upgrade changed only the functions, in place. The apply role changed the days, the tags, the levels and the tracing of everything there and back, and deleted it all. With
  `record: false` nothing reached X-Ray: not a call whose caller's trace was recorded, not a trace that code sent itself, and not one of a tracer of its own. The change to the level came from that test. One function was then deployed again with it: at `warn` and `error` the text of a crash stays.
- **rdk does not look at what the code logs.** A lower classification is as good as the check of whoever wrote the reason.
- **An alarm on a line below the level goes quiet,** and rdk does not see that. Except at `debug`, Lambda drops the JSON of another logger that has a `level` below `info`.
- **What Go's `log` package writes counts as `info`,** so nobody sees it at `warn` or above. That includes `log.Fatal`.
- **Nothing limits the history of a standard step function,** which AWS keeps for 90 days.
- **The live test of a log's key ran on 2 January 2027** too, with the real roles and every kind of log that can have a key. GitHub Actions had no part in it. A log got a key, changed to another and left it, each time in place, and its old lines stayed readable while their key was there. No
  function had the use of a key, and the apply role needed no more permissions, also to delete it all, the keys too. AWS refused the key for a log group of another project and of another environment.
- **While a key is off, AWS hides the lines under it, and gives no error:** `filter-log-events` only returns fewer lines. That took 9 minutes to take effect. Lines that are written meanwhile are kept, and can be read once the key is on again, and the function goes on
  working. This was shown for 11 minutes off. What happens over days was not tried, and AWS does not say. The README warns that a log can look quiet.
- **What a search in logs finds has a key of AWS's** for as long as CloudWatch keeps it. Another is a setting of the whole account.

---

## DD-91 — A bus says which roles of other projects may have its events

**Decision (the user's, 2027-01-02).** An `event-bus` can have `subscribe_permissions`: some of its events, and a description of the roles outside the project that may subscribe to them. The design, with the other project's queue as well, is
`docs/superpowers/specs/2027-01-02-shared-events-design.md`. **The bus's side is built, and its live test in AWS passed** on 2 January 2027. The queue's side comes next.

**Why.** Only the queues and step functions of a bus's own project could get its events. A project that reacts to another had no way but that project's storage, or Terraform of its own that nothing checked.

- **It gives a right, and is no subscription.** The other project makes that, with its own deploy role, and AWS checks the role then. So the bus doesn't list who listens, and a project without rdk can listen too.
- **Roles are described by their tags, path and name,** and one has to fit everything in an entry. That is one way for every project. No account can be named: it is the bus's own.
- **The bus's policy only denies.** In one account a role needs no leave from the bus, so an `Allow` there would stop nobody. It denies `events:CreateSubscriber` and `events:UpdateSubscriber` to whoever has another `rdk:project` than the bus.
- **One statement can't say "fits none of these".** IAM joins the conditions of a statement with "and". A role fails an entry by its tags or by its ARN, so there is a statement for each way to fail all entries. `internal/sharedbus` works them out,
  leaves out what another one covers, and stops at the 20 KB that AWS takes (`subscribe-policy-too-large`). Roles with the same events share their statements.
- **Two statements are about the filter alone.** With a list, IAM's `ForAnyValue` is false where there is no value. So a filter that names no event needs one of its own, with `Null`.
- **The bus's own project is let through by its tag** in every statement, so a deploy role can't shut itself out.
- **Of the administrators, only those of IAM Identity Center are let through:** the roles at its reserved path whose permission set ends in `AdministratorAccess`. Nobody else can make a role there. IAM can't tell any other administrator, so that one takes the policy
  off for a moment. The generated README has the commands.
- **The policy is made through the Cloud Control API** (`AWS::EventsV2::ResourcePolicy`), as the pinned provider has no resource for it.
- **The pipeline looks whether AWS has the policy that was asked for** (`refused-changes.sh`), as Terraform doesn't. The provider's `aws_cloudcontrolapi_resource` keeps what it asked for in the state even if AWS refused it, and never compares that with what AWS
  has (v6.75.0, `internal/service/cloudcontrol/resource.go`). So after a failed change the next plan had nothing to change, and a role that was taken out could go on subscribing. The plan has both, and the script
  compares them before each apply. If they differ, it asks AWS for the whole policy again, in place, and stops the deployment if AWS refuses. With a new change of the same policy in the plan
  it only warns, as that may be what corrects it, and compares again after Terraform.
- **A part of the bus's module is only there in a project that shares a bus** (`sharing` beside `module`, `kind.EventSharer`). So nothing that is generated for any other project changes but its roles.
- **rdk publishes the bus's ARN itself,** under the bus's own name, once the policy is there. An address of that name in a `published-addresses` is refused.
- **`events/<bus>.json` doesn't say who may listen, or where the bus is.** It has a version, and a new field in it needs no new one.
- **An event's schema is in that file, complete, as JSON Schema 2020-12.** It is always in `$defs` under its name, and the event has only a `$ref` to it. One of another repository has its source in front, as `mailer-index-job`, and two that would have one name are refused (`schema-name`). So a listener's type in Go keeps its name, also when another event is shared with the same schema.
  What schemas refer to is there too, once, so that two events with one `address` can have one type.
  The schemas of events that aren't shared stay out. `openapi.Bundle` makes this, and a test reads the result back as the same schemas.
- **A `$ref` to a part of a file that is in no place for a schema is refused** if an event is shared with it, such as `#/x-parts/line`. What that part refers to would be missing from the file.
- **The apply role may subscribe to a bus with two tags:** its own environment in `rdk:environment`, and `rdk:shared`. The project of the bus is not in the condition, as the bus's policy decides about that.
- **Both roles may decrypt with the key of any bus of their environment, only through EventBridge.** EventBridge asks for that, and for nothing else, of whoever makes, reads or deletes a subscriber (measured). It doesn't need `rdk:shared`: after a bus had stopped being shared, the other project could not plan any more, so it could not take its own subscriber away, and the bus could not be deleted. Who may listen is still held by the bus's tags and its policy. So the key has no tag for sharing.
  `RolesVersion` is 43, as 42 is kept for other work.
- **A kind can have findings whose level a policy sets** (`schema.Kind.Findings`, `findings` in its policy). The first is `role_in_every_environment`, a warning by itself: one role that fits in every environment could mix test and production.
- **The audit report lists it too, and an entry that names no project** (DD-88). Letting in every rdk project of an environment is allowed, and someone should see it.
- **An entry is a connection that goes out** (DD-78). It has the bus's classification or states another, by the rules that connections have. One event can't have two.

**Not chosen.**

- Listing the projects that may listen: a project without rdk has no name that AWS knows.
- One list of all shared events for all roles: a role that may have one event could then ask for another.
- Making the policy anew after a refused change (`-replace`): the bus would have no policy for a moment.
- Only failing the plan when AWS has another policy, with a `postcondition`: it says so, but someone then has to put it right by hand.
- An extra tag on the provider for shared buses: once the last of them is gone, Terraform's state names a provider that is gone too.

**Residual risk / still open.**

- **AWS says only "Access denied." when the bus's policy refuses a role,** and names no policy. That it holds within one account is seen in the live test, as AWS's examples are for other accounts.
- **Changes of one bus at the same moment were not seen to fail.** AWS refuses one of two subscribers that are made at once (measured in DD-64, within one project). But in the live test, three changes of the policy and three deployments went well while another role made and deleted subscribers 75 times. The advice to run the job again stays.
- **Whoever can give a role tags, a path or a name can make it fit.** With the tag `rdk:project` of the bus's own project, it gets every event. It needs permissions of its own for that, and to subscribe.
- **A `*` in a name also fits a path that begins so,** such as `app-prod-*` and the role `other` at `/app-prod-team/`. IAM's `*` takes a `/`, and it has no condition for a role's name alone. The README says so. Tags, or a name without `*`, don't have this.
- **Taking out an event or a role cuts nobody off.** AWS looks only when a subscriber is made or its filter changes.
- **The apply role could let another account in,** as IAM can't look into the policy that it puts. It may do that only for its own project's buses.
- **For a moment a bus can have its tag before its policy,** when it begins to be shared. Its address isn't published until both are there.
- **A change of the policy that AWS refuses is put right by the next deployment, and not by the one that failed.** Until then the old policy is in force. The same goes for a change that someone makes by hand. If the next deployment changes the policy again, the refused one comes first, for some seconds, also if that is what the next one takes back.
