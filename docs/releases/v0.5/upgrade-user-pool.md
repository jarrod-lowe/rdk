- **rdk can make user pools, so that people can log in, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make an Amazon Cognito user pool and what is in it, and can read the names and login addresses of every pool in the account and region. They cannot read or change users. Nothing else that is deployed changes.

  A new kind of file, `kind: user-pool`, makes a pool and the apps that people log in to. People log in on Cognito's own pages, with their email address and a passkey, or a password and a code from an authenticator app. Only an administrator can add someone. The security settings are always the same, and no app has a secret. For each app you say where the pages may send people, with one list, or a list for each type of environment.

  Each app has to log out of the login page as soon as it has its tokens. The README says why. A passkey belongs to the login address, which has the names of the project, the environment and the pool in it. So choose all three before people add passkeys. The pipeline stops a new name for a pool that has deletion protection, and `rdk apply` refuses a new name for the project. Nothing stops a new name for an environment: the new one starts empty, with a new pool, and the old one stays in AWS with nothing to manage it.

  The pipeline now stops a plan that deletes a user pool with deletion protection, or its login address, as a new name for the pool does. Nothing is changed then. This also covers an `aws_cognito_user_pool` in Terraform of your own. The plan of the pull request fails as well, and its comment still shows the changes. To delete a pool on purpose, deploy `deletion_protection: false` first.

  Every deployment now makes a plan, checks it, and applies exactly that one. If it says `Saved plan is stale`, something else changed the state in between: run the job again.

  Another new kind, `policy/user-pool`, can say how many days a login lasts, and which pools can be deleted, by type of environment.

  `rdk apply` now warns when the `permissions` of your own Terraform name `cognito-idp`. If such a module makes a client with a secret, any branch can read it.
