# W7: domain names (DD-55)

**Status:** approved on 30 December 2026. Part 1 is built, and its [live test](#the-live-test) passed that day.

**Superseded in part by [DD-66](2026-12-31-cdn-names-design.md):** one name may be inside another, and the permission for the records that prove a name is narrower. `RolesVersion` is 37. The sentences are marked below.

`kind: dns-zone` holds a domain for each environment. A user pool asks it for a name for its login pages. HTTP APIs have [part 3](2026-12-30-api-names-design.md), and CDNs have [DD-66](2026-12-31-cdn-names-design.md).

| Part | What |
| --- | --- |
| 1 | `dns-zone` with the types `route53`, `by-role` and `none`, for login pages |
| 2 | [`managed` zones](2026-12-31-managed-zones-design.md), which `bootstrap.sh` makes (DD-76) |
| 3 | [Names for HTTP APIs](2026-12-30-api-names-design.md) (DD-69) |
| Later | `by-hand` (rdk lists the records and waits), a script of the project's, NS and DNSSEC records in a parent zone, moving a zone, CDNs |

## What you write

```yaml
kind: dns-zone
name: main
description: Where our names live
---
kind: user-pool
name: people
connections:
  main:
    - name: login
```

The deployment file says what the zone is in each environment:

```yaml
environments:
  dev:
    dns_zones:
      main: { type: none }
  test:
    dns_zones:
      main: { type: route53, domain: test.example.com }
  prod:
    dns_zones:
      main:
        type: by-role
        domain: example.com
        read_role: arn:aws:iam::111122223333:role/dns-read
        write_role: arn:aws:iam::111122223333:role/dns-write
```

| Type | What it is | Settings besides `domain` |
| --- | --- | --- |
| `route53` | A zone that exists in the environment's account | `zone_id`, only if the lookup finds several |
| `by-role` | A Route 53 zone reached through two roles, usually in another account | `read_role` and `write_role`, both required. `zone_id`, unless rdk's template made the roles |
| `none` | No domain. AWS's own addresses stay, and `rdk apply` says so each time | None, and no `domain` |

- **A name is a connection** (DD-6). The zone offers `name`, and what uses it takes one at most.
- **The full name** is the name asked for, a dot, and the domain. `names: { login: signin.example.net }` in the zone's entry gives a full name that follows no pattern.
- **The domain needn't be the zone's own name.** The scripts look for a public zone called `test.example.com`, and then `example.com`.
- `rdk apply` works out names and never looks anything up (rule 2).

`rdk apply` refuses:

- a zone that an environment doesn't describe, or an entry for a zone that no definition has
- a full name used twice in one deployment. *(Superseded by DD-66, which allows it:)* or one name inside another. Proving the outer one needs records like `_x.<name>`, which could reach those of the inner one
- more names than fit in a session of a `by-role` zone, which is about 8 of 30 characters. AWS takes 2,048 characters for its policy. A second `dns-zone` can have the same domain and roles
- more names or roles than fit in the policies of the environment's own roles
- a login name of more than 63 characters, which is Cognito's limit
- the same role for reading and writing, or a role that this project makes itself
- a Region outside the `aws` partition, for a user pool's name, as `us-east-1` isn't there

## What is made

For each name, in the environment's own account unless it says otherwise:

1. A certificate, always, in the Region that the using resource needs: `us-east-1` for a user pool. It is replaced before the old one is deleted.
2. The record that proves it, in the zone. It stays, as AWS renews the certificate only while it is there.
3. The pool's custom domain, once the certificate is proved. Its passkeys belong to that name (`WebAuthnRelyingPartyID`).
4. An alias A record for it, in the zone.

- Cognito's own address stays beside it, so that adding a name deletes nothing. Passkeys work on the new name only.
- The published login address, and those for logging out and adding a passkey, use the new name. The issuer stays.
- With `none`, none of these is made. This changes rule 4 of the philosophy: how a zone is reached may decide which DNS parts are made, and nothing else may.
- Cognito refuses a name until the name above it has an address record. Its owner adds that. `bootstrap.sh`, `dns-roles.sh` and the plan check for it, and say what to add.

## Changing or removing

**A name:** change the files, and run `rdk apply`. Then run `bootstrap.sh`, and `dns-roles.sh` too if the zone is `by-role`. Deploy, and run them again. The first run allows the new name, and keeps the old one while it has a record in the zone. The second drops the old one.

**A `dns-zone` definition:** first remove the connections to it, and deploy as above. Then remove the definition and its entries in the deployment files. The other order fails, as Terraform needs the zone's provider to delete its records.

## What stops a deployment

Each is an error in the plan and in the deployment, before anything changes, unless it says otherwise:

- **A record that already exists,** and that Terraform's state doesn't have. rdk never takes one over, even with the right value. The message shows the record and says to investigate: someone made it, perhaps on purpose, such as another project that chose the same name. It says how to find out whose it is (CloudTrail keeps 90 days), and to choose another name if it is in use. It never says to just delete it.
- **Adding, changing or removing the login name of a protected pool that already exists.** Everyone's passkeys would stop working. To do it on purpose, deploy `deletion_protection: false` first, as for the pool's own address.
- **A change of a name's zone or type,** for now.
- **Roles that don't have all our names,** in the environment's account, or in another if rdk's template made them. That is a warning in a plan. Names that are no longer needed give a notice.

These only warn:

- **A record that already proves a name, in a plan that makes its certificate.** AWS says what that record is called only once the certificate exists, so nothing can tell a clash from the record of another certificate. If it is a clash, Terraform refuses it in the deployment, after the certificate is made. Nothing is taken over.
- **No address record at the name above a login name.** Cognito refuses the login name then.

## The roles

`RolesVersion` 29 *(37 since DD-66)*. New permissions of the apply role go in `WebPolicy`, and those of the plan role in its inline policy.

| Who | May | On |
| --- | --- | --- |
| Apply | `route53:ChangeResourceRecordSets` | The zone's ID. A and AAAA for the exact names, and CNAME for `_*.<name>` *(superseded by DD-66: `_`, 32 `?`, a dot and the name)*, each with a `Null` check, as `ForAllValues` passes when a key is missing |
| Both | `route53:GetHostedZone`, `ListResourceRecordSets` | The zone's ID. AWS can't limit reading by name |
| Both | `route53:GetChange` | Any change |
| Apply | `acm:RequestCertificate` | `acm:DomainNames` exactly the names, `acm:ValidationMethod` DNS, and both tags |
| Both | Read a certificate and its tags | Both tags. Any Region, as a generated bootstrap file names none |
| Apply | Delete and tag a certificate | Both tags |
| Apply | `cloudfront:UpdateDistribution` | Any distribution, but only when Cognito asks for the role (`aws:CalledVia`), and only if the environment has a name. Cognito changes one of AWS's own, which nobody knows before. The role's own calls aren't allowed by this, also on a distribution without tags. Denied on one that has another project's or environment's tag |
| Plan | `sts:AssumeRole` | The read roles that the deployment file names |
| Apply | `sts:AssumeRole` | The write roles that it names |

- **No role of the pipeline makes, changes or deletes a zone.**
- Both roles are denied `sts:AssumeRole` since DD-34. The denial gets one exception: the roles that the deployment file names, which an administrator approves in `bootstrap.sh`.
- With no name in use, the parameters hold values that match nothing. The roles of a `by-role` zone stay in theirs, as Terraform needs them to read and delete the records of its last name.
- An old name stays allowed while it has a record in the zone. `bootstrap.sh` looks, and drops it when it is run after the deployment. If it can't read the zone, it keeps the name and says so. It may not read a `by-role` zone, so there it asks the internet whether the name still has an address. A wildcard record in such a zone keeps an old name in `CertificateNames` for ever, which does no harm.

`bootstrap.sh` looks up the zone's ID for `route53`. It checks that the internet uses that zone, stops if several match, and shows the zone, the names and the roles before it asks. The IDs go in the stack's parameters, where the pipeline reads them.

## Zones reached by role

If the project has a `dns-zone`, `rdk-managed/bootstrap/` gets `dns-roles.yaml`, a CloudFormation template for the two roles, and `dns-roles.sh`. Someone with access to the zone's account runs the script. It finds the zone, shows what it will do, and deploys the template after a yes. The roles get the names in the deployment file.

- The read role trusts the plan roles of the environments that name it, and the write role their apply roles. The trust names the account, with `aws:PrincipalArn` as a condition, so it doesn't matter which is made first. That has the role's path in it.
- The write role allows the names of all those environments. Terraform therefore asks for a session limited to the environment's own names, and to its old ones whose records it is to delete. If they don't all fit in the session's policy, the plan of the deployment fails and says to change fewer names at a time. That stops mistakes, and not someone who changes the pipeline's code on purpose. Separate roles stop both.
- `dns-roles.sh` keeps an old name while it has a record in the zone, and drops it when it is run again after the deployment.
- The read role may also read the roles' own stack. From there the pipeline takes the zone's ID, and checks the names.
- A `by-role` zone without a `zone_id` has rdk's roles. With roles of the owner's own, the deployment file has `zone_id`, and nothing checks them: rdk can't see what they allow, or whether the read role can write.
- `dns-roles.sh` stops if one of the roles exists and its stack didn't make it, or if a role is in two pairs. Each zone needs a pair of its own.

## Between the parts of the code

The deployment's JSON has, for each environment:

```json
"dns_zones": {
  "main": {
    "type": "by-role", "domain": "example.com", "zone_id": "",
    "read_role": "arn:…", "write_role": "arn:…",
    "names": { "login": "login.example.com" }
  }
}
```

`names` has the full name of each name in use. Every key is always there, and empty where it has no value.

Terraform's `deployment` variable gets `dns_zones`, a map with `type`, `zone_id`, `role`, `names` and `leaving`. The scripts fill it in: `role` is the read role in a plan, and the write role in a deployment, which makes its own plan. `zone_id` is the one in the JSON, or the one that the stack has. `leaving` is a sorted list of full names. Each has an A or AAAA record, or the CNAME that proves it, in this environment's own Terraform state, and `names` no longer has it. (A deployment that stopped part of the way can have left the proof alone.) It is empty in a plan, which deletes nothing, and in most deployments. A zone of type `none` has none. The variable has `dns_zones` only if the project has a `dns-zone`.

Each `dns-zone` gets a provider of its own, which uses `role` if there is one, also when no name is in use. Only its module gets that provider, and it makes every record. What uses a name makes the certificate and gives the zone's module the records to make.

The roles stack has these parameters. Each is a list, except the last:

| Parameter | What |
| --- | --- |
| `DnsZoneArns` | The zones of type `route53` |
| `DnsNames` | Their full names |
| `DnsProofNames` | `_*.<name>` for each *(superseded by DD-66: `_`, 32 `?`, a dot and the name)* |
| `CertificateNames` | The full names of every zone, however it is reached |
| `DnsReadRoles`, `DnsWriteRoles` | The roles of `by-role` zones |
| `DnsZoneIds` | `main=Z0123,other=Z0456`, for the pipeline to read |

## The live test

Done on 30 December 2026, in two accounts, with one environment whose zone is `by-role` and one with `route53`. The deployments used the real roles, the generated
Terraform and the pipeline's checks, but not GitHub, nor `plan.sh` and `apply.sh` as a whole. What it showed:

### Making a name

- The first deployment of a pool with a name took 332 seconds. Cognito's domain was 3 to 4 minutes of that, and each record half a minute. The login page answered
  when it was first asked, about two minutes later, with a good certificate.
- Cognito refuses a name while the name above it has no A record. The pool is then there without its domain, and the same deployment works once there is one.
- The pool can have the name for its passkeys (`WebAuthnRelyingPartyID`) before it has the domain. A later change of something else in the pool leaves that name as it was.
- A certificate in `us-east-1` takes its tags in the request, and the condition on them allows it.

### CloudFront's permission

- Without `cloudfront:UpdateDistribution` Cognito refuses to make a domain: `InvalidParameterException`, "Insufficient permissions. CloudFront UpdateDistribution
  permission is required". So it looks like a wrong value, and not like a refusal by IAM.
- With the condition `aws:CalledVia` for `cognito-idp.amazonaws.com` it makes the domain, so the role has that condition. `aws:ViaAWSService` works too, but lets every service ask.
- To delete a domain needs no permission for CloudFront.
- CloudTrail showed that every call of `UpdateDistribution` by the test's roles came by way of `cognito-idp.amazonaws.com`. One of them was from a deployment with
  the narrowed permission, which worked.

### Taking a name out

- The pipeline's check stops it while the pool is protected. After `deletion_protection: false` the deployment deletes the domain, both records and the certificate, in 91 seconds.
- The pool then has no name for its passkeys.
- Cognito gave the same name back 390 seconds after the removal, and refused nothing. A shorter wait wasn't tried.

### The roles

- `aws:PrincipalArn` has a role's path in it, so the trust of the `by-role` roles is right for a pipeline role with a path.
- Dev's roles could take on the two roles of the zone that they should, and no other role that was tried. The write role was refused other names, the names above and below, and MX, TXT, NS
  and other CNAME records.
- The check stops the plan and the deployment if there is a record that isn't rdk's, and Route 53 itself refuses to make a second one.

**Not tested:** a pipeline in GitHub, a login with a passkey, `dns-roles.sh` a second time after a name has gone, and CloudTrail in the zone's account.

**The cost** was about US$0.31, all of it AWS Config's 102 recorded changes. It used no GitHub Actions.
