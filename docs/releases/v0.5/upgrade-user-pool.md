- **rdk can make user pools, so that people can log in, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make an Amazon Cognito user pool and what is in it. Nothing else that is deployed changes.

  A new kind of file, `kind: user-pool`, makes a pool and the apps that people log in to. People log in on Cognito's own pages, with their email address and a passkey, or a password and a code from an authenticator app. Only an administrator can add someone. The security settings are always the same, and no app has a secret. For each app you say where the pages may send people, with one list, or a list for each type of environment.

  Each app has to log out of the login page as soon as it has its tokens. The README says why. AWS refuses to delete a pool until its definition says `deletion_protection: false`. Do not rename a pool or a project once people have passkeys, as those belong to the login address.

  Another new kind, `policy/user-pool`, can say how many days a login lasts, and which pools can be deleted, by type of environment.

  `rdk apply` now warns when the `permissions` of your own Terraform name `cognito-idp`. If such a module makes a client with a secret, any branch can read it.
