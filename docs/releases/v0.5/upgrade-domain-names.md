- **People can log in at a name of your own, such as `login.example.com`, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. Nothing that is deployed changes until you use it.

  A new kind of file, `kind: dns-zone`, holds a domain, and a user pool connects to it with the name that it wants. The deployment file says what the zone is in each environment, in `dns_zones`: a zone of Route 53 in the same account, one that is reached through two roles, or `none`. rdk makes the certificate and the records, and never the zone. With `none` the pool keeps Cognito's address, and `rdk apply` says so each time. The README has an example.

  **Think before you add a name to a pool that people use.** Passkeys that they have made will not work at the new name. The pipeline stops such a change while the pool has deletion protection.
