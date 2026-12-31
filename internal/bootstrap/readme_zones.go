package bootstrap

// zonesReadme is for a project with a dns-zone. It has nothing of a deployment.
const zonesReadme = `
## Domain names

The deployment file says, for each environment, in which zone its names are (` + "`dns_zones`" + `). Its JSON has
the full names. No role of the pipeline makes, changes or deletes a zone. ` + "`bootstrap.sh`" + ` makes those of the
type ` + "`managed`" + `, and never deletes one.

**Before a name for login pages can be deployed,** the name above it needs an A record: ` + "`example.com`" + `, for
` + "`login.example.com`" + `. Cognito refuses the name without one. If a CDN of the same project has the name above, from the
same ` + "`dns-zone`" + `, there is nothing to do: the deployment makes that record first. Otherwise its owner adds one, and any
address will do if nothing else uses it, such as ` + "`198.51.100.1`" + `, which is nobody's. The scripts and the plan say if
it is missing. A name for a CDN or an API needs nothing above it.

**Before the first name of an API can be deployed,** the account needs a role of AWS's own,
` + "`AWSServiceRoleForAPIGateway`" + `. The pipeline may not make it. ` + "`bootstrap.sh`" + ` looks for it if an API has a name in
this account, and asks before it makes it. By hand, that is:

` + "```sh" + `
aws iam create-service-linked-role --aws-service-name ops.apigateway.amazonaws.com
` + "```" + `

Only API Gateway can use it, for AWS's own part of a name. All projects of the account share it, so nothing here
deletes it.

### A zone in the environment's own account (` + "`route53`" + `)

` + "`bootstrap.sh`" + ` finds the zone with your login: a public one, with the longest name that the domain equals or is
under. If there are several with that name, it stops, and the deployment file has to say which, as ` + "`zone_id`" + `.
It asks the internet, with ` + "`dig`" + `, whether that zone is the one in use. It shows the zone, the names and the
roles, and asks if any of them is new or goes.

If you deploy in another way, do the same by hand. The JSON has every parameter but the zones' ids, as
rdk never looks anything up. Where it has ` + "`hostedzone/NONE`" + ` and ` + "`none`" + `, and the environment has names in such
a zone, find the id:

` + "```sh" + `
aws route53 list-hosted-zones-by-name --dns-name <the zone's name> \
  --query 'HostedZones[?!Config.PrivateZone].[Name,Id]' --output text
` + "```" + `

Then give these two parameters, with a comma between several:

- ` + "`DnsZoneArns`" + `: ` + "`arn:aws:route53:::hostedzone/<id>`" + `. (In China or GovCloud, ` + "`aws-cn`" + ` or ` + "`aws-us-gov`" + `.)
- ` + "`DnsZoneIds`" + `: ` + "`<the definition's name>=<id>`" + `. The pipeline reads the id there.

Or put ` + "`zone_id`" + ` in the deployment file: then the JSON has both.

### A zone that rdk makes (` + "`managed`" + `)

` + "`bootstrap.sh`" + ` makes the zone in this account, with a stack of its own, ` + "`<project>-zone-<domain>-<8 characters>`" + `. It asks first. Then it
prints the name servers that whoever has the zone above it has to put in an NS record there, and it prints them on each run
until that is done. A deployment that would make a certificate stops until then.

- The stack is in the Region of the first environment that needed the zone. All environments of this account with that domain share it.
- The zone stays if the stack is deleted. Don't delete the stack: only that says for certain that the zone is this project's, and without
  it ` + "`bootstrap.sh`" + ` stops.
- If a public zone of that name is there already and rdk didn't make it, the script stops. Find out whose it is.
- The script needs to read, make and tag zones, and ` + "`ec2:DescribeVpcs`" + `, which AWS lists for making one.

If you deploy in another way, make the zone yourself, and use the type ` + "`route53`" + `.

**When you remove this repository,** its zones stay, at US$0.50 a month each. Find out what else uses them, such as email. Take away
the NS record above a zone before you delete it, or somebody else may be able to take over the name.

### A zone that is reached through roles (` + "`by-role`" + `)

` + "`../dns-roles.sh`" + ` makes the two roles, from ` + "`../dns-roles.yaml`" + `. Someone with administrator access to the zone's
account runs it, before or after this directory's script:

` + "```sh" + `
AWS_PROFILE=<an admin profile for the zone's account> ../dns-roles.sh
` + "```" + `

The roles get the names of every environment that names them, and trust those environments' plan and
apply roles. Run it again when a name is added. A deployment stops while the roles lack one of its names.
The template also works by hand, and says how in its comments.

With roles of your own, put ` + "`zone_id`" + ` in the deployment file. The script then leaves them alone, and nothing
checks what they allow. The one that writes has to change A and AAAA records for the names, and CNAME
records for ` + "`" + ProofPrefix + "<name>`" + `, which has 32 ` + "`?`" + `. Both have to read the zone (` + "`route53:GetHostedZone`" + `, ` + "`route53:ListResourceRecordSets`" + `) and
its changes (` + "`route53:GetChange`" + `). Any branch can use the one that reads, so it must not write.

### To remove a name

Merge, and let the deployment destroy its records and certificate. Then run the scripts again, from the main
branch, and they take the name away from the roles. If you run them earlier, they keep it, and say "kept until its
records are gone". For a name in a ` + "`by-role`" + ` zone, ` + "`bootstrap.sh`" + ` asks the internet, as it may not read the zone.
A role or a whole zone is not kept: they show it with a ` + "`-`" + `, and ask.
`
