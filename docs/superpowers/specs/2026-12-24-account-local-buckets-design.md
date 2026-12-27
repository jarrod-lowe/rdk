# Account-local S3 buckets

**Status:** decided and implemented (2026-12-24; DD-20). The live test passed
and found one problem, since fixed (`skip_destroy`, under "Changing the option on
a deployed bucket"); the fix is to be retested live. Picks up the backlog item "Account-local S3 buckets, probably as the default".
Builds on the naming policy (`2026-12-22-environments-naming-design.md`) and
deployment data (DD-19, `2026-12-24-deployment-data-design.md`).

## Problem

A bucket is named `<project>-<env>-<resource>-<account>` in S3's global
namespace. The account number makes a collision unlikely, but does not reserve
the name: anyone may create it first, and anyone may take it after the bucket
is deleted and receive requests meant for it.

Since March 2026 S3 has *account regional namespaces*: only account `<account>`
can create a bucket named `<name>-<account>-<region>-an`, before or after that
name is used. AWS recommends it. Bootstrap's state bucket already uses it.

## What AWS and the provider do

| Fact | Source |
| --- | --- |
| The name is `<prefix>-<12-digit account>-<region code>-an`. The whole name is 3 to 63 characters, suffix included: 37 are left in `us-east-1`. | [Namespaces][ns] |
| Through the API the caller sends the **full** name and the header `x-amz-bucket-namespace: account-regional`. Only the console, and CloudFormation's `BucketNamePrefix`, add the suffix. | [Namespaces][ns] |
| A name may end `-an` only in this namespace. | [Naming rules][rules] |
| Other accounts can never create the name, even after deletion. | [Namespaces][ns] |
| Existing buckets cannot be renamed into it; moving means a new bucket and a copy. | [News blog][news], [migration blog][migrate] |
| All S3 features and integrated services work as for a global bucket, and applications need no change. | [Namespaces][ns] |
| Creating one needs `s3:CreateBucket` and nothing more. The condition key `s3:x-amz-bucket-namespace` applies to that action only, so an organisation can require the namespace. | [Namespaces][ns], [service reference][sar] |
| Provider 6.75.0: `aws_s3_bucket.bucket_namespace` is `account-regional` or `global`, optional and computed; it, `bucket` and `bucket_prefix` each force a new resource. Added in 6.37.0. | [Provider docs][tfdoc], [source][tfsrc] |
| With `bucket`, the provider sends the name **as written** and fails the create if it is not in the account-regional form. With `bucket_prefix`, it adds a **random id** and then the suffix. | [Source][tfsrc] (`resourceBucketCreate`, `validBucketName`), [name generator][tfname] |

So the author of the Terraform adds the suffix. `bucket_prefix` does not suit
rdk: the name would be random, unknown at generate time, and 26 characters
longer.

**ARNs, policies, CloudFront.** The ARN is still `arn:<partition>:s3:::<name>`,
with no account or region field, so IAM and bucket policies do not change.
The regional domain name is still `<name>.s3.<region>.amazonaws.com`, which is
what a CloudFront origin with origin access control uses. AWS states no
exception for CloudFront, but no page names CloudFront and this namespace
together; check it when the CloudFront kind is built.

**Regions.** The backlog says AWS's pages disagree. Today they do not appear to:

- the user guide says every region **except Middle East (Bahrain, `me-south-1`)
  and Middle East (UAE, `me-central-1`)** ([Namespaces][ns]);
- the [announcement][new] and the [news blog][news] say 37 regions at launch,
  including China and GovCloud, without a list. That fits "all but two" of the
  regions open in March 2026, though no AWS page confirms the count.

The user guide is the only page that names regions, so rdk follows it.

## Decided: an option on the bucket, on by default

**Decided by the user, 2026-12-24.** Account-local naming is a field of the
`s3-bucket` kind, set per bucket in its definition, on by default.

```yaml
kind: s3-bucket
name: photos
description: Uploaded photos
account_local: false   # optional; the default is true
```

| `account_local` | Name | Limit on `<project>-<env>-<resource>` |
| --- | --- | --- |
| `true` (default) | `<project>-<env>-<resource>-<account>-<region>-an` | 32 characters |
| `false` | `<project>-<env>-<resource>-<account>`, exactly as today | 50 characters |

It belongs to the definition, so it is the same in every environment and every
deployment (DD-9).

### The field

A boolean, which the schema does not have yet: this adds `schema.BoolType`. A
choice of two strings would need no new type, but the decision is an on/off
option and later kinds will want one too.

```go
{Name: "account_local", Type: schema.BoolType, Default: true,
    Description: "Whether the bucket's name is reserved for this AWS account and region " +
        "(S3's account regional namespace), so that no other account can ever take it. " +
        "The name then ends -<account>-<region>-an. Default true. Set it to false for a name " +
        "in S3's global namespace, which leaves 18 more characters for the project, environment " +
        "and resource names. Changing it on a deployed bucket replaces the bucket: an empty " +
        "bucket is deleted and a new one created. If the bucket holds any objects, old versions " +
        "included, S3 refuses to delete it and the apply fails; objects are never moved or deleted.",
    Example: "false"},
```

- Parse accepts only YAML `true` and `false`. A quoted `"false"`, `no`, `0` or
  `null` is a new error, `field-not-bool`, whose hint shows the unquoted form.
- The registry test checks that a `BoolType` default is a bool.
- The default reaches the kind through parse, as for other fields. `NameNeeds`
  also treats an absent value as true, so a caller that skips parse gets the
  safe name.
- The seeds contain no bucket, and the generated README lists no fields, so
  neither shows the option. The README's "Physical names" section changes (see
  Terraform, below).

## Design

### Where the suffix is added

**At generate time, with placeholders**, as `{account}` works
today. The names table and variables files hold
`acme-dev-photos-{account}-{region}-an`; the Terraform root replaces both
placeholders from `var.deployment`. Generated files still hold no deployment
data (DD-19), the name is readable in review, and it stays in one place.

Rejected: letting the module append the suffix (the names table, README and
length check would show a name that is not the bucket's), and `bucket_prefix`
(random).

- `naming.RegionPlaceholder = "{region}"` joins `AccountPlaceholder`.
- `naming.Need` gains `Suffix`: text the provider requires at the end of the
  name. The policy never sees it, because it is AWS's rule and not a choice.
  `requestNames` asks the policy for a name with the suffix's length taken off
  the limits and the reserved suffixes left out (they concern the end of the
  whole name), appends the suffix, and runs `naming.Check` on the result.
- `s3bucket.NameNeeds` returns, by option:

| | `true` | `false` (unchanged) |
| --- | --- | --- |
| `Suffix` | `-{account}-{region}-an` | none |
| `Shape.Global` | false | true |
| Length | 3–63, whole name | 3–63 |
| `Forbidden` | the reserved prefixes, and every reserved suffix but `-an` | today's list, `-an` included |
| `Namespace` | `aws/s3-bucket/<account>/<region>` | `aws/s3-bucket` |

`NameInputs` stays `["name"]` for both.

### Length

The suffix is 17 characters plus the region code: 26 in `us-east-1`, 31 in
`ap-southeast-2`. Definitions hold no region, and a repository's deployments
may use several.

**Decided: always measure with a 14-character region**, the longest that
rdk accepts (`ap-southeast-2`, `ap-northeast-1`, `cn-northwest-1`). A
definition is then valid in every region or in none: a copy in Sydney cannot
hit an error it can fix only by renaming upstream's resource, and moving an
environment never makes a name too long. The cost is up to 5 characters in
regions with short codes. It can be relaxed later; tightening it later would
break repositories.

- `naming.MaxRegionLength = 14`. The deployment file's `region` gets
  `MaxLen: naming.MaxRegionLength`, so nothing longer gets past the check. A
  longer code would need an rdk release; the known ones are ISO regions, which
  are already a backlog item.
- 32 characters is tight: with the longest project (20) and environment (8)
  names, 2 are left for the resource, against 20 today. More typically,
  `acme-prod-` leaves 22.
- `name-not-possible` therefore explains the suffix, and says first to shorten
  a name, then that `account_local: false` allows 18 more characters at the
  cost of the reserved name. rdk still never truncates.

### Clashes

Two account-local buckets clash only in the same account and region, which
`NameTable` cannot know: it gives each environment a region of its own. So a
clash between environments is found by `NameClashes`, for each deployment, as
for Lambda functions and log groups. Within one environment it is still found
from the definitions. Global names keep today's rule. An account-local and a
global name can never be equal, since only one ends `-an`.

**Fix needed.** `NameClashes` always explains itself with "`X` and `Y` are one
account" and a hint about account numbers. With the region in the namespace,
two environments may use the *same* account name and clash because this
deployment gives them the same region. The message must say which it is.

**The state bucket.** rdk's own state bucket is in the same namespace, named
`<state_prefix>-<account>-<region>-an`, so a bucket whose
`<project>-<env>-<resource>` equals `aws.state_prefix` would be the state
bucket. `NameClashes` compares each deployment's bucket names with that
deployment's state buckets and reports `name-clash` on the deployment file at
`aws.state_prefix`. Deployments need no comparison with each other, since two
may not share an account (`deployment-account-shared`).

### Terraform

- Every name input becomes
  `${replace(replace(var.names["photos"]["name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`.
  One form for all names keeps the root independent of the option.
- `ModuleCall` passes `account_local` through, and the module gains the input:

```hcl
resource "aws_s3_bucket" "this" {
  bucket = var.name
  # null, not "global": the request for a global bucket is then the same as
  # before this option existed.
  bucket_namespace = var.account_local ? "account-regional" : null
}
```

- The README's "Physical names" note explains both placeholders and what a name
  ending `-an` means. The `names` variable's description mentions `{region}`.

### Connections

Nothing changes in the offer. IAM statements use `module.<bucket>.arn`, and
`<TARGET>_BUCKET_NAME` and `_BUCKET_ARN` are module outputs, so consumers
receive the real full name and ARN. Changing the option updates them in the
same apply.

The 4 KB environment check needs lengths. `connect.Names.primary` replaces
`{account}` with 12 digits, and must now give each name holding `{region}`
twice, with a 9- and a 14-character region, so that the existing shortest and
longest bounds are right wherever it is deployed. Each value grows by at most
18 bytes.

### Permissions

None to add. When this was written the apply role had `AdministratorAccess`, so
the roles templates did not change and nobody re-bootstrapped. Since DD-21 it
does not: it creates buckets with this project's and environment's tags, under
their names, which account-local names keep. The plan role is read-only. In an
organisation that requires the namespace, `account_local: false` fails at apply
with `AccessDenied`. That is the organisation's rule working; rdk cannot see it
earlier.

### Changing the option on a deployed bucket

Both name and namespace force a new bucket. Terraform deletes the old one
first. The module never sets `force_destroy` and has no input for it (a test keeps it so), so S3 refuses to delete a bucket
that holds objects (old versions included) and the apply fails part-way: data is not
lost. An **empty** bucket is replaced without complaint.

**The public access block stays.** Terraform destroys
`aws_s3_bucket_public_access_block` before the bucket. The live test showed that
a failed replacement therefore left the old bucket without it until the next
successful apply. The bucket was not public: it had no policy, and its object
ownership was `BucketOwnerEnforced`, which disables ACLs. But a safeguard was
gone. The module now sets `skip_destroy = true` on it, so Terraform only drops it
from the state, and it goes when the bucket is deleted. Tried live, the apply
still failed with `BucketNotEmpty`, all four settings stayed on, and a later
`terraform destroy` worked. It is the bucket's only sub-resource in the module.

The provider reads `skip_destroy` from the state when it destroys, so a bucket
deployed before this is protected only once an apply has stored the setting. An
apply that both brings the setting and replaces the bucket is not protected.

How the author is told:

1. **The field's documentation**, above.
2. **The pull request's plan comment**, which already lists
   `module.photos.aws_s3_bucket.this (replace)` for each environment.
   `plan-summary.sh` adds one warning line when an `aws_s3_bucket` is replaced
   or destroyed, saying that an empty bucket is deleted and that one holding any
   objects, old versions included, makes the apply fail. It needs
   only the resource's type and action, never a value.
3. **Not `rdk apply`.** It does not know what is deployed (rule 2). It could
   compare with the last generated names, but the warning would appear once,
   vanish on the next run, and fire for buckets never deployed.

To keep the data: define a second bucket with the other setting, deploy, copy
the objects, move the connections, then empty and remove the first.

### Regions without the namespace

**Bahrain and UAE cannot be deployed to at all today, whatever this option
says:** bootstrap's state bucket needs the namespace, and its CloudFormation
fails there. Turning the option off on every bucket would not help.

| Option | Consequence |
| --- | --- |
| Error naming the region (**chosen**) | Stops at `rdk apply`, before CloudFormation fails. |
| Error telling the author to set `account_local: false` | Bad advice today: the state bucket still fails. |
| Fall back to a global name with a warning | Never reached today. The setting would say one thing and the bucket be another, by region. When AWS adds the region, dropping it from rdk's list would replace live buckets. |
| Fall back silently | As above, and breaks rule 6. |

**Decided:** a new error, `deployment-region-unsupported`, on the
deployment file at `environments.<env>.region`, once per environment, naming
the state bucket as the reason and suggesting another region. The list holds
the *unsupported* regions (`me-south-1`, `me-central-1`), so new regions work
without a release. It sits beside `bootstrap.StateBucketName`.

**Mixed deployments.** One file with a supported and an unsupported region is
an error at the unsupported environment. As with any error, `rdk apply` then
generates nothing until it is fixed, and that includes another repository's
deployment file merged from a copy.

**If the state bucket ever supports those regions,** the check should become an
error per bucket that has the option on, telling the author to set
`account_local: false`, and still not a fallback. The option is per definition,
so that choice gives the bucket a global name in *every* deployment, replacing
it where it already exists. That is a visible, reviewed cost, where a fallback
would hide it. A copy that alone needs such a region would then have to change
a shared definition; that case would justify a per-deployment setting, which is
not worth adding before it exists.

### Existing buckets

The default changes the name of every existing bucket. **Decided: no pin
and no migration.** DD-7's pins are not built, and rdk has no users beyond its
own testing (DD-19). Anyone with a bucket to keep sets `account_local: false`
in the same change as the upgrade, which leaves it untouched. The PR
description says so.

## Decided by the user

All on 2026-12-24, besides the option itself:

1. **Length:** 32 characters everywhere, measured with the longest region code.
2. **Bahrain and UAE:** `rdk apply` refuses them.
3. **Existing buckets:** none needs keeping, so the default changes with no pin
   and no migration.

## Tests

**Unit.**

- schema and parse: `BoolType` accepts `true` and `false`, rejects strings,
  numbers and null with `field-not-bool`, applies its default; the registry
  test covers it.
- `s3bucket`: `NameNeeds` for on, off and absent; off is asserted equal to
  today's need, field by field; `NameInputs` matches both.
- `naming` and `apply`: the suffix is appended and the whole name checked; 32
  characters pass and 33 fail, 50 and 51 with the option off; the hint
  mentions `account_local` only when it is on; a policy never sees the suffix.
- clashes: same account and region clash; different regions do not; same
  account name with one region gives the region message; on and off never clash;
  a bucket named like the state bucket clashes, for each deployment and its own
  prefix, and a global one does not.
- `connect`: length bounds with the shortest and longest region.
- deployment: a 15-character region is refused; `me-south-1` and `me-central-1`
  give `deployment-region-unsupported`, alone and beside a supported region.
- pipeline: `plan-summary.sh` warns for a replaced and a destroyed bucket, and
  for nothing else.

**Golden.** Existing cases change to the new names. The `connections` case has
two buckets: `archive` gets `account_local: false`, so both forms are in one
root. The `environments` case shows the names per environment.

**Real Terraform (no AWS).** `TestTerraformValidate` covers both settings
through the golden cases. The console test evaluates both name expressions for
two accounts and two regions. A new `terraform test` with
`mock_provider "aws"` applies the module, for each setting, and asserts `bucket` and
`bucket_namespace`, and that the public access block has `skip_destroy`. A mocked provider does
not run the real create or its name validation, hence the next part.

**Live, in Sandbox, before the PR leaves draft.** Through the generated
pipeline in the test repository:

1. Deploy two buckets, one per setting, and a Lambda connected to both. Confirm
   both names, and that the Lambda reads and writes each through the names in
   its environment variables.
2. Plan again: no changes, for both.
3. Change the option on one empty bucket, in each direction: the comment shows
   the replacement and its warning, the apply succeeds, and the Lambda works.
4. Change it with an object in the bucket: the apply fails, the object
   survives with its public access block, and changing the option back recovers.
5. Clean up.

The bootstrap templates do not change, so bootstrap is not repeated.

## Documents to update

- `docs/errors.md`: `field-not-bool`, `deployment-region-unsupported`; the
  `name-not-possible` and `name-clash` rows.
- `docs/design-decisions.md`: a new DD-20 (the option, its default, the length
  rule, no fallback); DD-19's list of placeholders.
- `docs/backlog.md`: remove the item; keep "an organisation-wide policy could
  mandate the namespace" with DD-7's policy work; note under ISO regions that
  `MaxRegionLength` must rise.
- Environments and naming spec: the table of shapes and room, pointing here.
- Deployment spec, "Out of scope": Bahrain and UAE now fail at `rdk apply`.
- `s3bucket.go`: the comments that point to the backlog.

## Implementation steps

One PR, opened as a draft. Each step is test-first and leaves the suite green.

1. `CLAUDE.md` (new; the repository has none), with:

   > ## Pull requests
   >
   > - A pull request stays in **draft until it is tested**. If it can affect
   >   deployment (generated Terraform, the pipeline, bootstrap or permissions),
   >   that includes a live test in the Sandbox account. Put the results, and
   >   anything not tested, in the description.
   > - Do not mark a pull request ready, or suggest merging it, before then.
   > - If Codex does not review a draft by itself, ask it with an
   >   `@codex review` comment.

2. `schema.BoolType`, parse, `field-not-bool`.
3. `naming`: `RegionPlaceholder`, `MaxRegionLength`, the stand-in helpers,
   `Need.Suffix`; `requestNames` applies it.
4. `connect`: both region lengths. `NameClashes`: the corrected message.
5. The `account_local` field, `NameNeeds`, the module and `ModuleCall`; the
   root's nested `replace`; the README text; golden files.
6. The region's `MaxLen` and `deployment-region-unsupported`.
7. The warning in `plan-summary.sh`.
8. The `terraform test`; the documents above.
9. Full suite, Codex review if wanted, the live test, then ready for review.

## Not confirmed

- What S3 returns in Bahrain or UAE, and whether AWS has added either since the
  page was written.
- The exact regions behind AWS's "37".
- Whether Codex reviews drafts by itself (the `CLAUDE.md` wording covers both).
- Behaviour with CloudFront in particular (above).
- That the provider sends no namespace header after a switch from on to off.
  A real plan (provider 6.75.0, a hand-made state, no AWS) shows the
  replacement with the namespace "known after apply", so the old value is not
  carried over; live test step 3 covers the create itself.

[ns]: https://docs.aws.amazon.com/AmazonS3/latest/userguide/gpbucketnamespaces.html
[rules]: https://docs.aws.amazon.com/AmazonS3/latest/userguide/bucketnamingrules.html
[new]: https://aws.amazon.com/about-aws/whats-new/2026/03/amazon-s3-account-regional-namespaces/
[news]: https://aws.amazon.com/blogs/aws/introducing-account-regional-namespaces-for-amazon-s3-general-purpose-buckets/
[migrate]: https://aws.amazon.com/blogs/storage/migrate-to-amazon-s3-account-regional-namespaces/
[sar]: https://servicereference.us-east-1.amazonaws.com/v1/s3/s3.json
[tfdoc]: https://github.com/hashicorp/terraform-provider-aws/blob/v6.75.0/website/docs/r/s3_bucket.html.markdown
[tfsrc]: https://github.com/hashicorp/terraform-provider-aws/blob/v6.75.0/internal/service/s3/bucket.go
[tfname]: https://github.com/hashicorp/terraform-provider-aws/blob/v6.75.0/internal/create/naming.go
