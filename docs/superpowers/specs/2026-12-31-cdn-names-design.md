# W8: a CDN on its own domain name (DD-66)

**Status:** approved on 31 December 2026. Both parts are built. The live test passed, but for one thing: see [What the live test showed](#what-the-live-test-showed).

A site that a `cdn` (DD-54) serves can answer on a name of its own, such as `app.example.com`. It asks a `dns-zone` (DD-55) for the name, as a user pool
does for its login pages.

| Part | What | Built |
| --- | --- | --- |
| 1 | One name may be inside another: the pattern in the roles, the scripts and the session's policy | Yes |
| 2 | The CDN's name: the certificate, the records, the redirect, the protection and the warning. A login name waits for the site | Yes |

## Part 1: one name inside another

W7 refused a site at `example.com` with logins at `login.example.com`, or production at `example.com` with development at `dev.example.com`. Both are allowed
now, in one environment or in several, and in one zone or in two. `rdk apply` refuses only the same full name twice.

### The permission

To prove a name, AWS asks for a record such as `_3639ac514e785e898d2646601fa951d5.example.com`. W7 allowed `_*.example.com`, which also reaches the proofs of
`dev.example.com`. The pattern is now an underscore, exactly 32 `?`, a dot and the name. It is in these places:

- the apply role, by the parameter `DnsProofNames` of `roles.yaml`
- the role that writes, by `ProofNames` of `dns-roles.yaml`
- the policy of the session that Terraform asks for with that role

**It isn't a perfect wall.** A `?` of IAM matches a dot too. So whoever has the role for `example.com` can still make a made-up record such as
`_<28 characters>.dev.example.com`. A real proof of `dev.example.com` has 32 characters before its first dot, so it doesn't fit. The pattern stops mistakes, and
stops one environment from changing the real proofs of another.

**It depends on the length of AWS's records.** AWS's example has 32 characters, and its documents promise no number. If AWS makes them longer or shorter, Route 53 refuses
the record of a new certificate until rdk has another pattern. Certificates that exist renew with the record that is there.

The value for no names, `_none.none.invalid`, stays. The templates take that and the new pattern, and no longer `_*`.

### Whose record is it?

A record that begins with `_` belongs to the name that is left when its first label is taken away. The proof of `login.example.com` isn't one of `example.com`.

- **An old name with records left:** `bootstrap.sh` and `dns-roles.sh` looked at the number of labels already. So did what gives Terraform the old names (`leaving`).
- **A record that already proves a name:** `check-records.sh` took the proof of an inner name for one of the outer name. It takes only a record with one label
  before the name now.
- **AWS gives one page of records, from a name on.** Names inside this one can fill it. So `check-records.sh` asks from `_.<name>` on, as the two bootstrap scripts did.

An old outer name can stay allowed for longer than it has to. The scripts keep it while it has an address record, whoever made that. Cognito wants an address at `example.com` before
it takes `login.example.com`. If somebody adds one there after the site has gone, the scripts keep `example.com` until that record goes too.

### Room

The pattern is 31 characters longer for each name.

| Policy | Names of 30 characters before | Now |
| --- | --- | --- |
| The session for a `by-role` zone, 2,048 characters | 12 | 8 |
| The apply role's `WebPolicy`, for zones in its own account, 6,144 characters | 11 | 9 |

`rdk apply` counts them, and refuses more.

### Upgrading

- **`RolesVersion` is 37**, so every environment needs `bootstrap.sh` again. A deployment with the older rdk stops after that if the environment has names in a zone of its own account, as the
  older rdk looks for the older pattern.
- **`DNSRolesVersion` is 2.** `dns-roles.sh` has to run again where a zone is `by-role`. Nothing in the pipeline checks this: with the older roles a deployment works, but their pattern still
  reaches inner names. The session's own policy has the new pattern all the same. A new name needs the script in any case.

## Part 2: the CDN's name

This is built as approved. What turned out otherwise is under [What building it showed](#what-building-it-showed).

### What you write

```yaml
kind: cdn
name: site
description: The web app
bucket: site-files
connections:
  main:
    - name: app
```

The bucket has been a connection since later on 31 December 2026, `site-files: [{}]`, and `bucket` is refused. See `2026-12-30-cdn-design.md`.

Nothing is new in the deployment file. For the bare domain, the zone's entry there gives the full name:

```yaml
dns_zones:
  main:
    type: route53
    domain: example.com
    names: { app: example.com }
```

A site has one name at most. `rdk apply` refuses a second one, and a full name of more than 64 characters, which is the limit for a certificate's main name.

### What a visitor gets

| Address | Answer |
| --- | --- |
| `https://app.example.com/inbox?x=1` | The site, over IPv4 or IPv6, with TLS 1.2 or newer |
| `http://app.example.com/inbox?x=1` | A redirect to `https` |
| `https://d111.cloudfront.net/inbox?x=1` | A redirect to the same path and query on `app.example.com` |
| Any of these where the zone is `none` | As today: the site stays on its `cloudfront.net` address |

- **The redirect is temporary (302),** so browsers don't remember it if the name changes later. The small function that each CDN already runs makes it.
- **The minimum TLS version is fixed,** with no setting: AWS's `TLSv1.2_2025`.
- **The site's published address and its `url` output** become the new name. The output `domain_name` stays CloudFront's own, as a DNS record has to lead there.
- **Post-quantum encryption is on by itself.** CloudFront offers a quantum-safe key exchange with every security policy, and a browser that supports it uses it over TLS 1.3. The
  certificate's signature isn't quantum-safe.

### What is made

1. A certificate in `us-east-1`, where CloudFront needs it, and the record that proves it.
2. The name and the certificate on the CDN that is there already. Its `cloudfront.net` address stays the same.
3. An A and an AAAA record for the name, once the CDN has it.

A certificate is replaced before the old one is deleted.

### Adding, changing or removing a name

| Change | What happens |
| --- | --- |
| A new site with a name | No gap |
| Adding a name to a live site | Allowed. The old address redirects before the new name works, for about 5 minutes (3 min 46 s in the live test), and longer for a visitor whose DNS remembers that the name didn't exist. The plan warns of it |
| Changing or removing the name of a live site | Refused, before anything changes, until `deletion_protection: false` has been deployed. A zone with records can't become `none` at all: the connection goes first |

- **Installed apps and their offline data belong to the address.** People who installed the app at the old one have to install it and log in again.
- **If another CDN has the name already,** in any AWS account, AWS refuses it part of the way through the deployment. rdk can't see that beforehand. A DNS record that exists already is found in the
  plan, as in W7.
- **The addresses that an API, a bucket or a login client allows** are still written by hand. Add the new address to them before the site moves.

### Logins wait for the site

Cognito refuses `login.example.com` until `example.com` has an address. If the site and the pool ask the same `dns-zone`, the login name waits until the site's record is there, so
that the first deployment works in one go. The warnings about a missing address leave out a name that the deployment makes itself, in the same zone. Two zones can't wait
for each other, so there somebody adds that address first, as in W7, and the warnings stay.

### Permissions

From reading W7's roles, they allow all that a CDN's name needs. Nothing in `roles.yaml` or `dns-roles.yaml` changed. The live test, with the real roles, showed that they do.

### What building it showed

- **The redirect waits for the certificate.** Terraform would otherwise have changed the function at once, and the proof of a certificate can take half an hour or fail. The old address would have redirected to a
  name that didn't work for all that time. Now the gap is only the change of the CDN and its records.
- **The function takes the query as it came,** from `rawQueryString()`. The parsed one loses the order of repeated keys, and whether a key without a value had an `=`.
- **The records of sites are Terraform resources of their own,** `site` and `site_ipv6`. A login name waits for the first of them. Its own record stays in `address`, where W7 put it, so no login record is made
  again.
- **Every name was taken for a login name.** `bootstrap.sh` and `dns-roles.sh` would have asked for an address above a site too. The deployment's JSON has `need_address_above` now, the names for which that is so.
- **A zone with records can't become `none`,** also without protection. W7's `check-records.sh` refuses it. The connection has to go first, and that removes the name in every environment.
- **A name can't go from a login page to a site in one deployment,** or back. The two have different records, and `check-records.sh` refuses it with the same message as a name that changes its zone.
- **While a name changes, the site can't be used** for some minutes. The old records go first, so that none leads to a CDN that has let go of its name, and the new ones come last.

## The live test

One project in an AWS account for tests, with two environments: one zone by role, and one in the environment's own account. Deployments use the real plan and apply roles.

1. A site and a login page start together, with the login name inside the site's. Both answer, and the next plan shows no change.
2. The name works with a good certificate, TLS 1.1 is refused, and both kinds of address record are there.
3. The old address redirects with its path and query.
4. A live site gets a name, and the gap is measured.
5. Removing the name is refused, and then works after `deletion_protection: false`.
6. The role for the outer name is refused a proof of the inner one, and the made-up kind is tried as well.
7. The real apply roles delete everything.

**If AWS hadn't treated the pattern this way,** names inside each other would have been refused again.

### What the live test showed

Steps 1 to 7 passed on 31 December 2026, as the real plan and apply roles.

- **The pattern does what the design says.** The role for the outer name was refused a real-looking proof of the inner one, the inner one's own proof and its address. It could make the made-up kind.
- **A first deployment** of a site with a login page inside its name took 9 min 22 s, with nothing added by hand. Both answered within seconds of its end.
- **Adding a name to a live site** left a gap of 3 min 46 s, in which the old address redirected and the new one didn't work yet. The CDN and its Free plan stayed the same.
- **The redirect** kept each of 27 paths and queries letter for letter, with repeated keys, keys without a value and paths made to lead to another site. CloudFront itself refuses a path that begins with `/%2e%2e/` (400).
- **Taking the name off a CDN that stays ends in an error.** ACM went on saying that the CDN used the certificate for 45 minutes after the change of the CDN, both times that it was measured. Terraform's provider gives up after 20, and
  that can't be set. The site is fine by then, and has no name. The certificate stays in Terraform's state, and the next deployment after that time deleted it. The plan warns of this, and the pipeline explains the error.
- **The two other ways are fine.** When one certificate was swapped for another, as for a changed name, ACM let go of the old one within 22 seconds. That was a trial with a CDN made by hand. When the whole CDN was deleted, the
  certificate went in 1 second.
- **TLS 1.0 and 1.1 are refused, and the quantum-safe key exchange is offered** (`X25519MLKEM768`).

Not tested: a visit over IPv6 (its records are there), a changed name through rdk itself, and the pipeline on GitHub.

## Left for later

- A second name that redirects, such as `www.example.com` to `example.com`.
- An HTTPS record in DNS, which lets a browser use HTTP/3 from its first visit.
- Filling in a site's address by itself where an API, a bucket or a login client has to allow it.

## Sources

- [ACM: DNS validation](https://docs.aws.amazon.com/acm/latest/userguide/dns-validation.html), for the record's name
- [IAM: condition operators](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_elements_condition_operators.html), for `?`
- [CloudFront: alternate domain names](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/CNAMEs.html), for the certificate, the two records and names in use elsewhere
- [CloudFront: security policies](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/secure-connections-supported-viewer-protocols-ciphers.html), for the TLS versions
- [ACM: request a certificate](https://docs.aws.amazon.com/cli/v1/reference/acm/request-certificate.html), for the 64 characters
