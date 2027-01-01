# The CDN kind

**Status:** approved on 30 December 2026 (DD-54), and built. The live test below has passed. It builds on policies
(`2026-12-27-policies-design.md`), a bucket's own settings (DD-36) and published addresses (DD-43). It covers W4 and W5 of jmail-web's
requirements.

**Changed on 31 December 2026:** the CDN names its bucket under `connections`, as every other use of another resource is named, and no longer in the
field `bucket`. The old field is refused, with the connection to write. The connection has nothing to set, and there is exactly one to a bucket. The
bucket's `served_by`, the checks and what is deployed did not change. The rest of this page has the first form. The first definition below is now:

```yaml
kind: cdn
name: site
description: The web app
connections:
  site-files:
    - {}
unknown_paths: start-page
```

A kind, `cdn`, serves the files of one `s3-bucket` to everyone over HTTPS, on CloudFront's Free plan.

## The definition

The CDN names the bucket, and the bucket names the CDN. Unless both agree, `rdk apply` stops with an error, so one wrong name can't show
everyone the files of a bucket that isn't for them.

```yaml
kind: cdn
name: site
description: The web app
bucket: site-files
unknown_paths: start-page
```

```yaml
kind: s3-bucket
name: site-files
description: The web app's files
served_by: site
```

| Field of `cdn` | Default | What it is |
| --- | --- | --- |
| `bucket` | Required | The bucket whose files are served. *Superseded:* it is a connection now |
| `unknown_paths` | `not-found` | What a path that isn't a file gets: `not-found` or `start-page` |
| `plan` | The policy's: `free` | How it is paid for: `free` or `pay-as-you-go` |
| `requests_per_address` | The policy's: 2,000 | The most requests that one address may make in 5 minutes, 10 to 2,000,000,000. Free plan only |
| `deletion_protection` | `true` | Whether a deployment that would delete the CDN is stopped |

A policy can say what a definition leaves out, with values for each type of environment:

```yaml
kind: policy/cdn
name: cdns
description: How CDNs are paid for
defaults:
  plan: { default: free, dev: pay-as-you-go }
```

- A CDN's address can be published for other projects (DD-43), as `url`.
- A bucket with `served_by` can't be stored as `glacier-instant` in any type of environment, as reading from it costs about 23 times more.
- These are errors: a CDN whose bucket doesn't name it, a bucket whose CDN serves another one, a name that is no definition or one of another
  kind, and two CDNs for one bucket.

## What a visitor gets

The rule for paths looks at whether the last part has a dot. A small CloudFront function applies it (`paths.js` in the module), as
CloudFront's own error pages would also hide a missing script.

| Path | `unknown_paths: start-page` | `unknown_paths: not-found` |
| --- | --- | --- |
| `/` | `index.html` | `index.html` |
| `/app.123.js`, in the bucket | The file | The file |
| `/app.123.js`, missing | 404 | 404 |
| `/inbox/42` | `index.html` | 404 |
| `/docs/` | `index.html` | 404 |
| `/user/jane.doe` | 404, because of the dot | 404 |

- An encoded dot (`%2E`) or slash (`%2F`) counts as one.
- **A path that names nothing is always `index.html`:** `//`, `/.`, `/a/..` and the like. S3 would answer a request with no file name with the list of
  the bucket's files, which the CDN may read.
- A test runs the function in Node for each of these. CloudFront's own runtime is for the live test.

**Safe headers are always sent, with nothing to set.** They come from AWS's `SecurityHeadersPolicy`:

- Browsers use HTTPS only, for a year after each visit. Plain HTTP is redirected.
- No other site can show this one inside itself. The site can still frame its own pages.
- Browsers don't guess file types, and send other sites only the site's address, not the path.

The limits on what a page may load and connect to are not among them. They stay in the start page, as W3 says, and the Free plan doesn't allow
header policies of our own.

**Caching follows what each file says** (AWS's `CachingOptimized`). A file marked `no-cache` is checked again after one second, which is the
least that this policy keeps a file, so a new start page is served almost at once. A file with no mark can be stale for a day, so W2 must mark
every file. Only `GET` and `HEAD` are served, and query strings don't reach S3.

**Limits until W8 brings a domain name:** AWS accepts TLS 1.0 and 1.1 on its own `cloudfront.net` addresses, and that can't be changed.

## Cost, and a flood of visitors

**On the Free plan a flood costs nothing at CloudFront,** and an idle CDN costs nothing on either plan. A flood of 100 TB would cost about
US$9,770 on pay-as-you-go, by our estimate from AWS's prices.

|  | `free` | `pay-as-you-go` |
| --- | --- | --- |
| Included each month | 1 million requests, 100 GB | 10 million requests, 1 TB |
| Going over | No charge. AWS may slow it down | Charged, with no hard limit |
| How many | 3 for each AWS account, and none in one that is on the AWS Free Tier | 500 |
| Firewall (WAF) | Required, and included | None, as one costs US$6 to 7.30 a month |

- **S3 still charges for files that CloudFront hasn't cached:** US$0.44 for a million. Made-up file names could cause that, so the firewall
  blocks an address that passes `requests_per_address`. It counts each IPv6 address by itself, and one visitor can have many.
- **A fourth Free plan in an account fails in AWS,** and rdk can't see other projects' plans before. The deployment then stops with a new site still
  closed, as the bucket opens only once the plan is active. But the CDN and its firewall exist by then, and are charged by use: US$6 or more
  a month, mostly for the firewall. That lasts until the policy chooses pay-as-you-go for that environment, or the CDN is deleted.
- **A CDN that is already open on pay-as-you-go stays open** if AWS refuses its move to the Free plan. It is charged by use, as before, and for the
  firewall too, until the policy says pay-as-you-go again or a later deployment gets the plan.
- **Changing plan** keeps the CDN and its address.
- **No visitor logs are kept.** The Free plan has none, and they would hold visitors' addresses. The firewall's samples of requests are off for the
  same reason. Its counts, which have no addresses, are on.

### The order of a change

AWS lets go of neither the firewall nor the CDN while they are on a plan. So the plan starts after both and ends before them, and a firewall that
goes is deleted after the CDN has let go of it. The bucket's policy opens the site, so it is made last and deleted first. The Terraform in the
modules has this order, and a test applies each change with the real provider to an imitation of AWS that refuses any other: from the Free
plan to pay-as-you-go and back, and deletion.

CloudFront learns that a Free plan has ended some seconds later (between 10 and 13 in the live test), and refuses to let go of the firewall
until then. So a deployment that leaves the Free plan waits 60 seconds between the two, with a `sleep` on the computer that runs Terraform.

### A deployment that fails halfway

Terraform makes a part again if AWS made it and a later call for it failed.

- **The function, the access to S3, the firewall and the plan recover by themselves** in the next deployment. AWS refuses two functions, or two
  accesses to S3, with one name, so the failed one is deleted first. The CDN doesn't use it yet. A firewall may be in use, so the new one is made
  first, and its name ends in characters that differ each time.
- **A CDN that failed as it was made needs a person.** The next plan would replace it, and the pipeline doesn't let a deployment delete a CDN.
  An administrator disables and deletes it in the CloudFront console, and deploys again. The site isn't open yet, so no address is lost
  that anyone could use.

## Who can read the bucket

Only this one CDN can read the bucket's files from outside the project. The bucket itself stays closed, so a direct request is refused.

- The bucket's own module adds the permission to its policy, naming the CDN exactly. rdk connects the two, so neither overwrites the other.
- The CDN may also list the bucket, because S3 otherwise answers 403 and not 404 for a missing file. Visitors can't list it.
- **The two need each other**, but Terraform has an order for it: the bucket, then the CDN, and then the bucket's policy. For that the CDN gets
  the bucket's domain name from an output that doesn't wait for the policy, as all the others do. No other definition can refer to it.
- A new CDN answers 403 for the moment between the last two.

A bucket without `served_by` gets the same as before.

## Removing a CDN

A removed CDN loses its address for good, and AWS has no protection of its own for one. So rdk protects it as it does user pools and queues.

1. Set `deletion_protection: false`, and deploy. This adds the tag `rdk:deletable`.
2. Remove the definition, and the bucket's `served_by`, and deploy again.

Without step 1, the pipeline stops before it changes anything (`check-deletions.sh`). This matters because Terraform would otherwise end the
plan and switch the site off before AWS refused to delete it. It covers an `aws_cloudfront_distribution` in Terraform of your own too. As a second
guard, the deploy role may only delete a CDN with the tag. The plan in the pull request warns of both steps.

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 17). The deploy role can change only its own project's things, with these exceptions,
where AWS offers no limit:

| Thing | How it is held to the project | What is left open |
| --- | --- | --- |
| The CDN | By tags | Both roles can read the settings of a CDN that has no tags |
| Its function | By name, and by tags when it is made | Making one under any name that is free, with the project's tags |
| Its firewall | By name and tags |  |
| Its access to S3 (origin access control) | Can't be | The role could delete another project's, but AWS refuses while it is in use. It gets no right to change one |
| Its plan | Can't be | The role could cancel another project's Free plan. That site would keep working, but on pay-as-you-go. Or it could put another project's CDN on the Free plan |

The role is never given the actions that approve or upgrade to a paid plan.

What the apply role may do for websites is in a managed policy of its own, `WebPolicy` (`<project>-<environment>-rdk-web`). At the longest names
that rdk allows:

| Policy | Characters | Before | AWS's limit |
| --- | --- | --- | --- |
| `WebPolicy` | 2,567 | None | 6,144 |
| The apply role's inline policies | 7,577 | 7,406 | 10,240 |
| The plan role's inline policies | 2,304 | 1,572 | 10,240 |
| `DeployPolicy` | 3,431 | 3,431 | 6,144 |
| What both deploy roles may read | 5,136 | 5,136 | 6,144 |

The firewall must be made in `us-east-1`, in the United States, whatever Region the project uses. It holds settings only. CloudFront keeps copies
of the site's files around the world.

## The live test

It ran on 30 December 2026 in an account for tests, as the project `w4a1230` with a dev and a prod environment. The roles that rdk makes did the
deployments, from a computer and not from GitHub, with Terraform's state kept there. [Pull request 78](https://github.com/jarrod-lowe/rdk/pull/78)
has the cost.

1. **Each path gives what the table above says,** in both modes, and the bucket refuses a direct request.
2. **The headers are there** on a file, on the start page, on a 404 and on a blocked request. Another site's frame stays empty in Chromium, which
   got CloudFront's answers through this computer.
3. **A changed start page** was served in less than a second. That can be up to a second more, as AWS's policy keeps every file that long.
4. **The firewall and the Free plan are set as the policy says,** and the next plan shows no change. With a limit of 10 requests, an address was
   blocked after 41 seconds.
5. **One environment moved to pay-as-you-go and back,** with the same address.
6. **Dev's deploy role was refused prod's CDN, function and firewall,** and paid plans.
7. **Removing the definition without step 1 was stopped,** and the site stayed up.
8. **The real deploy roles then deleted both CDNs and all their parts.**

It found two faults, which are fixed:

- **The deploy role could not start a Free plan.** AWS checks what a CDN has served, with the role's own permission. So the role has
  `cloudwatch:GetMetricData`, which can't be held to one CDN. It shows numbers only.
- **A move from the Free plan failed the first time,** as CloudFront learned too late that the plan had ended. The module now waits (see the order
  of a change).

AWS does count the tags in a request that makes a CDN, a function or a firewall. A first deployment takes three to four minutes, mostly the CDN's.

**Not tested:** a browser that asks CloudFront itself, IPv6, edges other than Sydney's, ending another project's plan, and a fourth Free plan.
The last is tested against an imitation of AWS only.

## Left for later

- A domain name (W8), which can be added without a new CDN.
- Alarms and a dashboard (W17). Done since, in `2026-12-31-cdn-alarm-design.md` (DD-65), with no second alarm topic.
- Putting files in the bucket (W2). Done since, in `2026-12-30-publish-design.md` (DD-59), with no need to empty the cache.
- More than one bucket, or an API behind the same address.

## Sources

AWS's pages, read on 30 December 2026:

- [Flat-rate plans](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html) and [pay-as-you-go prices](https://aws.amazon.com/cloudfront/pricing/pay-as-you-go/)
- [Firewall prices](https://aws.amazon.com/waf/pricing/), which change on 1 February 2027
- [Access to a private bucket](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/private-content-restricting-access-to-s3.html)
- [Managed header policies](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/using-managed-response-headers-policies.html) and [cache policies](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/using-managed-cache-policies.html)
- [What each CloudFront permission can be limited to](https://servicereference.us-east-1.amazonaws.com/v1/cloudfront/cloudfront.json)
- [Terraform's Free plan resource](https://raw.githubusercontent.com/hashicorp/terraform-provider-aws/v6.75.0/website/docs/r/pricingplanmanager_subscription.html.markdown)
