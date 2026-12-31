- **One domain name can be inside another, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Production can have `example.com`, and development `dev.example.com`, in one zone or in two. Until the script has run, every apply stops before it changes anything, and a plan warns. If you have names already, run it just before you merge the upgrade, as deployments with the older version stop after it. Nothing that is deployed changes. `rdk apply` still refuses the same full name twice.

  **Run `rdk-managed/bootstrap/dns-roles.sh` again too, if you have a zone of the type `by-role`.** Nothing stops if you forget. With roles of your own for such a zone, narrow what the one that writes may do in the same way: CNAME records for an underscore, 32 `?`, a dot and the name.

  The role that deploys could make the record that proves a name to AWS, and those of all names inside it. Now it is held to `_`, exactly 32 characters, and the name. That stops one environment from changing the real proofs of another by mistake. It isn't a perfect wall, as a `?` of IAM matches a dot too.

  There is room for fewer names: about 8 of 30 characters in a zone of the type `by-role`, and as many for each environment in zones of its own account. `rdk apply` says so if there are too many.
