# W7 part 2: zones that rdk makes (DD-77)

**Status:** approved on 31 December 2026 and built. It [passed its live test](#the-live-test) on 1 January 2027. **[M]** marks what was measured in live tests, **[D]** what AWS documents, and **[G]** a guess.

It is part 2 of [domain names](2026-12-30-domain-names-design.md) (DD-55).

## What you write

The definition doesn't change. In the deployment file:

```yaml
environments:
  test:
    dns_zones:
      main: { type: managed, domain: test.example.com }
  prod:
    dns_zones:
      main: { type: none }
```

`domain` is the zone's own name. `names` works as for the other types, but every full name has to be in the domain. `rdk apply` refuses `zone_id` and roles.

1. An administrator runs `bootstrap.sh`. It asks, makes the zone, puts its ID in the roles' policy, and prints four name servers.
2. A person puts those in an NS record for `test.example.com` in the zone above, or sets them at the registrar.
3. The pipeline deploys. It changes our records in the zone, never the zone.

## Where the zone lives

**A CloudFormation stack for each zone**, `<project>-zone-<domain, with - for each dot>-<8 characters of its hash>`. It is not in a roles stack, as environments can share a zone, and it must outlive any of them.

- The stack is in the Region of the first environment, by name, that needs the zone. It stays there.
- `DeletionPolicy: RetainExceptOnCreate`: the zone stays if its stack is deleted, and goes only if making it failed [[D][policy]].
- The stack has termination protection. `bootstrap.sh` turns it on again in each run.
- The pipeline's roles can't make, change or delete zones.
- Route 53 refuses to delete a zone that has records besides its own NS and SOA [[D][delete]].

### Whose zone it is

Only the stack says that a zone is ours. Its parameters have the domain and GitHub's number of the repository, and its output the zone's ID. `bootstrap.sh` looks for the stack by its name, first in the Region that the zone's tag gives, and then in the Regions of this account's environments. It stops, says to investigate, and changes nothing if:

- there is a public zone of that name, and no such stack
- the stack is for another repository or domain, or is in two Regions
- the stack's zone is gone, or another is in its place.

### The tags

| Tag | Zone | Stack | Value |
| --- | --- | --- | --- |
| `rdk:project` | Yes | Yes | The project, as on everything that rdk makes. Costs go by it |
| `rdk:zone-stack` | Yes | No | The ARN of the stack, with its Region |
| `rdk:environment` | No | No | Several environments can share the zone. A name would be wrong for all but one, and would change with each bootstrap |

- Neither value depends on the definition's name, the environment, the state profile or rdk's version. So none of those changes a tag.
- Each run compares the tags with these. CloudFormation doesn't notice a change that somebody made, so the script puts the zone's right itself (`route53:ChangeTagsForResource`), and reads them again. It updates the stack for the stack's own.
- It says what each was. It asks nothing, as the stack has made certain that the zone is ours.
- Tags of the user's own stay, on both.

## The order in `bootstrap.sh`

1. It looks for each zone, before any roles stack. For one that isn't there it shows the name, the price and what stops being found, and asks.
2. The rest of the questions use the zone's name, as it has no ID yet. A `route53` entry with a domain inside a zone that is to be made finds that one, as it will once the zone is there.
3. After the last yes it makes the zones. It looks once more that nobody made one meanwhile. If making one fails, no roles stack was changed.
4. It puts the IDs in the parameters of the roles stacks, and deploys those.
5. At the end it says which zones aren't connected, with the record to add, and which of the project's zones nothing uses.

## When something changes

rdk never deletes a zone.

| Change | What happens |
| --- | --- |
| Definition removed | Names go first, by a deployment, as before. The zone stays |
| Definition renamed | Same zone and tags. Names take two deployments, as before |
| Another `domain` | A new zone, with new servers. The old one stays. Names take two deployments |
| `managed` to `none` | Refused while the names have records. The zone stays |
| `managed` to `route53`, same domain | Same zone and ID, so nothing moves |
| `route53` to `managed` | Refused, as rdk didn't make that zone. Keep `route53` |
| To or from `by-role` | Another zone: two deployments |

`bootstrap.sh` lists this project's zones that no environment has a domain in. It finds them by their tags. It says to find out what still uses them. **The NS record above goes before the zone:** if it stays behind, somebody else may be able to take over the name [[D][dangling]].

## Sharing, and names that are taken

- **Same project, account and `domain`:** one zone. Each environment's role may change only its own names in it.
- **One domain inside another, same account:** say `managed` for `example.com`, and `route53` with `domain: test.example.com` for the other. That needs no NS record.
- **Another project, same account:** it uses `route53`. With `managed` its `bootstrap.sh` stops, though AWS would allow several zones of one name [[D][same]].
- **Another account:** nothing here can see its zones. If the internet already has name servers for the domain, `bootstrap.sh` shows them, and a person has to type yes. No option answers that, not even `--allow-new`. A domain that was just registered has its registrar's servers, so it isn't an error.

## Before the zone above points to it

AWS proves a certificate only if the internet finds its record. Terraform would wait 30 minutes and fail, with some parts made.

- **How it asks.** It finds the servers of the nearest zone above, and asks one of them for the NS records of the domain. Resolvers remember for a while that there were none, and those servers don't. If none of them answers, as in a network that blocks it, it asks the usual resolver.
- **What counts as connected.** One of the zone's servers is enough.
- **`bootstrap.sh`** prints the four servers on each run until then. It doesn't wait.
- **A plan warns. A deployment stops,** before it changes anything, if it would make a certificate in the zone, or if one is there that has waited for its proof since an earlier deployment. This is so for `route53` too.
- If DNS can't be asked, or the zone's servers can't be read, it warns and goes on.

It usually takes minutes, and up to 48 hours [[D][time]]. In the last test it took a few minutes at most [M].

The login name `login.test.example.com` still needs an A record at `test.example.com`. If no site has that name, a person adds the record in the new zone.

## Permissions and sizes

- **Roles:** nothing new. They can already read the zone's name servers. `RolesVersion` and the sizes of the policies stay. In the policies, `managed` is the same as `route53`.
- **`bootstrap.sh`:** its administrator also makes, reads and tags zones, and needs `ec2:DescribeVpcs`, by AWS's page [[D][cfn]]. It reads `tag:GetResources` for the list of unused zones, and goes on without it.

## Price

- **US$0.50 a month for each zone**, and US$0.10 after the first 25. The whole month is charged at creation, and then monthly. Free if deleted within 12 hours [[D][price]].
- Queries: US$0.40 a million. Our address records are free, as they are aliases to AWS [[D][price]].

## The live test

An API with a name, in an account for tests. The owner of a real domain adds and removes one NS record. It showed that:

1. `bootstrap.sh` makes the zone, with the tags above on the zone and the stack. A second run changes nothing.
2. The deployment stops before the NS record is there, and works after it, without another bootstrap.
3. A second environment shares the zone, and its tags stay.
4. Tags that somebody changed or took away are put right, on the zone and on the stack, and others stay.
5. It refuses a zone of that name that it didn't make.
6. The roles can't delete the zone, or change its NS record or its tags.
7. Deleting the stack leaves the zone, and the next run stops.
8. Changes to `route53` and to `none` leave the zone as it was, and the script lists it as unused.

**Passed on 1 January 2027**, all 121 checks of the test proper, with the real roles. Measured:

- The first deployment after the NS record took 116 seconds, with the certificate, and the name answered 1.4 seconds later.
- A changed tag on the stack makes CloudFormation write the stack's tags on the zone too. Those of rdk stay right.
- When making a stack failed after AWS had made the zone, the zone went with it.

**Not tried:** environments in two Regions with one zone, as only one Region of the test account has rdk's state bucket; another state profile or version of rdk; and the pipeline on GitHub. rdk's own tests have the first two.

[policy]: https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-attribute-deletionpolicy.html
[delete]: https://docs.aws.amazon.com/Route53/latest/APIReference/API_DeleteHostedZone.html
[dangling]: https://docs.aws.amazon.com/Route53/latest/DeveloperGuide/protection-from-dangling-dns.html
[same]: https://docs.aws.amazon.com/Route53/latest/DeveloperGuide/hosted-zone-public-considerations.html
[time]: https://aws.amazon.com/blogs/security/regional-routing-for-aws-access-portals-implementing-custom-vanity-domains-for-iam-identity-center/
[cfn]: https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-route53-hostedzone.html
[price]: https://aws.amazon.com/route53/pricing/
