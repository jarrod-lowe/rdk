# Lambda — the first resource deployed end to end

**Status:** approved design, pre-implementation.

## Problem

DD-11 step 2: a Lambda kind, with its own module and a seeded Go handler behind
an interface, that a developer can deploy to one environment by running
`terraform apply` by hand. PR-1 proved that a definition becomes a deterministic
tree, but `s3-bucket` has no code in it. This PR proves that a definition
becomes something you can deploy and run: definition, then generated code and
Terraform, then build, then deploy, then invoke.

Three existing decisions constrain the shape:

- **DD-8.** `rdk apply` is pure, local and offline. It cannot run `go build`.
- **DD-3.** The generated entrypoint lives in the managed directory and calls
  into a user-owned package that rdk seeds once and never rewrites. The
  contract is a Go interface, so a contract change is a compile error in the
  user's file.
- **DD-1.** Output is deterministic. The built artifact should be too, or
  Terraform redeploys the function on every run.

## Decisions taken in review

| Question | Decision |
| --- | --- |
| What builds the handler | A separate build step that `rdk apply` generates, run by hand in this PR and by the DD-8 pipeline in PR-4. Terraform only takes the zip and its hash. |
| Where `go.mod` comes from | `rdk init` seeds it once, following DD-3: absent → seed, present → never touch. `rdk apply` reads the module path from it. |
| The module path when seeding | `rdk init --module <path>`. If omitted, it comes from `git remote get-url origin`. With neither, init still succeeds: it seeds `rdk/config.yaml`, skips `go.mod`, and warns, naming `--module` (changed 2026-12-21 so that zero-argument init keeps working for repos with no Go code). `rdk apply` fails with `go-mod-missing` only once a Lambda needs the module path. |
| Where user code lives | `handlers/<name>/`, one package per Lambda. |
| The contract | Managed code in `rdk-managed/` sets up logging and tracing, starts the Lambda runtime, and calls into the user's code. The definition names the input and output types. They may be AWS types or the user's own, and a user type is seeded if it is missing. Later, connections supply the types they need, often AWS ones. |
| How types are written in YAML | A structured mapping (`{ aws: S3Event }` or `{ type: ResizeRequest }`), in the same spirit as DD-12 references. There is no string grammar. |
| Whether a user type "already exists" | Decided per file: `handlers/<name>/<snake>_type.go` is seeded only if that file is absent. The `_type` suffix stops Go's filename build rules (`_test`, `_<GOOS>`, `_<GOARCH>`) from ever matching a seeded file. rdk never parses user Go code. |
| How the AWS Lambda dependency reaches `go.mod` | rdk never edits `go.mod` after seeding. The build step runs `go mod tidy -diff`, which writes nothing, and fails with "run `go mod tidy`" if anything is missing. |
| Observability | JSON `slog` and OpenTelemetry tracing, set up by the managed code. It is fixed in this PR and meant to become configurable later. |

## Goals

- A `kind: lambda` definition, after `rdk apply`, the build step and
  `terraform apply`, gives a working function that can be invoked, with the
  user's handler running in it.
- Running the build twice on the same source and toolchain gives
  byte-identical zips, so a rebuild with no changes plans no change.
- The user owns everything outside `rdk-managed/`: `go.mod`, `go.sum` and
  `handlers/`. rdk creates those files once and never writes them again.
- If the contract changes, the compile error lands in the user's file, not in
  managed code.

## Non-goals

- Triggers and connections (PR-3). A Lambda in this PR is invoked directly.
- Multiple environments, naming policy, and the pipeline (PR-3 and PR-4).
- Configurable observability. That comes later, as a policy value (DD-7).
- Any language other than Go (DD-11).
- Deleting a removed Lambda's handler directory. rdk warns and leaves it
  (DD-3).

## Design

### The definition

```yaml
kind: lambda
name: thumbnailer
description: Resizes uploaded images into thumbnails
input:  { type: ResizeRequest }   # or { aws: S3Event }
output: { type: ResizeResult }
memory_mb: 256          # optional, default 128
timeout_seconds: 30     # optional, default 10
```

- `input` and `output` are required. A type reference has exactly one key:
  - `aws` names an entry in a curated table that rdk owns, mapping a name to a
    Go import path and type (for example, `S3Event` maps to
    `github.com/aws/aws-lambda-go/events` `S3Event`). An unknown name is a
    field-level diagnostic that lists the known names.
  - `type` is a Go identifier, exported, for a type the user owns in
    `handlers/<name>/`.

  The starting AWS table is small: `S3Event`, `SQSEvent`, `SNSEvent`,
  `EventBridgeEvent`, `APIGatewayV2HTTPRequest` and
  `APIGatewayV2HTTPResponse`. Connections in PR-3 grow it.
- `name` is stricter than other kinds' names, because it becomes the function
  name, the IAM role name, a Go package and the `handlers/<name>/` directory. It
  must match `^[a-z][a-z0-9-]{0,31}$`: lowercase letters, digits and dashes,
  starting with a letter, at most 32 characters. Lambda function names and IAM
  role names both cap at 64, and the 32 left over are headroom for the prefix
  naming policy (DD-7) will add. Naming policy checks the composed name against
  64 when it lands. Lowercase only, because IAM role names are unique without
  regard to case and some filesystems ignore case. A name that is a Go keyword
  or `main` once its dashes are removed is rejected, since that becomes the
  package name.
- User type names (`{ type: X }`) must be ASCII, exported Go identifiers, and
  may not be `Handler` or `New`, which the seeded `handler.go` declares.
- `description` is at most 256 characters, Lambda's own limit.
- `memory_mb` and `timeout_seconds` are integers with Lambda's own bounds
  (128–10240 and 1–900), checked at parse time.
- The runtime is `provided.al2023` on `arm64`, and neither is configurable in
  this PR.

### Spine changes to support it

- **schema** gains two field types:
  - `IntType`, with optional bounds;
  - `TypeRefType`, a one-key mapping that is validated as described above.
- **parse** validates the new types with the same field-level diagnostics as
  existing fields, under new codes (`field-not-int`, `int-out-of-range`,
  `bad-type-ref`, `unknown-aws-type`), each documented in `docs/errors.md`.
- **apply** gains two things:
  1. Seeding during apply, through the existing `Store.Seed`: create once and
     never overwrite. Today only `rdk init` seeds.
  2. Reading the module path from `go.mod`, using `golang.org/x/mod/modfile`
     rather than hand-parsing. A missing or unparsable `go.mod` is a
     diagnostic with the hint `rdk init --module <path>` or
     `go mod init <path>`.
- **init** gains `--module` and the seeded `go.mod`. Its `go` directive is the
  Go version rdk itself was built with, following DD-17's "track the current
  toolchain".

### Seeding happens under the transaction lock

`Materialize` rejects repo-root entries today. They are reserved for DD-14's
outside files, which rdk owns and reconciles. Seeds are different: the user
owns them, and rdk creates each one once. A seed still counts as a write, and
`rdk lock` promises that no apply writes anything while the repository is
held. So seeding cannot be a separate `Store.Seed` call made before
`Materialize`.

Instead, `FileSet` gains a seed list (`set.Seed(path, data)`), kept separate
from outside files. `Materialize` creates the seeds under `.rdk/apply.lock`:
after the re-check that comes before anything becomes visible, and before
the displace and publish renames. Each seed is created once, and an existing
file is left alone, exactly as `Store.Seed` does today. If seeding fails, the
apply aborts with nothing published. Any seeds already created are the
user's files, and re-running is safe, because a second attempt skips seeds
that already exist.

`rdk init` seeds `go.mod` through the existing `Store.Seed`, as it already
does for `rdk/config.yaml`.

### What `rdk apply` produces

```text
go.mod                          # seeded by rdk init; user-owned
handlers/thumbnailer/           # seeded by rdk apply, per file; user-owned
├── handler.go                  #   New + Handle: "not implemented"
├── resize_request_type.go      #   type ResizeRequest struct{}
└── resize_result_type.go       #   (one file per user type)
rdk-managed/
├── lambdaruntime/              # Go package: logging, tracing, Start
├── lambda/thumbnailer/main.go  # package main: names types, calls Start
├── build/main.go               # go run ./rdk-managed/build
└── terraform/
    ├── main.tf.json            # module "thumbnailer" → ./modules/lambda
    └── modules/lambda/         # function, role, log group, tracing
```

Because the managed directory and `handlers/` are in the same Go module as the
user's code, imports just work. `go vet ./...` and `go test ./...` in the
user's repo also cover the managed code, which is what we want.

### The contract

`rdk-managed/lambdaruntime` (generated, so it is replaced on every apply):

```go
type Handler[In, Out any] interface {
    Handle(ctx context.Context, in In) (Out, error)
}

// Start sets up slog and OpenTelemetry, calls newHandler once per cold
// start, then serves invocations through it.
func Start[In, Out any](newHandler func(context.Context) (Handler[In, Out], error))
```

The generated `main.go` names the types from the definition, so the generated
code never has to discover them from user code. The handler package is always
imported as `userhandler`, so no lambda name can clash with `main.go`'s own
identifiers (`context`, `events`, `lambdaruntime`, `handler`):

```go
import userhandler "example.com/svc/handlers/thumbnailer"

type handler = lambdaruntime.Handler[
    userhandler.ResizeRequest, userhandler.ResizeResult]

func main() {
    lambdaruntime.Start(func(ctx context.Context) (handler, error) {
        return userhandler.New(ctx)
    })
}
```

The seeded `handlers/thumbnailer/handler.go` (user-owned from then on):

```go
// The compiler checks this line against the types in rdk/thumbnailer.yaml.
// If you change input or output there, this is where the error appears.
var _ lambdaruntime.Handler[ResizeRequest, ResizeResult] = (*Handler)(nil)

type Handler struct{}

// New runs once per cold start: create SDK clients and read config here.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }

func (h *Handler) Handle(
    ctx context.Context, in ResizeRequest,
) (ResizeResult, error) {
    return ResizeResult{}, errors.New("thumbnailer: not implemented")
}
```

The `var _` assertion carries DD-3's requirement into the user's own file. If
the user deletes it, the error moves to the generated `main.go`, which is
still a compile error, just in a worse place.

### Observability

`Start` sets up the following before the first invocation:

- **Logging:** a JSON `slog` handler on stdout as the default logger. A record
  logged with the invocation's context (`slog.InfoContext(ctx, ...)`) carries
  the request id and the trace id. A record logged without it (`slog.Info`)
  carries neither. That is deliberate: the only context-free alternative is a
  process-wide "current invocation", which would put the wrong request id on log
  lines once Lambda runs invocations concurrently in one process, and a missing
  id is better than a wrong one. The seeded `handler.go` tells the user to log
  with the context.
- **Tracing:** an OpenTelemetry tracer provider, with the Lambda
  instrumentation wrapping each invocation in a span and the span placed in
  `ctx`. User code adds child spans with the ordinary OpenTelemetry API.

**The export path is the AWS Distro for OpenTelemetry (ADOT) Lambda layer**
(decided 2026-12-21). The layer runs a collector extension in the function's
environment. `lambdaruntime` exports OTLP to that local collector, and the
collector forwards the traces to X-Ray. The layer ARN is region-specific, so
it becomes a module variable with a pinned default. The plan's first task
pins that ARN and the dependency versions, and confirms with a real deploy
to a sandbox account that a trace arrives. The module turns on active
tracing and grants the role write access to X-Ray.

Pinned and confirmed by Task 1 on 2026-12-21. A throwaway `provided.al2023`
arm64 function, built with exactly these versions and given this layer, was
deployed to the sandbox account in `ap-southeast-2` and invoked twice. Each
invocation produced a trace in X-Ray containing the handler's child span,
linked to Lambda's own function segments. Each also wrote a JSON log line to
CloudWatch with the request id and the matching trace id. The layer's default
collector configuration (`/opt/collector-config/config.yaml`) needed no
environment variables or extra setup. The probe's resources were deleted
afterwards.

`lambdaruntime` should use `otellambda/xrayconfig` (same module version), which
was what the probe used. Its `NewTracerProvider` exports OTLP to the layer's
local collector with X-Ray-compatible trace ids, and its
`WithRecommendedOptions` wires the tracer provider and the X-Ray propagator
into `otellambda.InstrumentHandler`.

- **Layer:**
  `arn:aws:lambda:<region>:901920570463:layer:aws-otel-collector-arm64-ver-0-156-0:4`.
  The account and name are the same in each commercial region.
- **Go modules:**
  - `github.com/aws/aws-lambda-go` v1.55.1;
  - `go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda`
    v0.73.0;
  - `go.opentelemetry.io/otel`, its SDK and the OTLP exporters, all v1.48.0;
  - `golang.org/x/mod` v0.44.0.
- **Known issues with this layer:** two open security issues against it,
  aws-otel-lambda #1162 (grpc 1.82.1, CVE-2026-84445, believed unreachable in
  the collector) and #1171 (built with Go 1.26.7, CVE-2026-111943). Both are
  unfixed as of this date. AWS Inspector and Security Hub will flag functions
  that use the layer. Because the ARN is a module variable, moving to a fixed
  layer is a one-line change to its default.

### The build step

`go run ./rdk-managed/build` is a generated Go program that uses only the
standard library. Being Go, it is cross-platform and needs no `zip` tool. It
finds the module root itself (`go env GOMOD`), so it runs from anywhere in the
module, and fails if there is no `rdk-managed/` there rather than building
nothing. It then:

1. Runs `go mod tidy -diff`. A diff means `go.mod` is missing something, so it
   stops and prints the `go.mod` part of the diff and the exact
   `go get <module>@<version> ...` for the runtime's pinned dependencies,
   followed by `go mod tidy`. If go fails without a diff, it reports go's own
   error and offers no remedy.
2. Checks, with `go list -m`, that each pinned dependency is selected at no
   lower than its pinned version, replace directives included, and reports
   every shortfall at once.
3. For each Lambda, builds with `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build
   -trimpath -buildvcs=false -tags lambda.norpc -ldflags="-s -w -buildid="`,
   writing a binary named `bootstrap`. The environment is pinned so the user's
   settings cannot change the binary: `GOARM64=v8.0`, `GOEXPERIMENT=` (empty),
   `GOFIPS140=off`, `GOWORK=off` and `GOFLAGS=-mod=readonly`, which also
   means a build never edits `go.mod`. `GOENV` is left alone so private
   module settings still apply.
4. Zips it with `archive/zip`, using a fixed modification time and fixed
   permissions, into `.rdk/build/<name>.zip`. `.rdk/` is already rdk's
   self-ignoring directory, so build output never reaches git.

The Terraform reads the zip with `filename` and
`source_code_hash = filebase64sha256(...)`. Same source plus same toolchain
gives the same zip, which means no redeploy. Reproducibility holds for the
same Go toolchain: a different Go version may compress or compile differently.

### The Terraform module

`modules/lambda` creates:

- the function (`provided.al2023`, `arm64`, active tracing);
- an execution role, with basic execution and X-Ray write permissions;
- a CloudWatch log group with an explicit retention period, linked from the
  function's `logging_config` with `log_format = "JSON"` (Terraform requires a
  format alongside the log group, and JSON matches the bootstrap's slog output). It is created by
  Terraform, not implicitly by Lambda, so `terraform destroy` removes it too.

Module inputs: `name`, `description`, `memory_mb`, `timeout_seconds`, and
`zip_path`. rdk emits the expression that points `zip_path` at
`.rdk/build/<name>.zip`, and DD-12 allows rdk-emitted expressions. Outputs:
the function's ARN and name, ready for PR-3's references.

### Handler directories with no definition

On apply, any `handlers/<dir>/` with no matching Lambda definition gets a
warning diagnostic (`orphaned-handler`) and is left in place, as DD-3
prefers.

## Testing

- **Golden:** a new `testdata/golden/lambda` case, covering the generated
  `main.go`, the runtime package, the build program and the Terraform. The
  test also checks the seeded files and that a second apply changes nothing.
- **Seeding:** existing files are never overwritten, one file is seeded per
  user type, and an AWS type seeds nothing.
- **Compile:** the golden output plus the seeded handlers are built with
  `go build ./...` against real dependencies. Like `TestTerraformValidate`,
  this needs the network, so it is a smoke test run locally and in CI.
- **Build reproducibility:** the build runs twice and the two zips must be
  byte-identical.
- **Terraform:** `TestTerraformValidate` covers the new module. CI already
  installs OpenTofu.
- **Deploying by hand:** the PR's evidence is a real `terraform apply` into a
  sandbox account, then `aws lambda invoke` returning the stub's error,
  followed by a trace in X-Ray and a JSON log line in CloudWatch.

## Resolved at approval

1. **The OpenTelemetry export path is the ADOT layer.** The plan's first
   task pins its ARN and versions against a real account (see
   Observability).
2. **`output` is required.** An optional form, for handlers that return
   nothing, can be added later without breaking anything.
3. **Log retention is a fixed 30 days,** until policy (DD-7) can supply a
   value.
