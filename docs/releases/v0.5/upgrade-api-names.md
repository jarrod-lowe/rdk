- **An API can have a name of your own, such as `api.example.com`, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make names in API Gateway with the tags of the project and environment, and change and read those.

  An `http-api` connects to a `kind: dns-zone` with the name that it wants. rdk makes the certificate, the records and the name, which answers over IPv4 and IPv6. AWS's own address goes on working, so nobody's calls break. Your functions still call that one. The tests after a deployment, which wait up to two minutes for a new name, and the `url` that you publish for other projects, use the name. A plan that changes or removes a name warns, as whoever has the old one finds nothing there.

  The first name in an account needs a role that belongs to AWS, `AWSServiceRoleForAPIGateway`. `bootstrap.sh` makes it if it is missing and one of your APIs has a name, and it asks first.

  One thing changes in every API that is deployed: its log now also says which host name each request was sent to, as `domainName`. For a call to the name, the address that it came from can be an IPv6 one.
