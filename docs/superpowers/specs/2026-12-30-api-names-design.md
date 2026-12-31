# W10: names for HTTP APIs (DD-69)

**Status:** approved on 30 December 2026, with all six recommendations, and built that day. It is part 3 of [W7](2026-12-30-domain-names-design.md) (DD-55).
The [live test](#live-test-about-us035) passed on 2026-12-31, and what it showed says "measured". **[M]** marks what it did not show. [What the build showed](#what-the-build-showed) is at the end.

## What you write

```yaml
kind: http-api
name: core
connections:
  main:            # the dns-zone
    - name: api    # api.example.com
```

The deployment file doesn't change: `none` leaves AWS's address, and `names` can give another full name. An API has at most one name, which is the whole host, with no path. A name has at most 64 characters, as [a certificate's first name does][acm].

## What is made

In the API's module, in the API's Region:

1. A certificate, with both tags, replaced before the old one goes. [AWS wants it in the API's Region][regional].
2. `aws_apigatewayv2_domain_name`: `REGIONAL`, `TLS_1_2`, `dualstack`, tagged: see [IPv6](#ipv6).
3. An API mapping with an empty path, to `$default`. It waits for the stage.

The zone's module makes the proof and the two aliases, for IPv4 and IPv6, from the same two outputs that a pool has.

- **TLS limit:** [AWS's newer policies, with post-quantum TLS, are for REST APIs only][tls]. An HTTP API can't be mapped to a name that uses one.
- **Routing rules** [send requests only to REST APIs][rules], so we use a mapping.
- **Quotas:** [120 names per Region][quota]. AWS takes [one creation, change or deletion of a name every 30 seconds per account][limits]. Two in one deployment worked: 73 resources in 108 seconds, and the names answered 7 and 11 seconds after that (measured).

## What `url` means

| Who asks | Address | Why |
| --- | --- | --- |
| A function's connection, and a module of the project's own | AWS's | It works while the name is being made, changed or removed |
| This project's tests | The name | So that a deployment shows that it works |
| `published-addresses`, README | The name | It is the one to give to others |

- **A function can't wait for the name.** If it also answers that API, Terraform would have a cycle. Without waiting, its calls would fail for minutes.
- **Signed calls:** [IAM judges the API's id, not its host][arn]. The host is part of the signature, so a caller signs for the name. AWS's documents don't say outright that this works for HTTP APIs, and it does (measured). The tests' client takes the Region from `AWS_REGION` for such a host, which `deploy-tests.sh` sets to the environment's, also on a laptop, and `external-api` already accepts one.
- **Login tokens:** issuer, client and scope have no host, so nothing changes (measured).
- **CORS:** `cors_origins` lists pages, not APIs, so it stays. An app has to list the new address in `settings_allowed_addresses`.
- **Live updates** have an address of their own.
- **Other projects** read the published address when they deploy, so they use the old one until then.

## AWS's own address

**It stays open, with no setting.** Both addresses have the same checks, limits and log, so closing it protects little. The log gets `$context.domainName`, to show who still uses it.

[Closing it is possible][disable]; callers then [get a 404][closed]. That would break functions' calls, other projects until they deploy again, and pages not yet changed.

## A live API

- **Adding** a name changes nothing at the old address, so no downtime. In the live test Terraform took 40 seconds for it, AWS's address answered each of 135 calls
  meanwhile, and the deploy tests passed 11 seconds after Terraform had ended (measured).
- **Changing** it stops the old name at the start of the deployment, as its record and its mapping go first. The new one works once its certificate is proved, some
  minutes later. In the live test the old one stopped 7 seconds after Terraform began, Terraform took 143 seconds, and the new one answered 17 seconds after that (measured). Pages and other projects that have the old name fail until they change.
- **Removing** it is the same, and `url` goes back to AWS's. It took 69 seconds (measured).
- The plan warns of a change or removal. `bootstrap.sh` runs before and after, as in W7.
- **Reuse** after deletion: AWS took the same name again at once (measured).

## The certificate and Cognito

A pool and an API can't have the same full name: there is one address for each. Different names have different proofs. If a name moves from a pool to an API, both certificates have [the same proof, in any Region of one account][proof], so the zone's record stays. That move needs W7's step for a protected pool.

AWS warns against [two certificates for one name in a Region][regional], such as a wildcard one. The README says so.

## Permissions

`RolesVersion` 36. [The ARN of a name][iam] has the name in it, but creation is on `/domainnames`, which hasn't. AWS lists tag conditions for both. So we use tags, as for APIs, and need no list of names.

| Where | Change | Characters |
| --- | --- | --- |
| Apply, inline `CreateApiNames` | `/domainnames`: create, if the request has both tags | about 260 |
| Apply, inline `ChangeOwnApis` | `/domainnames/*`: change, map, delete, by tags | about 55 |
| Plan, inline `websites`, and `WebPolicy`: `ReadWebsites` | `apigateway:GET` on `/domainnames/*`, by tags | 71 in each |
| `ReadPolicy` (5,245), `DeployPolicy` (5,975) | Nothing | 0 |

- `roles.yaml` grows by 618 bytes, to 55,669 in the largest golden project. It goes through the state bucket, where CloudFormation takes 1 MB (DD-68), so this is no limit. At their longest, the apply role's inline policies went from 9,227 to
  9,542 characters and the plan role's from 4,337 to 4,408, both of 10,240. `WebPolicy` went from 4,691 to 4,762, of 6,144.
- **Reading a name is not in `ReadPolicy`**, as this design first had it. The definitions' own permissions need the room there. With secrets (DD-61) and 59
  characters more, the golden project `parameters` no longer fitted, and nor would a user's project like it.
- The reference also lists `AddCertificateToDomain` for creation, though it describes it as for mutual TLS. It is not needed (measured).
- **AWS judges a mapping by the tags of its name** (measured, with a name of the project's own), as it does the parts of an API. So `ChangeOwnApis` is enough for both. It refuses
  a mapping for a name of another project, of another environment or without tags (measured).
- **The tags in the request that makes a name** do not count as the name's own (measured 2026-12-31), as they do for an API. With them in `ChangeOwn`, AWS refused `apigateway:POST` on `/domainnames`. So
  `CreateApiNames` asks for them in the request (`aws:RequestTag`), as `CreateLiveUpdates` does.
- **AWS checks a change of an API's tags as a change of the API too** (measured), which is why `ApiTags` can be for all of them. It does the same
  for a name: the apply role can change the tags of its own, and cannot claim another's (measured).
- **A role of AWS's own:** the first name in an account needs [`AWSServiceRoleForAPIGateway`][slr]. The pipeline may not make it. `bootstrap.sh` makes it if it is missing.

## Failures

- **Halfway:** AWS's address still works. The next deployment goes on from there, with one exception. If Terraform is stopped while AWS makes something, AWS can finish that, and
  Terraform does not know of it. In the live test that was the mapping. The next deployment then failed: `409 ConflictException: ApiMapping key already exists for this domain
  name` (measured). It is Terraform's usual weakness, and a name that was cut off is the same (not measured). Taking the name out of
  the definition and deploying (107 seconds), and then putting it back (129 seconds), puts it right with the pipeline's own role, and AWS's address works throughout (measured). The module
  cannot take over a mapping that is there, and should not: something else may have made it.
- **An unproved certificate:** Terraform stops after 30 minutes.
- **An existing record:** `check-records.sh` stops it, as now. The check for an A record above the name stays for pools only.
- **A name that exists in API Gateway** already: AWS refuses it.
- **Deleting:** AWS may say for a while that the certificate is in use. The provider retries for 20 minutes.

## Tests

Golden and policy tests, and a Terraform run with the pretend AWS that adds, changes and removes a name. One API there calls itself, and one environment has `none`.

## Live test, about US$0.35

In the Sandbox, with one `route53` and one `by-role` zone. Mostly AWS Config's records; a zone is free if deleted within 12 hours.

1. Try the two permission questions and the service role with a small role.
2. Deploy an API, then add a name while calling it every second.
3. At the name: signed, token, open and CORS calls. (IPv6 came after it.)
4. Give two APIs names in one deployment.
5. Change the name, remove it, and use it again at once.
6. Stop a deployment halfway, and repeat it.

## IPv6

Built on 31 December 2026, after the live test above, and tried in AWS the same evening **[M]**: a live name changed in place, in 38 seconds of Terraform (30 of them for the new record), and
answered every call meanwhile, one each second. It kept its certificate, its A record and all its tags. Six of Route 53's health checkers then got a 200 at its IPv6 address.

- **The name is `dualstack`** (`ip_address_type`). [AWS changes that in place][ipname], and so does Terraform's provider, which waits until the name is ready again.
- **AWS's own address stays with IPv4.** [A name need not have the same type as its API][ipname], so the name answers over IPv6 without a change there.
- **An AAAA record, `address_ipv6`, is beside the A one, `address`.** The zone's module is told which names get it (`ipv6_names`), as a login name gets none. The A record keeps its place in
  Terraform's state, so nothing is made again for a live name. The AAAA record waits for the change of the name, and goes before the name does.
- **No permission changes.** The apply role may already change its names, and both the roles and the session's policy allow AAAA for the exact names, also with the first version of `dns-roles.sh`.
- **`check-records.sh` stops for an AAAA record that somebody else made**, also beside our own A record.
- **The address in the log can be an IPv6 one.** Nothing of rdk's reads the caller's address.

## What the build showed

- **`bootstrap.sh` knew only names for logins.** It warned of a missing A record above every name. It now has the kind of what asks for each name (`NAME_KINDS`). The same list says
  whether the account needs AWS's role.
- **The new name is made before the old one is deleted, and that helps little.** The zone's module deletes the old record first, so the old name is gone by then.
- **The tests of a deployment** start as soon as Terraform ends. In the live test the first 200 came 17 to 30
  seconds after that, and a later connection could still get API Gateway's own certificate, as its servers learn a name at different times (measured). So the tests' client sends a
  request again if DNS has no such name or the certificate is for another, within the two minutes that all tests share. Then nothing was sent, so nothing is done twice. It never
  takes a wrong certificate, and any other error is final. This was built after the test, and was not tried in AWS.
- **A server that knows a name and not its mapping** may answer 403 with AWS's `{"message":"Forbidden"}` **[M]**. A test that wants a refusal would then pass without reaching the API.
- **The log shows which host was called** (measured).

## Decisions

All are the user's, of 30 December 2026.

1. AWS's own address stays open, always.
2. The project's functions go on calling AWS's address. Tests and other projects use the name.
3. One name for each API, with no paths.
4. Changing or removing a live name warns, and does not stop, as nothing is lost for good.
5. `bootstrap.sh` makes AWS's service role, so the pipeline needs no such permission.
6. IPv6 comes once the zone's module has AAAA records. It has had them since DD-66, and names of APIs use them.

[acm]: https://docs.aws.amazon.com/cli/latest/reference/acm/request-certificate.html
[regional]: https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-regional-api-custom-domain-create.html
[tls]: https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-custom-domain-tls-version.html
[rules]: https://docs.aws.amazon.com/apigateway/latest/developerguide/rest-api-routing-rules.html
[quota]: https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-quotas.html
[limits]: https://docs.aws.amazon.com/apigateway/latest/developerguide/limits.html
[arn]: https://docs.aws.amazon.com/apigateway/latest/developerguide/arn-format-reference.html
[disable]: https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-disable-default-endpoint.html
[ipname]: https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-custom-domain-names-ip-address-type.html
[closed]: https://repost.aws/knowledge-center/api-gateway-disable-endpoint
[proof]: https://docs.aws.amazon.com/acm/latest/userguide/dns-validation.html
[iam]: https://docs.aws.amazon.com/service-authorization/latest/reference/list_apigateway.html
[slr]: https://docs.aws.amazon.com/apigateway/latest/developerguide/using-service-linked-roles.html
